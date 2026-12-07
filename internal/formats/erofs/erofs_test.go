// SPDX-FileCopyrightText: 2026 Philip Eklöf
//
// SPDX-License-Identifier: MIT

package erofs

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"pxy.se/go/binate/internal/formats/archive"
)

// needMkfs skips the test without mkfs.erofs.
func needMkfs(t *testing.T) {
	t.Helper()
	if _, err := exec.LookPath("mkfs.erofs"); err != nil {
		t.Skip("mkfs.erofs not found")
	}
}

// entry is an entry of a tar archive an image is made of.
type entry struct {
	hdr  tar.Header
	data string
}

var t0 = time.Date(2025, 3, 4, 5, 6, 7, 123456789, time.UTC)

// testEntries are entries of each type, of owners, times and hard links.
func testEntries() []entry {
	return []entry{
		{hdr: tar.Header{Name: "./", Typeflag: tar.TypeDir, Mode: 0o755, ModTime: t0}},
		{hdr: tar.Header{Name: "dir/", Typeflag: tar.TypeDir, Mode: 0o750, Uid: 1000, Gid: 100, ModTime: t0.Add(time.Hour)}},
		{hdr: tar.Header{Name: "dir/a", Typeflag: tar.TypeReg, Mode: 0o4755, ModTime: t0}, data: "a\n"},
		{hdr: tar.Header{Name: "big", Typeflag: tar.TypeReg, Mode: 0o644, Uid: 100000, ModTime: t0}, data: strings.Repeat("compressible text\n", 20000)},
		{hdr: tar.Header{Name: "empty", Typeflag: tar.TypeReg, Mode: 0o600, ModTime: t0}},
		{hdr: tar.Header{Name: "hard", Typeflag: tar.TypeLink, Linkname: "dir/a"}},
		{hdr: tar.Header{Name: "link", Typeflag: tar.TypeSymlink, Linkname: "dir/a", Mode: 0o777, ModTime: t0}},
		{hdr: tar.Header{Name: "null", Typeflag: tar.TypeChar, Mode: 0o666, Devmajor: 1, Devminor: 3, ModTime: t0}},
		{hdr: tar.Header{Name: "disk", Typeflag: tar.TypeBlock, Mode: 0o660, Devmajor: 259, Devminor: 70000, ModTime: t0}},
		{hdr: tar.Header{Name: "fifo", Typeflag: tar.TypeFifo, Mode: 0o644, ModTime: t0}},
	}
}

// image returns an image of the entries, made by mkfs.erofs with args,
// skipping the test without it.
func image(t *testing.T, ents []entry, args ...string) []byte {
	t.Helper()
	needMkfs(t)
	return mkfsImage(t, ents, args...)
}

// mkfsImage returns an image of the entries, made by mkfs.erofs with
// args.
func mkfsImage(t testing.TB, ents []entry, args ...string) []byte {
	t.Helper()
	var b bytes.Buffer
	w := tar.NewWriter(&b)
	for _, e := range ents {
		h := e.hdr
		h.Size, h.Format = int64(len(e.data)), tar.FormatPAX
		if err := w.WriteHeader(&h); err != nil {
			t.Fatal(err)
		}
		if _, err := io.WriteString(w, e.data); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	src, img := filepath.Join(dir, "tree.tar"), filepath.Join(dir, "image.erofs")
	if err := os.WriteFile(src, b.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
	args = append(append([]string{"--quiet", "--tar=f"}, args...), img, src)
	if out, err := exec.Command("mkfs.erofs", args...).CombinedOutput(); err != nil {
		t.Fatalf("mkfs.erofs: %v\n%s", err, out)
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
	root, err := Read(r, blob, "image.erofs", nil)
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
// links, and the contents of files, targets of symlinks and numbers of
// devices.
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
			l := fmt.Sprintf("%s %07o %d:%d %d", p, st.Mode, st.Uid, st.Gid, st.Nlink)
			switch st.Mode & unix.S_IFMT {
			case unix.S_IFREG:
				data := contents(t, root, p)
				if len(data) > 10 {
					data = fmt.Sprintf("%d bytes", len(data))
				}
				l += fmt.Sprintf(" %q", data)
			case unix.S_IFLNK:
				l += " -> " + st.Target
			case unix.S_IFCHR, unix.S_IFBLK:
				l += fmt.Sprintf(" %d,%d", unix.Major(st.Rdev), unix.Minor(st.Rdev))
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

// TestRead checks the tree of images of each layout and compression, of
// every type of entry, as Linux mounts them.
func TestRead(t *testing.T) {
	want := []string{
		"big 0100644 100000:0 1 \"360000 bytes\"",
		"dir 0040750 1000:100 2",
		"dir/a 0104755 0:0 2 \"a\\n\"",
		"disk 0060660 0:0 1 259,70000",
		"empty 0100600 0:0 1 \"\"",
		"fifo 0010644 0:0 1",
		"hard 0104755 0:0 2 \"a\\n\"",
		"link 0120777 0:0 1 -> dir/a",
		"null 0020666 0:0 1 1,3",
	}
	for _, args := range [][]string{
		nil,
		{"--chunksize=4096"},
		{"-zlz4hc", "-Eztailpacking"},
		{"-zlzma", "-C65536", "-Efragments,dedupe"},
		{"-zdeflate", "-Elegacy-compress"},
		{"-zzstd"},
	} {
		name := strings.Join(args, " ")
		if name == "" {
			name = "uncompressed"
		}
		t.Run(name, func(t *testing.T) {
			root := read(t, image(t, testEntries(), args...))
			if got := tree(t, root); !slices.Equal(got, want) {
				t.Errorf("got\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
			}
			if got := contents(t, root, "big"); got != strings.Repeat("compressible text\n", 20000) {
				t.Errorf("big holds %d bytes", len(got))
			}
			for rel, mtime := range map[string]time.Time{"": t0, "dir": t0.Add(time.Hour), "link": t0} {
				st, err := root.Stat(rel)
				if err != nil {
					t.Fatal(err)
				}
				if !st.Mtime.Equal(mtime) || st.MtimePrecision != 0 || st.Implied {
					t.Errorf("%q: mtime %v, precision %v, implied %v", rel, st.Mtime, st.MtimePrecision, st.Implied)
				}
			}
		})
	}
}

// TestReadNonUTF8Names checks that names that aren't valid UTF-8 keep
// their bytes, for a directory, a file and a symlink.
func TestReadNonUTF8Names(t *testing.T) {
	needMkfs(t)
	src := t.TempDir()
	const dir = "dir-\xff"
	const file = "file-\xfe"
	const link = "link-\xfd"
	if err := os.Mkdir(filepath.Join(src, dir), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(src, dir, file), []byte("data"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(file, filepath.Join(src, dir, link)); err != nil {
		t.Fatal(err)
	}
	img := filepath.Join(t.TempDir(), "image.erofs")
	if out, err := exec.Command("mkfs.erofs", "--quiet", img, src).CombinedOutput(); err != nil {
		t.Fatalf("mkfs.erofs: %v\n%s", err, out)
	}
	data, err := os.ReadFile(img)
	if err != nil {
		t.Fatal(err)
	}
	root := read(t, data)
	if got := contents(t, root, dir+"/"+file); got != "data" {
		t.Errorf("got %q, want data", got)
	}
	st, err := root.Stat(dir + "/" + link)
	if err != nil {
		t.Fatal(err)
	}
	if st.Target != file {
		t.Errorf("link target %q, want %q", st.Target, file)
	}
}

// TestReadPipe checks an image read from a pipe as from a file, with
// progress.
func TestReadPipe(t *testing.T) {
	data := image(t, testEntries(), "-zlz4")
	path := filepath.Join(t.TempDir(), "image.erofs")
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	for name, src := range map[string]io.Reader{"file": f, "pipe": struct{ io.Reader }{bytes.NewReader(data)}} {
		blob, err := archive.NewBlob(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		var p archive.Progress
		root, err := Read(src, blob, "image.erofs", &p)
		if err != nil {
			t.Fatal(err)
		}
		if got := contents(t, root, "dir/a"); got != "a\n" {
			t.Errorf("%s: dir/a holds %q", name, got)
		}
		read := p.Read() == int64(len(data))
		if name == "file" {
			read = p.Read() > 0 && p.Read() <= int64(len(data))
		}
		// Of the root and the nine entries.
		if !read || p.Entries() != 10 || p.Current() != "image.erofs:null" {
			t.Errorf("%s: read %d of %d, %d entries, current %q", name, p.Read(), len(data), p.Entries(), p.Current())
		}
		_ = root.Close()
	}
}

// TestReadExtraDevice checks that the files of an image whose data is on
// an extra device can't be read, while the rest is shown, and that they
// are read when the device follows the image in the same file, at the
// address its device table gives, as in a flattened image.
func TestReadExtraDevice(t *testing.T) {
	needMkfs(t)
	dir := t.TempDir()
	src := filepath.Join(dir, "tree")
	if err := os.MkdirAll(filepath.Join(src, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(src, "sub", "file"), bytes.Repeat([]byte("data"), 5000), 0o644); err != nil {
		t.Fatal(err)
	}
	img, blob := filepath.Join(dir, "image.erofs"), filepath.Join(dir, "blob")
	// Which mkfs.erofs doesn't create.
	if err := os.WriteFile(blob, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("mkfs.erofs", "--quiet", "--chunksize=4096", "--blobdev="+blob, img, src).CombinedOutput(); err != nil {
		t.Fatalf("mkfs.erofs: %v\n%s", err, out)
	}
	data, err := os.ReadFile(img)
	if err != nil {
		t.Fatal(err)
	}
	root := read(t, data)
	if names, err := root.ReadDir("sub"); err != nil || !slices.Equal(names, []string{"file"}) {
		t.Fatalf("sub: %q, %v", names, err)
	}
	if _, err := root.Open("sub/file", false); err == nil || !strings.Contains(err.Error(), "extra device") {
		t.Errorf("opening sub/file: %v", err)
	}

	// The device's unified address, in blocks, is in its slot of the
	// device table, which the super block gives the place of.
	dev, err := os.ReadFile(blob)
	if err != nil {
		t.Fatal(err)
	}
	le := binary.LittleEndian
	sb := data[1024:]
	if n := le.Uint16(sb[86:]); n != 1 {
		t.Fatalf("%d extra devices", n)
	}
	slot := data[int(le.Uint16(sb[88:]))*128:]
	start := int(le.Uint32(slot[68:])) << sb[12]
	if start == 0 {
		t.Skip("mkfs.erofs gave the device no unified address")
	}
	if start < len(data) {
		t.Fatalf("device at %d in an image of %d bytes", start, len(data))
	}
	flat := append(append(data, make([]byte, start-len(data))...), dev...)
	if got, want := contents(t, read(t, flat), "sub/file"), strings.Repeat("data", 5000); got != want {
		t.Errorf("sub/file of the flattened image: %d bytes, want %d", len(got), len(want))
	}
}

// TestReadStopped checks that reading stops once its source is stopped.
func TestReadStopped(t *testing.T) {
	data := image(t, testEntries(), "-zlz4")
	blob, err := archive.NewBlob(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = blob.Close() }()
	errStop := errors.New("stopped")
	if _, err := Read(&stopped{Reader: bytes.NewReader(data), err: errStop}, blob, "image.erofs", nil); !errors.Is(err, errStop) {
		t.Errorf("got %v", err)
	}
}

// stopped is a source stopped once all is read, as archive.Stopper.
type stopped struct {
	io.Reader
	done bool
	err  error
}

func (s *stopped) Read(b []byte) (int, error) {
	n, err := s.Reader.Read(b)
	if err == io.EOF {
		s.done = true
	}
	return n, err
}

func (s *stopped) Stopped() error {
	if s.done {
		return s.err
	}
	return nil
}

func TestReadErrors(t *testing.T) {
	data := image(t, testEntries(), "-zlz4hc")
	corrupt := bytes.Clone(data)
	// Of the super block, whose checksum fails.
	corrupt[1024+40]++
	for _, tc := range []struct {
		name string
		data []byte
		want string
	}{
		{"empty", nil, "empty, not an EROFS image"},
		{"garbage", bytes.Repeat([]byte("not erofs "), 200), "no EROFS magic number"},
		{"short", data[:1100], "too short for a super block"},
		{"checksum", corrupt, "super block checksum"},
		{"truncated", data[:len(data)/2], "beyond the end"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := tryRead(t, bytes.NewReader(tc.data))
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("got %v, want %q", err, tc.want)
			}
		})
	}
}

func TestDetect(t *testing.T) {
	data := image(t, testEntries(), "-zlz4")
	var zipped bytes.Buffer
	zw := zip.NewWriter(&zipped)
	if _, err := zw.Create("a"); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	small := bytes.Clone(data)
	small[1024+12] = 8
	for _, tc := range []struct {
		name string
		data []byte
		want bool
	}{
		{"image", data, true},
		{"start", data[:1024+16], true},
		{"cut", data[:1024+15], false},
		{"block size", small, false},
		{"zeros", make([]byte, 4096), false},
		{"zip", zipped.Bytes(), false},
	} {
		if got, err := Detect(bytes.NewReader(tc.data)); got != tc.want || err != nil {
			t.Errorf("%s: got %v, %v", tc.name, got, err)
		}
	}
}

func FuzzRead(f *testing.F) {
	f.Add([]byte{})
	if _, err := exec.LookPath("mkfs.erofs"); err == nil {
		ents := testEntries()
		// Without a checksum, which changes to the super block break.
		for _, args := range [][]string{{"-Enosbcrc"}, {"-Enosbcrc", "-zlz4hc", "-Eztailpacking"}, {"-Enosbcrc", "-zlzma", "-Efragments"}} {
			f.Add(mkfsImage(f, ents, args...))
		}
	}
	dir := f.TempDir()
	f.Fuzz(func(t *testing.T, data []byte) {
		Detect(bytes.NewReader(data))
		blob, err := archive.NewBlob(dir)
		if err != nil {
			t.Fatal(err)
		}
		r, err := Read(bytes.NewReader(data), blob, "image.erofs", nil)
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
