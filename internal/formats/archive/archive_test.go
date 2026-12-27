// SPDX-FileCopyrightText: 2026 Philip Eklöf
//
// SPDX-License-Identifier: MIT

package archive

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"pxy.se/go/binate/internal/stat"
)

// newRoot returns an empty root, following symlinks as follow says.
func newRoot(t *testing.T, follow func(string) bool) *Root {
	t.Helper()
	blob, err := NewBlob(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	r := New("a.zip", "zip", blob, follow)
	t.Cleanup(func() { _ = r.Close() })
	return r
}

func putFile(t *testing.T, r *Root, rel, data string) {
	t.Helper()
	e := &Entry{Stat: stat.Stat{Mode: unix.S_IFREG | 0o644, Size: int64(len(data))}}
	if err := r.Store(e, strings.NewReader(data)); err != nil {
		t.Fatal(err)
	}
	r.Put(rel, e)
}

func symlink(r *Root, rel, target string) {
	r.Put(rel, &Entry{Stat: stat.Stat{Mode: unix.S_IFLNK | 0o777, Target: target, Size: int64(len(target))}})
}

func contents(t *testing.T, r *Root, rel string) string {
	t.Helper()
	f, err := r.Open(rel, false)
	if err != nil {
		t.Fatalf("%s: %v", rel, err)
	}
	b, err := io.ReadAll(f)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// TestFollow checks that a member beneath a symlink to a directory goes
// in the directory where the format follows it, as tar's, and else
// replaces the symlink with a directory, as unzip, which makes symlinks
// only once all else is extracted, would leave it.
func TestFollow(t *testing.T) {
	for _, tc := range []struct {
		name   string
		follow func(string) bool
		inDir  bool
	}{
		{"tar", FollowedByTar, true},
		{"never", nil, false},
	} {
		r := newRoot(t, tc.follow)
		putFile(t, r, "d/f", "f")
		symlink(r, "alias", "d")
		putFile(t, r, "alias/g", "g")
		if err := r.Finish(); err != nil {
			t.Fatal(err)
		}
		names, _ := r.ReadDir("d")
		e, err := r.Entry("alias", false)
		if err != nil {
			t.Fatal(err)
		}
		if tc.inDir {
			if !slices.Equal(names, []string{"f", "g"}) || e.Mode&unix.S_IFMT != unix.S_IFLNK {
				t.Errorf("%s: d holds %q, alias %o", tc.name, names, e.Mode)
			}
			continue
		}
		if !slices.Equal(names, []string{"f"}) || e.Mode&unix.S_IFMT != unix.S_IFDIR || contents(t, r, "alias/g") != "g" {
			t.Errorf("%s: d holds %q, alias %o", tc.name, names, e.Mode)
		}
	}
	// A symlink to nothing, which symlink(2) can't make, isn't followed
	// to its own directory.
	r := newRoot(t, FollowedByTar)
	symlink(r, "empty", "")
	putFile(t, r, "empty/f", "f")
	if err := r.Finish(); err != nil {
		t.Fatal(err)
	}
	if e, err := r.Entry("empty", false); err != nil || e.Mode&unix.S_IFMT != unix.S_IFDIR || contents(t, r, "empty/f") != "f" {
		t.Errorf("empty: %o, %v", e.Mode, err)
	}
}

// TestStore checks that files' contents follow one another in the blob,
// and that Finish counts links and lists directories.
func TestStore(t *testing.T) {
	r := newRoot(t, nil)
	putFile(t, r, "a", "first")
	putFile(t, r, "sub/b", "second")
	putFile(t, r, "a", "replaced")
	if err := r.Finish(); err != nil {
		t.Fatal(err)
	}
	for rel, want := range map[string]string{"a": "replaced", "sub/b": "second"} {
		if got := contents(t, r, rel); got != want {
			t.Errorf("%s holds %q, want %q", rel, got, want)
		}
	}
	if names, _ := r.ReadDir(""); !slices.Equal(names, []string{"a", "sub"}) {
		t.Errorf("root holds %q", names)
	}
	if st, _ := r.Stat(""); st.Nlink != 3 {
		t.Errorf("root has %d links", st.Nlink)
	}
	if r.Archive() != "zip" || r.Path("sub/b") != "a.zip:sub/b" {
		t.Errorf("format %q, path %q", r.Archive(), r.Path("sub/b"))
	}
}

// TestCountAt checks that each byte read is counted once, however often,
// and in whatever order, it is read.
func TestCountAt(t *testing.T) {
	var p Progress
	r := p.CountAt(strings.NewReader(strings.Repeat("x", 100)))
	for _, read := range []struct{ off, n, want int64 }{
		{90, 10, 10},
		{0, 10, 20},
		{5, 10, 25},
		{90, 10, 25},
		{30, 10, 35},
		{20, 10, 45},
		{50, 5, 50},
		{0, 100, 100},
		{0, 100, 100},
	} {
		if _, err := r.ReadAt(make([]byte, read.n), read.off); err != nil {
			t.Fatal(err)
		}
		if got := p.Read(); got != read.want {
			t.Errorf("after %d at %d: %d read, want %d", read.n, read.off, got, read.want)
		}
	}
	// What a read fails to read isn't counted.
	if _, err := r.ReadAt(make([]byte, 10), 95); err != io.EOF {
		t.Errorf("past the end: %v", err)
	}
	if got := p.Read(); got != 100 {
		t.Errorf("past the end: %d read", got)
	}
}

// TestKeepDirectories checks that a directory with entries stays where a
// later entry of another type has its name, as tar fails to replace it,
// and an empty one too if KeepDirectories was called, as unzip keeps it,
// and that a hard link not put there counts no link.
func TestKeepDirectories(t *testing.T) {
	for _, keep := range []bool{false, true} {
		r := newRoot(t, FollowedByTar)
		if keep {
			r.KeepDirectories()
		}
		dir := func() *Entry { return &Entry{Stat: stat.Stat{Mode: unix.S_IFDIR | 0o755}} }
		r.Put("full", dir())
		putFile(t, r, "full/f", "x")
		r.Put("empty", dir())
		putFile(t, r, "target", "t")
		file := &Entry{Stat: stat.Stat{Mode: unix.S_IFREG | 0o644}}
		if r.Puts("full", file) || r.Puts("empty", file) == keep || !r.Puts("full", dir()) || !r.Puts("new", file) {
			t.Errorf("keep %v: Puts full %v, empty %v, a directory at full %v, new %v", keep,
				r.Puts("full", file), r.Puts("empty", file), r.Puts("full", dir()), r.Puts("new", file))
		}
		putFile(t, r, "full", "file")
		symlink(r, "full", "elsewhere")
		putFile(t, r, "empty", "file")
		link := &Entry{}
		r.HardLink(link, "target")
		r.Put("full", link)
		if err := r.Finish(); err != nil {
			t.Fatal(err)
		}
		if e, err := r.Entry("full", false); err != nil || e.Mode&unix.S_IFMT != unix.S_IFDIR {
			t.Errorf("keep %v: full: %+v, %v", keep, e, err)
		}
		if got := contents(t, r, "full/f"); got != "x" {
			t.Errorf("keep %v: full/f holds %q", keep, got)
		}
		want := uint32(unix.S_IFREG)
		if keep {
			want = unix.S_IFDIR
		}
		if e, err := r.Entry("empty", false); err != nil || e.Mode&unix.S_IFMT != want {
			t.Errorf("keep %v: empty: %+v, %v", keep, e, err)
		}
		if st, err := r.Stat("target"); err != nil || st.Nlink != 1 {
			t.Errorf("keep %v: target: %+v, %v", keep, st, err)
		}
	}
}

// TestReaderAt checks that an archive in a regular file is read where it
// is, and one in anything else, as a pipe, from its copy at the start of
// the blob, whose space Finish frees, the files stored after it.
func TestReaderAt(t *testing.T) {
	data := strings.Repeat("x", 3*zeroBlock)
	path := filepath.Join(t.TempDir(), "a.zip")
	if err := os.WriteFile(path, []byte(data), 0o644); err != nil {
		t.Fatal(err)
	}
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	for _, tc := range []struct {
		name   string
		src    io.Reader
		copied bool
	}{
		{"file", f, false},
		{"sized", strings.NewReader(data), false},
		{"pipe", struct{ io.Reader }{strings.NewReader(data)}, true},
	} {
		r := newRoot(t, nil)
		var p Progress
		ra, size, err := r.ReaderAt(tc.src, &p)
		if err != nil {
			t.Fatal(err)
		}
		b := make([]byte, size)
		if _, err := ra.ReadAt(b, 0); err != nil || string(b) != data {
			t.Fatalf("%s: read %d bytes, %v", tc.name, len(b), err)
		}
		if _, ok := ra.(*io.SectionReader); ok != tc.copied || p.Read() != size {
			t.Errorf("%s: copied %t, %d read", tc.name, ok, p.Read())
		}
		putFile(t, r, "f", "after")
		if err := r.Finish(); err != nil {
			t.Fatal(err)
		}
		if got := contents(t, r, "f"); got != "after" {
			t.Errorf("%s: f holds %q", tc.name, got)
		}
		start := make([]byte, 1)
		if _, err := r.blob.ReadAt(start, 0); tc.copied && err == nil && start[0] != 0 && canPunch(t, r.blob.Name()) {
			t.Errorf("%s: the copy's space isn't freed", tc.name)
		}
	}
}

// TestReaderAtSparse checks that an archive copied, as a pipe, leaves
// its blocks of zeros as holes in the blob, at its end too, and reads
// them as zeros.
func TestReaderAtSparse(t *testing.T) {
	data := strings.Repeat("\x00", 8*zeroBlock) + "x" + strings.Repeat("\x00", 8*zeroBlock)
	r := newRoot(t, nil)
	ra, size, err := r.ReaderAt(struct{ io.Reader }{strings.NewReader(data)}, nil)
	if err != nil {
		t.Fatal(err)
	}
	b := make([]byte, size)
	if _, err := ra.ReadAt(b, 0); err != nil || string(b) != data {
		t.Fatalf("read %d bytes, %v", size, err)
	}
	var st unix.Stat_t
	if err := unix.Fstat(int(r.blob.Fd()), &st); err != nil {
		t.Fatal(err)
	}
	if st.Size != size || st.Blocks*512 > 2*zeroBlock && canSparse(t, r.blob.Name()) {
		t.Errorf("blob of %d bytes, %d allocated", st.Size, st.Blocks*512)
	}
}

// TestRefer checks that entries referring to the archive read their
// contents from it: from a file in place, through a descriptor of its
// own once the file given is closed, seeing changes to it, from a source
// reading a file, as a section, through a descriptor of the file once it
// is closed, from a file of another archive, from what a source read until
// stopped reads, once it is stopped, and from the copy of a pipe in the
// blob, which Finish then keeps, but for the space decompressed to after
// it.
func TestRefer(t *testing.T) {
	const data = "0123456789"
	path := filepath.Join(t.TempDir(), "disk.img")
	if err := os.WriteFile(path, []byte(data), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name string
		src  func() io.Reader
	}{
		{"file", func() io.Reader {
			f, err := os.Open(path)
			if err != nil {
				t.Fatal(err)
			}
			return f
		}},
		{"sized", func() io.Reader { return strings.NewReader(data) }},
		{"filed", func() io.Reader {
			f, err := os.Open(path)
			if err != nil {
				t.Fatal(err)
			}
			return &filed{SectionReader: io.NewSectionReader(f, 0, int64(len(data))), f: f}
		}},
		{"stopped", func() io.Reader {
			return &stopping{SectionReader: io.NewSectionReader(strings.NewReader(data), 0, int64(len(data)))}
		}},
		{"pipe", func() io.Reader { return struct{ io.Reader }{strings.NewReader(data)} }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newRoot(t, nil)
			src := tc.src()
			if _, _, err := r.ReaderAt(src, nil); err != nil {
				t.Fatal(err)
			}
			if _, err := io.WriteString(r.Scratch(), "scratch"); err != nil {
				t.Fatal(err)
			}
			e := &Entry{Stat: stat.Stat{Mode: unix.S_IFREG | 0o644, Size: 4}}
			if err := r.Refer(e, 3); err != nil {
				t.Fatal(err)
			}
			r.Put("p1", e)
			// Of parts, as a file of a file system in clusters.
			parts := &Entry{Stat: stat.Stat{Mode: unix.S_IFREG | 0o644, Size: 6}}
			if err := r.ReferExtents(parts, []Extent{{1, 2}, {6, 3}, {0, 1}}); err != nil {
				t.Fatal(err)
			}
			r.Put("parts", parts)
			// Of zeros too, and alone.
			holes := &Entry{Stat: stat.Stat{Mode: unix.S_IFREG | 0o644, Size: 6}}
			if err := r.ReferExtents(holes, []Extent{{1, 2}, {Hole, 3}, {0, 1}}); err != nil {
				t.Fatal(err)
			}
			r.Put("holes", holes)
			zeros := &Entry{Stat: stat.Stat{Mode: unix.S_IFREG | 0o644, Size: 4}}
			if err := r.ReferExtents(zeros, []Extent{{Hole, 4}}); err != nil {
				t.Fatal(err)
			}
			r.Put("zeros", zeros)
			// Of extents found as it is read, of the archive from its
			// start, once it is stopped or closed too.
			later := &Entry{Stat: stat.Stat{Mode: unix.S_IFREG | 0o644, Size: 6}}
			err := r.ReferLater(later, func(src io.ReaderAt) ([]Extent, error) {
				b := make([]byte, len(data))
				if n, err := src.ReadAt(b, 0); n != len(data) || err != nil && err != io.EOF {
					return nil, fmt.Errorf("the archive reads %q, %v", b[:n], err)
				}
				return []Extent{{1, 2}, {6, 3}, {0, 1}}, nil
			})
			if err != nil {
				t.Fatal(err)
			}
			r.Put("later", later)
			putFile(t, r, "stored", "after")
			for _, bad := range [][2]int64{{-1, 1}, {7, 4}, {0, 11}} {
				if err := r.Refer(&Entry{Stat: stat.Stat{Size: bad[1]}}, bad[0]); err == nil {
					t.Errorf("%d bytes at %d referred to", bad[1], bad[0])
				}
			}
			for _, bad := range [][]Extent{{{0, 2}, {7, 4}}, {{0, 2}, {2, 2}}, {{0, 2}, {-2, 4}}, {{0, 2}, {Hole, -1}, {0, 5}}} {
				if err := r.ReferExtents(&Entry{Stat: stat.Stat{Size: 6}}, bad); err == nil {
					t.Errorf("%v referred to", bad)
				}
			}
			if err := r.Finish(); err != nil {
				t.Fatal(err)
			}
			switch f := src.(type) {
			case *os.File:
				_ = f.Close()
			case *filed:
				_ = f.f.Close()
			case *stopping:
				// As reading another archive with it is canceled.
				f.stopped = true
			}
			if got := contents(t, r, "p1"); got != "3456" {
				t.Errorf("p1 holds %q", got)
			}
			if got := contents(t, r, "parts"); got != "126780" {
				t.Errorf("parts holds %q", got)
			}
			if got := contents(t, r, "holes"); got != "12\x00\x00\x000" {
				t.Errorf("holes holds %q", got)
			}
			if got := contents(t, r, "zeros"); got != "\x00\x00\x00\x00" {
				t.Errorf("zeros holds %q", got)
			}
			if got := contents(t, r, "later"); got != "126780" {
				t.Errorf("later holds %q", got)
			}
			// Read at each offset, across the parts.
			f, err := r.Open("parts", false)
			if err != nil {
				t.Fatal(err)
			}
			for off := range 7 {
				b := make([]byte, 3)
				n, err := f.(io.ReaderAt).ReadAt(b, int64(off))
				if want := "126780"[off:min(off+3, 6)]; string(b[:n]) != want || (n < 3) != (err == io.EOF) {
					t.Errorf("at %d: %q, %v, want %q", off, b[:n], err, want)
				}
			}
			// Of the file read in place, and of none of a copy.
			info, err := f.Stat()
			if err != nil {
				t.Fatal(err)
			}
			if _, ok := info.Sys().(*syscall.Stat_t); ok != (tc.name == "file" || tc.name == "filed") {
				t.Errorf("parts gives a status: %t", ok)
			}
			_ = f.Close()
			if got := contents(t, r, "stored"); got != "after" {
				t.Errorf("stored holds %q", got)
			}
			if tc.name == "pipe" && canPunch(t, r.blob.Name()) {
				b := make([]byte, 1)
				if _, err := r.blob.ReadAt(b, r.base+int64(len(data))); err != nil || b[0] != 0 {
					t.Errorf("the space decompressed to isn't freed: %q, %v", b, err)
				}
			}
			if tc.name == "file" || tc.name == "filed" {
				if err := os.WriteFile(path, []byte("abcdefghij"), 0o644); err != nil {
					t.Fatal(err)
				}
				if got := contents(t, r, "p1"); got != "defg" {
					t.Errorf("p1 holds %q once changed", got)
				}
				if got := contents(t, r, "parts"); got != "bcghia" {
					t.Errorf("parts holds %q once changed", got)
				}
				if got := contents(t, r, "later"); got != "bcghia" {
					t.Errorf("later holds %q once changed", got)
				}
				if err := os.WriteFile(path, []byte(data), 0o644); err != nil {
					t.Fatal(err)
				}
			}
		})
	}
}

// TestReferLater checks the extents of files referred to fit while they
// take no more memory than they should, and no file has been referred to
// later, and then files referred to later
// have their extents found as they are read, kept of the files read last
// within as much again, but of the file read last always, and that an
// error finding or checking them is one of reading.
func TestReferLater(t *testing.T) {
	defer func(budget int64) { extentsBudget = budget }(extentsBudget)
	extentsBudget = 5 * extentCost
	r := newRoot(t, nil)
	if _, _, err := r.ReaderAt(strings.NewReader("0123456789"), nil); err != nil {
		t.Fatal(err)
	}
	for i := range 2 {
		if !r.ExtentsFit(5-2*i) || r.ExtentsFit(6-2*i) {
			t.Fatalf("%d extents don't fit after %d files", 5-2*i, i)
		}
		e := &Entry{Stat: stat.Stat{Mode: unix.S_IFREG | 0o644, Size: 3}}
		if err := r.ReferExtents(e, []Extent{{0, 1}, {5, 2}}); err != nil {
			t.Fatal(err)
		}
		r.Put(fmt.Sprint("now", i), e)
	}
	if !r.ExtentsFit(1) || r.ExtentsFit(2) {
		t.Fatal("not one extent fits after two files of two extents")
	}
	found := map[string]int{}
	later := func(name string, extents []Extent, err error) {
		size := int64(3)
		if extents != nil {
			size = 0
			for _, x := range extents {
				size += x.Size
			}
		}
		e := &Entry{Stat: stat.Stat{Mode: unix.S_IFREG | 0o644, Size: size}}
		refer := func(io.ReaderAt) ([]Extent, error) {
			found[name]++
			return extents, err
		}
		if err := r.ReferLater(e, refer); err != nil {
			t.Fatal(err)
		}
		r.Put(name, e)
	}
	later("a", []Extent{{1, 1}, {7, 1}, {8, 1}}, nil)
	if r.ExtentsFit(1) {
		t.Fatal("an extent fits after a file referred to later")
	}
	later("b", []Extent{{2, 1}, {8, 1}, {9, 1}}, nil)
	later("large", []Extent{{0, 1}, {2, 1}, {4, 1}, {6, 1}, {8, 1}}, nil)
	later("broken", nil, errors.New("broken"))
	later("beyond", []Extent{{9, 3}}, nil)
	if err := r.Finish(); err != nil {
		t.Fatal(err)
	}
	if len(found) != 0 {
		t.Errorf("extents found before reading: %v", found)
	}
	// Of three extents each, of which as much again as the budget keeps
	// one file's, and of more than it, kept alone.
	for i, c := range []struct {
		name, want string
		found      int
	}{{"a", "178", 1}, {"a", "178", 1}, {"b", "289", 1}, {"a", "178", 2}, {"large", "02468", 1}, {"large", "02468", 1}, {"a", "178", 3}} {
		if got := contents(t, r, c.name); got != c.want || found[c.name] != c.found {
			t.Errorf("%d: %s holds %q, found %d times, want %q, %d", i, c.name, got, found[c.name], c.want, c.found)
		}
	}
	for _, name := range []string{"broken", "beyond"} {
		f, err := r.Open(name, false)
		if err != nil {
			t.Fatal(err)
		}
		if b, err := io.ReadAll(f); err == nil {
			t.Errorf("%s read as %q", name, b)
		}
		_ = f.Close()
	}
}

// TestReferFails checks that a file read in place in parts fails where
// reading the source does, even with all it asked for.
func TestReferFails(t *testing.T) {
	src := &failing{Reader: strings.NewReader("0123456789")}
	r := newRoot(t, nil)
	if _, _, err := r.ReaderAt(src, nil); err != nil {
		t.Fatal(err)
	}
	parts := &Entry{Stat: stat.Stat{Mode: unix.S_IFREG | 0o644, Size: 4}}
	if err := r.ReferExtents(parts, []Extent{{1, 2}, {6, 2}}); err != nil {
		t.Fatal(err)
	}
	r.Put("parts", parts)
	if err := r.Finish(); err != nil {
		t.Fatal(err)
	}
	src.err = errors.New("broken")
	f, err := r.Open("parts", false)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	b := make([]byte, 4)
	if n, err := f.(io.ReaderAt).ReadAt(b, 0); n != 2 || !errors.Is(err, src.err) {
		t.Errorf("read %d bytes, %v", n, err)
	}
}

// failing is a sized source whose reads return all asked for, but with
// err once set.
type failing struct {
	*strings.Reader
	err error
}

func (f *failing) ReadAt(b []byte, off int64) (int, error) {
	n, err := f.Reader.ReadAt(b, off)
	if f.err != nil {
		return n, f.err
	}
	return n, err
}

// TestBacked checks that a file of an entry read in place from a file on
// disk gives that file's status as its Sys, as it is now, through an
// archive read from it in place too, and that a file stored in the blob
// gives none.
func TestBacked(t *testing.T) {
	path := filepath.Join(t.TempDir(), "disk.img")
	if err := os.WriteFile(path, []byte("0123456789"), 0o644); err != nil {
		t.Fatal(err)
	}
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	r := newRoot(t, nil)
	if _, _, err := r.ReaderAt(f, nil); err != nil {
		t.Fatal(err)
	}
	e := &Entry{Stat: stat.Stat{Mode: unix.S_IFREG | 0o644, Size: 8}}
	if err := r.Refer(e, 2); err != nil {
		t.Fatal(err)
	}
	r.Put("p1", e)
	putFile(t, r, "stored", "x")
	if err := r.Finish(); err != nil {
		t.Fatal(err)
	}
	ctime := func(root *Root, rel string) (syscall.Timespec, bool) {
		t.Helper()
		f, err := root.Open(rel, false)
		if err != nil {
			t.Fatal(err)
		}
		info, err := f.Stat()
		if err != nil {
			t.Fatal(err)
		}
		st, ok := info.Sys().(*syscall.Stat_t)
		if !ok {
			return syscall.Timespec{}, false
		}
		return st.Ctim, true
	}
	if _, ok := ctime(r, "stored"); ok {
		t.Error("a stored file gives a status")
	}
	before, ok := ctime(r, "p1")
	if !ok {
		t.Fatal("p1 gives no status")
	}

	// An archive in p1, read in place too.
	p1, err := r.Open("p1", false)
	if err != nil {
		t.Fatal(err)
	}
	inner := newRoot(t, nil)
	if _, _, err := inner.ReaderAt(p1, nil); err != nil {
		t.Fatal(err)
	}
	ie := &Entry{Stat: stat.Stat{Mode: unix.S_IFREG | 0o644, Size: 2}}
	if err := inner.Refer(ie, 1); err != nil {
		t.Fatal(err)
	}
	inner.Put("q1", ie)
	parts := &Entry{Stat: stat.Stat{Mode: unix.S_IFREG | 0o644, Size: 3}}
	if err := inner.ReferExtents(parts, []Extent{{1, 1}, {4, 2}}); err != nil {
		t.Fatal(err)
	}
	inner.Put("q2", parts)
	if err := inner.Finish(); err != nil {
		t.Fatal(err)
	}
	for _, rel := range []string{"q1", "q2"} {
		if got, ok := ctime(inner, rel); !ok || got != before {
			t.Errorf("nested %s: %v, %t, want %v", rel, got, ok, before)
		}
	}

	// Past the clock's tick, for the change time to differ.
	time.Sleep(20 * time.Millisecond)
	if err := os.WriteFile(path, []byte("abcdefghij"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		root *Root
		rel  string
	}{{r, "p1"}, {inner, "q1"}} {
		if after, ok := ctime(c.root, c.rel); !ok || after == before {
			t.Errorf("%s once changed: %v, %t", c.rel, after, ok)
		}
	}
}

// stopping reads its section until stopped, which Unstopped reads
// whatever (see Unstopped).
type stopping struct {
	*io.SectionReader
	stopped bool
}

func (s *stopping) ReadAt(b []byte, off int64) (int, error) {
	if s.stopped {
		return 0, errors.New("canceled")
	}
	return s.SectionReader.ReadAt(b, off)
}

func (s *stopping) Unstopped() io.ReaderAt { return s.SectionReader }

// filed is a section of f, from its start, which it says it reads (see
// Filed).
type filed struct {
	*io.SectionReader
	f *os.File
}

func (f *filed) File() *os.File { return f.f }

// TestShared checks that a root read into a blob after another stores
// its files after the other's, copying an archive and decompressing parts
// there too, and frees that space without touching the other's files, and that the blob
// truncated to where it started leaves the other's intact.
func TestShared(t *testing.T) {
	first := newRoot(t, nil)
	putFile(t, first, "f", "first")
	if err := first.Finish(); err != nil {
		t.Fatal(err)
	}
	base := first.off
	r := New("b.zip", "zip", first.blob, nil)
	if r.base != base || r.off != base {
		t.Fatalf("starts at %d, writing at %d, after %d", r.base, r.off, base)
	}
	data := strings.Repeat("archive ", 64<<10)
	ra, size, err := r.ReaderAt(struct{ io.Reader }{strings.NewReader(data)}, nil)
	if err != nil {
		t.Fatal(err)
	}
	b := make([]byte, size)
	if _, err := ra.ReadAt(b, 0); err != nil || string(b) != data {
		t.Fatalf("read %d bytes, %v", len(b), err)
	}
	if _, err := io.WriteString(r.Scratch(), "part"); err != nil {
		t.Fatal(err)
	}
	putFile(t, r, "f", "second")
	if err := r.Finish(); err != nil {
		t.Fatal(err)
	}
	if r.copied != size+int64(len("part")) {
		t.Errorf("%d bytes copied and decompressed", r.copied)
	}
	if got := contents(t, first, "f"); got != "first" {
		t.Errorf("the first root's f holds %q", got)
	}
	if got := contents(t, r, "f"); got != "second" {
		t.Errorf("the second root's f holds %q", got)
	}
	start := make([]byte, 1)
	if _, err := r.blob.ReadAt(start, base); err == nil && start[0] != 0 && canPunch(t, r.blob.Name()) {
		t.Error("the copy's space isn't freed")
	}
	if err := r.blob.Truncate(base); err != nil {
		t.Fatal(err)
	}
	if got := contents(t, first, "f"); got != "first" {
		t.Errorf("truncated, the first root's f holds %q", got)
	}
}

// TestReload checks that a root whose entries refer to a file in place,
// or made one read in place with none, is read again once the file has
// changed, from the descriptor it holds, and
// a directory of it as a root of its own, opposite git too, is that of the
// root read again, but that one unchanged, copied from a pipe, or that
// can't be read again isn't, and that an error reading it again is
// returned.
func TestReload(t *testing.T) {
	path := filepath.Join(t.TempDir(), "disk.img")
	write := func(data string, mtime time.Time) {
		if err := os.WriteFile(path, []byte(data), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(path, mtime, mtime); err != nil {
			t.Fatal(err)
		}
	}
	// Of a file d/p of 2 bytes where its first byte says.
	blob, err := NewBlob(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = blob.Close() })
	read := func(src io.Reader) (*Root, error) {
		r := New("disk.img", "disk", blob, nil)
		ra, _, err := r.ReaderAt(src, nil)
		if err != nil {
			return nil, err
		}
		b := make([]byte, 1)
		if _, err := ra.ReadAt(b, 0); err != nil {
			return nil, err
		}
		switch b[0] {
		case 'x':
			return nil, errors.New("broken")
		case '-':
			// None, as a disk image with no partitions.
			if err := r.InPlace(); err != nil {
				return nil, err
			}
			return r, r.Finish()
		}
		e := &Entry{Stat: stat.Stat{Mode: unix.S_IFREG | 0o644, Size: 2}}
		if err := r.Refer(e, int64(b[0]-'0')); err != nil {
			return nil, err
		}
		r.Put("d/p", e)
		return r, r.Finish()
	}
	open := func() *Root {
		f, err := os.Open(path)
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		r, err := read(f)
		if err != nil {
			t.Fatal(err)
		}
		r.Rereadable(read)
		return r
	}
	reload := func(r *Root) *Root {
		t.Helper()
		next, err := r.Reload()
		if err != nil {
			t.Fatal(err)
		}
		return next.(*Root)
	}

	write("3--ab-cd", time.Unix(1e9, 0))
	r := open()
	if reload(r) != r {
		t.Error("unchanged, read again")
	}
	sub, err := r.Sub("d")
	if err != nil {
		t.Fatal(err)
	}
	sub.(*Root).SetGitModes()
	write("6--ab-cd", time.Unix(2e9, 0))
	next := reload(r)
	if next == r || next.own != r.own || contents(t, next, "d/p") != "cd" {
		t.Errorf("changed, read again as %q", contents(t, next, "d/p"))
	}
	if reload(next) != next {
		t.Error("read again twice")
	}
	if got := reload(sub.(*Root)); got.Path("") != sub.(*Root).Path("") || !got.gitModes || contents(t, got, "p") != "cd" {
		t.Errorf("directory read again as %q, git modes %v", got.Path(""), got.gitModes)
	}

	write("x--ab-cd", time.Unix(3e9, 0))
	if _, err := next.Reload(); err == nil || err.Error() != "broken" {
		t.Errorf("read again broken, %v", err)
	}

	write("---ab-cd", time.Unix(4e9, 0))
	empty := open()
	if reload(empty) != empty {
		t.Error("empty, unchanged, read again")
	}
	write("6--ab-cd", time.Unix(5e9, 0))
	if got := reload(empty); got == empty || contents(t, got, "d/p") != "cd" {
		t.Error("empty, changed, not read again")
	}

	write("3--ab-cd", time.Unix(6e9, 0))
	piped, err := read(struct{ io.Reader }{strings.NewReader("3--ab-cd")})
	if err != nil {
		t.Fatal(err)
	}
	piped.Rereadable(read)
	unset := open()
	unset.reread = nil
	write("6--ab-cd", time.Unix(7e9, 0))
	for name, r := range map[string]*Root{"piped": piped, "not rereadable": unset} {
		if reload(r) != r {
			t.Errorf("%s, read again", name)
		}
	}
}

// TestReferShared checks that roots referring to the same file, as each
// version of an image opened again once changed, share one descriptor of
// it, which stays open until the last is closed, and those of another
// file have their own.
func TestReferShared(t *testing.T) {
	dir := t.TempDir()
	refer := func(name string) *Root {
		f, err := os.Open(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		r := newRoot(t, nil)
		if _, _, err := r.ReaderAt(f, nil); err != nil {
			t.Fatal(err)
		}
		e := &Entry{Stat: stat.Stat{Mode: unix.S_IFREG | 0o644, Size: 4}}
		if err := r.Refer(e, 3); err != nil {
			t.Fatal(err)
		}
		r.Put("p1", e)
		if err := r.Finish(); err != nil {
			t.Fatal(err)
		}
		return r
	}
	for _, name := range []string{"a.img", "b.img"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("0123456789"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	first, again, other := refer("a.img"), refer("a.img"), refer("b.img")
	if first.own != again.own || first.own == other.own {
		t.Fatal("not one descriptor of each file")
	}
	own := first.own
	if err := first.Close(); err != nil {
		t.Fatal(err)
	}
	if got := contents(t, again, "p1"); got != "3456" {
		t.Errorf("once another is closed, read %q", got)
	}
	if err := again.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := own.Stat(); err == nil {
		t.Error("open once all are closed")
	}
}

// TestAbandon checks that a root abandoned, as by a format failing to
// read it, lets go of its archive's descriptor.
func TestAbandon(t *testing.T) {
	p := filepath.Join(t.TempDir(), "a.img")
	if err := os.WriteFile(p, []byte("0123456789"), 0o644); err != nil {
		t.Fatal(err)
	}
	f, err := os.Open(p)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	r := newRoot(t, nil)
	if _, _, err := r.ReaderAt(f, nil); err != nil {
		t.Fatal(err)
	}
	if err := r.Refer(&Entry{Stat: stat.Stat{Mode: unix.S_IFREG | 0o644, Size: 4}}, 3); err != nil {
		t.Fatal(err)
	}
	own := r.own
	if own == nil {
		t.Fatal("no descriptor held")
	}
	r.Abandon()
	if _, err := own.Stat(); err == nil {
		t.Error("open once abandoned")
	}
}

// TestSub checks that a directory of a root as a root of its own has the
// entries below it, with their paths in the archive, and that only a
// directory is one.
func TestSub(t *testing.T) {
	r := newRoot(t, nil)
	putFile(t, r, "dir/f", "f")
	putFile(t, r, "dir/sub/g", "g")
	putFile(t, r, "top", "top")
	if err := r.Finish(); err != nil {
		t.Fatal(err)
	}
	s, err := r.Sub("dir")
	if err != nil {
		t.Fatal(err)
	}
	if got := s.Path(""); got != "a.zip:dir" {
		t.Errorf("Path(\"\") = %q", got)
	}
	if got := s.Path("sub/g"); got != "a.zip:dir/sub/g" {
		t.Errorf("Path(\"sub/g\") = %q", got)
	}
	names, err := s.ReadDir("")
	slices.Sort(names)
	if err != nil || !slices.Equal(names, []string{"f", "sub"}) {
		t.Errorf("ReadDir(\"\") = %q, %v", names, err)
	}
	if got := contents(t, s.(*Root), "f"); got != "f" {
		t.Errorf("f holds %q", got)
	}
	sub, err := s.(*Root).Sub("sub")
	if err != nil {
		t.Fatal(err)
	}
	if e, err := sub.Entry("g", false); err != nil || e.Size != 1 {
		t.Errorf("Entry(\"g\") = %+v, %v", e, err)
	}
	if _, err := s.Entry("top", false); !errors.Is(err, unix.ENOENT) {
		t.Errorf("Entry(\"top\") = %v, want ENOENT", err)
	}
	if _, err := r.Sub("top"); !errors.Is(err, unix.ENOTDIR) {
		t.Errorf("Sub(\"top\") = %v, want ENOTDIR", err)
	}
	if _, err := r.Sub("none"); !errors.Is(err, unix.ENOENT) {
		t.Errorf("Sub(\"none\") = %v, want ENOENT", err)
	}
}

// TestPutDeep checks that putting an entry in a deep directory that is
// there doesn't walk the directories of its path, where no symlink is
// followed. A small archive can have many paths of thousands of them.
func TestPutDeep(t *testing.T) {
	r := newRoot(t, nil)
	dir := strings.Repeat("a/", 2000)
	putFile(t, r, dir+"f", "f")
	e := &Entry{Stat: stat.Stat{Mode: unix.S_IFREG | 0o644}}
	if n := testing.AllocsPerRun(10, func() { r.Put(dir+"g", e) }); n > 100 {
		t.Errorf("%v allocations to put a file 2000 directories deep", n)
	}
	if got := contents(t, r, dir+"f"); got != "f" {
		t.Errorf("the file put before holds %q", got)
	}
}

// TestScratch checks that scratch space follows the archive copied, and
// the scratch space before, and is read as written, and that files stored
// follow it, while Finish frees it.
func TestScratch(t *testing.T) {
	r := newRoot(t, nil)
	if _, _, err := r.ReaderAt(struct{ io.Reader }{strings.NewReader("archive")}, nil); err != nil {
		t.Fatal(err)
	}
	first := r.Scratch()
	if _, err := io.WriteString(first, "first part"); err != nil {
		t.Fatal(err)
	}
	second := r.Scratch()
	if _, err := io.WriteString(second, "second"); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		s    *Scratch
		want string
	}{{first, "first part"}, {second, "second"}} {
		b, err := io.ReadAll(io.NewSectionReader(tc.s, 0, 100))
		if err != nil || string(b) != tc.want {
			t.Errorf("got %q, %v, want %q", b, err, tc.want)
		}
		if n, err := tc.s.ReadAt(make([]byte, 1), int64(len(tc.want))); n != 0 || err != io.EOF {
			t.Errorf("beyond %q: got %d, %v", tc.want, n, err)
		}
	}
	putFile(t, r, "f", "after")
	if err := r.Finish(); err != nil {
		t.Fatal(err)
	}
	if got := contents(t, r, "f"); got != "after" {
		t.Errorf("f holds %q", got)
	}
	if r.copied != int64(len("archivefirst partsecond")) {
		t.Errorf("%d bytes copied and decompressed", r.copied)
	}
	start := make([]byte, 1)
	if _, err := r.blob.ReadAt(start, r.copied-1); err == nil && start[0] != 0 && canPunch(t, r.blob.Name()) {
		t.Error("the space decompressed to isn't freed")
	}
}

// TestProgressTotal checks that the total follows the size of a file, up
// and down, is kept once the file is closed, and is never less than what
// was read.
func TestProgressTotal(t *testing.T) {
	f, err := os.CreateTemp(t.TempDir(), "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close() })
	var p Progress
	check := func(when string, want int64) {
		t.Helper()
		if got := p.Total(f, 10); got != want {
			t.Errorf("%s: total %d, want %d", when, got, want)
		}
	}
	resize := func(size int64) {
		t.Helper()
		if err := f.Truncate(size); err != nil {
			t.Fatal(err)
		}
	}
	resize(50)
	check("grown", 50)
	resize(30)
	check("shrunk", 30)
	_ = f.Close()
	check("closed", 30)
	if _, err := io.Copy(io.Discard, p.Count(strings.NewReader(strings.Repeat("x", 40)))); err != nil {
		t.Fatal(err)
	}
	check("read beyond that", 40)
	p = Progress{}
	check("closed before its size was seen", 10)
}

// stoppable is a source that is stopped once err is set.
type stoppable struct {
	io.Reader
	err error
}

func (s *stoppable) Stopped() error { return s.err }

// TestScratchStopped checks that decompressing to scratch space ends once
// the source is stopped, as little that is read of it can decompress to a
// lot.
func TestScratchStopped(t *testing.T) {
	r := newRoot(t, nil)
	src := &stoppable{Reader: strings.NewReader("archive")}
	if _, _, err := r.ReaderAt(src, nil); err != nil {
		t.Fatal(err)
	}
	s := r.Scratch()
	if _, err := io.WriteString(s, "before"); err != nil {
		t.Fatal(err)
	}
	src.err = errors.New("stopped")
	if n, err := io.WriteString(s, "after"); n != 0 || !errors.Is(err, src.err) {
		t.Errorf("stopped: wrote %d bytes, %v", n, err)
	}
	if b, err := io.ReadAll(io.NewSectionReader(s, 0, 100)); err != nil || string(b) != "before" {
		t.Errorf("holds %q, %v", b, err)
	}
}

// TestScratchOrder checks that space written out of order, over another's,
// fails rather than overwriting it.
func TestScratchOrder(t *testing.T) {
	r := newRoot(t, nil)
	first, second := r.Scratch(), r.Scratch()
	if _, err := io.WriteString(first, "first"); err != nil {
		t.Fatal(err)
	}
	if _, err := io.WriteString(second, "second"); !errors.Is(err, errOrder) {
		t.Errorf("of two at once: got %v", err)
	}
	if _, err := io.WriteString(first, " more"); err != nil {
		t.Errorf("the first again: %v", err)
	}
	putFile(t, r, "f", "stored")
	if _, err := io.WriteString(r.Scratch(), "after"); !errors.Is(err, errOrder) {
		t.Errorf("after a file was stored: got %v", err)
	}
	if _, _, err := r.ReaderAt(strings.NewReader("archive"), nil); !errors.Is(err, errOrder) {
		t.Errorf("the archive after a file was stored: got %v", err)
	}
	if got := contents(t, r, "f"); got != "stored" {
		t.Errorf("f holds %q", got)
	}
}

// canSparse reports whether the file system of dir leaves holes where a
// file is written past its end, or extended by its size, as the copy of
// an archive leaves its blocks of zeros.
func canSparse(t *testing.T, dir string) bool {
	t.Helper()
	f, err := os.CreateTemp(dir, "sparse")
	if err != nil {
		t.Fatal(err)
	}
	defer os.Remove(f.Name())
	defer f.Close()
	if _, err := f.WriteAt([]byte("x"), 1<<20); err != nil {
		t.Fatal(err)
	}
	if err := f.Truncate(2 << 20); err != nil {
		t.Fatal(err)
	}
	var st unix.Stat_t
	if err := unix.Fstat(int(f.Fd()), &st); err != nil {
		t.Fatal(err)
	}
	return st.Blocks*512 < 1<<20
}

// canPunch reports whether the file system of dir can punch holes, as
// Finish frees the space of an archive copied where it can.
func canPunch(t *testing.T, dir string) bool {
	t.Helper()
	f, err := os.CreateTemp(dir, "punch")
	if err != nil {
		t.Fatal(err)
	}
	defer os.Remove(f.Name())
	defer f.Close()
	if _, err := f.Write([]byte("x")); err != nil {
		t.Fatal(err)
	}
	return unix.Fallocate(int(f.Fd()), unix.FALLOC_FL_PUNCH_HOLE|unix.FALLOC_FL_KEEP_SIZE, 0, 1) == nil
}

// TestLink checks that an entry linked to another, however the format
// finds it, shares its contents and counts its links, and that a link
// to an entry that can't be read can't be either.
func TestLink(t *testing.T) {
	r := newRoot(t, nil)
	putFile(t, r, "a", "shared")
	a, _ := r.resolve("a")
	b := new(Entry)
	Link(b, a)
	r.Put("b", b)
	bad := &Entry{Stat: stat.Stat{Mode: unix.S_IFREG | 0o644}, Err: io.ErrUnexpectedEOF}
	r.Put("bad", bad)
	c := new(Entry)
	Link(c, bad)
	r.Put("c", c)
	// Nor can one to a directory, and one to an entry replaced since
	// counts only its own name.
	putFile(t, r, "dir/f", "f")
	dir, _ := r.resolve("dir")
	d := new(Entry)
	Link(d, dir)
	r.Put("d", d)
	putFile(t, r, "old", "old")
	old, _ := r.resolve("old")
	putFile(t, r, "old", "new")
	n := new(Entry)
	Link(n, old)
	r.Put("n", n)
	if err := r.Finish(); err != nil {
		t.Fatal(err)
	}
	for _, rel := range []string{"a", "b"} {
		if st, _ := r.Stat(rel); st.Nlink != 2 || contents(t, r, rel) != "shared" {
			t.Errorf("%s has %d links", rel, st.Nlink)
		}
	}
	for _, rel := range []string{"c", "d"} {
		if _, err := r.Open(rel, false); err == nil {
			t.Errorf("%s opened", rel)
		}
	}
	for rel, want := range map[string]string{"n": "old", "old": "new"} {
		if st, _ := r.Stat(rel); st.Nlink != 1 || contents(t, r, rel) != want {
			t.Errorf("%s has %d links", rel, st.Nlink)
		}
	}
}

// TestListErr checks that a directory whose listing ends early is read as
// one, and lists the entries it has with the error.
func TestListErr(t *testing.T) {
	r := newRoot(t, nil)
	r.Put("d", &Entry{Stat: stat.Stat{Mode: unix.S_IFDIR | 0o755}, ListErr: io.ErrUnexpectedEOF})
	putFile(t, r, "d/f", "f")
	if err := r.Finish(); err != nil {
		t.Fatal(err)
	}
	if st, err := r.Stat("d"); err != nil || st.Mode != unix.S_IFDIR|0o755 {
		t.Errorf("stat: %v, %v", st, err)
	}
	names, err := r.ReadDir("d")
	var pathErr *fs.PathError
	if !slices.Equal(names, []string{"f"}) || !errors.As(err, &pathErr) || pathErr.Op != "readdir" || pathErr.Err != io.ErrUnexpectedEOF {
		t.Errorf("ReadDir: %q, %v", names, err)
	}
	if got := contents(t, r, "d/f"); got != "f" {
		t.Errorf("d/f: %q", got)
	}
}

// TestOpenMode checks that an opened file has the mode Stat gives, with
// setuid, setgid and sticky, and the one git records opposite git.
func TestOpenMode(t *testing.T) {
	for _, git := range []bool{false, true} {
		r := newRoot(t, nil)
		if git {
			r.SetGitModes()
		}
		e := &Entry{Stat: stat.Stat{Mode: unix.S_IFREG | unix.S_ISUID | unix.S_ISVTX | 0o750, Size: 1}}
		if err := r.Store(e, strings.NewReader("x")); err != nil {
			t.Fatal(err)
		}
		r.Put("f", e)
		if err := r.Finish(); err != nil {
			t.Fatal(err)
		}
		f, err := r.Open("f", false)
		if err != nil {
			t.Fatal(err)
		}
		info, _ := f.Stat()
		st, _ := r.Stat("f")
		want := fs.FileMode(st.Mode&0o777) | fs.ModeSetuid | fs.ModeSticky
		if git {
			want = 0o755
		}
		if info.Mode() != want {
			t.Errorf("git modes %t: %v, want %v", git, info.Mode(), want)
		}
	}
}

// TestMark checks that an entry marked as left out is shown with why
// unless an entry is there, and that any entry put later takes its place,
// as does a directory for one in it.
func TestMark(t *testing.T) {
	r := newRoot(t, nil)
	putFile(t, r, "kept", "kept")
	for _, rel := range []string{"kept", "file", "dir", "shown"} {
		r.Mark(rel, &Entry{Stat: stat.Stat{Mode: unix.S_IFDIR | 0o700}, Err: io.ErrUnexpectedEOF})
	}
	// Nor in place of a file in its way, and in place of a directory not
	// there, until one is.
	r.Mark("kept/in", &Entry{Stat: stat.Stat{Mode: unix.S_IFREG | 0o644}, Err: io.ErrUnexpectedEOF})
	r.Mark("new/in", &Entry{Stat: stat.Stat{Mode: unix.S_IFREG | 0o644}, Err: io.ErrUnexpectedEOF})
	r.Mark("later/in", &Entry{Stat: stat.Stat{Mode: unix.S_IFREG | 0o644}, Err: io.ErrUnexpectedEOF})
	putFile(t, r, "later/f", "later")
	// A directory holding only marks isn't kept for them, nor counts a
	// link from a directory marked in it.
	r.Put("empty", &Entry{Stat: stat.Stat{Mode: unix.S_IFDIR | 0o755}})
	r.Mark("empty/f", &Entry{Stat: stat.Stat{Mode: unix.S_IFREG | 0o644}, Err: io.ErrUnexpectedEOF})
	putFile(t, r, "empty", "now a file")
	// One with an entry in place of a mark in it stays.
	r.Put("mixed", &Entry{Stat: stat.Stat{Mode: unix.S_IFDIR | 0o755}})
	r.Mark("mixed/f", &Entry{Stat: stat.Stat{Mode: unix.S_IFREG | 0o644}, Err: io.ErrUnexpectedEOF})
	putFile(t, r, "mixed/f", "f")
	putFile(t, r, "mixed", "not put")
	r.Put("parent", &Entry{Stat: stat.Stat{Mode: unix.S_IFDIR | 0o755}})
	r.Mark("parent/gone/f", &Entry{Stat: stat.Stat{Mode: unix.S_IFREG | 0o644}, Err: io.ErrUnexpectedEOF})
	if !r.Puts("file", &Entry{Stat: stat.Stat{Mode: unix.S_IFREG | 0o644}}) {
		t.Error("a file isn't put over a mark")
	}
	putFile(t, r, "file", "file")
	putFile(t, r, "dir/f", "f")
	if err := r.Finish(); err != nil {
		t.Fatal(err)
	}
	if st, _ := r.Stat("parent"); st.Nlink != 2 {
		t.Errorf("parent has %d links", st.Nlink)
	}
	for rel, want := range map[string]string{"kept": "kept", "file": "file", "dir/f": "f", "later/f": "later", "empty": "now a file", "mixed/f": "f"} {
		if got := contents(t, r, rel); got != want {
			t.Errorf("%s holds %q", rel, got)
		}
	}
	for _, rel := range []string{"shown", "new"} {
		if _, err := r.Entry(rel, false); !errors.Is(err, io.ErrUnexpectedEOF) {
			t.Errorf("%s: %v", rel, err)
		}
	}
	if names, _ := r.ReadDir("later"); !slices.Equal(names, []string{"f"}) {
		t.Errorf("later holds %q", names)
	}
}
