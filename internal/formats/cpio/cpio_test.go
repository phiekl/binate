// SPDX-FileCopyrightText: 2026 Philip Eklöf
//
// SPDX-License-Identifier: MIT

package cpio

import (
	stdtar "archive/tar"
	"bytes"
	"compress/gzip"
	"encoding/binary"
	"errors"
	"fmt"
	"hash/crc32"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"
	"pxy.se/go/compress/lzo"
	"pxy.se/go/compress/xz"
	"pxy.se/go/compress/zstd"
	"pxy.se/go/initrd"
	"pxy.se/go/initrd/cpio"

	"pxy.se/go/binate/internal/formats/archive"
)

type entry struct {
	e    cpio.Entry
	data string
}

// archiveOf returns a newc archive of the entries, of their data's sizes,
// and links of 1 if 0, with a trailer.
func archiveOf(t testing.TB, entries ...entry) []byte {
	t.Helper()
	var b bytes.Buffer
	w := cpio.NewWriter(&b)
	for _, x := range entries {
		e := x.e
		e.Size = int64(len(x.data))
		if e.Nlink == 0 {
			e.Nlink = 1
		}
		if err := w.WriteHeader(&e); err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write([]byte(x.data)); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func gzipped(t testing.TB, data []byte) []byte {
	t.Helper()
	var b bytes.Buffer
	w := gzip.NewWriter(&b)
	if _, err := w.Write(data); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func zstdOf(t testing.TB, data []byte) []byte {
	t.Helper()
	w, err := zstd.NewWriter(nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = w.Close() }()
	return w.EncodeAll(data, nil)
}

func lzoOf(t testing.TB, data []byte) []byte {
	t.Helper()
	var b bytes.Buffer
	w := lzo.NewWriter(&b)
	if _, err := w.Write(data); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

// readFrom reads the initrd in r, failing the test of an error.
func readFrom(t *testing.T, r io.Reader) *archive.Root {
	t.Helper()
	root, err := tryRead(t, r)
	if err != nil {
		t.Fatal(err)
	}
	return root
}

func tryRead(t *testing.T, r io.Reader) (*archive.Root, error) {
	t.Helper()
	blob, err := archive.NewBlob(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	root, err := Read(r, blob, "initrd.img", nil)
	if err != nil {
		_ = blob.Close()
		return nil, err
	}
	t.Cleanup(func() { _ = root.Close() })
	return root, nil
}

func read(t *testing.T, data ...[]byte) *archive.Root {
	t.Helper()
	return readFrom(t, bytes.NewReader(bytes.Join(data, nil)))
}

// tree returns the entries of root as lines of their paths, types, modes,
// owners, and contents or targets.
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
				t.Fatal(err)
			}
			l := p + " " + map[uint32]string{
				unix.S_IFREG: "file", unix.S_IFDIR: "dir", unix.S_IFLNK: "symlink", unix.S_IFCHR: "char",
				unix.S_IFBLK: "block", unix.S_IFIFO: "fifo", unix.S_IFSOCK: "socket",
			}[st.Mode&unix.S_IFMT] + fmt.Sprintf(" %04o", st.Mode&0o7777)
			switch st.Mode & unix.S_IFMT {
			case unix.S_IFREG:
				l += " " + contents(t, root, p)
			case unix.S_IFLNK:
				l += " -> " + st.Target
			}
			lines = append(lines, l)
			if st.Mode&unix.S_IFMT == unix.S_IFDIR {
				walk(p)
			}
		}
	}
	walk("")
	return lines
}

func contents(t *testing.T, root *archive.Root, rel string) string {
	t.Helper()
	f, err := root.Open(rel, false)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	b, err := io.ReadAll(f)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func checkTree(t *testing.T, root *archive.Root, want ...string) {
	t.Helper()
	if got := tree(t, root); !slices.Equal(got, want) {
		t.Errorf("got\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

// TestRead checks the tree of an initrd as dracut makes one: an
// uncompressed early microcode archive, and a compressed main one, of which
// the later replaces what's in its place.
func TestRead(t *testing.T) {
	early := archiveOf(t,
		entry{cpio.Entry{Name: ".", Mode: 0o40755}, ""},
		entry{cpio.Entry{Name: "kernel", Mode: 0o40755}, ""},
		entry{cpio.Entry{Name: "kernel/x86", Mode: 0o40755}, ""},
		entry{cpio.Entry{Name: "kernel/x86/microcode", Mode: 0o40755}, ""},
		entry{cpio.Entry{Name: "kernel/x86/microcode/GenuineIntel.bin", Mode: 0o100644}, "ucode"},
		entry{cpio.Entry{Name: "init", Mode: 0o100755}, "old"},
	)
	main := archiveOf(t,
		entry{cpio.Entry{Name: "init", Mode: 0o100755}, "#!/bin/sh"},
		entry{cpio.Entry{Name: "bin", Mode: 0o40755}, ""},
		entry{cpio.Entry{Name: "bin/sh", Mode: 0o100755, Inode: 5, Nlink: 2}, ""},
		entry{cpio.Entry{Name: "bin/ash", Mode: 0o100755, Inode: 5, Nlink: 2}, "shell"},
		entry{cpio.Entry{Name: "sbin", Mode: 0o120777}, "bin"},
		entry{cpio.Entry{Name: "dev", Mode: 0o40755}, ""},
		entry{cpio.Entry{Name: "dev/console", Mode: 0o20600, RdevMajor: 5, RdevMinor: 1}, ""},
		entry{cpio.Entry{Name: "run", Mode: 0o41777}, ""},
	)
	for name, compress := range map[string]func(testing.TB, []byte) []byte{
		"gzip": gzipped, "zstd": zstdOf, "lzo": lzoOf,
		"none": func(_ testing.TB, b []byte) []byte { return b },
	} {
		t.Run(name, func(t *testing.T) {
			root := read(t, early, compress(t, main))
			checkTree(t, root,
				"bin dir 0755",
				"bin/ash file 0755 shell",
				"bin/sh file 0755 shell",
				"dev dir 0755",
				"dev/console char 0600",
				"init file 0755 #!/bin/sh",
				"kernel dir 0755",
				"kernel/x86 dir 0755",
				"kernel/x86/microcode dir 0755",
				"kernel/x86/microcode/GenuineIntel.bin file 0644 ucode",
				"run dir 1777",
				"sbin symlink 0777 -> bin",
			)
			st, err := root.Stat("bin/sh")
			if err != nil || st.Nlink != 2 {
				t.Errorf("bin/sh: %+v, %v", st, err)
			}
			if st, err := root.Stat("dev/console"); err != nil || st.Rdev != unix.Mkdev(5, 1) {
				t.Errorf("dev/console: %+v, %v", st, err)
			}
			if st, err := root.Stat(""); err != nil || st.Implied || st.Mode != unix.S_IFDIR|0o755 {
				t.Errorf("the root: %+v, %v", st, err)
			}
		})
	}
}

// TestReadAsLinux checks what Linux does unlike tar: entries of missing
// parents are skipped, parents are looked up through symlinks, absolute
// ones too, and hard links are of inodes, until a trailer.
func TestReadAsLinux(t *testing.T) {
	first := archiveOf(t,
		entry{cpio.Entry{Name: "usr", Mode: 0o40755}, ""},
		entry{cpio.Entry{Name: "usr/lib", Mode: 0o40755}, ""},
		entry{cpio.Entry{Name: "lib", Mode: 0o120777}, "/usr/lib"},
		entry{cpio.Entry{Name: "lib/a", Mode: 0o100644}, "a"},
		entry{cpio.Entry{Name: "missing/b", Mode: 0o100644}, "b"},
		entry{cpio.Entry{Name: "x", Mode: 0o100644, Inode: 3, Nlink: 2}, "x"},
	)
	// Of another inode, as the trailer before resets them.
	second := archiveOf(t, entry{cpio.Entry{Name: "y", Mode: 0o100644, Inode: 3, Nlink: 2}, "y"})
	checkTree(t, read(t, first, second),
		"lib symlink 0777 -> /usr/lib",
		"usr dir 0755",
		"usr/lib dir 0755",
		"usr/lib/a file 0644 a",
		"x file 0644 x",
		"y file 0644 y",
	)
	// Without a "." entry, the root records nothing, as Linux's rootfs
	// keeps its own.
	if st, err := read(t, second).Stat(""); err != nil || !st.Implied {
		t.Errorf("the root: %+v, %v", st, err)
	}
}

// TestReadSpecialLinks checks that hard links of a fifo are one node of
// two links, as Linux links them.
func TestReadSpecialLinks(t *testing.T) {
	root := read(t, archiveOf(t,
		entry{cpio.Entry{Name: "p", Mode: 0o10644, Inode: 5, Nlink: 2}, ""},
		entry{cpio.Entry{Name: "q", Mode: 0o10644, Inode: 5, Nlink: 2}, ""},
	))
	for _, rel := range []string{"p", "q"} {
		if st, err := root.Stat(rel); err != nil || st.Mode&unix.S_IFMT != unix.S_IFIFO || st.Nlink != 2 {
			t.Errorf("%s: %+v, %v", rel, st, err)
		}
	}
}

// TestReadWarnings checks that the entries Linux skips are warned of,
// the first maxWarnings of them, and how many more there are, naming the
// archive of an initrd of several.
func TestReadWarnings(t *testing.T) {
	root := read(t, archiveOf(t, entry{cpio.Entry{Name: "missing/a", Mode: 0o100644}, "a"}))
	want := []string{`skipping entry of which a parent dir is missing, as Linux does (entry "missing/a")`}
	if got := root.Warnings(); !slices.Equal(got, want) {
		t.Errorf("got warnings %q", got)
	}
	var entries []entry
	for i := range maxWarnings + 2 {
		entries = append(entries, entry{cpio.Entry{Name: fmt.Sprintf("missing/%d", i), Mode: 0o100644}, ""})
	}
	got := read(t, archiveOf(t, entries...)).Warnings()
	if len(got) != maxWarnings+1 || got[maxWarnings] != "2 more warnings of unpacking are not shown" {
		t.Errorf("got warnings %q", got)
	}
	// Of several archives, the archive is named.
	root = read(t, archiveOf(t, entry{cpio.Entry{Name: "a", Mode: 0o100644}, "a"}),
		archiveOf(t, entry{cpio.Entry{Name: "missing/b", Mode: 0o100644}, "b"}))
	want = []string{`skipping entry of which a parent dir is missing, as Linux does (entry "missing/b", archive 1)`}
	if got := root.Warnings(); !slices.Equal(got, want) {
		t.Errorf("of two archives: got warnings %q", got)
	}
	// Of one before an odc archive, which counts too.
	root = read(t, archiveOf(t, entry{cpio.Entry{Name: "missing/a", Mode: 0o100644}, "a"}), odcArchive())
	want = []string{
		"Linux stops unpacking at cpio archive 1, as it is of the odc format. It and the archives after it are not shown",
		`skipping entry of which a parent dir is missing, as Linux does (entry "missing/a", archive 0)`,
	}
	if got := root.Warnings(); !slices.Equal(got, want) {
		t.Errorf("before an odc archive: got warnings %q", got)
	}
}

// errStop is what stopAfter is stopped with.
var errStop = errors.New("stopped")

// stopAfter is a pipe stopped once Stopped has been called n times.
type stopAfter struct {
	io.Reader
	n, calls int
}

func (s *stopAfter) Stopped() error {
	if s.calls++; s.n > 0 && s.calls >= s.n {
		return errStop
	}
	return nil
}

// TestReadStopped checks that storing files stops once the source is
// stopped, after what it was read to is, between files and within one.
func TestReadStopped(t *testing.T) {
	data := gzipped(t, archiveOf(t,
		entry{cpio.Entry{Name: "a", Mode: 0o100644}, "a"},
		entry{cpio.Entry{Name: "b", Mode: 0o100644}, "b"},
	))
	tryStop := func(n int) (int, error) {
		blob, err := archive.NewBlob(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		s := &stopAfter{Reader: bytes.NewReader(data), n: n}
		root, err := Read(s, blob, "initrd.img", nil)
		if err == nil {
			_ = root.Close()
		} else {
			_ = blob.Close()
		}
		return s.calls, err
	}
	calls, err := tryStop(0)
	if err != nil {
		t.Fatal(err)
	}
	// Stopped at the last entry stored, once all is decompressed.
	if _, err := tryStop(calls); !errors.Is(err, errStop) {
		t.Errorf("got %v", err)
	}
	// Stopped while storing a file of chunks, before its last.
	data = gzipped(t, archiveOf(t, entry{cpio.Entry{Name: "big", Mode: 0o100644}, strings.Repeat("big", 1<<20)}))
	if calls, err = tryStop(0); err != nil {
		t.Fatal(err)
	}
	// Of storing it, not of decompressing, or of checking between entries.
	if _, err := tryStop(calls - 1); !errors.Is(err, errStop) || !strings.HasPrefix(err.Error(), `entry "big": `) {
		t.Errorf("within a file: got %v", err)
	}
}

// TestReadOwnersAndTimes checks that owners, setuid bits, and mtimes to the
// second, are as Linux sets them, of dirs too.
func TestReadOwnersAndTimes(t *testing.T) {
	root := read(t, archiveOf(t,
		entry{cpio.Entry{Name: "d", Mode: 0o40750, UID: 1, GID: 2, Mtime: 1000}, ""},
		entry{cpio.Entry{Name: "d/su", Mode: 0o104755, UID: 3, GID: 4, Mtime: 2000}, "x"},
	))
	for rel, want := range map[string][3]int64{"d": {1, 2, 1000}, "d/su": {3, 4, 2000}} {
		st, err := root.Stat(rel)
		if err != nil || st.Uid != uint32(want[0]) || st.Gid != uint32(want[1]) || !st.Mtime.Equal(time.Unix(want[2], 0)) || st.MtimePrecision != time.Second {
			t.Errorf("%s: %+v, %v", rel, st, err)
		}
	}
	if st, err := root.Stat("d/su"); err != nil || st.Mode != unix.S_IFREG|unix.S_ISUID|0o755 {
		t.Errorf("d/su: %+v, %v", st, err)
	}
}

// TestReadPipe checks that an initrd from a pipe, copied to the blob, and
// decompressed there after, reads as one from a file, of which progress is
// counted.
func TestReadPipe(t *testing.T) {
	data := bytes.Join([][]byte{
		archiveOf(t, entry{cpio.Entry{Name: "a", Mode: 0o100644}, "a"}),
		gzipped(t, archiveOf(t, entry{cpio.Entry{Name: "b", Mode: 0o100644}, strings.Repeat("b", 100000)})),
	}, nil)
	path := filepath.Join(t.TempDir(), "initrd.img")
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	for name, src := range map[string]io.Reader{"file": f, "pipe": struct{ io.Reader }{bytes.NewReader(data)}} {
		blob, err := archive.NewBlob(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		var p archive.Progress
		root, err := Read(src, blob, "initrd.img", &p)
		if err != nil {
			t.Fatal(err)
		}
		if got := contents(t, root, "b"); got != strings.Repeat("b", 100000) || contents(t, root, "a") != "a" {
			t.Errorf("%s: b holds %d bytes", name, len(got))
		}
		if p.Read() != int64(len(data)) || p.Entries() != 2 || p.Current() != "initrd.img:b" {
			t.Errorf("%s: read %d of %d, %d entries, current %q", name, p.Read(), len(data), p.Entries(), p.Current())
		}
		_ = root.Close()
	}
}

// odcArchive returns an archive of the odc format of a file a.
func odcArchive() []byte {
	var b bytes.Buffer
	for _, name := range []string{"a", cpio.Trailer} {
		fmt.Fprintf(&b, "070707%06o%06o%06o%06o%06o%06o%06o%011o%06o%011o%s\x00", 0, 1, 0o100644, 0, 0, 1, 0, 0, len(name)+1, 0, name)
	}
	return b.Bytes()
}

// TestReadODC checks that reading stops at an archive of the odc format,
// as Linux does, keeping the archives before it, and warns of it, without
// reading what follows, here also what can't be read, or in a compressed
// part.
func TestReadODC(t *testing.T) {
	before := archiveOf(t, entry{cpio.Entry{Name: "early", Mode: 0o100644}, "e"})
	after := gzipped(t, archiveOf(t, entry{cpio.Entry{Name: "late", Mode: 0o100644}, "l"}))
	want := []string{"Linux stops unpacking at cpio archive 1, as it is of the odc format. It and the archives after it are not shown"}
	for desc, data := range map[string][]byte{
		"archive after":   slices.Concat(before, odcArchive(), after),
		"garbage after":   slices.Concat(before, odcArchive(), []byte("garbage")),
		"compressed part": slices.Concat(before, gzipped(t, slices.Concat(odcArchive(), []byte("garbage")))),
	} {
		root := read(t, data)
		checkTree(t, root, `early file 0644 e`)
		if got := root.Warnings(); !slices.Equal(got, want) {
			t.Errorf("%s: got warnings %q", desc, got)
		}
	}
	if got := read(t, before).Warnings(); got != nil {
		t.Errorf("without odc: got warnings %q", got)
	}
}

// TestSelect checks that the archives selected are shown as unpacked
// after all those before, leaving out those not selected, with the
// directories those had created, without their modes, owners or times,
// and that a selection of no archive the initrd has is refused.
func TestSelect(t *testing.T) {
	first := archiveOf(t,
		entry{cpio.Entry{Name: ".", Mode: 0o40700}, ""},
		entry{cpio.Entry{Name: "usr", Mode: 0o40700, UID: 5}, ""},
		entry{cpio.Entry{Name: "usr/a", Mode: 0o100644}, "a"},
		entry{cpio.Entry{Name: "b", Mode: 0o100644}, "old"},
	)
	second := gzipped(t, archiveOf(t,
		entry{cpio.Entry{Name: "usr/lib", Mode: 0o40755}, ""},
		entry{cpio.Entry{Name: "usr/lib/c", Mode: 0o100644, Inode: 3, Nlink: 2}, ""},
		entry{cpio.Entry{Name: "usr/lib/d", Mode: 0o100644, Inode: 3, Nlink: 2}, "d"},
		entry{cpio.Entry{Name: "b", Mode: 0o100600}, "new"},
	))
	third := archiveOf(t, entry{cpio.Entry{Name: "e", Mode: 0o100644}, "e"})
	data := slices.Concat(first, second, third)
	selected := func(set string) (*archive.Root, error) {
		t.Helper()
		read, err := Select(set)
		if err != nil {
			return nil, err
		}
		blob, err := archive.NewBlob(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		root, err := read(bytes.NewReader(data), blob, "initrd.img@"+set, nil)
		if err != nil {
			_ = blob.Close()
			return nil, err
		}
		t.Cleanup(func() { _ = root.Close() })
		return root, nil
	}
	root, err := selected("1")
	if err != nil {
		t.Fatal(err)
	}
	checkTree(t, root,
		"b file 0600 new",
		"usr dir 0755",
		"usr/lib dir 0755",
		"usr/lib/c file 0644 d",
		"usr/lib/d file 0644 d",
	)
	if st, err := root.Stat("usr"); err != nil || !st.Implied {
		t.Errorf("usr, created: %+v, %v", st, err)
	}
	if st, err := root.Stat("usr/lib"); err != nil || st.Implied {
		t.Errorf("usr/lib: %+v, %v", st, err)
	}
	if got := root.Path("usr"); got != "initrd.img@1:usr" {
		t.Errorf("the path of usr is %q", got)
	}
	root, err = selected("0,2-")
	if err != nil {
		t.Fatal(err)
	}
	checkTree(t, root,
		"b file 0644 old",
		"e file 0644 e",
		"usr dir 0700",
		"usr/a file 0644 a",
	)
	if st, err := root.Stat(""); err != nil || st.Implied || st.Mode != unix.S_IFDIR|0o700 {
		t.Errorf("the root: %+v, %v", st, err)
	}
	for set, want := range map[string]string{
		"3":   "no archive 3, as the initrd has 3 (0 to 2)",
		"1-5": "no archive 5",
		"x":   `invalid archive "x"`,
		"":    "invalid archive",
	} {
		if _, err := selected(set); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: %v, want %q", set, err, want)
		}
	}
}

func TestReadErrors(t *testing.T) {
	image := make([]byte, 4096)
	image[0] = 1
	copy(image[1024+56:], []byte{0x53, 0xef})
	for _, tc := range []struct {
		name string
		data []byte
		want string
		is   error
	}{
		{"empty", nil, "empty, not a cpio archive", nil},
		{"garbage", []byte("garbage"), "unknown magic", nil},
		{"truncated", archiveOf(t, entry{cpio.Entry{Name: "a", Mode: 0o100644}, "data"})[:50], "", cpio.ErrTruncated},
		{"ext2", image, "ext2 filesystem", initrd.ErrRAMDisk},
	} {
		_, err := tryRead(t, bytes.NewReader(tc.data))
		if err == nil || !strings.Contains(err.Error(), tc.want) || tc.is != nil && !errors.Is(err, tc.is) {
			t.Errorf("%s: got %v", tc.name, err)
		}
	}
	// Of zeros only, it's of no archives, as Linux unpacks nothing of it.
	checkTree(t, read(t, make([]byte, 512)))
}

// TestReadBlobFull checks that failing to decompress to the blob says so.
func TestReadBlobFull(t *testing.T) {
	full, err := os.OpenFile("/dev/full", os.O_RDWR, 0)
	if err != nil {
		t.Skip(err)
	}
	// Of a file, which isn't copied to the blob first.
	path := filepath.Join(t.TempDir(), "initrd.img")
	if err := os.WriteFile(path, gzipped(t, archiveOf(t, entry{cpio.Entry{Name: "a", Mode: 0o100644}, "a"})), 0o644); err != nil {
		t.Fatal(err)
	}
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	_, err = Read(f, full, "initrd.img", nil)
	if err == nil || !strings.Contains(err.Error(), "decompressing the archive to /dev/full") || !errors.Is(err, unix.ENOSPC) {
		t.Errorf("got %v", err)
	}
}

func TestDetect(t *testing.T) {
	arc := archiveOf(t, entry{cpio.Entry{Name: "a", Mode: 0o100644}, "a"})
	var tarred bytes.Buffer
	tw := stdtar.NewWriter(&tarred)
	if err := tw.WriteHeader(&stdtar.Header{Name: "070701" + strings.Repeat("0", 90), Typeflag: stdtar.TypeReg, Mode: 0o644}); err != nil {
		t.Fatal(err)
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name string
		data []byte
		want bool
	}{
		{"newc", arc, true},
		{"odc", odcArchive(), true},
		{"after zeros", append(make([]byte, 1000), arc...), true},
		{"gzip", gzipped(t, arc), true},
		{"zstd after zeros", append(make([]byte, 8), zstdOf(t, append(make([]byte, 16), arc...))...), true},
		{"lzo", lzoOf(t, arc), true},
		{"a tar archive of a name of a cpio header's start", tarred.Bytes(), false},
		{"gzipped text", gzipped(t, []byte("text")), false},
		{"a magic alone", []byte("070701"), false},
		{"zeros", make([]byte, 1000), false},
		{"nothing", nil, false},
		{"garbage", []byte("garbage"), false},
	} {
		if got, err := Detect(bytes.NewReader(tc.data)); got != tc.want || err != nil {
			t.Errorf("%s: got %v, %v", tc.name, got, err)
		}
	}
}

func FuzzRead(f *testing.F) {
	arc := archiveOf(f,
		entry{cpio.Entry{Name: "d", Mode: 0o40755}, ""},
		entry{cpio.Entry{Name: "d/f", Mode: 0o100644, Inode: 3, Nlink: 2}, "x"},
		entry{cpio.Entry{Name: "h", Mode: 0o100644, Inode: 3, Nlink: 2}, ""},
		entry{cpio.Entry{Name: "l", Mode: 0o120777}, "d"},
		entry{cpio.Entry{Name: "l/g", Mode: 0o100644}, "g"},
	)
	f.Add([]byte{})
	f.Add(arc)
	f.Add(append(arc, gzipped(f, arc)...))
	dir := f.TempDir()
	f.Fuzz(func(t *testing.T, data []byte) {
		Detect(bytes.NewReader(data))
		blob, err := archive.NewBlob(dir)
		if err != nil {
			t.Fatal(err)
		}
		r, err := Read(bytes.NewReader(data), blob, "initrd.img", nil)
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

// TestReadDictLimit checks that a compressed part declaring a dictionary,
// or window, over the limit fails, saying how to raise it, as detecting
// it does, and that one within the limit is read. zstd's frame
// is of a single segment, whose window is its size.
func TestReadDictLimit(t *testing.T) {
	t.Cleanup(func() { archive.SetDictLimit(archive.DefaultDictLimit) })
	data := strings.Repeat("binate ", 200000)
	z := zstdOf(t, archiveOf(t, entry{cpio.Entry{Name: "a", Mode: 0o100644}, data}))
	archive.SetDictLimit(1 << 20)
	_, err := tryRead(t, bytes.NewReader(z))
	if _, ok := errors.AsType[*archive.DictLimitError](err); !ok || !strings.HasSuffix(err.Error(), "compressed with a dictionary larger than the limit of 1M, which BINATE_DICT_LIMIT can raise") {
		t.Errorf("got %v", err)
	}
	ok, err := Detect(bytes.NewReader(z))
	if _, limited := errors.AsType[*archive.DictLimitError](err); ok || !limited {
		t.Errorf("detected %v, %v", ok, err)
	}
	archive.SetDictLimit(8 << 20)
	if got := contents(t, read(t, z), "a"); got != data {
		t.Errorf("a holds %d bytes", len(got))
	}
}

// TestReadDamagedZstd checks that a zstd part with a block larger than its
// window is said to be damaged, and isn't taken for one over the dictionary
// limit, either when it is read or when its format is detected.
func TestReadDamagedZstd(t *testing.T) {
	// A raw block of 2 KiB in a window of 1 KiB.
	z := append([]byte("\x28\xb5\x2f\xfd\x00\x00\x01\x40\x00"), make([]byte, 2<<10)...)
	_, err := tryRead(t, bytes.NewReader(z))
	if err == nil || !strings.HasSuffix(err.Error(), "zstd block exceeds its size limit") {
		t.Errorf("got %v", err)
	}
	if ok, err := Detect(bytes.NewReader(z)); ok || err != nil {
		t.Errorf("detected %v, %v", ok, err)
	}
}

// TestDetectDictLimitLater checks that a header after zeros, of a stream
// whose later block, which the header runs into, declares a dictionary
// over the limit, fails detection with the limit's error, and within the
// limit is detected.
func TestDetectDictLimitLater(t *testing.T) {
	t.Cleanup(func() { archive.SetDictLimit(archive.DefaultDictLimit) })
	const block = 4096
	data := append(make([]byte, block-50), archiveOf(t, entry{cpio.Entry{Name: "a", Mode: 0o100644}, "a"})...)
	var b bytes.Buffer
	w, err := xz.WriterConfig{DictCap: 64 << 10, BlockSize: block}.NewWriter(&b)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write(data); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	z := b.Bytes()
	// Each block after the first declares 8 MiB, its header's checksum
	// made again. A header is told by its checksum, past the stream's.
	blocks := 0
	for p := 12; p < len(z)-12; p++ {
		size := (int(z[p]) + 1) * 4
		if z[p] == 0 || p+size > len(z) || crc32.ChecksumIEEE(z[p:p+size-4]) != binary.LittleEndian.Uint32(z[p+size-4:]) {
			continue
		}
		if blocks++; blocks > 1 {
			// The filter's id and its properties' size, of no sizes before.
			if z[p+1] != 0 || z[p+2] != 0x21 || z[p+3] != 1 {
				t.Fatalf("block header % x", z[p:p+size])
			}
			z[p+4] = 22
			binary.LittleEndian.PutUint32(z[p+size-4:], crc32.ChecksumIEEE(z[p:p+size-4]))
		}
		p += size - 1
	}
	if blocks < 2 {
		t.Fatalf("%d blocks", blocks)
	}
	for _, limit := range []int64{1 << 20, 8 << 20} {
		archive.SetDictLimit(limit)
		ok, err := Detect(bytes.NewReader(z))
		_, limited := errors.AsType[*archive.DictLimitError](err)
		if limit == 1<<20 && (ok || !limited) || limit == 8<<20 && (!ok || err != nil) {
			t.Errorf("limit %d: detected %v, %v", limit, ok, err)
		}
	}
}
