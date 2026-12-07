// SPDX-FileCopyrightText: 2026 Philip Eklöf
//
// SPDX-License-Identifier: MIT

package main

import (
	"errors"
	"fmt"
	"math/rand/v2"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"

	"golang.org/x/sys/unix"
)

// extractDirEnv names the directory extractions go to, in place of
// --extract-dir.
const extractDirEnv = "BINATE_EXTRACT_DIR"

// extractChoice returns the extract directory that --extract-dir names,
// or BINATE_EXTRACT_DIR when the option isn't given, and whether either is
// set. An empty value turns extracting off. When neither is set, the
// session's directory is made in TMPDIR (see makeTempSessionDir).
func extractChoice(given bool, option string) (dir string, set bool) {
	if given {
		return option, true
	}
	return os.LookupEnv(extractDirEnv)
}

// maxSideName is the most bytes of a side's name, encoded, in the name of
// the directory of its comparison, two of which, and an @, fit a name.
const maxSideName = 120

// sideName returns the name of side, given as arg, in the name of the
// directory of extractions of its comparison: its last path component,
// encoded (see encodeName), fd:N for an archive read from a descriptor,
// as process substitution gives, or what a side of git compares that has
// none, as "worktree".
func sideName(arg string, side input, git bool) string {
	switch side.kind {
	case inputWorkTree:
		return "worktree"
	case inputIndex:
		return "index"
	case inputNull:
		return "null"
	}
	if name, ok := backendOf(arg); ok && !git {
		if _, ok := archiveFormats[name]; ok || name == gitBackend {
			arg = arg[len(name)+1:]
		}
	}
	if side.kind == inputArchive && side.path != "" {
		// Of the path in it, if one is compared, as of a.tar:app/src,
		// else of its file. Its last component is kept whole, as which
		// colons are of archives in it is told only once it is read.
		if inner := path.Clean("/" + side.inner); inner != "/" {
			return encodeName(path.Base(inner), maxSideName)
		}
		if n, ok := fdNumber(side.path); ok {
			// Unencoded, as a name's colon is, and no name can then be
			// the same.
			return "fd:" + n
		}
		arg = side.path
	}
	base := arg
	if i := strings.LastIndexByte(strings.TrimRight(arg, "/"), '/'); i >= 0 {
		base = arg[i+1:]
	}
	base = strings.TrimRight(base, "/")
	if base == "" || base == "." || base == ".." {
		if abs, err := filepath.Abs(arg); err == nil {
			base = filepath.Base(abs)
		}
	}
	return encodeName(base, maxSideName)
}

// fdNumber returns the number of the descriptor path names, as
// /dev/fd/63, if it names one.
func fdNumber(path string) (string, bool) {
	for _, dir := range []string{"/dev/fd/", "/proc/self/fd/"} {
		if n, ok := strings.CutPrefix(path, dir); ok && n != "" && strings.Trim(n, "0123456789") == "" {
			return n, true
		}
	}
	return "", false
}

// encodeName returns s with each byte but those of [0-9A-Za-z_.~%+-]
// written as =XX, in hex, and = too, so that the name can be decoded, at
// most max bytes long, cut before an =XX rather than in it.
func encodeName(s string, max int) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		plain := c >= '0' && c <= '9' || c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z' || strings.IndexByte("_.~%+-", c) >= 0
		n := 1
		if !plain {
			n = 3
		}
		if b.Len()+n > max {
			break
		}
		if plain {
			b.WriteByte(c)
		} else {
			fmt.Fprintf(&b, "=%02X", c)
		}
	}
	return b.String()
}

// sessionDir is the directory of a session's extractions.
type sessionDir struct {
	// parent is the directory the session's directory is in, and f the
	// session's directory, which is named name in parent.
	parent *os.File
	f      *os.File
	name   string
	// path is the session directory's path when it was made. On exit, the
	// path is read again from f, and this is only used if that fails.
	path string
	// top is the extract directory given by --extract-dir or
	// BINATE_EXTRACT_DIR, which holds parent. It is "" for a directory
	// made in TMPDIR, which has no parent of its own to remove.
	top string
}

// sessionTries is how many times a session's directory is named for the
// time, a millisecond later each, before giving up, as when another
// session started in the same millisecond, or one exiting removed that of
// the comparison, which is then made again.
const sessionTries = 20

// makeSessionDir creates the directory for this session's extractions in
// dir: in the directory named for the sides, left@right, created if
// missing, one named for the time now gives, as 261126.143012.123, to the
// millisecond, never there before. Neither is followed if a symlink, and
// both are made private.
//
// When only one side is shown, right is "" and the outer directory is
// named left@. The trailing @ distinguishes it from the input's encoded
// basename, where any @ is written as =40. Without it, the session could
// end up inside the input being viewed, when the input sits in dir.
func makeSessionDir(dir, left, right string, now func() time.Time) (*sessionDir, error) {
	top, err := openDirPath(dir)
	if err != nil {
		return nil, fmt.Errorf("the extract directory: %w", err)
	}
	defer func() { _ = top.Close() }()
	outerName := left + "@" + right
	var outer *os.File
	var name string
	for try := 1; ; try++ {
		if outer == nil {
			if err := unix.Mkdirat(int(top.Fd()), outerName, 0o700); err != nil && !errors.Is(err, unix.EEXIST) {
				return nil, fmt.Errorf("creating %s: %w", filepath.Join(dir, outerName), err)
			}
			if outer, err = openDirAt(top, outerName); err != nil {
				if errors.Is(err, unix.ENOENT) && try < sessionTries {
					// Removed since it was made.
					continue
				}
				return nil, fmt.Errorf("opening %s: %w", filepath.Join(dir, outerName), err)
			}
		}
		name = now().Format("060102.150405.000")
		err := unix.Mkdirat(int(outer.Fd()), name, 0o700)
		if err == nil {
			break
		}
		if !errors.Is(err, unix.EEXIST) && !errors.Is(err, unix.ENOENT) || try == sessionTries {
			_ = outer.Close()
			return nil, fmt.Errorf("creating %s: %w", filepath.Join(dir, outerName, name), err)
		}
		if errors.Is(err, unix.ENOENT) {
			// Removed by a session exiting, once empty, since it was
			// opened: made again.
			_ = outer.Close()
			outer = nil
			continue
		}
		time.Sleep(time.Millisecond)
	}
	f, err := openDirAt(outer, name)
	if err != nil {
		_ = outer.Close()
		return nil, fmt.Errorf("opening %s: %w", filepath.Join(dir, outerName, name), err)
	}
	return &sessionDir{parent: outer, f: f, name: name, path: dirPath(f, filepath.Join(dir, outerName, name)), top: dir}, nil
}

// tempSuffix holds the characters of the random part of the name of a
// session directory made in TMPDIR.
const tempSuffix = "0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz"

// tempTries is how many random names makeTempSessionDir tries before
// giving up.
const tempTries = 100

// makeTempSessionDir creates the directory for this session's extractions
// in dir, which is TMPDIR when no extract directory is given. It is named
// binate-yymmdd.HHMMSS-XXXXXX after the time now gives, with six random
// letters and digits that keep sessions started in the same second apart.
// The name tells nothing of the inputs, as dir is usually shared with
// other users. The directory is new and private, and it is opened without
// following a symlink.
func makeTempSessionDir(dir string, now func() time.Time) (*sessionDir, error) {
	top, err := openDirPath(dir)
	if err != nil {
		return nil, fmt.Errorf("the temporary directory: %w", err)
	}
	prefix := "binate-" + now().Format("060102.150405") + "-"
	var name string
	for try := 1; ; try++ {
		b := []byte(prefix)
		for range 6 {
			b = append(b, tempSuffix[rand.IntN(len(tempSuffix))])
		}
		name = string(b)
		err := unix.Mkdirat(int(top.Fd()), name, 0o700)
		if err == nil {
			break
		}
		if !errors.Is(err, unix.EEXIST) || try == tempTries {
			_ = top.Close()
			return nil, fmt.Errorf("creating %s: %w", filepath.Join(dir, name), err)
		}
	}
	f, err := openDirAt(top, name)
	if err != nil {
		_ = top.Close()
		return nil, fmt.Errorf("opening %s: %w", filepath.Join(dir, name), err)
	}
	return &sessionDir{parent: top, f: f, name: name, path: dirPath(f, filepath.Join(dir, name))}, nil
}

// openDirPath opens the directory at path only to create and remove
// entries in it. It is opened with O_PATH, which doesn't wait for a writer
// the way opening a FIFO for reading does, and O_DIRECTORY refuses
// anything but a directory at once.
func openDirPath(path string) (*os.File, error) {
	fd, err := unix.Open(path, unix.O_PATH|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, &os.PathError{Op: "open", Path: path, Err: err}
	}
	return os.NewFile(uintptr(fd), path), nil
}

// dirPath returns the path the kernel gives for the open directory f. It
// can differ from the path it was opened by, as when that path holds a
// symlink followed by "..", which filepath.Join removes without following
// the symlink. If the kernel gives no path, fallback is returned.
func dirPath(f *os.File, fallback string) string {
	if p, err := os.Readlink(fmt.Sprintf("/proc/self/fd/%d", f.Fd())); err == nil && filepath.IsAbs(p) {
		return p
	}
	return fallback
}

// openDirAt opens the directory name in dir, not following a symlink.
func openDirAt(dir *os.File, name string) (*os.File, error) {
	fd, err := unix.Openat(int(dir.Fd()), name, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, err
	}
	return os.NewFile(uintptr(fd), name), nil
}

// remove removes the session's directory if it is empty, as when nothing
// was extracted. With an extract directory given, it then removes the
// comparison's directory too if that is empty. It returns the session
// directory's path if it was kept, or "" if not.
func (s *sessionDir) remove() (kept string) {
	defer func() { _ = s.parent.Close() }()
	defer func() { _ = s.f.Close() }()
	if err := unix.Unlinkat(int(s.parent.Fd()), s.name, unix.AT_REMOVEDIR); err != nil {
		if errors.Is(err, unix.ENOENT) && !s.movedWithEntries() {
			return ""
		}
		// The path is read now, as the directory may have been moved
		// since it was made, with what was extracted into it.
		return dirPath(s.f, s.path)
	}
	if s.top == "" {
		return ""
	}
	// The comparison's directory is removed by its name, which another
	// session may have replaced since. It is only removed if empty, and
	// no harm is done then.
	if t, err := openDirPath(s.top); err == nil {
		_ = unix.Unlinkat(int(t.Fd()), filepath.Base(s.parent.Name()), unix.AT_REMOVEDIR)
		_ = t.Close()
	}
	return ""
}

// movedWithEntries reports whether the session's directory, no longer
// found by its name, was moved elsewhere rather than removed, and holds
// entries, as what was extracted into it.
func (s *sessionDir) movedWithEntries() bool {
	var st unix.Stat_t
	if unix.Fstat(int(s.f.Fd()), &st) != nil || st.Nlink == 0 {
		return false
	}
	names, _ := s.f.Readdirnames(1)
	return len(names) > 0
}
