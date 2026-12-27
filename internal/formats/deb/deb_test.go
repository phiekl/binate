// SPDX-FileCopyrightText: 2026 Philip Eklöf
//
// SPDX-License-Identifier: MIT

package deb

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"
	"pxy.se/go/compress/xz"
	"pxy.se/go/compress/zstd"
	godeb "pxy.se/go/deb"

	"pxy.se/go/binate/internal/formats/archive"
)

// file is an entry of a member and the data of a regular file.
type file struct {
	hdr  tar.Header
	data string
}

// t0 is the time of the entries of fixtures that set none.
var t0 = time.Unix(1700000000, 0)

// tarOf returns a tar archive of the files.
func tarOf(t testing.TB, files ...file) []byte {
	t.Helper()
	var b bytes.Buffer
	w := tar.NewWriter(&b)
	for _, f := range files {
		h := f.hdr
		h.Format, h.Size = tar.FormatGNU, int64(len(f.data))
		if h.Mode == 0 {
			h.Mode = 0o644
		}
		if h.ModTime.IsZero() {
			h.ModTime = t0
		}
		if err := w.WriteHeader(&h); err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write([]byte(f.data)); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

// compressors returns the writers of the compressions of members, by the
// extensions of the members' names.
func compressors() map[string]func(io.Writer) (io.WriteCloser, error) {
	return map[string]func(io.Writer) (io.WriteCloser, error){
		".gz":  func(w io.Writer) (io.WriteCloser, error) { return gzip.NewWriter(w), nil },
		".xz":  func(w io.Writer) (io.WriteCloser, error) { return xz.NewWriter(w) },
		".zst": func(w io.Writer) (io.WriteCloser, error) { return zstd.NewWriter(w) },
	}
}

// compressed returns data compressed as the member name extension ext says,
// or as it is if ext is "".
func compressed(t testing.TB, ext string, data []byte) []byte {
	t.Helper()
	if ext == "" {
		return data
	}
	var b bytes.Buffer
	w, err := compressors()[ext](&b)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write(data); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

// arMember is a member of a package's ar archive.
type arMember struct {
	name string
	data []byte
}

// arOf returns an ar archive of the members.
func arOf(members ...arMember) []byte {
	b := []byte("!<arch>\n")
	for _, m := range members {
		b = fmt.Appendf(b, "%-16s%-12d%-6d%-6d%-8o%-10d`\n", m.name, t0.Unix(), 0, 0, 0o100644, len(m.data))
		b = append(b, m.data...)
		if len(m.data)%2 != 0 {
			b = append(b, '\n')
		}
	}
	return b
}

// packageOf returns a package of the control and data members, both tar
// archives, compressed as ext says.
func packageOf(t testing.TB, ext string, control, data []byte) []byte {
	t.Helper()
	return arOf(arMember{"debian-binary", []byte("2.0\n")},
		arMember{"control.tar" + ext, compressed(t, ext, control)},
		arMember{"data.tar" + ext, compressed(t, ext, data)})
}

// controlFile is the control file of fixtures.
const controlFile = "Package: x\nVersion: 1\nArchitecture: all\n"

// controlOf returns a control member of a control file and files.
func controlOf(t testing.TB, files ...file) []byte {
	t.Helper()
	return tarOf(t, append([]file{
		{tar.Header{Name: "./", Typeflag: tar.TypeDir, Mode: 0o755}, ""},
		{tar.Header{Name: "./control"}, controlFile},
	}, files...)...)
}

func tryRead(t *testing.T, r io.Reader) (*archive.Root, error) {
	t.Helper()
	blob, err := archive.NewBlob(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	root, err := Read(r, blob, "x.deb", nil)
	if err != nil {
		_ = blob.Close()
		return nil, err
	}
	t.Cleanup(func() { _ = root.Close() })
	return root, nil
}

func read(t *testing.T, data []byte) *archive.Root {
	t.Helper()
	root, err := tryRead(t, bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	return root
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

// tree returns the entries of root as lines of their paths, modes, owners,
// links, mtimes other than t0, and targets, device numbers or contents.
// An entry that records no mode, owner or time is marked implied.
func tree(t *testing.T, root *archive.Root) []string {
	t.Helper()
	var lines []string
	var walk func(rel string)
	walk = func(rel string) {
		st, err := root.Stat(rel)
		if err != nil {
			t.Fatal(err)
		}
		l := fmt.Sprintf("%q %07o %d/%s:%d/%s %d", rel, st.Mode, st.Uid, st.User, st.Gid, st.Group, st.Nlink)
		switch {
		case st.Implied:
			l += " implied"
		case !st.Mtime.Equal(t0):
			l += fmt.Sprintf(" at %d", st.Mtime.Unix())
		}
		switch st.Mode & unix.S_IFMT {
		case unix.S_IFLNK:
			l += " -> " + st.Target
		case unix.S_IFCHR, unix.S_IFBLK:
			l += fmt.Sprintf(" %d,%d", unix.Major(st.Rdev), unix.Minor(st.Rdev))
		case unix.S_IFREG:
			l += fmt.Sprintf(" %q", contents(t, root, rel))
		}
		lines = append(lines, l)
		if st.Mode&unix.S_IFMT != unix.S_IFDIR {
			return
		}
		names, err := root.ReadDir(rel)
		if err != nil {
			t.Fatal(err)
		}
		for _, name := range names {
			if rel != "" {
				name = rel + "/" + name
			}
			walk(name)
		}
	}
	walk("")
	return lines
}

func checkTree(t *testing.T, root *archive.Root, want ...string) {
	t.Helper()
	if got := tree(t, root); !slices.Equal(got, want) {
		t.Errorf("got\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

// TestRead checks the tree of a package in every compression, with every
// type of entry in the data member, and the control member in DEBIAN.
func TestRead(t *testing.T) {
	control := controlOf(t, file{tar.Header{Name: "./postinst", Mode: 0o755}, "#!/bin/sh\n"})
	data := tarOf(t,
		file{tar.Header{Name: "./", Typeflag: tar.TypeDir, Mode: 0o755, Uname: "root", Gname: "root"}, ""},
		file{tar.Header{Name: "./usr/", Typeflag: tar.TypeDir, Mode: 0o750, ModTime: time.Unix(1000, 0)}, ""},
		file{tar.Header{Name: "./usr/su", Mode: 0o4755, Uid: 1, Gid: 2, Uname: "u", Gname: "g"}, "su"},
		file{tar.Header{Name: "./usr/hard", Typeflag: tar.TypeLink, Linkname: "./usr/su", Mode: 0o4755, Uid: 1, Gid: 2, Uname: "u", Gname: "g"}, ""},
		file{tar.Header{Name: "./usr/soft", Typeflag: tar.TypeSymlink, Linkname: "/no\xffwhere", Mode: 0o777}, ""},
		file{tar.Header{Name: "./dev/", Typeflag: tar.TypeDir, Mode: 0o755}, ""},
		file{tar.Header{Name: "./dev/null", Typeflag: tar.TypeChar, Mode: 0o666, Devmajor: 1, Devminor: 3}, ""},
		file{tar.Header{Name: "./dev/sda", Typeflag: tar.TypeBlock, Mode: 0o660, Devmajor: 8, Devminor: 300}, ""},
		file{tar.Header{Name: "./fifo", Typeflag: tar.TypeFifo, Mode: 0o600}, ""},
		file{tar.Header{Name: "./\xff"}, "bytes"},
	)
	for _, ext := range []string{"", ".gz", ".xz", ".zst"} {
		t.Run("control.tar"+ext, func(t *testing.T) {
			root := read(t, packageOf(t, ext, control, data))
			checkTree(t, root,
				`"" 0040755 0/root:0/root 5`,
				`"DEBIAN" 0040755 0/:0/ 2`,
				fmt.Sprintf(`"DEBIAN/control" 0100644 0/:0/ 1 %q`, controlFile),
				`"DEBIAN/postinst" 0100755 0/:0/ 1 "#!/bin/sh\n"`,
				`"dev" 0040755 0/:0/ 2`,
				`"dev/null" 0020666 0/:0/ 1 1,3`,
				`"dev/sda" 0060660 0/:0/ 1 8,300`,
				`"fifo" 0010600 0/:0/ 1`,
				`"usr" 0040750 0/:0/ 2 at 1000`,
				`"usr/hard" 0104755 1/u:2/g 2 "su"`,
				"\"usr/soft\" 0120777 0/:0/ 1 -> /no\xffwhere",
				`"usr/su" 0104755 1/u:2/g 2 "su"`,
				`"\xff" 0100644 0/:0/ 1 "bytes"`,
			)
			if st, err := root.Stat("usr/su"); err != nil || st.MtimePrecision != time.Second {
				t.Errorf("usr/su: %+v, %v", st, err)
			}
			if w := root.Warnings(); w != nil {
				t.Errorf("got warnings %q", w)
			}
			if root.Archive() != "deb" {
				t.Errorf("format %q", root.Archive())
			}
		})
	}
}

// TestReadPipe checks that a package from a pipe, which is copied to the
// blob first, reads as one from a file, and that progress reaches its size.
func TestReadPipe(t *testing.T) {
	big := strings.Repeat("big", 100000)
	data := packageOf(t, ".xz", controlOf(t), tarOf(t, file{tar.Header{Name: "./big"}, big}))
	name := filepath.Join(t.TempDir(), "x.deb")
	if err := os.WriteFile(name, data, 0o644); err != nil {
		t.Fatal(err)
	}
	f, err := os.Open(name)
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
		root, err := Read(src, blob, "x.deb", &p)
		if err != nil {
			t.Fatal(err)
		}
		if got := contents(t, root, "big"); got != big || contents(t, root, "DEBIAN/control") != controlFile {
			t.Errorf("%s: big holds %d bytes", name, len(got))
		}
		if p.Read() != int64(len(data)) || p.Entries() != 4 || p.Current() != "x.deb:DEBIAN/control" {
			t.Errorf("%s: read %d of %d, %d entries, current %q", name, p.Read(), len(data), p.Entries(), p.Current())
		}
		_ = root.Close()
	}
}

// TestReadOwnDebian checks that a DEBIAN of the data member gives way to
// the control files, with a warning, and that one further down doesn't.
func TestReadOwnDebian(t *testing.T) {
	root := read(t, packageOf(t, "", controlOf(t), tarOf(t,
		file{tar.Header{Name: "./DEBIAN/control"}, "hidden"},
		file{tar.Header{Name: "./link", Typeflag: tar.TypeLink, Linkname: "./DEBIAN/control"}, ""},
		file{tar.Header{Name: "./usr/DEBIAN"}, "shown"},
	)))
	checkTree(t, root,
		`"" 0040755 0/:0/ 4 implied`,
		`"DEBIAN" 0040755 0/:0/ 2`,
		fmt.Sprintf(`"DEBIAN/control" 0100644 0/:0/ 1 %q`, controlFile),
		`"link" 0100644 0/:0/ 1 "hidden"`,
		`"usr" 0040755 0/:0/ 2 implied`,
		`"usr/DEBIAN" 0100644 0/:0/ 1 "shown"`,
	)
	want := "the package installs a DEBIAN of its own, which is not shown, as the control files are there"
	if got := root.Warnings(); len(got) == 0 || got[0] != want {
		t.Errorf("got warnings %q", got)
	}
	// Other warnings, here of six fields, don't take its place, and a symlink
	// to nothing is left out as well.
	root = read(t, packageOf(t, "",
		tarOf(t, file{tar.Header{Name: "./control"}, "Package: X\nVersion: 1\nRevision: 2\nOptional: y\nRecommended: z\nClass: c\n"}),
		tarOf(t, file{tar.Header{Name: "./DEBIAN", Typeflag: tar.TypeSymlink, Linkname: "nothing"}, ""})))
	if got := root.Warnings(); len(got) != maxWarnings+1 || got[0] != want {
		t.Errorf("with warnings of fields: got warnings %q", got)
	}
}

// TestReadWarnings checks that what dpkg fails on, or can install
// differently, is warned of for both members, the first maxWarnings of
// them, and how many more there are.
func TestReadWarnings(t *testing.T) {
	dir := file{tar.Header{Name: "./", Typeflag: tar.TypeDir, Mode: 0o755}, ""}
	root := read(t, packageOf(t, "", controlOf(t, file{tar.Header{Name: "./conffiles"}, "/etc\n"}), tarOf(t, dir,
		file{tar.Header{Name: "./etc/", Typeflag: tar.TypeDir, Mode: 0o755}, ""},
		file{tar.Header{Name: "./x.dpkg-new"}, ""},
	)))
	got := root.Warnings()
	if len(got) != 2 || !slices.ContainsFunc(got, func(s string) bool {
		return strings.HasPrefix(s, `dpkg is likely to fail on "etc", as it is a conffile, and `)
	}) ||
		!slices.ContainsFunc(got, func(s string) bool {
			return strings.HasPrefix(s, `dpkg may install "x.dpkg-new" differently, as dpkg gives files names `)
		}) {
		t.Errorf("got warnings %q", got)
	}
	// go-deb gives no more than 100 of each kind.
	for _, tc := range []struct {
		n    int
		last string
	}{
		{maxWarnings, `dpkg may install "4.dpkg-new" differently, as `},
		{maxWarnings + 2, "2 more warnings about the package are not shown"},
		{101, "more than 95 more warnings about the package are not shown"},
	} {
		files := []file{dir}
		for i := range tc.n {
			files = append(files, file{tar.Header{Name: fmt.Sprintf("./%d.dpkg-new", i)}, ""})
		}
		got := read(t, packageOf(t, "", controlOf(t), tarOf(t, files...))).Warnings()
		if len(got) != min(tc.n, maxWarnings+1) || !strings.HasPrefix(got[len(got)-1], tc.last) {
			t.Errorf("of %d: got warnings %q", tc.n, got)
		}
	}
	// A warning about the control member names the entry in DEBIAN, and one
	// about a whole member names none.
	pkg := arOf(arMember{"debian-binary", []byte("2.0\n")}, arMember{"control.tar", controlOf(t)},
		arMember{"data.tar.xz", append(compressed(t, ".xz", tarOf(t, dir)[:512]), compressed(t, ".xz", tarOf(t, file{tar.Header{Name: "./a"}, "a"}))...)})
	root = read(t, pkg)
	if got := root.Warnings(); len(got) != 1 || !strings.HasPrefix(got[0], "dpkg may install the package differently, as dpkg reads only the first xz stream") {
		t.Errorf("of two xz streams: got warnings %q", got)
	}
	if got := contents(t, root, "a"); got != "a" {
		t.Errorf("a of the second xz stream holds %q", got)
	}
	root = read(t, packageOf(t, "", controlOf(t, file{tar.Header{Name: "./a.b"}, ""}), tarOf(t, dir)))
	if got := root.Warnings(); len(got) != 1 || !strings.HasPrefix(got[0], `dpkg may install "DEBIAN/a.b" differently, as `) {
		t.Errorf("of the control member: got warnings %q", got)
	}
}

// TestReadFieldWarnings checks that a field of the control file that dpkg
// refuses, or reads as something else, is warned of before the entries.
func TestReadFieldWarnings(t *testing.T) {
	data := tarOf(t, file{tar.Header{Name: "./", Typeflag: tar.TypeDir, Mode: 0o755}, ""}, file{tar.Header{Name: "./x.dpkg-new"}, ""})
	entry := `dpkg may install "x.dpkg-new" differently, as `
	for _, tc := range []struct {
		control string
		want    []string
	}{
		{controlFile, []string{entry}},
		{"Package: x\nVersion: 1\n", []string{`dpkg is likely to fail on the field "Architecture", as dpkg refuses to install a package without this field`, entry}},
		{"Package: X\nVersion: 1\nRevision: 2\nArchitecture: all\n", []string{
			`dpkg reads the field "Package" differently, as dpkg takes only names in lower case, and reads the name "x"`,
			`dpkg reads the field "Revision" differently, as dpkg appends it to the Version, and reads the version "1-2"`,
			entry,
		}},
	} {
		got := read(t, packageOf(t, "", tarOf(t, file{tar.Header{Name: "./control"}, tc.control}), data)).Warnings()
		if !slices.EqualFunc(got, tc.want, strings.HasPrefix) {
			t.Errorf("%q: got warnings %q, want %q", tc.control, got, tc.want)
		}
	}
}

// errStop is what stopAfter is stopped with.
var errStop = errors.New("stopped")

// stopAfter is a pipe that is stopped once Stopped has been called n times.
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

// TestReadStopped checks that reading stops wherever the source is stopped,
// as while it is copied, decompressed or its files are stored.
func TestReadStopped(t *testing.T) {
	data := packageOf(t, ".xz", controlOf(t), tarOf(t, file{tar.Header{Name: "./a"}, "a"}, file{tar.Header{Name: "./big"}, strings.Repeat("big", 1<<20)}))
	tryStop := func(n int) (int, error) {
		blob, err := archive.NewBlob(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		s := &stopAfter{Reader: bytes.NewReader(data), n: n}
		root, err := Read(s, blob, "x.deb", nil)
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
	for n := 1; n <= calls; n++ {
		if _, err := tryStop(n); !errors.Is(err, errStop) {
			t.Errorf("stopped at %d of %d: got %v", n, calls, err)
		}
	}
}

// TestReadErrors checks what reading rejects.
func TestReadErrors(t *testing.T) {
	good := packageOf(t, ".gz", controlOf(t), tarOf(t, file{tar.Header{Name: "./a"}, "a"}))
	through := tarOf(t, file{tar.Header{Name: "./lib", Typeflag: tar.TypeSymlink, Linkname: "usr/lib"}, ""}, file{tar.Header{Name: "./lib/a"}, "a"})
	// A zstd frame of a raw block of 2 KiB in a window of 1 KiB, which isn't
	// over the dictionary limit.
	damaged := append([]byte("\x28\xb5\x2f\xfd\x00\x00\x01\x40\x00"), make([]byte, 2<<10)...)
	for _, tc := range []struct {
		name string
		data []byte
		want string
		is   error
	}{
		{"empty", nil, "empty, not a Debian package", nil},
		{"garbage", []byte(strings.Repeat("garbage", 100)), "not a Debian binary package", godeb.ErrNotDeb},
		{"another ar archive", arOf(arMember{"a.o", nil}), "not a Debian binary package", godeb.ErrNotDeb},
		{"truncated", good[:len(good)-20], "", godeb.ErrCorrupt},
		{"a hard link to nothing", packageOf(t, "", controlOf(t), tarOf(t, file{tar.Header{Name: "./a", Typeflag: tar.TypeLink, Linkname: "./b"}, ""})), "", godeb.ErrCorrupt},
		{"a path through a symlink", packageOf(t, "", controlOf(t), through), `unpack "./lib/a"`, godeb.ErrUnsupported},
		{"bzip2", arOf(arMember{"debian-binary", []byte("2.0\n")}, arMember{"control.tar", controlOf(t)}, arMember{"data.tar.bz2", []byte("BZh9")}), "obsolete", godeb.ErrUnsupported},
		{"a damaged zstd data member", arOf(arMember{"debian-binary", []byte("2.0\n")}, arMember{"control.tar", controlOf(t)}, arMember{"data.tar.zst", damaged}), "data.tar.zst: corrupt", godeb.ErrCorrupt},
		{"no control file", packageOf(t, "", tarOf(t, file{tar.Header{Name: "./md5sums"}, ""}), tarOf(t)), "the package has no control file", nil},
		{"a control file without a Version", packageOf(t, "", tarOf(t, file{tar.Header{Name: "./control"}, "Package: x\n"}), tarOf(t)), `missing or empty "Version" field`, godeb.ErrCorrupt},
		{"a damaged control file", packageOf(t, "", tarOf(t, file{tar.Header{Name: "./control"}, controlFile + "x\n"}), tarOf(t)), "control file, near line 4", godeb.ErrCorrupt},
		{"a damaged zstd control member", arOf(arMember{"debian-binary", []byte("2.0\n")}, arMember{"control.tar.zst", damaged}, arMember{"data.tar", tarOf(t)}), "corrupt", godeb.ErrCorrupt},
	} {
		_, err := tryRead(t, bytes.NewReader(tc.data))
		if err == nil || !strings.Contains(err.Error(), tc.want) || tc.is != nil && !errors.Is(err, tc.is) {
			t.Errorf("%s: got %v", tc.name, err)
		}
	}
}

// TestReadBlobFull checks that failing to decompress to the blob says so.
func TestReadBlobFull(t *testing.T) {
	full, err := os.OpenFile("/dev/full", os.O_RDWR, 0)
	if err != nil {
		t.Skip(err)
	}
	// A file isn't copied to the blob first.
	name := filepath.Join(t.TempDir(), "x.deb")
	if err := os.WriteFile(name, packageOf(t, ".gz", controlOf(t), tarOf(t, file{tar.Header{Name: "./a"}, "a"})), 0o644); err != nil {
		t.Fatal(err)
	}
	f, err := os.Open(name)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	_, err = Read(f, full, "x.deb", nil)
	if err == nil || !strings.Contains(err.Error(), "decompressing the archive to /dev/full") || !errors.Is(err, unix.ENOSPC) {
		t.Errorf("got %v", err)
	}
}

// rawZstd returns data, of at most 128 KiB, as a zstd frame of one raw block
// that declares a window of 256 MiB.
func rawZstd(data []byte) []byte {
	size := len(data)<<3 | 1
	return append([]byte{0x28, 0xb5, 0x2f, 0xfd, 0, 0x90, byte(size), byte(size >> 8), byte(size >> 16)}, data...)
}

// TestReadDictLimit checks that a member that declares a dictionary, or
// window, over the limit fails, saying how to raise it, and that one within
// the limit is read.
func TestReadDictLimit(t *testing.T) {
	t.Cleanup(func() { archive.SetDictLimit(archive.DefaultDictLimit) })
	// xz declares a dictionary of 8 MiB, and zstd a window of as much.
	data := tarOf(t, file{tar.Header{Name: "./a"}, strings.Repeat("binate ", 200000)})
	for _, ext := range []string{".xz", ".zst"} {
		pkg := arOf(arMember{"debian-binary", []byte("2.0\n")}, arMember{"control.tar", controlOf(t)}, arMember{"data.tar" + ext, compressed(t, ext, data)})
		archive.SetDictLimit(1 << 20)
		_, err := tryRead(t, bytes.NewReader(pkg))
		if _, ok := errors.AsType[*archive.DictLimitError](err); !ok || !strings.HasSuffix(err.Error(), "larger than the limit of 1M, which BINATE_DICT_LIMIT can raise") {
			t.Errorf("%s: got %v", ext, err)
		}
		for _, limit := range []int64{8 << 20, 0} {
			archive.SetDictLimit(limit)
			if got := contents(t, read(t, pkg), "a"); len(got) != 1400000 {
				t.Errorf("%s, limit %d: a holds %d bytes", ext, limit, len(got))
			}
		}
	}
	// Without a limit, a window over dpkg's of 128 MiB is read too.
	control, data := controlOf(t), tarOf(t, file{tar.Header{Name: "./a"}, "a"})
	for member, pkg := range map[string][]byte{
		"control": arOf(arMember{"debian-binary", []byte("2.0\n")}, arMember{"control.tar.zst", rawZstd(control)}, arMember{"data.tar", data}),
		"data":    arOf(arMember{"debian-binary", []byte("2.0\n")}, arMember{"control.tar", control}, arMember{"data.tar.zst", rawZstd(data)}),
	} {
		archive.SetDictLimit(128 << 20)
		_, err := tryRead(t, bytes.NewReader(pkg))
		if _, ok := errors.AsType[*archive.DictLimitError](err); !ok {
			t.Errorf("%s member over the limit: got %v", member, err)
		}
		archive.SetDictLimit(0)
		if got := contents(t, read(t, pkg), "a"); got != "a" {
			t.Errorf("%s member without a limit: a holds %q", member, got)
		}
	}
}

func TestDetect(t *testing.T) {
	pkg := packageOf(t, ".xz", controlOf(t), tarOf(t))
	for _, tc := range []struct {
		name string
		data []byte
		want bool
	}{
		{"package", pkg, true},
		{"start of a package", pkg[:godeb.DetectSize], true},
		{"cut within the first header", pkg[:godeb.DetectSize-1], false},
		{"another ar archive", arOf(arMember{"a.o", make([]byte, 100)}), false},
		{"tar", tarOf(t, file{tar.Header{Name: "debian-binary"}, "2.0\n"}), false},
		{"nothing", nil, false},
	} {
		if got, err := Detect(bytes.NewReader(tc.data)); got != tc.want || err != nil {
			t.Errorf("%s: got %v, %v", tc.name, got, err)
		}
	}
}

func FuzzRead(f *testing.F) {
	control := controlOf(f, file{tar.Header{Name: "./conffiles"}, "/d/f\n"})
	data := tarOf(f,
		file{tar.Header{Name: "./d/", Typeflag: tar.TypeDir, Mode: 0o755}, ""},
		file{tar.Header{Name: "./d/f"}, "x"},
		file{tar.Header{Name: "./h", Typeflag: tar.TypeLink, Linkname: "./d/f"}, ""},
		file{tar.Header{Name: "./l", Typeflag: tar.TypeSymlink, Linkname: "d"}, ""},
		file{tar.Header{Name: "./DEBIAN/f"}, "x"},
	)
	f.Add([]byte{})
	for _, ext := range []string{"", ".gz", ".xz", ".zst"} {
		f.Add(packageOf(f, ext, control, data))
	}
	dir := f.TempDir()
	f.Fuzz(func(t *testing.T, data []byte) {
		_, _ = Detect(bytes.NewReader(data))
		blob, err := archive.NewBlob(dir)
		if err != nil {
			t.Fatal(err)
		}
		r, err := Read(bytes.NewReader(data), blob, "x.deb", nil)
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
