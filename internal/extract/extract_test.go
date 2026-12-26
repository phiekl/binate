// SPDX-FileCopyrightText: 2026 Philip Eklöf
//
// SPDX-License-Identifier: MIT

package extract

import (
	"context"
	"errors"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"pxy.se/go/binate/internal/source"
)

func TestMain(m *testing.M) {
	// The modes of the files that the tests make depend on the umask.
	unix.Umask(0o022)
	os.Exit(m.Run())
}

func TestClean(t *testing.T) {
	for _, tc := range []struct {
		name, want, err string
	}{
		{"left/app", "left/app", ""},
		{"left//app/", "left/app", ""},
		{"a/../b", "b", ""},
		{"", "", "no name"},
		{"/etc/passwd", "", "absolute"},
		{"..", "", "not in the extract directory"},
		{"a/../../b", "", "not in the extract directory"},
		{".", "", "not in the extract directory"},
	} {
		got, err := Clean(tc.name)
		if got != tc.want || (err == nil) != (tc.err == "") || err != nil && !strings.Contains(err.Error(), tc.err) {
			t.Errorf("Clean(%q) = %q, %v, want %q, %q", tc.name, got, err, tc.want, tc.err)
		}
	}
}

// newDir returns a Dir of a new directory, of umask 022.
func newDir(t *testing.T) (*Dir, string) {
	t.Helper()
	path := t.TempDir()
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close() })
	return NewDir(f, path, 0o022), path
}

// TestExtract checks that a directory is extracted with its files,
// directories and symlinks, their modes without setuid, as the umask
// allows, and times, leaving out a FIFO, and replacing what was there.
func TestExtract(t *testing.T) {
	src := t.TempDir()
	mtime := time.Date(2020, 1, 2, 3, 4, 5, 6, time.UTC)
	for _, p := range []string{"app/sub"} {
		if err := os.MkdirAll(filepath.Join(src, p), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for p, data := range map[string]string{"app/run": "#!\n", "app/sub/f": "f\n"} {
		if err := os.WriteFile(filepath.Join(src, p), []byte(data), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Chmod(filepath.Join(src, "app/run"), 0o4777); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("../run", filepath.Join(src, "app/sub/link")); err != nil {
		t.Fatal(err)
	}
	if err := unix.Mkfifo(filepath.Join(src, "app/fifo"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(filepath.Join(src, "app/sub"), 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(filepath.Join(src, "app/sub"), 0o755) })
	for _, p := range []string{"app/run", "app/sub", "app"} {
		if err := os.Chtimes(filepath.Join(src, p), mtime, mtime); err != nil {
			t.Fatal(err)
		}
	}
	if err := unix.Lutimes(filepath.Join(src, "app/sub/link"), []unix.Timeval{unix.NsecToTimeval(mtime.UnixNano()), unix.NsecToTimeval(mtime.UnixNano())}); err != nil {
		t.Fatal(err)
	}

	d, dst := newDir(t)
	t.Cleanup(func() {
		_ = filepath.WalkDir(dst, func(p string, _ os.DirEntry, _ error) error { return os.Chmod(p, 0o755) })
	})
	if err := os.MkdirAll(filepath.Join(dst, "left/app/old"), 0o755); err != nil {
		t.Fatal(err)
	}
	res, err := d.Extract(context.Background(), source.Disk(src), "app", "left/app", &Progress{})
	if err != nil {
		t.Fatal(err)
	}
	if res.Entries != 5 || len(res.Skipped) != 1 || res.Skipped[0] != "app/fifo" {
		t.Errorf("result %+v, want 5 entries and app/fifo left out", res)
	}
	if _, err := os.Lstat(filepath.Join(dst, "left/app/old")); !os.IsNotExist(err) {
		t.Errorf("what was there is kept: %v", err)
	}
	for p, want := range map[string]os.FileMode{
		"left/app/run": 0o755, "left/app/sub": os.ModeDir | 0o555, "left/app": os.ModeDir | 0o755,
	} {
		info, err := os.Lstat(filepath.Join(dst, p))
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode() != want || !info.ModTime().Equal(mtime) {
			t.Errorf("%s: mode %v, mtime %v, want %v, %v", p, info.Mode(), info.ModTime(), want, mtime)
		}
	}
	if b, err := os.ReadFile(filepath.Join(dst, "left/app/sub/f")); err != nil || string(b) != "f\n" {
		t.Errorf("left/app/sub/f: %q, %v", b, err)
	}
	info, err := os.Lstat(filepath.Join(dst, "left/app/sub/link"))
	if err != nil {
		t.Fatal(err)
	}
	srcInfo, err := os.Lstat(filepath.Join(src, "app/sub/link"))
	if err != nil {
		t.Fatal(err)
	}
	if target, _ := os.Readlink(filepath.Join(dst, "left/app/sub/link")); target != "../run" || !info.ModTime().Equal(srcInfo.ModTime()) {
		t.Errorf("link: %q, mtime %v", target, info.ModTime())
	}
}

// TestExtractReplaceReadOnly checks that what was extracted of
// directories without write or search permission is replaced when
// extracted again, and kept when that is canceled, which removes what it
// wrote.
func TestExtractReplaceReadOnly(t *testing.T) {
	src := t.TempDir()
	for _, p := range []string{"app/ro", "app/none"} {
		if err := os.MkdirAll(filepath.Join(src, p), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(src, "app/ro/f"), []byte("f\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for p, mode := range map[string]os.FileMode{"app/ro": 0o555, "app/none": 0o000} {
		if err := os.Chmod(filepath.Join(src, p), mode); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(filepath.Join(src, p), 0o755) })
	}
	d, dst := newDir(t)
	t.Cleanup(func() {
		_ = filepath.WalkDir(dst, func(p string, _ os.DirEntry, _ error) error { return os.Chmod(p, 0o755) })
	})
	for i := range 2 {
		if _, err := d.Extract(context.Background(), source.Disk(src), "app", "left/app", &Progress{}); err != nil {
			t.Fatalf("extraction %d: %v", i+1, err)
		}
	}
	if b, err := os.ReadFile(filepath.Join(dst, "left/app/ro/f")); err != nil || string(b) != "f\n" {
		t.Errorf("left/app/ro/f: %q, %v", b, err)
	}

	// Canceled as the last file is read, what it wrote is removed, and it
	// says so, and what was extracted before is kept.
	ctx, cancel := context.WithCancel(context.Background())
	root := cancelingDisk{source.Disk(src), cancel}
	if _, err := d.Extract(ctx, root, "app", "left/app", &Progress{}); err != context.Canceled {
		t.Errorf("canceled: %v", err)
	}
	if entries, err := os.ReadDir(filepath.Join(dst, "left")); err != nil || len(entries) != 1 || entries[0].Name() != "app" {
		t.Errorf("canceled: left holds %v, %v, want app alone", entries, err)
	}
	if b, err := os.ReadFile(filepath.Join(dst, "left/app/ro/f")); err != nil || string(b) != "f\n" {
		t.Errorf("canceled: left/app/ro/f: %q, %v", b, err)
	}
}

// TestExtractKeepsOnFailure checks that what a name held is kept when
// what replaces it can't be read, or fails to be written, and replaced
// whole otherwise, a file by a directory too, leaving no temporary name.
func TestExtractKeepsOnFailure(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root reads everything")
	}
	src := t.TempDir()
	for name, data := range map[string]string{"f": "new", "dir/g": "g", "secret": "s"} {
		if err := os.MkdirAll(filepath.Dir(filepath.Join(src, name)), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(src, name), []byte(data), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Chmod(filepath.Join(src, "secret"), 0); err != nil {
		t.Fatal(err)
	}
	d, dst := newDir(t)
	if err := os.WriteFile(filepath.Join(dst, "out"), []byte("old"), 0o644); err != nil {
		t.Fatal(err)
	}
	res, err := d.Extract(context.Background(), source.Disk(src), "secret", "out", &Progress{})
	if err != nil || res.Entries != 0 || len(res.Failed) != 1 {
		t.Errorf("unreadable: %+v, %v", res, err)
	}
	if _, err := d.Extract(context.Background(), twiceDisk{source.Disk(src)}, "dir", "out", &Progress{}); err == nil {
		t.Error("writing a name twice didn't fail")
	}
	if b, err := os.ReadFile(filepath.Join(dst, "out")); err != nil || string(b) != "old" {
		t.Errorf("out: %q, %v, want old kept", b, err)
	}
	for _, rel := range []string{"f", "dir", "f"} {
		if _, err := d.Extract(context.Background(), source.Disk(src), rel, "out", &Progress{}); err != nil {
			t.Fatalf("%s: %v", rel, err)
		}
	}
	if b, err := os.ReadFile(filepath.Join(dst, "out")); err != nil || string(b) != "new" {
		t.Errorf("out: %q, %v, want new", b, err)
	}
	if entries, err := os.ReadDir(dst); err != nil || len(entries) != 1 {
		t.Errorf("left %v, %v, want out alone", entries, err)
	}
}

// TestExtractDiskModes checks that an entry on disk keeps its file's
// permissions, not the mode its side compares, as a work tree's are git's.
func TestExtractDiskModes(t *testing.T) {
	src := t.TempDir()
	if err := os.MkdirAll(filepath.Join(src, "dir"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(src, "dir/f"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	d, dst := newDir(t)
	if _, err := d.Extract(context.Background(), gitModes{source.Disk(src)}, "dir", "dir", &Progress{}); err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]os.FileMode{"dir": 0o700, "dir/f": 0o600} {
		if info, err := os.Lstat(filepath.Join(dst, name)); err != nil || info.Mode().Perm() != want {
			t.Errorf("%s: %v, %v, want %v", name, info.Mode(), err, want)
		}
	}
}

// gitModes is a directory whose entries have the modes git records, as a
// work tree's.
type gitModes struct{ source.Disk }

func (g gitModes) Entry(rel string, follow bool) (source.Entry, error) {
	e, err := g.Disk.Entry(rel, follow)
	if e.Mode&unix.S_IFMT == unix.S_IFDIR {
		e.Mode = unix.S_IFDIR | 0o755
	} else {
		e.Mode = e.Mode&unix.S_IFMT | 0o644
	}
	return e, err
}

// cancelingDisk is a side on disk that cancels as a file it opened is
// closed.
type cancelingDisk struct {
	source.Disk
	cancel context.CancelFunc
}

type cancelingFile struct {
	source.File
	cancel context.CancelFunc
}

func (f cancelingFile) Close() error {
	f.cancel()
	return f.File.Close()
}

func (d cancelingDisk) Open(rel string, follow bool) (source.File, error) {
	f, err := d.Disk.Open(rel, follow)
	if err != nil {
		return nil, err
	}
	return cancelingFile{f, d.cancel}, nil
}

// twiceDisk is a side on disk that lists each name of a directory twice,
// which writing the second time fails at.
type twiceDisk struct{ source.Disk }

func (d twiceDisk) ReadDir(rel string) ([]string, error) {
	names, err := d.Disk.ReadDir(rel)
	return append(names, names...), err
}

// cutDisk is a side on disk whose directories list their first name
// alone, with an error, as of damage after it.
type cutDisk struct{ source.Disk }

func (d cutDisk) ReadDir(rel string) ([]string, error) {
	names, err := d.Disk.ReadDir(rel)
	if err != nil || len(names) < 2 {
		return names, err
	}
	slices.Sort(names)
	return names[:1], &os.PathError{Op: "readdir", Path: d.Path(rel), Err: unix.EUCLEAN}
}

// TestExtractListedPart checks that a directory whose listing fails after
// some of its names is written with those, in place of a copy written
// before, whose entries it keeps, and counted by them.
func TestExtractListedPart(t *testing.T) {
	src := t.TempDir()
	if err := os.Mkdir(filepath.Join(src, "app"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"a", "b"} {
		if err := os.WriteFile(filepath.Join(src, "app", name), []byte(name+name), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	d, dst := newDir(t)
	if _, err := d.Extract(context.Background(), source.Disk(src), "app", "left/app", &Progress{}); err != nil {
		t.Fatal(err)
	}
	cut := cutDisk{source.Disk(src)}
	if n, err := d.Size(context.Background(), cut, "app"); err != nil || n != 2 {
		t.Errorf("Size = %d, %v, want 2, of a", n, err)
	}
	res, err := d.Extract(context.Background(), cut, "app", "left/app", &Progress{})
	if err != nil {
		t.Fatal(err)
	}
	if res.Entries != 2 || len(res.Failed) != 1 || !errors.Is(res.Failed[0], unix.EUCLEAN) {
		t.Errorf("result %+v, want 2 entries and the listing failed", res)
	}
	if b, err := os.ReadFile(filepath.Join(dst, "left/app/a")); err != nil || string(b) != "aa" {
		t.Errorf("left/app/a: %q, %v", b, err)
	}
	if _, err := os.Lstat(filepath.Join(dst, "left/app/b")); !os.IsNotExist(err) {
		t.Errorf("b, not listed, is there: %v", err)
	}
}

// TestExtractWriteFails checks that failing to write removes what was
// written, and names the entry it failed at once.
func TestExtractWriteFails(t *testing.T) {
	src := t.TempDir()
	if err := os.MkdirAll(filepath.Join(src, "app/sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(src, "app/sub/f"), []byte("f"), 0o644); err != nil {
		t.Fatal(err)
	}
	d, dst := newDir(t)
	// Named once, by the entry's path.
	_, err := d.Extract(context.Background(), twiceDisk{source.Disk(src)}, "app", "left/app", &Progress{})
	if want := filepath.Join(dst, "left/app/sub/f") + ": file exists"; err == nil || err.Error() != want {
		t.Errorf("writing a name twice: %v, want %s", err, want)
	}
	// Nor left, made on its way.
	if _, err := os.Lstat(filepath.Join(dst, "left")); !os.IsNotExist(err) {
		t.Errorf("left is there: %v", err)
	}
}

// TestExtractStoppedBefore checks that extracting stopped before it
// starts leaves what the name holds, and makes nothing, and that Remove
// removes what was extracted with the directories made on its way, but
// not those that were there.
func TestExtractStoppedBefore(t *testing.T) {
	src := t.TempDir()
	if err := os.WriteFile(filepath.Join(src, "f"), []byte("new"), 0o644); err != nil {
		t.Fatal(err)
	}
	d, dst := newDir(t)
	if err := os.MkdirAll(filepath.Join(dst, "kept"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dst, "kept/f"), []byte("old"), 0o644); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	for _, name := range []string{"kept/f", "a/b/f"} {
		if _, err := d.Extract(ctx, source.Disk(src), "f", name, &Progress{}); !errors.Is(err, context.Canceled) {
			t.Errorf("%s: %v, want %v", name, err, context.Canceled)
		}
	}
	if b, err := os.ReadFile(filepath.Join(dst, "kept/f")); err != nil || string(b) != "old" {
		t.Errorf("kept/f: %q, %v, want old", b, err)
	}
	if _, err := os.Lstat(filepath.Join(dst, "a")); !os.IsNotExist(err) {
		t.Errorf("a made: %v", err)
	}

	for _, name := range []string{"kept/g", "a/b/f"} {
		res, err := d.Extract(context.Background(), source.Disk(src), "f", name, &Progress{})
		if err != nil {
			t.Fatal(err)
		}
		if err := d.Remove(name, res); err != nil {
			t.Fatal(err)
		}
	}
	entries, err := os.ReadDir(dst)
	if err != nil || len(entries) != 1 || entries[0].Name() != "kept" {
		t.Errorf("left %v, %v, want only kept", entries, err)
	}
	if _, err := os.Lstat(filepath.Join(dst, "kept/f")); err != nil {
		t.Errorf("kept/f: %v", err)
	}
}

// TestExtractThroughSymlink checks that a name through a symlink in the
// directory, as one extracted, is refused, and nothing written where it
// leads.
func TestExtractThroughSymlink(t *testing.T) {
	src := t.TempDir()
	if err := os.WriteFile(filepath.Join(src, "f"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	d, dst := newDir(t)
	outside := t.TempDir()
	if err := os.Symlink(outside, filepath.Join(dst, "link")); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Exists("link/f"); err == nil || !strings.Contains(err.Error(), "symlink") {
		t.Errorf("Exists through a symlink: %v", err)
	}
	if _, err := d.Extract(context.Background(), source.Disk(src), "f", "link/f", &Progress{}); err == nil {
		t.Error("extracted through a symlink")
	}
	if entries, _ := os.ReadDir(outside); len(entries) != 0 {
		t.Errorf("written where the symlink leads: %v", entries)
	}
	if ok, err := d.Exists("link"); !ok || err != nil {
		t.Errorf("Exists(link) = %v, %v", ok, err)
	}
	if ok, err := d.Exists("none/f"); ok || err != nil {
		t.Errorf("Exists(none/f) = %v, %v", ok, err)
	}
}

// TestExtractNotIntoItself checks that a directory holding the one
// extracted to is extracted without it, not into itself without end.
func TestExtractNotIntoItself(t *testing.T) {
	src := t.TempDir()
	session := filepath.Join(src, "app", "extract", "session")
	if err := os.MkdirAll(session, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(src, "app", "f"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	f, err := os.Open(session)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	d := NewDir(f, session, 0o022)
	res, err := d.Extract(context.Background(), source.Disk(src), "app", "left/app", &Progress{})
	if err != nil {
		t.Fatal(err)
	}
	// app, f and extract, without the session's directory in it.
	if res.Entries != 3 {
		t.Errorf("%d entries, want 3", res.Entries)
	}
	if entries, err := os.ReadDir(filepath.Join(session, "left/app/extract")); err != nil || len(entries) != 0 {
		t.Errorf("left/app/extract: %v, %v", entries, err)
	}

	// Nor from in itself, which would copy it into itself, or replace it
	// before reading it, reached through a symlink too.
	if err := os.Symlink("app/extract", filepath.Join(src, "link")); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct{ root, rel, name string }{
		{src, "app/extract/session", "left/s"},
		{src, "app/extract/session/left", "left/app/copy"},
		{src, "app/extract/session/left/app", "left/app"},
		{filepath.Join(src, "link"), "session/left/app", "left/app"},
	} {
		if _, err := d.Extract(context.Background(), source.Disk(c.root), c.rel, c.name, &Progress{}); !errors.Is(err, errInside) {
			t.Errorf("%s of %s: %v, want %v", c.rel, c.root, err, errInside)
		}
	}
	if b, err := os.ReadFile(filepath.Join(session, "left/app/f")); err != nil || string(b) != "x" {
		t.Errorf("left/app/f: %q, %v", b, err)
	}
	if _, err := os.Lstat(filepath.Join(session, "left/s")); !os.IsNotExist(err) {
		t.Errorf("left/s written: %v", err)
	}
}

// TestExtractUnreadable checks that entries that can't be read are left
// out, each said with its error, a directory written empty, the rest
// extracted, and the size counting what is read, while failing to write
// stops extracting.
func TestExtractUnreadable(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root reads everything")
	}
	src := t.TempDir()
	for p, data := range map[string]string{"app/ok": "ok", "app/secret": "s", "app/locked/f": "f"} {
		if err := os.MkdirAll(filepath.Dir(filepath.Join(src, p)), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(src, p), []byte(data), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for _, p := range []string{"app/secret", "app/locked"} {
		if err := os.Chmod(filepath.Join(src, p), 0); err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() { _ = os.Chmod(filepath.Join(src, "app/locked"), 0o755) })

	d, dst := newDir(t)
	if n, err := d.Size(context.Background(), source.Disk(src), "app"); err != nil || n != 3 {
		t.Errorf("Size = %d, %v, want 3: ok and secret, not what locked holds", n, err)
	}
	p := &Progress{}
	res, err := d.Extract(context.Background(), source.Disk(src), "app", "left/app", p)
	if err != nil {
		t.Fatal(err)
	}
	if res.Entries != 3 || len(res.Failed) != 2 || p.Failed() != 2 {
		t.Errorf("result %+v, failed %d, want 3 entries and 2 failed", res, p.Failed())
	}
	for _, err := range res.Failed {
		if !strings.Contains(err.Error(), "permission denied") || !strings.Contains(err.Error(), src) {
			t.Errorf("failure %v, want the path and why", err)
		}
	}
	if _, err := os.Lstat(filepath.Join(dst, "left/app/secret")); !os.IsNotExist(err) {
		t.Errorf("unreadable file written: %v", err)
	}
	// Alone, it leaves no directory made on its way either.
	res, err = d.Extract(context.Background(), source.Disk(src), "app/secret", "one/secret", &Progress{})
	if err != nil || res.Entries != 0 || len(res.Failed) != 1 {
		t.Errorf("unreadable file alone: %+v, %v", res, err)
	}
	if _, err := os.Lstat(filepath.Join(dst, "one")); !os.IsNotExist(err) {
		t.Errorf("one made: %v", err)
	}
	// With its mode, which the source's is.
	locked := filepath.Join(dst, "left/app/locked")
	if info, err := os.Stat(locked); err != nil || info.Mode().Perm() != 0 {
		t.Errorf("unreadable directory: %v, %v, want it of mode 0", info, err)
	}
	if err := os.Chmod(locked, 0o700); err != nil {
		t.Fatal(err)
	}
	if entries, err := os.ReadDir(locked); err != nil || len(entries) != 0 {
		t.Errorf("unreadable directory: %v, %v, want it empty", entries, err)
	}
	if b, err := os.ReadFile(filepath.Join(dst, "left/app/ok")); err != nil || string(b) != "ok" {
		t.Errorf("left/app/ok: %q, %v", b, err)
	}

	// A directory that can't be written in stops it.
	if err := os.Mkdir(filepath.Join(dst, "ro"), 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(filepath.Join(dst, "ro"), 0o755) })
	if _, err := d.Extract(context.Background(), source.Disk(src), "app", "ro/app", &Progress{}); err == nil || !strings.Contains(err.Error(), "permission denied") {
		t.Errorf("writing in a read-only directory: %v", err)
	}
}

// brokenDisk is a directory whose file named bad fails to be read after
// its first byte, and whose entries are dated at mtime.
type brokenDisk struct {
	source.Disk
	mtime time.Time
}

func (d brokenDisk) Entry(rel string, follow bool) (source.Entry, error) {
	e, err := d.Disk.Entry(rel, follow)
	e.Mtime = d.mtime
	return e, err
}

func (d brokenDisk) Open(rel string, follow bool) (source.File, error) {
	f, err := d.Disk.Open(rel, follow)
	if err != nil || path.Base(rel) != "bad" {
		return f, err
	}
	return &brokenFile{File: f}, nil
}

type brokenFile struct {
	source.File
	read bool
}

func (f *brokenFile) Read(b []byte) (int, error) {
	if f.read {
		return 0, unix.EIO
	}
	f.read = true
	return f.File.Read(b[:1])
}

// TestExtractCountsKept checks that the bytes extracted count only the
// files kept, not one that failed to be read part way, which is removed.
func TestExtractCountsKept(t *testing.T) {
	src := t.TempDir()
	for name, data := range map[string]string{"app/bad": "12345", "app/ok": "1234"} {
		if err := os.MkdirAll(filepath.Join(src, "app"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(src, name), []byte(data), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	d, dst := newDir(t)
	res, err := d.Extract(context.Background(), brokenDisk{Disk: source.Disk(src)}, "app", "app", &Progress{})
	if err != nil {
		t.Fatal(err)
	}
	if res.Bytes != 4 || len(res.Failed) != 1 {
		t.Errorf("%d bytes, %d failed, want 4 bytes and 1 failed", res.Bytes, len(res.Failed))
	}
	if _, err := os.Lstat(filepath.Join(dst, "app/bad")); !os.IsNotExist(err) {
		t.Errorf("app/bad kept: %v", err)
	}
}

// TestExtractFarTimes checks that times before 1678 and after 2262, past
// what nanoseconds since 1970 hold, are kept where the file system can
// hold them.
func TestExtractFarTimes(t *testing.T) {
	src := t.TempDir()
	if err := os.WriteFile(filepath.Join(src, "f"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, mtime := range []time.Time{
		time.Date(1600, 1, 2, 3, 4, 5, 6, time.UTC),
		time.Date(2300, 1, 2, 3, 4, 5, 6, time.UTC),
	} {
		// Whether the file system holds it, set as the time it is.
		probe := filepath.Join(t.TempDir(), "probe")
		if err := os.WriteFile(probe, nil, 0o644); err != nil {
			t.Fatal(err)
		}
		ts := unix.Timespec{Sec: mtime.Unix(), Nsec: int64(mtime.Nanosecond())}
		var st unix.Stat_t
		if unix.UtimesNano(probe, []unix.Timespec{ts, ts}) != nil || unix.Stat(probe, &st) != nil || st.Mtim != ts {
			t.Logf("%v: not held by the file system", mtime)
			continue
		}
		d, dst := newDir(t)
		if _, err := d.Extract(context.Background(), brokenDisk{Disk: source.Disk(src), mtime: mtime}, "f", "f", &Progress{}); err != nil {
			t.Fatal(err)
		}
		if info, err := os.Lstat(filepath.Join(dst, "f")); err != nil || !info.ModTime().Equal(mtime) {
			t.Errorf("mtime %v, %v, want %v", info.ModTime().UTC(), err, mtime)
		}
	}
}
