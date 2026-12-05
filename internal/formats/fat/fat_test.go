// SPDX-FileCopyrightText: 2026 Philip Eklöf
//
// SPDX-License-Identifier: MIT

package fat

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
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"
	"pxy.se/go/fatfs"

	"pxy.se/go/binate/internal/disktest"
	"pxy.se/go/binate/internal/formats/archive"
	"pxy.se/go/binate/internal/stat"
)

// tool runs a command of mtools or dosfstools, skipping the test without
// it.
func tool(t testing.TB, name string, args ...string) {
	t.Helper()
	if _, err := exec.LookPath(name); err != nil {
		t.Skipf("%s not found", name)
	}
	cmd := exec.Command(name, args...)
	cmd.Env = append(os.Environ(), "MTOOLS_SKIP_CHECK=1", "TZ=UTC")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%s: %v\n%s", name, err, out)
	}
}

var t0 = time.Date(2025, 3, 4, 5, 6, 8, 0, time.UTC)

// The arguments of mkfs.vfat of images of each FAT, of 4 MiB of FAT12,
// and 40 MiB of the others.
var (
	fat12 = []string{"-F", "12"}
	fat16 = []string{"-F", "16"}
	fat32 = []string{"-F", "32", "-s", "1"}
)

// image returns the path of an image of a FAT file system of kib KiB,
// made by mkfs.vfat with args, of the files, by their paths, each modified at t0,
// with the read-only attribute of those in readOnly.
func image(t testing.TB, files map[string]string, readOnly []string, kib int, args ...string) string {
	t.Helper()
	dir := t.TempDir()
	tree := filepath.Join(dir, "tree")
	if err := os.Mkdir(tree, 0o755); err != nil {
		t.Fatal(err)
	}
	for name, data := range files {
		p := filepath.Join(tree, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(data), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(p, t0, t0); err != nil {
			t.Fatal(err)
		}
	}
	img := filepath.Join(dir, "fat.img")
	tool(t, "mkfs.vfat", append(append([]string{"-C"}, args...), img, fmt.Sprint(kib))...)
	entries, err := os.ReadDir(tree)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		tool(t, "mcopy", "-s", "-m", "-i", img, filepath.Join(tree, e.Name()), "::/")
	}
	for _, name := range readOnly {
		tool(t, "mattrib", "-i", img, "+r", "::/"+name)
	}
	return img
}

func tryRead(t *testing.T, r io.Reader) (*archive.Root, error) {
	t.Helper()
	blob, err := archive.NewBlob(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	root, err := Read(r, blob, "fat.img", nil)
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

func open(t *testing.T, path string) *os.File {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close() })
	return f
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

// tree returns the entries of root as lines of their paths, modes, files'
// mtimes other than t0, details and contents, or why they can't be read.
func tree(t *testing.T, root *archive.Root) []string {
	t.Helper()
	var lines []string
	var walk func(rel string)
	walk = func(rel string) {
		names, err := root.ReadDir(rel)
		if err != nil {
			t.Fatal(err)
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
			l := fmt.Sprintf("%s %07o", p, st.Mode)
			// mcopy gives directories the time they are made.
			if st.Mode&unix.S_IFMT == unix.S_IFREG && !st.Mtime.Equal(t0) {
				l += " " + st.Mtime.String()
			}
			for _, d := range st.Details {
				l += fmt.Sprintf(" %s=%s", d.Label, d.Value)
			}
			if st.Mode&unix.S_IFMT == unix.S_IFDIR {
				lines = append(lines, l)
				walk(p)
				continue
			}
			data, err := contents(root, p)
			if err != nil {
				l += fmt.Sprintf(" %v", err)
			} else if len(data) > 10 {
				l += fmt.Sprintf(" %d bytes", len(data))
			} else {
				l += fmt.Sprintf(" %q", data)
			}
			lines = append(lines, l)
		}
	}
	walk("")
	return lines
}

// testFiles are files of short and long names, in directories, and of
// many clusters.
var testFiles = map[string]string{
	"README.TXT":             "short\n",
	"Long Name.txt":          "long\n",
	"EFI/BOOT/BOOTX64.EFI":   "stub\n",
	"EFI/Linux/ukify.efi":    strings.Repeat("uki ", 3000),
	"loader/entries/a.conf":  "title a\n",
	"loader/loader.conf":     "timeout 3\n",
	"empty":                  "",
	"smörgås/räksmörgås.txt": "ö\n",
}

// TestRead checks the tree of an image of each FAT, read in place from a
// file and copied from a pipe, as Linux mounts it: no modes or owners
// recorded, but those extraction gives, mtimes to two seconds, and short
// names and attributes as details.
func TestRead(t *testing.T) {
	// As mtools names and marks them, directories without attributes.
	want := []string{
		"EFI 0040755 attrs=none",
		"EFI/BOOT 0040755 attrs=none",
		"EFI/BOOT/BOOTX64.EFI 0100644 attrs=archive \"stub\\n\"",
		"EFI/Linux 0040755 short=LINUX attrs=none",
		"EFI/Linux/ukify.efi 0100644 attrs=archive 12000 bytes",
		"Long Name.txt 0100644 short=LONGNA~1.TXT attrs=archive \"long\\n\"",
		"README.TXT 0100644 attrs=read-only, archive \"short\\n\"",
		"empty 0100644 attrs=archive \"\"",
		"loader 0040755 attrs=none",
		"loader/entries 0040755 attrs=none",
		"loader/entries/a.conf 0100644 short=A~1.CON attrs=archive \"title a\\n\"",
		"loader/loader.conf 0100644 short=LOADER~1.CON attrs=archive \"timeout 3\\n\"",
		"smörgås 0040755 attrs=none",
		"smörgås/räksmörgås.txt 0100644 short=RÄKSMÖ~1.TXT attrs=archive \"ö\\n\"",
	}
	for _, args := range [][]string{fat12, fat16, fat32} {
		img := image(t, testFiles, []string{"README.TXT"}, 40<<10, args...)
		data, err := os.ReadFile(img)
		if err != nil {
			t.Fatal(err)
		}
		for name, src := range map[string]io.Reader{"file": open(t, img), "pipe": struct{ io.Reader }{bytes.NewReader(data)}} {
			t.Run(fmt.Sprint(args, name), func(t *testing.T) {
				root := read(t, src)
				got := tree(t, root)
				if !slices.Equal(got, want) {
					t.Errorf("got\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
				}
				if modes, owners := root.Unrecorded(); !modes || !owners {
					t.Errorf("modes and owners recorded: %t, %t", !modes, !owners)
				}
				st, err := root.Stat("Long Name.txt")
				if err != nil {
					t.Fatal(err)
				}
				if st.MtimePrecision != 2*time.Second || st.Btime.IsZero() || !st.Ctime.Equal(st.Mtime) || st.Atime.IsZero() {
					t.Errorf("times %+v", st)
				}
				if st, err := root.Stat(""); err != nil || !st.Implied {
					t.Errorf("root %+v, %v", st, err)
				}
			})
		}
	}
}

// TestReadInPlace checks files, of clusters in one run or in several,
// are read where they are in an image in a file, and show changes to it,
// and in a copy of an image from a pipe.
func TestReadInPlace(t *testing.T) {
	big := strings.Repeat("0123456789", 3000)
	img := image(t, map[string]string{"a": strings.Repeat("a", 5000), "b": "b"}, nil, 4<<10, fat12...)
	tool(t, "mdel", "-i", img, "::/a")
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "c"), []byte(big), 0o644); err != nil {
		t.Fatal(err)
	}
	// In the gap a left, and after b.
	tool(t, "mcopy", "-i", img, filepath.Join(dir, "c"), "::/c")
	data, err := os.ReadFile(img)
	if err != nil {
		t.Fatal(err)
	}
	fsys, err := fatfs.Open(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	entries, err := fsys.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	var extents []fatfs.Extent
	for _, e := range entries {
		if e.Name() == "c" {
			extents, err = e.(*fatfs.DirEntry).Extents()
		}
	}
	if err != nil || len(extents) < 2 {
		t.Fatalf("c of %d extents, %v, the test meant several", len(extents), err)
	}
	for name, src := range map[string]io.Reader{"file": open(t, img), "pipe": struct{ io.Reader }{bytes.NewReader(data)}} {
		t.Run(name, func(t *testing.T) {
			root := read(t, src)
			if got, err := contents(root, "c"); got != big || err != nil {
				t.Errorf("c holds %d bytes, %v", len(got), err)
			}
			if name != "file" {
				return
			}
			changed := bytes.Clone(data)
			last := extents[len(extents)-1]
			copy(changed[last.Offset:], "CHANGED")
			if err := os.WriteFile(img, changed, 0o644); err != nil {
				t.Fatal(err)
			}
			defer func() { _ = os.WriteFile(img, data, 0o644) }()
			got, err := contents(root, "c")
			if want := big[:len(big)-int(last.Size)] + "CHANGED" + big[len(big)-int(last.Size)+7:]; got != want || err != nil {
				t.Errorf("c once changed: %v", err)
			}
		})
	}
}

// fatEntry returns the offset in the image data of the FAT entry of
// cluster c of a FAT16 file system.
func fatEntry(data []byte, c uint32) int {
	return int(binary.LittleEndian.Uint16(data[14:]))*512 + 2*int(c)
}

// cluster returns the first cluster of the entry name.
func cluster(t *testing.T, data []byte, name string) uint32 {
	t.Helper()
	fsys, err := fatfs.Open(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	info, err := fsys.Stat(name)
	if err != nil {
		t.Fatal(err)
	}
	return info.Sys().(*fatfs.Stat).Cluster
}

// TestReadCorrupt checks files and directories that damage to the file
// system keeps from being read, as a broken chain, can't be read, while
// the rest is shown.
func TestReadCorrupt(t *testing.T) {
	files := map[string]string{"big": strings.Repeat("x", 5000), "ok": "ok\n", "dir/f": "f\n", "other/g": "g\n"}
	data, err := os.ReadFile(image(t, files, nil, 40<<10, fat16...))
	if err != nil {
		t.Fatal(err)
	}
	// big's chain leads to a free cluster after its second, and dir's to
	// one beyond the file system after its first.
	big, dirC := cluster(t, data, "big"), cluster(t, data, "dir")
	binary.LittleEndian.PutUint16(data[fatEntry(data, big+1):], 0)
	binary.LittleEndian.PutUint16(data[fatEntry(data, dirC):], 0xfff0)
	got := tree(t, read(t, bytes.NewReader(data)))
	want := []string{
		"big: corrupt FAT file system: cluster chain from " + fmt.Sprint(big) + " leads to a free cluster",
		"dir: corrupt FAT file system: cluster chain from " + fmt.Sprint(dirC) + " leads to cluster 65520, not of the file system",
		"ok 0100644 attrs=archive \"ok\\n\"",
		"other 0040755 attrs=none",
		"other/g 0100644 attrs=archive \"g\\n\"",
	}
	if !slices.Equal(got, want) {
		t.Errorf("got\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

// TestReadNoShortName checks an entry of a long name but no short name,
// which Linux lists but can't look up, can't be read.
func TestReadNoShortName(t *testing.T) {
	data, err := os.ReadFile(image(t, map[string]string{"Long Name.txt": "x", "ok": "ok\n"}, nil, 40<<10, fat16...))
	if err != nil {
		t.Fatal(err)
	}
	i := bytes.Index(data, []byte("LONGNA~1TXT"))
	if i < 0 {
		t.Fatal("no record of Long Name.txt")
	}
	copy(data[i:], "           ")
	// The checksum of the blank short name, in each of its long name's
	// records before it.
	var sum byte
	for _, c := range data[i : i+11] {
		sum = (sum&1)<<7 | sum>>1
		sum += c
	}
	for j := i - 32; data[j+11] == 0x0f; j -= 32 {
		data[j+13] = sum
	}
	got := tree(t, read(t, bytes.NewReader(data)))
	want := []string{
		"Long Name.txt: corrupt FAT file system: entry has no short name, by which Linux looks it up",
		"ok 0100644 attrs=archive \"ok\\n\"",
	}
	if !slices.Equal(got, want) {
		t.Errorf("got\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

// TestReadNoClusters checks a file of a size but no first cluster reads
// as zeros, as on Linux, from an image read in place and from a pipe.
func TestReadNoClusters(t *testing.T) {
	data, err := os.ReadFile(image(t, map[string]string{"ok": "ok\n"}, nil, 40<<10, fat16...))
	if err != nil {
		t.Fatal(err)
	}
	i := bytes.Index(data, []byte("OK         \x20"))
	if i < 0 {
		t.Fatal("no record of ok")
	}
	binary.LittleEndian.PutUint16(data[i+26:], 0)
	want := []string{"ok 0100644 attrs=archive \"\\x00\\x00\\x00\""}
	for name, src := range map[string]io.Reader{"in place": bytes.NewReader(data), "pipe": struct{ io.Reader }{bytes.NewReader(data)}} {
		if got := tree(t, read(t, src)); !slices.Equal(got, want) {
			t.Errorf("%s: got\n%s\nwant\n%s", name, strings.Join(got, "\n"), strings.Join(want, "\n"))
		}
	}
}

// TestReadNoClustersLarge checks a large file of no clusters isn't made
// whole when the image is read, its zeros made as they are read rather
// than stored, as would take long.
func TestReadNoClustersLarge(t *testing.T) {
	data, err := os.ReadFile(image(t, map[string]string{"big": "b"}, nil, 40<<10, fat16...))
	if err != nil {
		t.Fatal(err)
	}
	i := bytes.Index(data, []byte("BIG        \x20"))
	if i < 0 {
		t.Fatal("no record of big")
	}
	binary.LittleEndian.PutUint16(data[i+26:], 0)
	binary.LittleEndian.PutUint32(data[i+28:], 0xffffffff)
	for name, src := range map[string]io.Reader{"in place": bytes.NewReader(data), "pipe": struct{ io.Reader }{bytes.NewReader(data)}} {
		blob, err := archive.NewBlob(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		root, err := Read(src, blob, "fat.img", nil)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = root.Close() }()
		if info, err := blob.Stat(); err != nil || info.Size() > int64(len(data)) {
			t.Errorf("%s: the blob holds %d bytes, %v", name, info.Size(), err)
		}
		f, err := root.Open("big", false)
		if err != nil {
			t.Fatal(err)
		}
		b := []byte("xyz")
		if n, err := f.(io.ReaderAt).ReadAt(b, 0xffffffff-3); n != 3 || err != nil || string(b) != "\x00\x00\x00" {
			t.Errorf("%s: read %q, %v", name, b[:n], err)
		}
		_ = f.Close()
	}
}

// TestReadDirTwice checks a directory the file system has at two paths,
// as of two entries of its first cluster, is read at the first only, as
// a file system of such directories within each other would be endless.
func TestReadDirTwice(t *testing.T) {
	files := map[string]string{"a/f": "f\n", "b/g": "g\n"}
	data, err := os.ReadFile(image(t, files, nil, 40<<10, fat16...))
	if err != nil {
		t.Fatal(err)
	}
	a, b := cluster(t, data, "a"), cluster(t, data, "b")
	// The record of b in the root directory, its first cluster's low half.
	i := bytes.Index(data, []byte("B          \x10"))
	if i < 0 || binary.LittleEndian.Uint16(data[i+26:]) != uint16(b) {
		t.Fatal("no record of b")
	}
	binary.LittleEndian.PutUint16(data[i+26:], uint16(a))
	got := tree(t, read(t, bytes.NewReader(data)))
	want := []string{
		"a 0040755 attrs=none",
		"a/f 0100644 attrs=archive \"f\\n\"",
		"b: the same directory as fat.img:a, which the file system has at two paths",
	}
	if !slices.Equal(got, want) {
		t.Errorf("got\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

func TestReadErrors(t *testing.T) {
	data, err := os.ReadFile(image(t, testFiles, nil, 40<<10, fat16...))
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name string
		data []byte
		want string
	}{
		{"empty", nil, "empty, not a FAT file system"},
		{"garbage", bytes.Repeat([]byte("not fat "), 200), "not a FAT file system"},
		{"short", data[:100], "not a FAT file system: too small"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := tryRead(t, bytes.NewReader(tc.data))
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("got %v, want %q", err, tc.want)
			}
		})
	}
}

// TestReadTruncated checks a directory and a file of an image cut short,
// beyond its end, can't be read, as on Linux, while the rest is shown, and
// a directory whose chain goes on beyond the end, but whose entries end
// within it, is listed.
func TestReadTruncated(t *testing.T) {
	data, err := os.ReadFile(image(t, map[string]string{"a": "a", "d/f": "f", "z": strings.Repeat("z", 100000)}, nil, 40<<10, fat16...))
	if err != nil {
		t.Fatal(err)
	}
	fsys, err := fatfs.Open(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	// Where each file starts, by name.
	at := map[string]int64{}
	entries, err := fsys.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		extents, err := e.(*fatfs.DirEntry).Extents()
		if err != nil {
			t.Fatal(err)
		}
		at[e.Name()] = extents[0].Offset
	}
	// Where d's cluster is, as mcopy puts it after a's.
	d := cluster(t, data, "d")
	if d != cluster(t, data, "a")+1 {
		t.Fatal("d's cluster isn't after a's")
	}
	cs := fsys.ClusterSize()
	got := tree(t, read(t, bytes.NewReader(data[:at["a"]+cs])))
	want := []string{
		"a 0100644 attrs=archive \"a\"",
		"d: beyond the end of the image",
		"z: beyond the end of the image",
	}
	if !slices.Equal(got, want) {
		t.Errorf("got\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	// d's chain goes on to the cluster after its own, beyond the end, as
	// f's contents are.
	binary.LittleEndian.PutUint16(data[fatEntry(data, d):], uint16(d+1))
	got = tree(t, read(t, bytes.NewReader(data[:at["a"]+2*cs])))
	want = []string{
		"a 0100644 attrs=archive \"a\"",
		"d 0040755 attrs=none",
		"d/f: beyond the end of the image",
		"z: beyond the end of the image",
	}
	if !slices.Equal(got, want) {
		t.Errorf("got\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

// TestReadAfterEndMarker checks a sector of a directory after the entry
// that marks its end, which fails to read, fails nothing, as Linux reads
// no further.
func TestReadAfterEndMarker(t *testing.T) {
	data, err := os.ReadFile(image(t, map[string]string{"a": "a", "d/f": "f"}, nil, 40<<10, fat16...))
	if err != nil {
		t.Fatal(err)
	}
	fsys, err := fatfs.Open(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	entries, err := fsys.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	i := slices.IndexFunc(entries, func(e fs.DirEntry) bool { return e.Name() == "a" })
	extents, err := entries[i].(*fatfs.DirEntry).Extents()
	if err != nil {
		t.Fatal(err)
	}
	// d's cluster is after a's, as mcopy puts it, and its last sector
	// after its end marker.
	cs := fsys.ClusterSize()
	if cluster(t, data, "d") != cluster(t, data, "a")+1 || cs < 1024 {
		t.Fatal("d's cluster isn't after a's, of more than a sector")
	}
	d := extents[0].Offset + cs
	r := failingReader{bytes.NewReader(data), d + cs - 512, d + cs}
	got := tree(t, read(t, r))
	want := []string{
		"a 0100644 attrs=archive \"a\"",
		"d 0040755 attrs=none",
		"d/f 0100644 attrs=archive \"f\"",
	}
	if !slices.Equal(got, want) {
		t.Errorf("got\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

// failingReader is an image read in place whose reads of from to to fail.
type failingReader struct {
	*bytes.Reader
	from, to int64
}

func (f failingReader) ReadAt(b []byte, off int64) (int, error) {
	if off < f.to && off+int64(len(b)) > f.from {
		return 0, unix.EIO
	}
	return f.Reader.ReadAt(b, off)
}

// crossLinked writes to a file, of which it returns the path and the
// files' size, a FAT16 image of as many clusters as FAT16 has, of a sector
// each, whose root holds files, each of the same chain of every other
// cluster, of which the first holds "first" and the last "last". It is
// sparse, mostly holes.
func crossLinked(t *testing.T, files int) (string, int64) {
	const ss, clusters, rootEntries = 512, 65524, 512
	fatLength := ((clusters+2)*2 + ss - 1) / ss
	dataStart := int64(1+fatLength+rootEntries*32/ss) * ss
	sectors := dataStart/ss + clusters
	boot := make([]byte, ss)
	copy(boot, []byte{0xeb, 0x3c, 0x90})
	binary.LittleEndian.PutUint16(boot[11:], ss)
	boot[13], boot[16], boot[21] = 1, 1, 0xf8
	binary.LittleEndian.PutUint16(boot[14:], 1)
	binary.LittleEndian.PutUint16(boot[17:], rootEntries)
	binary.LittleEndian.PutUint32(boot[32:], uint32(sectors))
	binary.LittleEndian.PutUint16(boot[22:], uint16(fatLength))
	boot[510], boot[511] = 0x55, 0xaa
	fat := make([]byte, fatLength*ss)
	binary.LittleEndian.PutUint32(fat, 0xfffffff8)
	last := uint32(2)
	for c := uint32(2); c+2 < clusters+2; c += 2 {
		binary.LittleEndian.PutUint16(fat[2*c:], uint16(c+2))
		last = c + 2
	}
	binary.LittleEndian.PutUint16(fat[2*last:], 0xffff)
	size := int64(last/2) * ss
	root := make([]byte, 0, files*32)
	for i := range files {
		e := make([]byte, 32)
		copy(e, fmt.Sprintf("F%-7d   ", i))
		e[11] = fatfs.AttrArchive
		binary.LittleEndian.PutUint16(e[26:], 2)
		binary.LittleEndian.PutUint32(e[28:], uint32(size))
		root = append(root, e...)
	}
	path := filepath.Join(t.TempDir(), "cross.img")
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	for _, part := range []struct {
		at   int64
		data []byte
	}{
		{0, boot}, {ss, fat}, {int64(1+fatLength) * ss, root},
		{dataStart, []byte("first")},
		{dataStart + int64(last-2)*ss + ss - 4, []byte("last")},
	} {
		if _, err := f.WriteAt(part.data, part.at); err != nil {
			t.Fatal(err)
		}
	}
	if err := f.Truncate(sectors * ss); err != nil {
		t.Fatal(err)
	}
	return path, size
}

// TestReadCrossLinked checks an image whose files are all of the same
// chain, of many clusters apart, keeps the extents of only as many files
// as take 64 MiB, as their number would take 384 MiB, without finding
// those of the files after, and that the files referred to later, whose
// extents are found as they are read, read as the first.
func TestReadCrossLinked(t *testing.T) {
	path, size := crossLinked(t, 512)
	runtime.GC()
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	root := read(t, open(t, path))
	runtime.GC()
	runtime.ReadMemStats(&after)
	// Of the files after one that didn't fit, the extents aren't found.
	kept, total := int64(after.HeapAlloc)-int64(before.HeapAlloc), after.TotalAlloc-before.TotalAlloc
	if kept > 128<<20 || total > 256<<20 {
		t.Errorf("reading kept %d MiB, allocated %d MiB", kept>>20, total>>20)
	}
	for _, name := range []string{"F0", "F511"} {
		got, err := contents(root, name)
		if err != nil || int64(len(got)) != size || !strings.HasPrefix(got, "first") || !strings.HasSuffix(got, "last") {
			t.Errorf("%s: %d bytes, %v", name, len(got), err)
		}
	}
}

func TestDetect(t *testing.T) {
	data, err := os.ReadFile(image(t, nil, nil, 40<<10, fat32...))
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name string
		data []byte
		want bool
	}{
		{"image", data, true},
		{"boot sector", data[:512], true},
		{"cut", data[:511], false},
		{"zeros", make([]byte, 4096), false},
		{"disk", disktest.MBR(string(data[:4096])), false},
	} {
		if got, err := Detect(bytes.NewReader(tc.data)); got != tc.want || err != nil {
			t.Errorf("%s: got %v, %v", tc.name, got, err)
		}
	}
}

// TestDetails checks the details of an entry: its short name only where
// it differs, and its attributes.
func TestDetails(t *testing.T) {
	st := &fatfs.Stat{ShortName: "LONGNA~1.TXT", Attr: fatfs.AttrHidden | fatfs.AttrSystem}
	want := []stat.Detail{{Label: "short", Value: "LONGNA~1.TXT"}, {Label: "attrs", Value: "hidden, system"}}
	if got := details(st, "Long Name.txt"); !slices.Equal(got, want) {
		t.Errorf("got %v", got)
	}
	want = []stat.Detail{{Label: "attrs", Value: "none"}}
	if got := details(&fatfs.Stat{ShortName: "A.TXT"}, "A.TXT"); !slices.Equal(got, want) {
		t.Errorf("got %v", got)
	}
}

func FuzzRead(f *testing.F) {
	f.Add([]byte{})
	if _, err := exec.LookPath("mkfs.vfat"); err == nil {
		if _, err := exec.LookPath("mcopy"); err == nil {
			data, err := os.ReadFile(image(f, map[string]string{"Long Name.txt": "x", "d/f": "f"}, nil, 4<<10, fat12...))
			if err != nil {
				f.Fatal(err)
			}
			// Of the boot sector, FAT and root directory.
			f.Add(data[:64<<10])
		}
	}
	dir := f.TempDir()
	f.Fuzz(func(t *testing.T, data []byte) {
		Detect(bytes.NewReader(data))
		blob, err := archive.NewBlob(dir)
		if err != nil {
			t.Fatal(err)
		}
		r, err := Read(bytes.NewReader(data), blob, "fat.img", nil)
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
