// SPDX-FileCopyrightText: 2026 Philip Eklöf
//
// SPDX-License-Identifier: MIT

package main

import (
	stdzip "archive/zip"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"pxy.se/go/binate/internal/disktest"
	"pxy.se/go/binate/internal/formats/archive"
	"pxy.se/go/binate/internal/source"
	"pxy.se/go/binate/internal/stat"
	"pxy.se/go/compress/xz"
	"pxy.se/go/git"
)

// stopAtFile is a zip archive in memory, opened in the tree as a file of
// another archive is, that calls stop once a read starts at at, as where
// a file's local header or contents are.
type stopAtFile struct {
	*bytes.Reader
	at   int64
	stop func()
}

func (f *stopAtFile) ReadAt(b []byte, off int64) (int, error) {
	if off == f.at {
		f.stop()
	}
	return f.Reader.ReadAt(b, off)
}

func (f *stopAtFile) Stat() (fs.FileInfo, error) { return nil, errors.New("no stat") }
func (f *stopAtFile) Close() error               { return nil }

// stopAtEnd is a zip archive read as a pipe, as one of a git revision
// is, that calls stop once it has been read to its end.
type stopAtEnd struct {
	r    io.Reader
	stop func()
}

func (f *stopAtEnd) Read(b []byte) (int, error) {
	n, err := f.r.Read(b)
	if err == io.EOF {
		f.stop()
	}
	return n, err
}

func (f *stopAtEnd) Stat() (fs.FileInfo, error) { return nil, errors.New("no stat") }
func (f *stopAtEnd) Close() error               { return nil }

// TestOpenArchiveStopped checks that a zip archive opened in the tree,
// stopped while its second file is read, fails, though the zip reader
// keeps that file as damaged, and that the temporary file is truncated
// back to what it held before.
func TestOpenArchiveStopped(t *testing.T) {
	zip, second := testZip(t)
	blob, err := archive.NewBlob(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = blob.Close() })
	if _, err := blob.WriteString("before"); err != nil {
		t.Fatal(err)
	}
	c := &child{blobs: [2]*os.File{blob}}
	stop := make(chan struct{})
	var once sync.Once
	f := &stopAtFile{Reader: bytes.NewReader(zip), at: second, stop: func() { once.Do(func() { close(stop) }) }}
	root, err := c.openArchive(0, f, "a.zip", new(archive.Progress), stop)
	if !errors.Is(err, errStopped) || root != nil {
		t.Errorf("stopped: root returned %t, error %v", root != nil, err)
	}
	info, err := blob.Stat()
	if err != nil {
		t.Fatal(err)
	}
	if info.Size() != int64(len("before")) {
		t.Errorf("stopped: temporary file of %d bytes, want %d", info.Size(), len("before"))
	}
}

// TestOpenArchiveNullSide checks that /dev/null has a temporary file for
// archives opened in its place, as a commit's trees put a revision there,
// and that a side without one fails to open one.
func TestOpenArchiveNullSide(t *testing.T) {
	t.Setenv("TMPDIR", t.TempDir())
	c := &child{in: inputs{left: input{kind: inputNull, path: "/dev/null"}, right: input{kind: inputNull, path: "/dev/null"}}}
	if err := c.openArchives(); err != nil {
		t.Fatal(err)
	}
	for i, blob := range c.blobs {
		if blob == nil {
			t.Errorf("side %d: no temporary file", i)
			continue
		}
		_ = blob.Close()
	}
	zip, _ := testZip(t)
	c = &child{}
	root, err := c.openArchive(1, &stopAtFile{Reader: bytes.NewReader(zip), at: -1, stop: func() {}}, "a.zip", nil, make(chan struct{}))
	if err == nil || root != nil {
		t.Errorf("without a temporary file: root returned %t, error %v", root != nil, err)
	}
}

// TestOpenEntryStopped checks that a zip archive opened in the tree,
// stopped while its first file is read, fails without going on to the
// second.
func TestOpenEntryStopped(t *testing.T) {
	zip, _ := testZip(t)
	zr, err := stdzip.NewReader(bytes.NewReader(zip), int64(len(zip)))
	if err != nil {
		t.Fatal(err)
	}
	first, err := zr.File[0].DataOffset()
	if err != nil {
		t.Fatal(err)
	}
	blob, err := archive.NewBlob(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = blob.Close() })
	c := &child{blobs: [2]*os.File{blob}}
	stop := make(chan struct{})
	var once sync.Once
	f := &stopAtFile{Reader: bytes.NewReader(zip), at: first, stop: func() { once.Do(func() { close(stop) }) }}
	var p archive.Progress
	root, err := c.openArchive(0, f, "a.zip", &p, stop)
	if !errors.Is(err, errStopped) || root != nil {
		t.Errorf("stopped: root returned %t, error %v", root != nil, err)
	}
	if n := p.Entries(); n != 1 {
		t.Errorf("stopped: %d entries read, want 1", n)
	}
}

// TestOpenStreamStopped checks that a zip archive read as a pipe, stopped
// once it is copied to the temporary file, fails without its entries read
// from the copy.
func TestOpenStreamStopped(t *testing.T) {
	zip, _ := testZip(t)
	blob, err := archive.NewBlob(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = blob.Close() })
	c := &child{blobs: [2]*os.File{blob}}
	stop := make(chan struct{})
	var once sync.Once
	f := &stopAtEnd{r: bytes.NewReader(zip), stop: func() { once.Do(func() { close(stop) }) }}
	var p archive.Progress
	root, err := c.openArchive(0, f, "a.zip", &p, stop)
	if !errors.Is(err, errStopped) || root != nil {
		t.Errorf("stopped: root returned %t, error %v", root != nil, err)
	}
	if n := p.Entries(); n != 0 {
		t.Errorf("stopped: %d entries read, want none", n)
	}
}

// TestReadArchiveStopped checks that the archive of a side stops being read
// as the other side fails, from a file and from a pipe, also where all that
// is left to read of it is in the temporary file, which closing its file
// doesn't stop.
func TestReadArchiveStopped(t *testing.T) {
	dir := writeFiles(t, map[string]string{"a": "first", "b": "second"})
	for format, data := range map[string][]byte{"cpio": gzipped(t, cpioOf(t, dir)), "zip": zipOf(t, dir, nil)} {
		path := filepath.Join(t.TempDir(), "archive")
		if err := os.WriteFile(path, data, 0o644); err != nil {
			t.Fatal(err)
		}
		for _, pipe := range []bool{false, true} {
			for _, stopped := range []bool{false, true} {
				f, err := os.Open(path)
				if err != nil {
					t.Fatal(err)
				}
				size := int64(len(data))
				if pipe {
					_ = f.Close()
					var w *os.File
					if f, w, err = os.Pipe(); err != nil {
						t.Fatal(err)
					}
					// It fits the pipe's buffer.
					if _, err := w.Write(data); err != nil {
						t.Fatal(err)
					}
					_ = w.Close()
					size = -1
				}
				blob, err := archive.NewBlob(t.TempDir())
				if err != nil {
					t.Fatal(err)
				}
				c := &child{archives: [2]*os.File{f}, blobs: [2]*os.File{blob}, sizes: [2]int64{size}, stops: [2]chan struct{}{make(chan struct{})}}
				if stopped {
					close(c.stops[0])
				}
				_, err = c.readArchive(0, input{path: path, kind: inputArchive, format: format, at: -1})
				if stopped != errors.Is(err, errStopped) || !stopped && err != nil {
					t.Errorf("%s, pipe %t, stopped %t: %v", format, pipe, stopped, err)
				}
				_ = blob.Close()
			}
		}
	}
}

// TestReadArchiveGrown checks that a file that grew since it was opened, as
// while the other side was read, is read to its end.
func TestReadArchiveGrown(t *testing.T) {
	dir := writeFiles(t, map[string]string{"a": "first", "b": "second", "c": "third"})
	tarData := tarOf(t, dir, nil)
	// Cut after an entry, a tar archive reads without an error.
	for format, tc := range map[string]struct {
		data []byte
		size int
	}{"tar": {tarData, bytes.Index(tarData, []byte("second")) + 512}, "zip": {zipOf(t, dir, nil), 100}} {
		path := filepath.Join(t.TempDir(), "archive")
		if err := os.WriteFile(path, tc.data, 0o644); err != nil {
			t.Fatal(err)
		}
		f, err := os.Open(path)
		if err != nil {
			t.Fatal(err)
		}
		blob, err := archive.NewBlob(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = blob.Close() })
		c := &child{archives: [2]*os.File{f}, blobs: [2]*os.File{blob}, sizes: [2]int64{int64(tc.size)}, stops: [2]chan struct{}{make(chan struct{})}}
		if _, err := c.readArchive(0, input{path: path, kind: inputArchive, format: format, at: -1}); err != nil {
			t.Errorf("%s: %v", format, err)
			continue
		}
		if _, err := c.read[0].Entry("c", false); err != nil {
			t.Errorf("%s: c: %v", format, err)
		}
	}
}

// logHook calls itself for all that is logged.
type logHook func()

func (h logHook) Enabled(context.Context, slog.Level) bool  { return true }
func (h logHook) Handle(context.Context, slog.Record) error { h(); return nil }
func (h logHook) WithAttrs([]slog.Attr) slog.Handler        { return h }
func (h logHook) WithGroup(string) slog.Handler             { return h }

// TestOpenArchiveGrown checks that a tar archive opened in the tree that
// grows as it is read is read to its end.
func TestOpenArchiveGrown(t *testing.T) {
	data := tarOf(t, writeFiles(t, map[string]string{"a": "first", "b": "second", "c": "third"}), nil)
	// Cut after an entry, it reads without an error.
	cut := bytes.Index(data, []byte("second")) + 512
	path := writeFile(t, filepath.Join(t.TempDir(), "a.tar"), data[:cut])
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close() })
	blob, err := archive.NewBlob(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = blob.Close() })
	// It logs that it reads the archive once it has its size.
	grow := logHook(func() { writeFile(t, path, data) })
	c := &child{blobs: [2]*os.File{blob}, log: slog.New(grow)}
	root, err := c.openArchive(0, f, "a.tar", nil, make(chan struct{}))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := root.Entry("c", false); err != nil {
		t.Errorf("c: %v", err)
	}
}

// TestStopFileGrows checks that a file that grows while it is read from
// start to end is read to its new end.
func TestStopFileGrows(t *testing.T) {
	f, err := os.CreateTemp(t.TempDir(), "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close() })
	src := stopReaderAt(f, 0, nil)
	if _, err := f.WriteAt([]byte("added"), 0); err != nil {
		t.Fatal(err)
	}
	if b, err := io.ReadAll(src); err != nil || string(b) != "added" {
		t.Errorf("read %q, %v", b, err)
	}
}

// testZip returns a zip archive of two stored files, a and b, of 64 KiB
// each, and where the second's local header is.
func testZip(t *testing.T) ([]byte, int64) {
	t.Helper()
	var buf bytes.Buffer
	w := stdzip.NewWriter(&buf)
	var second int64
	for i, name := range []string{"a", "b"} {
		if err := w.Flush(); err != nil {
			t.Fatal(err)
		}
		if i == 1 {
			second = int64(buf.Len())
		}
		f, err := w.CreateHeader(&stdzip.FileHeader{Name: name, Method: stdzip.Store})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := f.Write([]byte(strings.Repeat(name, 1<<16))); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes(), second
}

// TestOpenArchiveKeptAfterStop checks that a disk image opened in another
// archive, read whole, has its partitions read once reading is canceled
// after, as of the other side, as its root is kept to open again.
func TestOpenArchiveKeptAfterStop(t *testing.T) {
	blob, err := archive.NewBlob(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = blob.Close() })
	outer := archive.New("a.zip", "zip", blob, nil)
	image := disktest.MBR("first\n")
	e := &archive.Entry{Stat: stat.Stat{Mode: 0o100644, Size: int64(len(image))}}
	if err := outer.Store(e, bytes.NewReader(image)); err != nil {
		t.Fatal(err)
	}
	outer.Put("disk.img", e)
	if err := outer.Finish(); err != nil {
		t.Fatal(err)
	}
	f, err := outer.Open("disk.img", false)
	if err != nil {
		t.Fatal(err)
	}
	c := &child{blobs: [2]*os.File{blob}}
	stop := make(chan struct{})
	root, err := c.openArchive(0, f, "a.zip:disk.img", new(archive.Progress), stop)
	if err != nil {
		t.Fatal(err)
	}
	close(stop)
	p1, err := root.Open("p1", false)
	if err != nil {
		t.Fatal(err)
	}
	data, err := io.ReadAll(p1)
	if err != nil || !strings.HasPrefix(string(data), "first\n") {
		t.Errorf("p1 holds %q, %v", data, err)
	}
}

// TestIsArchive checks that an archive is recognized by its first bytes,
// whether the file can be read at any offset or only as a stream. It also
// checks that a file is not taken for an archive when it isn't one or is
// empty, without an error, and that the error is given when the file can't
// be read, when an xz stream needs a dictionary over the limit, or when the
// check is stopped.
func TestIsArchive(t *testing.T) {
	zip, _ := testZip(t)
	dir := t.TempDir()
	open := func(name string, data []byte) *os.File {
		t.Helper()
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, data, 0o644); err != nil {
			t.Fatal(err)
		}
		f, err := os.Open(path)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = f.Close() })
		return f
	}
	stopped := make(chan struct{})
	close(stopped)
	closed := open("closed", zip)
	_ = closed.Close()
	// xz writes a dictionary of 8 MiB, over a limit of 1 MiB.
	newXZ := func(w io.Writer) (io.WriteCloser, error) { return xz.NewWriter(w) }
	xzTar := compressed(t, tarOf(t, writeFiles(t, map[string]string{"f": "x"}), nil), newXZ)
	archive.SetDictLimit(1 << 20)
	t.Cleanup(func() { archive.SetDictLimit(archive.DefaultDictLimit) })
	for _, tc := range []struct {
		name          string
		f             source.File
		stop          chan struct{}
		want, wantErr bool
	}{
		{"zip", open("a", zip), nil, true, false},
		{"zip stream", &stopAtEnd{r: bytes.NewReader(zip), stop: func() {}}, nil, true, false},
		{"text", open("text", []byte("not an archive\n")), nil, false, false},
		{"empty", open("empty", nil), nil, false, false},
		{"unreadable", closed, nil, false, true},
		{"over the dictionary limit", open("tar.xz", xzTar), nil, false, true},
		{"stopped", open("b", zip), stopped, false, true},
	} {
		got, err := isArchive(tc.f, tc.stop)
		if got != tc.want || (err != nil) != tc.wantErr {
			t.Errorf("%s: archive %v, %v, want %v, error %v", tc.name, got, err, tc.want, tc.wantErr)
		}
	}
	if _, err := isArchive(open("c.tar.xz", xzTar), nil); !errors.As(err, new(*archive.DictLimitError)) {
		t.Errorf("over the dictionary limit: %v", err)
	}
}

// TestOutsideTop checks that an error of a path outside the repository's
// top says binate's rule in place of the library's words where they end
// it, and after it otherwise, still wrapping the library's error. Other
// errors are kept as they are.
func TestOutsideTop(t *testing.T) {
	const why = "binate reads nothing outside the repository's top"
	other := errors.New("other")
	for _, tc := range []struct {
		err  error
		want string
	}{
		{fmt.Errorf("/a is outside /top: %w", git.ErrOutside), "/a is outside /top: " + why},
		{fmt.Errorf("%w, at /a", git.ErrOutside), git.ErrOutside.Error() + ", at /a (" + why + ")"},
		{other, "other"},
	} {
		err := outsideTop(tc.err)
		if err.Error() != tc.want {
			t.Errorf("%q: got %q, want %q", tc.err, err, tc.want)
		}
		if !errors.Is(err, tc.err) {
			t.Errorf("%q: the error isn't wrapped", tc.err)
		}
	}
}
