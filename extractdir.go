// SPDX-FileCopyrightText: 2026 Philip Eklöf
//
// SPDX-License-Identifier: MIT

package main

import (
	"errors"
	"fmt"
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

// sessionDir is the directory of a session's extractions, in that of its
// comparison, in the extract directory.
type sessionDir struct {
	// outer is the directory of the comparison, and f the session's, in
	// it, named name.
	outer *os.File
	f     *os.File
	name  string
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
	top, err := os.Open(dir)
	if err != nil {
		return nil, fmt.Errorf("the extract directory: %w", err)
	}
	defer func() { _ = top.Close() }()
	if info, err := top.Stat(); err != nil {
		return nil, fmt.Errorf("the extract directory: %w", err)
	} else if !info.IsDir() {
		return nil, fmt.Errorf("the extract directory %s: not a directory", dir)
	}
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
	return &sessionDir{outer: outer, f: f, name: name}, nil
}

// openDirAt opens the directory name in dir, not following a symlink.
func openDirAt(dir *os.File, name string) (*os.File, error) {
	fd, err := unix.Openat(int(dir.Fd()), name, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, err
	}
	return os.NewFile(uintptr(fd), name), nil
}

// remove removes the session's directory if empty, and then the
// comparison's if empty too, as when nothing was extracted.
func (s *sessionDir) remove(top string) {
	defer func() { _ = s.outer.Close() }()
	_ = s.f.Close()
	if unix.Unlinkat(int(s.outer.Fd()), s.name, unix.AT_REMOVEDIR) != nil {
		return
	}
	// By its name, which another session may have replaced since: as it
	// is only removed if empty, no harm is done then.
	if t, err := os.Open(top); err == nil {
		_ = unix.Unlinkat(int(t.Fd()), filepath.Base(s.outer.Name()), unix.AT_REMOVEDIR)
		_ = t.Close()
	}
}
