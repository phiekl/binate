// SPDX-FileCopyrightText: 2026 Philip Eklöf
//
// SPDX-License-Identifier: MIT

package main

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

func TestEncodeName(t *testing.T) {
	for _, tc := range []struct {
		s    string
		max  int
		want string
	}{
		{"app-1.0.tar.gz", 120, "app-1.0.tar.gz"},
		{"a_b~c%d+e", 120, "a_b~c%d+e"},
		{"fork@main", 120, "fork=40main"},
		{"a=b", 120, "a=3Db"},
		{"a b:c/d", 120, "a=20b=3Ac=2Fd"},
		{"é", 120, "=C3=A9"},
		// Cut before an escape, not in it.
		{"ab@c", 4, "ab"},
		{"ab@c", 5, "ab=40"},
	} {
		if got := encodeName(tc.s, tc.max); got != tc.want {
			t.Errorf("encodeName(%q, %d) = %q, want %q", tc.s, tc.max, got, tc.want)
		}
	}
	if got := encodeName(strings.Repeat("@", 100), maxSideName); len(got) != 120 {
		t.Errorf("100 escapes give %d bytes, want 120", len(got))
	}
}

func TestSideName(t *testing.T) {
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	archive := func(path, inner string) input {
		return input{kind: inputArchive, path: path, inner: inner}
	}
	for _, tc := range []struct {
		arg  string
		side input
		git  bool
		want string
	}{
		{"tar:/x/app-1.0.tar.gz", archive("/x/app-1.0.tar.gz", ""), false, "app-1.0.tar.gz"},
		{"tar:/x/app.tar:app-1.0/src", archive("/x/app.tar", "app-1.0/src"), false, "src"},
		{"/x/app.tar:app/", archive("/x/app.tar", "app/"), false, "app"},
		{"/x/app.tar:inner.tgz:sub/etc", archive("/x/app.tar", "inner.tgz:sub/etc"), false, "etc"},
		// A colon is kept, as of a directory's name, until read.
		{"/x/app.tar:release:v1", archive("/x/app.tar", "release:v1"), false, "release=3Av1"},
		{"/x/app.tar:app/sub/..", archive("/x/app.tar", "app/sub/.."), false, "app"},
		{"/x/app.tar:.", archive("/x/app.tar", "."), false, "app.tar"},
		{"/x/app.tar:sub/../..", archive("/x/app.tar", "sub/../.."), false, "app.tar"},
		{"git:~/src/project@v1.0", input{kind: inputGit}, false, "project=40v1.0"},
		{"/tmp/a/", input{kind: inputDir}, false, "a"},
		{".", input{kind: inputDir}, false, filepath.Base(wd)},
		{"/", input{kind: inputDir}, false, "=2F"},
		{"HEAD~3", input{kind: inputGit}, true, "HEAD~3"},
		// A revision isn't taken for an archive's prefix.
		{"tar:dir", input{kind: inputGit}, true, "tar=3Adir"},
		{".", input{kind: inputWorkTree}, true, "worktree"},
		{":", input{kind: inputIndex}, true, "index"},
		{"/dev/null", input{kind: inputNull}, false, "null"},
		// A pipe, as from process substitution, by its descriptor.
		{"tar:/dev/fd/63", archive("/dev/fd/63", ""), false, "fd:63"},
		{"/proc/self/fd/5", archive("/proc/self/fd/5", ""), false, "fd:5"},
		{"/dev/fd/63:app", archive("/dev/fd/63", "app"), false, "app"},
		{"/dev/fd/x", archive("/dev/fd/x", ""), false, "x"},
		{"/dev/fd/7", input{kind: inputDir}, false, "7"},
	} {
		if got := sideName(tc.arg, tc.side, tc.git); got != tc.want {
			t.Errorf("sideName(%q) = %q, want %q", tc.arg, got, tc.want)
		}
	}
}

// TestSessionDir checks that a session's directory is made in that of its
// comparison, shared, never reused, never through a symlink, and removed
// once empty, with the comparison's once it is.
func TestSessionDir(t *testing.T) {
	dir := realTempDir(t)
	start := time.Date(2026, 11, 26, 14, 30, 12, 123e6, time.Local)
	// A clock stopped at start, or one going on from it.
	stopped := func() time.Time { return start }
	at := start
	ticking := func() time.Time {
		at = at.Add(time.Millisecond)
		return at
	}
	a, err := makeSessionDir(dir, "l", "r", stopped)
	if err != nil {
		t.Fatal(err)
	}
	// In the same millisecond, the next one is taken.
	at = start.Add(-time.Millisecond)
	b, err := makeSessionDir(dir, "l", "r", ticking)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"l@r/261126.143012.123", "l@r/261126.143012.124"} {
		if info, err := os.Lstat(filepath.Join(dir, name)); err != nil || !info.IsDir() || info.Mode().Perm() != 0o700 {
			t.Errorf("%s: %v, %v", name, info, err)
		}
	}
	if _, err := makeSessionDir(dir, "l", "r", stopped); err == nil {
		t.Error("reused a session's directory")
	}
	if err := os.WriteFile(filepath.Join(dir, "l@r/261126.143012.124/f"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if kept := a.remove(); kept != "" {
		t.Errorf("an empty session reported as kept at %s", kept)
	}
	if kept, want := b.remove(), filepath.Join(dir, "l@r/261126.143012.124"); kept != want {
		t.Errorf("a session with a file kept at %q, want %q", kept, want)
	}
	if _, err := os.Stat(filepath.Join(dir, "l@r/261126.143012.123")); !os.IsNotExist(err) {
		t.Errorf("empty session kept: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "l@r/261126.143012.124/f")); err != nil {
		t.Errorf("session with a file removed: %v", err)
	}
	c, err := makeSessionDir(dir, "x", "y", stopped)
	if err != nil {
		t.Fatal(err)
	}
	c.remove()
	if _, err := os.Stat(filepath.Join(dir, "x@y")); !os.IsNotExist(err) {
		t.Errorf("empty comparison kept: %v", err)
	}

	// The comparison's removed by a session exiting, once opened, before
	// the session's is made in it, is made again.
	var removing func() time.Time
	removing = func() time.Time {
		if err := os.Remove(filepath.Join(dir, "x@y")); err != nil && !os.IsNotExist(err) {
			t.Error(err)
		}
		removing = stopped
		return start
	}
	d, err := makeSessionDir(dir, "x", "y", func() time.Time { return removing() })
	if err != nil {
		t.Fatalf("with the comparison's removed: %v", err)
	}
	if info, err := os.Lstat(filepath.Join(dir, "x@y/261126.143012.123")); err != nil || !info.IsDir() {
		t.Errorf("with the comparison's removed: %v, %v", info, err)
	}
	d.remove()

	// A session showing one side is named after that side with an @ added.
	// An empty directory with the side's own name already sits in dir, as
	// when the input is in the extract directory, and it must be left
	// alone.
	if err := os.Mkdir(filepath.Join(dir, "x"), 0o755); err != nil {
		t.Fatal(err)
	}
	e, err := makeSessionDir(dir, "x", "", stopped)
	if err != nil {
		t.Fatal(err)
	}
	if info, err := os.Lstat(filepath.Join(dir, "x@/261126.143012.123")); err != nil || !info.IsDir() {
		t.Errorf("of one side: %v, %v", info, err)
	}
	e.remove()
	if entries, err := os.ReadDir(filepath.Join(dir, "x")); err != nil || len(entries) != 0 {
		t.Errorf("the side's own directory: %v, %v", entries, err)
	}
	if _, err := os.Lstat(filepath.Join(dir, "x@")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("of one side, left: %v", err)
	}
	// An archive in dir with the side's name must not block the session
	// directory either.
	if err := os.WriteFile(filepath.Join(dir, "y.tar"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if e, err := makeSessionDir(dir, "y.tar", "", stopped); err != nil {
		t.Errorf("of an archive in the extract directory: %v", err)
	} else {
		e.remove()
	}

	if err := os.Symlink(t.TempDir(), filepath.Join(dir, "s@t")); err != nil {
		t.Fatal(err)
	}
	if _, err := makeSessionDir(dir, "s", "t", stopped); err == nil {
		t.Error("made a session through a symlink")
	}
	file := filepath.Join(dir, "file")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := makeSessionDir(file, "l", "r", stopped); err == nil || !strings.Contains(err.Error(), "not a directory") {
		t.Errorf("in a file: %v", err)
	}
}

// TestTempSessionDir checks the directory made in TMPDIR when no extract
// directory is given. It is named for the time with a random suffix, it is
// private, and it is removed on exit only when empty. The path of a kept
// session is read on exit, after TMPDIR was renamed.
func TestTempSessionDir(t *testing.T) {
	dir := realTempDir(t)
	tmp := filepath.Join(dir, "tmp")
	if err := os.Mkdir(tmp, 0o700); err != nil {
		t.Fatal(err)
	}
	start := time.Date(2026, 12, 7, 14, 30, 12, 0, time.Local)
	now := func() time.Time { return start }
	name := regexp.MustCompile(`^binate-261207\.143012-[0-9A-Za-z]{6}$`)
	a, err := makeTempSessionDir(tmp, now)
	if err != nil {
		t.Fatal(err)
	}
	b, err := makeTempSessionDir(tmp, now)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range []*sessionDir{a, b} {
		if !name.MatchString(s.name) || s.path != filepath.Join(tmp, s.name) {
			t.Errorf("named %q at %q", s.name, s.path)
		}
		if info, err := os.Lstat(s.path); err != nil || !info.IsDir() || info.Mode().Perm() != 0o700 {
			t.Errorf("%s: %v, %v", s.name, info, err)
		}
	}
	if a.name == b.name {
		t.Errorf("two sessions share %s", a.name)
	}
	if err := os.WriteFile(filepath.Join(b.path, "f"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if kept := a.remove(); kept != "" {
		t.Errorf("an empty session reported as kept at %s", kept)
	}
	moved := filepath.Join(dir, "moved")
	if err := os.Rename(tmp, moved); err != nil {
		t.Fatal(err)
	}
	if kept, want := b.remove(), filepath.Join(moved, b.name); kept != want {
		t.Errorf("a session with a file kept at %q, want %q", kept, want)
	}
	entries, err := os.ReadDir(moved)
	if err != nil || len(entries) != 1 || entries[0].Name() != b.name {
		t.Errorf("left in the temporary directory: %v, %v", entries, err)
	}

	file := filepath.Join(dir, "file")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := makeTempSessionDir(file, now); err == nil || !strings.Contains(err.Error(), "not a directory") {
		t.Errorf("in a file: %v", err)
	}
	// A FIFO is refused at once, without waiting for a writer.
	fifo := filepath.Join(dir, "fifo")
	if err := unix.Mkfifo(fifo, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := makeTempSessionDir(fifo, now); err == nil || !strings.Contains(err.Error(), "not a directory") {
		t.Errorf("in a FIFO: %v", err)
	}

	// The path given is where the directory really is. Here the kernel
	// follows link before "..", and the directory is made in real, not in
	// dir, where removing link/.. from the path lexically would point.
	if err := os.MkdirAll(filepath.Join(dir, "real/inner"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("real/inner", filepath.Join(dir, "link")); err != nil {
		t.Fatal(err)
	}
	c, err := makeTempSessionDir(filepath.Join(dir, "link")+"/..", now)
	if err != nil {
		t.Fatal(err)
	}
	if want := filepath.Join(dir, "real", c.name); c.path != want {
		t.Errorf("through link/.., path %q, want %q", c.path, want)
	}
	if kept := c.remove(); kept != "" {
		t.Errorf("an empty session reported as kept at %s", kept)
	}
}

// TestTempSessionDirMoved checks that a session's directory moved during
// the session is reported on exit at its new path when it holds what was
// extracted, and not at all when it is empty or was removed.
func TestTempSessionDirMoved(t *testing.T) {
	dir := realTempDir(t)
	now := time.Now
	newSession := func() *sessionDir {
		t.Helper()
		s, err := makeTempSessionDir(dir, now)
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	full, empty, gone := newSession(), newSession(), newSession()
	if err := os.WriteFile(filepath.Join(full.path, "f"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	for _, s := range []*sessionDir{full, empty} {
		if err := os.Rename(s.path, s.path+".moved"); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Remove(gone.path); err != nil {
		t.Fatal(err)
	}
	if kept, want := full.remove(), full.path+".moved"; kept != want {
		t.Errorf("a moved session with a file kept at %q, want %q", kept, want)
	}
	if kept := empty.remove(); kept != "" {
		t.Errorf("a moved empty session reported as kept at %s", kept)
	}
	if kept := gone.remove(); kept != "" {
		t.Errorf("a removed session reported as kept at %s", kept)
	}
}

// realTempDir returns a temporary directory for a test by the path the
// kernel gives for it, with any symlink in TMPDIR resolved.
func realTempDir(t *testing.T) string {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return dir
}
