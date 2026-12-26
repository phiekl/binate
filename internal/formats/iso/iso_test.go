// SPDX-FileCopyrightText: 2026 Philip Eklöf
//
// SPDX-License-Identifier: MIT

package iso

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"
	"pxy.se/go/iso9660"

	"pxy.se/go/binate/internal/disktest"
	"pxy.se/go/binate/internal/formats/archive"
)

func TestMain(m *testing.M) {
	// The modes of the files that the tests make depend on the umask.
	unix.Umask(0o022)
	os.Exit(m.Run())
}

var t0 = time.Date(2025, 3, 4, 5, 6, 7, 0, time.UTC)

// image returns an ISO 9660 image made by xorriso with args of the
// files, by their paths, of mode 0644 but those ending in .sh, of 0755,
// and symlinks of the targets of links, each modified at t0, skipping the
// test without xorriso.
func image(t testing.TB, files, links map[string]string, args ...string) []byte {
	t.Helper()
	if _, err := exec.LookPath("xorriso"); err != nil {
		t.Skip("xorriso not found")
	}
	dir := t.TempDir()
	tree := filepath.Join(dir, "tree")
	if err := os.Mkdir(tree, 0o755); err != nil {
		t.Fatal(err)
	}
	mkdir := func(p string) {
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for name, data := range files {
		p := filepath.Join(tree, name)
		mkdir(p)
		mode := os.FileMode(0o644)
		if strings.HasSuffix(name, ".sh") {
			mode = 0o755
		}
		if err := os.WriteFile(p, []byte(data), mode); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(p, mode); err != nil {
			t.Fatal(err)
		}
	}
	for name, target := range links {
		p := filepath.Join(tree, name)
		mkdir(p)
		if err := os.Symlink(target, p); err != nil {
			t.Fatal(err)
		}
	}
	ts := []unix.Timespec{unix.NsecToTimespec(t0.UnixNano()), unix.NsecToTimespec(t0.UnixNano())}
	err := filepath.WalkDir(tree, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		return unix.UtimesNanoAt(unix.AT_FDCWD, p, ts, unix.AT_SYMLINK_NOFOLLOW)
	})
	if err != nil {
		t.Fatal(err)
	}
	img := filepath.Join(dir, "image.iso")
	cmd := exec.Command("xorriso", append([]string{"-no_rc", "-outdev", img, "-map", tree, "/"}, args...)...)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("xorriso: %v\n%s", err, out)
	}
	data, err := os.ReadFile(img)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func tryRead(t *testing.T, r io.Reader) (*archive.Root, error) {
	t.Helper()
	blob, err := archive.NewBlob(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	root, err := Read(r, blob, "image.iso", nil)
	if err != nil {
		_ = blob.Close()
		return nil, err
	}
	t.Cleanup(func() { _ = root.Close() })
	return root, nil
}

func read(t *testing.T, r io.Reader) *archive.Root {
	t.Helper()
	root, err := tryRead(t, r)
	if err != nil {
		t.Fatal(err)
	}
	return root
}

// sources returns readers of data from a file, where it is read in place,
// and from a pipe, where it is copied.
func sources(t *testing.T, data []byte) map[string]io.Reader {
	t.Helper()
	p := filepath.Join(t.TempDir(), "image.iso")
	if err := os.WriteFile(p, data, 0o644); err != nil {
		t.Fatal(err)
	}
	f, err := os.Open(p)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close() })
	return map[string]io.Reader{"file": f, "pipe": struct{ io.Reader }{bytes.NewReader(data)}}
}

func contents(root *archive.Root, rel string) (string, error) {
	f, err := root.Open(rel, false)
	if err != nil {
		return "", err
	}
	defer func() { _ = f.Close() }()
	b, err := io.ReadAll(f)
	return string(b), err
}

// tree returns the entries of root as lines of their paths, modes,
// owners, mtimes other than t0, targets, details and contents, or why
// they can't be read.
func tree(t *testing.T, root *archive.Root) []string {
	t.Helper()
	var lines []string
	var walk func(rel string)
	walk = func(rel string) {
		names, err := root.ReadDir(rel)
		if err != nil {
			// Of a listing that ends early, after the entries it has.
			var pathErr *fs.PathError
			if !errors.As(err, &pathErr) || pathErr.Op != "readdir" {
				t.Fatal(err)
			}
			defer func() { lines = append(lines, fmt.Sprintf("%s/: %v", rel, pathErr.Err)) }()
		}
		for _, name := range names {
			p := name
			if rel != "" {
				p = rel + "/" + name
			}
			st, err := root.Stat(p)
			if err != nil {
				var pathErr *fs.PathError
				errors.As(err, &pathErr)
				lines = append(lines, fmt.Sprintf("%s: %v", p, pathErr.Err))
				continue
			}
			l := fmt.Sprintf("%s %07o %d:%d", p, st.Mode, st.Uid, st.Gid)
			if !st.Mtime.Equal(t0) {
				l += " " + st.Mtime.String()
			}
			if st.Target != "" {
				l += " -> " + st.Target
			}
			for _, d := range st.Details {
				l += fmt.Sprintf(" %s=%s", d.Label, d.Value)
			}
			switch st.Mode & unix.S_IFMT {
			case unix.S_IFDIR:
				lines = append(lines, l)
				walk(p)
				continue
			case unix.S_IFREG:
				data, err := contents(root, p)
				if err != nil {
					l += fmt.Sprintf(" %v", err)
				} else if len(data) > 10 {
					l += fmt.Sprintf(" %d bytes", len(data))
				} else {
					l += fmt.Sprintf(" %q", data)
				}
			}
			lines = append(lines, l)
		}
	}
	walk("")
	return lines
}

func check(t *testing.T, got, want []string) {
	t.Helper()
	if !slices.Equal(got, want) {
		t.Errorf("got\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

// TestRead checks the tree of an image of Rock Ridge, read in place from
// a file and copied from a pipe: modes and owners recorded, symlinks and
// mtimes to the second, and the deep directories xorriso relocates where
// they belong.
func TestRead(t *testing.T) {
	data := image(t, map[string]string{"README.TXT": "short\n", "Long Name.txt": "long\n", "run.sh": "#!/bin/sh\n", "empty": "", "smörgås/räksmörgås.txt": "ö\n", "a/b/c/d/e/f/g/h/i/deeper.txt": "deep\n"},
		map[string]string{"link": "README.TXT", "a/up": "../Long Name.txt"},
		"-compliance", "deep_paths_off", "-rr_reloc_dir", "rr_moved")
	uid, gid := os.Getuid(), os.Getgid()
	o := fmt.Sprintf("%d:%d", uid, gid)
	want := []string{
		"Long Name.txt 0100644 " + o + " \"long\\n\"",
		"README.TXT 0100644 " + o + " \"short\\n\"",
		"a 0040755 " + o,
		"a/b 0040755 " + o,
		"a/b/c 0040755 " + o,
		"a/b/c/d 0040755 " + o,
		"a/b/c/d/e 0040755 " + o,
		"a/b/c/d/e/f 0040755 " + o,
		"a/b/c/d/e/f/g 0040755 " + o,
		"a/b/c/d/e/f/g/h 0040755 " + o,
		"a/b/c/d/e/f/g/h/i 0040755 " + o,
		"a/b/c/d/e/f/g/h/i/deeper.txt 0100644 " + o + " \"deep\\n\"",
		"a/up 0120777 " + o + " -> ../Long Name.txt",
		"empty 0100644 " + o + " \"\"",
		"link 0120777 " + o + " -> README.TXT",
		"run.sh 0100755 " + o + " \"#!/bin/sh\\n\"",
		"smörgås 0040755 " + o,
		"smörgås/räksmörgås.txt 0100644 " + o + " \"ö\\n\"",
	}
	for name, src := range sources(t, data) {
		t.Run(name, func(t *testing.T) {
			root := read(t, src)
			check(t, tree(t, root), want)
			if modes, owners := root.Unrecorded(); modes || owners {
				t.Errorf("modes and owners unrecorded: %t, %t", modes, owners)
			}
			st, err := root.Stat("README.TXT")
			if err != nil {
				t.Fatal(err)
			}
			if st.MtimePrecision != time.Second || st.Atime.IsZero() || st.Ctime.IsZero() {
				t.Errorf("times %+v", st)
			}
			if st, err := root.Stat(""); err != nil || st.Implied || st.Mode != unix.S_IFDIR|0o755 {
				t.Errorf("root %+v, %v", st, err)
			}
		})
	}
}

// TestReadUnrecorded checks images of Joliet names and of ISO 9660 names
// alone, which record no modes or owners, have those extraction gives.
func TestReadUnrecorded(t *testing.T) {
	files := map[string]string{"Long Name.txt": "long\n", "run.sh": "#!/bin/sh\n", "dir/f": "f"}
	for _, tc := range []struct {
		name string
		args []string
		want []string
	}{
		{"joliet", []string{"-rockridge", "off", "-joliet", "on"}, []string{
			"Long Name.txt 0100644 0:0 \"long\\n\"",
			"dir 0040755 0:0",
			"dir/f 0100644 0:0 \"f\"",
			"run.sh 0100644 0:0 \"#!/bin/sh\\n\"",
		}},
		{"iso9660", []string{"-rockridge", "off"}, []string{
			"dir 0040755 0:0",
			"dir/f 0100644 0:0 \"f\"",
			"long_name.txt 0100644 0:0 \"long\\n\"",
			"run.sh 0100644 0:0 \"#!/bin/sh\\n\"",
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := read(t, bytes.NewReader(image(t, files, nil, tc.args...)))
			check(t, tree(t, root), tc.want)
			if modes, owners := root.Unrecorded(); !modes || !owners {
				t.Errorf("modes and owners recorded: %t, %t", !modes, !owners)
			}
			if st, err := root.Stat(""); err != nil || !st.Implied {
				t.Errorf("root %+v, %v", st, err)
			}
		})
	}
}

// TestReadZisofs checks a file compressed with zisofs is decompressed
// into the blob, beside files read in place, from a file and a pipe.
// TestReadNamedTwice checks that of Joliet names that differ in their
// dots at the end, listed by the same name, the first is shown, as Linux
// looks the name up.
func TestReadNamedTwice(t *testing.T) {
	files := map[string]string{"report": "first\n", "report.": "second\n"}
	root := read(t, bytes.NewReader(image(t, files, nil, "-rockridge", "off", "-joliet", "on")))
	check(t, tree(t, root), []string{"report 0100644 0:0 \"first\\n\""})
}

// TestReadUnannounced checks the Rock Ridge entries of an image whose
// root directory announces none, which Linux reads too, but for the
// modes and owners of entries that have none.
func TestReadUnannounced(t *testing.T) {
	data := image(t, map[string]string{"file": "f"}, map[string]string{"link": "file"})
	sp := bytes.Index(data, []byte("SP\x07\x01\xbe\xef"))
	er := bytes.Index(data[sp:], []byte("ER"))
	if sp < 0 || er < 0 {
		t.Fatal("no SP or ER entry")
	}
	copy(data[sp:], "XX")
	copy(data[sp+er:], "XX")
	root := read(t, bytes.NewReader(data))
	check(t, tree(t, root), []string{
		"file 0100644 0:0 \"f\"",
		"link 0120777 0:0 -> file",
	})
	if modes, owners := root.Unrecorded(); !modes || !owners {
		t.Errorf("modes and owners recorded: %t, %t", !modes, !owners)
	}
}

func TestReadZisofs(t *testing.T) {
	big := strings.Repeat("compress me ", 20000)
	data := image(t, map[string]string{"z": big, "plain": "plain"}, nil, "-zisofs", "default", "-set_filter_r", "--zisofs", "/z", "--")
	o := fmt.Sprintf("%d:%d", os.Getuid(), os.Getgid())
	want := []string{
		"plain 0100644 " + o + " \"plain\"",
		fmt.Sprintf("z 0100644 %s compression=zisofs %d bytes", o, len(big)),
	}
	for name, src := range sources(t, data) {
		t.Run(name, func(t *testing.T) {
			root := read(t, src)
			check(t, tree(t, root), want)
			if got, err := contents(root, "z"); got != big || err != nil {
				t.Errorf("z: %d bytes, %v", len(got), err)
			}
		})
	}
}

// TestReadFailsReleased checks that an image whose reading fails after a
// file is read in place, as one compressed after it can't be stored,
// isn't held open.
func TestReadFailsReleased(t *testing.T) {
	data := image(t, map[string]string{"z": strings.Repeat("compress me ", 20000), "plain": "plain"}, nil, "-zisofs", "default", "-set_filter_r", "--zisofs", "/z", "--")
	dir := t.TempDir()
	img, blobPath := filepath.Join(dir, "image.iso"), filepath.Join(dir, "blob")
	for _, p := range []string{img, blobPath} {
		if err := os.WriteFile(p, data, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	f, err := os.Open(img)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	// Read only, for storing to fail.
	blob, err := os.Open(blobPath)
	if err != nil {
		t.Fatal(err)
	}
	defer blob.Close()
	open := func() int {
		fds, err := os.ReadDir("/proc/self/fd")
		if err != nil {
			t.Skip(err)
		}
		return len(fds)
	}
	before := open()
	if _, err := Read(f, blob, "image.iso", nil); err == nil {
		t.Fatal("read into a blob open read only")
	}
	if after := open(); after != before {
		t.Errorf("%d descriptors open after a failed read, %d before", after, before)
	}
}

// extentOf returns where the data of the file name starts in the image.
func extentOf(t *testing.T, data []byte, name string) iso9660.Extent {
	t.Helper()
	fsys, err := iso9660.Open(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	dir, file := filepath.Split(name)
	entries, err := fsys.ReadDir(cleanDir(dir))
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if e.Name() == file {
			x, err := e.(*iso9660.DirEntry).Extents()
			if err != nil || len(x) != 1 {
				t.Fatalf("%s: %v, %v", name, x, err)
			}
			return x[0]
		}
	}
	t.Fatalf("%s not found", name)
	return iso9660.Extent{}
}

func cleanDir(dir string) string {
	if dir = strings.TrimSuffix(dir, "/"); dir == "" {
		return "."
	}
	return dir
}

// TestReadInPlace checks files are read where they are in an image file,
// and show changes to it.
func TestReadInPlace(t *testing.T) {
	big := strings.Repeat("0123456789", 3000)
	data := image(t, map[string]string{"big": big}, nil)
	x := extentOf(t, data, "big")
	p := filepath.Join(t.TempDir(), "image.iso")
	if err := os.WriteFile(p, data, 0o644); err != nil {
		t.Fatal(err)
	}
	f, err := os.Open(p)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	root := read(t, f)
	changed := bytes.Clone(data)
	copy(changed[x.Offset+10:], "CHANGED")
	if err := os.WriteFile(p, changed, 0o644); err != nil {
		t.Fatal(err)
	}
	if got, err := contents(root, "big"); got != big[:10]+"CHANGED"+big[17:] || err != nil {
		t.Errorf("big once changed: %v", err)
	}
}

// dirRecords returns where the records of the root directory are in the
// image, of 2048 byte blocks.
func dirRecords(t *testing.T, data []byte) int {
	t.Helper()
	pvd := data[16*2048:]
	return int(binary.LittleEndian.Uint32(pvd[156+2:])) * 2048
}

// record returns where the record of the name, of the ISO 9660 names of
// xorriso's, is in the root directory.
func record(t *testing.T, data []byte, name string) int {
	t.Helper()
	at := dirRecords(t, data)
	for off := at; data[off] != 0; off += int(data[off]) {
		n := int(data[off+32])
		if string(data[off+33:off+33+n]) == name {
			return off
		}
	}
	t.Fatalf("record %s not found", name)
	return 0
}

// TestReadDamaged checks entries damage keeps from being read, as a
// directory record cut, a directory at two paths and a file beyond the
// end of the image, can't be read, while the rest is shown.
func TestReadDamaged(t *testing.T) {
	data := image(t, map[string]string{"a/f": "a", "b/g": "b", "c/e": "e", "c/h": "c", "y": "y", "z": strings.Repeat("z", 100000)}, nil)
	o := fmt.Sprintf("%d:%d", os.Getuid(), os.Getgid())
	// b's record leads to a's directory.
	damaged := bytes.Clone(data)
	a, b := record(t, data, "A"), record(t, data, "B")
	copy(damaged[b+2:b+10], data[a+2:a+10])
	// c's directory has a record running past its block after e's, which
	// is listed, as Linux lists it.
	c := record(t, data, "C")
	cDir := int(binary.LittleEndian.Uint32(data[c+2:])) * 2048
	first := cDir + int(data[cDir]) + int(data[cDir+int(data[cDir])])
	second := first + int(data[first])
	damaged[second] = 200
	damaged[second+32] = 190
	check(t, tree(t, read(t, bytes.NewReader(damaged))), []string{
		"a 0040755 " + o,
		"a/f 0100644 " + o + " \"a\"",
		"b: the same directory as image.iso:a, which the image has at two paths",
		"c 0040755 " + o,
		"c/e 0100644 " + o + " \"e\"",
		"c/: corrupt ISO 9660 file system: directory record of 200 bytes and a name of 190 in block " + fmt.Sprint(cDir/2048),
		"y 0100644 " + o + " \"y\"",
		"z 0100644 " + o + " 100000 bytes",
	})

	// An image cut short within z.
	x := extentOf(t, data, "z")
	check(t, tree(t, read(t, bytes.NewReader(data[:x.Offset+4096]))), []string{
		"a 0040755 " + o,
		"a/f 0100644 " + o + " \"a\"",
		"b 0040755 " + o,
		"b/g 0100644 " + o + " \"b\"",
		"c 0040755 " + o,
		"c/e 0100644 " + o + " \"e\"",
		"c/h 0100644 " + o + " \"c\"",
		"y 0100644 " + o + " \"y\"",
		"z: beyond the end of the image",
	})

	// y's record says z's record is of its next section, which has Rock
	// Ridge entries of no file type. The file is listed by the name of
	// its last record, as Linux lists it.
	sections := bytes.Clone(data)
	y, z := record(t, data, "Y.;1"), record(t, data, "Z.;1")
	sections[y+25] |= 0x80
	px := z + 33 + int(data[z+32])
	px += px & 1
	for string(sections[px:px+2]) != "PX" {
		px += int(sections[px+2])
	}
	clear(sections[px+4 : px+12])
	check(t, tree(t, read(t, bytes.NewReader(sections))), []string{
		"a 0040755 " + o,
		"a/f 0100644 " + o + " \"a\"",
		"b 0040755 " + o,
		"b/g 0100644 " + o + " \"b\"",
		"c 0040755 " + o,
		"c/e 0100644 " + o + " \"e\"",
		"c/h 0100644 " + o + " \"c\"",
		"z: corrupt ISO 9660 file system: file type 0",
	})
}

func TestReadErrors(t *testing.T) {
	data := image(t, map[string]string{"f": "f"}, nil)
	for _, tc := range []struct {
		name string
		data []byte
		want string
	}{
		{"empty", nil, "empty, not an ISO 9660 image"},
		{"garbage", bytes.Repeat([]byte("not iso "), 8000), "not an ISO 9660 file system"},
		{"short", data[:16*2048+100], "not an ISO 9660 file system: volume descriptors run past the end"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := tryRead(t, bytes.NewReader(tc.data))
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("got %v, want %q", err, tc.want)
			}
		})
	}
}

// TestDetect checks an image is told by its first volume descriptor, also
// one of a partition table to boot from a USB stick, which isn't a disk
// image's.
func TestDetect(t *testing.T) {
	data := image(t, map[string]string{"f": "f"}, nil)
	hybrid := bytes.Clone(data)
	disktest.Entry(hybrid, 0, 0x17, 0, uint32(len(data)/512))
	hybrid[0x1be] = 0x80
	disktest.Sign(hybrid)
	for _, tc := range []struct {
		name string
		data []byte
		want bool
	}{
		{"image", data, true},
		{"hybrid", hybrid, true},
		{"cut", data[:iso9660.DetectSize-1], false},
		{"zeros", make([]byte, 64<<10), false},
		{"in a disk image", disktest.MBR(string(data)), false},
	} {
		if got, err := Detect(bytes.NewReader(tc.data)); got != tc.want || err != nil {
			t.Errorf("%s: got %v, %v", tc.name, got, err)
		}
	}
}

// TestMountable checks that the volume descriptors of an image are told
// as Linux mounts it by, up to their terminator, passing over those it
// doesn't know.
func TestMountable(t *testing.T) {
	// descriptors returns the start of an image of volume descriptors of
	// the types, from 32 KiB, of logical blocks of bs bytes, of Joliet
	// names where of type 2.
	descriptors := func(bs uint16, types ...int) []byte {
		head := make([]byte, MountSize)
		for i, typ := range types {
			d := head[(16+i)*2048:]
			if typ < 0 {
				continue
			}
			d[0] = byte(typ)
			copy(d[1:], "CD001")
			binary.LittleEndian.PutUint16(d[128:], bs)
			if typ == 2 {
				copy(d[88:], "%/E")
			}
		}
		return head
	}
	for _, tc := range []struct {
		name string
		head []byte
		want bool
	}{
		{"image", image(t, map[string]string{"f": "f"}, nil), true},
		{"joliet", image(t, map[string]string{"f": "f"}, nil, "-rockridge", "off", "-joliet", "on"), true},
		{"primary", descriptors(2048, 1, 255), true},
		{"of blocks of 1024 bytes", descriptors(1024, 1, 255), true},
		{"of blocks of 512 bytes", descriptors(512, 1, 255), false},
		{"after a boot record", descriptors(2048, 0, 1, 255), true},
		{"after one of no identifier", descriptors(2048, 1, -1, 1), true},
		{"cut before the terminator", descriptors(2048, 1, 255)[:17*2048], false},
		{"cut within the terminator", descriptors(2048, 1, 255)[:18*2048-1], false},
		{"ending at the terminator", descriptors(2048, 1, 255)[:18*2048], true},
		{"of Joliet names alone", descriptors(2048, 2), true},
		{"after the terminator", descriptors(2048, 255, 1), false},
		{"after Joliet's", descriptors(2048, 2, 1)[:17*2048], true},
		{"none", descriptors(2048, 0, 255), false},
		{"identifier alone", descriptors(2048, 0)[:iso9660.DetectSize], false},
		{"cut before it", descriptors(2048, 0, 1)[:17*2048+100], false},
	} {
		if got := Mountable(tc.head); got != tc.want {
			t.Errorf("%s: got %v", tc.name, got)
		}
	}
}

func FuzzRead(f *testing.F) {
	f.Add([]byte{})
	if _, err := exec.LookPath("xorriso"); err == nil {
		data := image(f, map[string]string{"Long Name.txt": "x", "d/f": "f", "z": strings.Repeat("z", 5000)}, map[string]string{"l": "d/f"},
			"-zisofs", "default", "-set_filter_r", "--zisofs", "/z", "--")
		f.Add(data)
	}
	dir := f.TempDir()
	f.Fuzz(func(t *testing.T, data []byte) {
		_, _ = Detect(bytes.NewReader(data))
		blob, err := archive.NewBlob(dir)
		if err != nil {
			t.Fatal(err)
		}
		r, err := Read(bytes.NewReader(data), blob, "image.iso", nil)
		if err != nil {
			_ = blob.Close()
			return
		}
		defer func() { _ = r.Close() }()
		var walk func(rel string)
		walk = func(rel string) {
			if _, err := r.Stat(rel); err != nil {
				return
			}
			if f, err := r.Open(rel, false); err == nil {
				_, _ = io.Copy(io.Discard, f)
				_ = f.Close()
			}
			names, _ := r.ReadDir(rel)
			for _, name := range names {
				if rel != "" {
					name = rel + "/" + name
				}
				walk(name)
			}
		}
		walk("")
	})
}
