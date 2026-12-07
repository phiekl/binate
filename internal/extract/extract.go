// SPDX-FileCopyrightText: 2026 Philip Eklöf
//
// SPDX-License-Identifier: MIT

// Package extract copies entries of a side into the directory of a
// session's extractions, and nowhere else: every path is resolved beneath
// it, never through a symlink, as an archive's names and those typed are
// not to be trusted.
package extract

import (
	"context"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"golang.org/x/sys/unix"

	"pxy.se/go/binate/internal/files"
	"pxy.se/go/binate/internal/source"
)

// Dir is the directory of a session's extractions.
type Dir struct {
	f *os.File
	// path is the directory's path, as shown.
	path  string
	umask uint32
	// dev and ino are the directory's, which is never extracted into
	// itself, as when the side compared holds it.
	dev, ino uint64
}

// NewDir returns the directory open as f, named path, into which files
// are created as umask allows.
func NewDir(f *os.File, path string, umask uint32) *Dir {
	d := &Dir{f: f, path: path, umask: umask}
	var st unix.Stat_t
	if unix.Fstat(int(f.Fd()), &st) == nil {
		d.dev, d.ino = uint64(st.Dev), st.Ino // uint32 on mips64
	}
	return d
}

// isSelf reports whether the directory at rel of root, if on disk, is the
// directory extracted to.
func (d *Dir) isSelf(root source.Root, rel string) bool {
	if _, ok := root.(source.DiskRoot); !ok {
		return false
	}
	var st unix.Stat_t
	return unix.Lstat(root.Path(rel), &st) == nil && uint64(st.Dev) == d.dev && st.Ino == d.ino
}

// Hides reports whether the entry at rel of root, listed as e, is the
// directory extracted to, which the tree leaves out. It is made at startup
// and would otherwise show as a difference when a compared directory holds
// it. Only an entry with the directory's inode number is looked up again,
// to compare its device too.
func (d *Dir) Hides(root source.Root, rel string, e source.Entry) bool {
	return d.ino != 0 && e.Ino == d.ino && d.isSelf(root, rel)
}

// errInside is the error of extracting what is in the directory itself.
var errInside = errors.New("in the session's extract directory, which is not extracted from")

// Inside reports whether the entry at rel of root, if on disk, is the
// directory extracted to, or in it, as what earlier extractions wrote,
// which extracting would copy into itself, or replace before reading.
func (d *Dir) Inside(root source.Root, rel string) bool {
	if _, ok := root.(source.DiskRoot); !ok {
		return false
	}
	abs, err := filepath.Abs(root.Path(rel))
	if err != nil {
		return false
	}
	// From where the entry really is, for one reached through a symlink.
	dir, err := filepath.EvalSymlinks(filepath.Dir(abs))
	if err != nil {
		return false
	}
	for p := filepath.Join(dir, filepath.Base(abs)); ; p = filepath.Dir(p) {
		var st unix.Stat_t
		if unix.Lstat(p, &st) == nil && uint64(st.Dev) == d.dev && st.Ino == d.ino {
			return true
		}
		if p == "/" {
			return false
		}
	}
}

// Proc returns a path naming the directory open, for Landlock's rule on
// it, which is placed on the very directory, wherever it has moved.
func (d *Dir) Proc() string {
	return fmt.Sprintf("/proc/self/fd/%d", d.f.Fd())
}

// Path returns where name is in the directory, as shown, or the directory
// for "".
func (d *Dir) Path(name string) string {
	if name == "" {
		return d.path
	}
	return d.path + "/" + name
}

// errOutside is the error of a name that isn't beneath the directory.
var errOutside = errors.New("not in the extract directory")

// Clean returns name made a path in the directory, or an error if it
// isn't one: it must be relative, and stay beneath it.
func Clean(name string) (string, error) {
	switch c := path.Clean(name); {
	case name == "":
		return "", errors.New("no name to extract to")
	case strings.HasPrefix(name, "/"):
		return "", fmt.Errorf("%s: an absolute path, %w", name, errOutside)
	case c == "." || c == ".." || strings.HasPrefix(c, "../"):
		return "", fmt.Errorf("%s: %w", name, errOutside)
	default:
		return c, nil
	}
}

// openDir opens the directory name, one component, in fd, as a parent to
// create in, failing if it is a symlink.
func openDir(fd int, name string) (int, error) {
	return unix.Openat(fd, name, unix.O_PATH|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
}

// parent returns the directory holding name, cleaned, opened, and name's
// last component. Each is walked one at a time, never through a symlink,
// which a name cleaned can't leave the directory by, as RESOLVE_BENEATH
// would see to: openat2 is refused by some sandboxes.
func (d *Dir) parent(name string) (fd int, base string, err error) {
	fd, base, _, err = d.walk(name, false)
	return fd, base, err
}

// walk is parent, creating the directories before name's last component
// if create, and returning those it created, as paths in the directory,
// even if it fails, for prune to remove.
func (d *Dir) walk(name string, create bool) (fd int, base string, made []string, err error) {
	dirs := strings.Split(name, "/")
	base = dirs[len(dirs)-1]
	fd, err = unix.Dup(int(d.f.Fd()))
	if err != nil {
		return -1, "", nil, err
	}
	for i, dir := range dirs[:len(dirs)-1] {
		if create {
			switch err := unix.Mkdirat(fd, dir, 0o777); {
			case err == nil:
				made = append(made, strings.Join(dirs[:i+1], "/"))
			case !errors.Is(err, unix.EEXIST):
				_ = unix.Close(fd)
				return -1, "", made, err
			}
		}
		next, err := openDir(fd, dir)
		_ = unix.Close(fd)
		if errors.Is(err, unix.ENOTDIR) || errors.Is(err, unix.ELOOP) {
			err = errors.New("a file or a symlink in the way")
		}
		if err != nil {
			return -1, "", made, err
		}
		fd = next
	}
	return fd, base, made, nil
}

// prune removes the directories walk made, the last first, those still
// empty, as when what was extracted into them is removed.
func (d *Dir) prune(made []string) {
	for _, name := range slices.Backward(made) {
		if fd, base, err := d.parent(name); err == nil {
			_ = unix.Unlinkat(fd, base, unix.AT_REMOVEDIR)
			_ = unix.Close(fd)
		}
	}
}

// Exists reports whether name, cleaned, is taken in the directory.
func (d *Dir) Exists(name string) (bool, error) {
	fd, base, err := d.parent(name)
	if errors.Is(err, unix.ENOENT) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("%s: %w", name, err)
	}
	defer func() { _ = unix.Close(fd) }()
	var st unix.Stat_t
	switch err := unix.Fstatat(fd, base, &st, unix.AT_SYMLINK_NOFOLLOW); {
	case errors.Is(err, unix.ENOENT):
		return false, nil
	case err != nil:
		return false, fmt.Errorf("%s: %w", name, err)
	}
	return true, nil
}

// Remove removes what res says extracting wrote to name, cleaned, with
// all it holds, if there, and the directories made on its way, as when
// extracting more than one entry is stopped.
func (d *Dir) Remove(name string, res Result) error {
	defer d.prune(res.Made)
	fd, base, err := d.parent(name)
	if errors.Is(err, unix.ENOENT) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("%s: %w", d.Path(name), err)
	}
	defer func() { _ = unix.Close(fd) }()
	if err := removeAll(fd, base); err != nil {
		return fmt.Errorf("%s: %w", d.Path(name), err)
	}
	return nil
}

// Progress is how far extracting has got, in bytes of files, of a total
// told beforehand (see Size). It may be read while extracting runs.
type Progress struct {
	total, done atomic.Int64
	failed      atomic.Int64
	current     atomic.Pointer[string]
}

// Failed returns how many entries could not be read so far.
func (p *Progress) Failed() int64 {
	return p.failed.Load()
}

// Current returns the path, relative to its side, of the file being
// written, or "".
func (p *Progress) Current() string {
	if c := p.current.Load(); c != nil {
		return *c
	}
	return ""
}

// AddTotal adds n bytes to be written.
func (p *Progress) AddTotal(n int64) {
	p.total.Add(n)
}

// Bytes returns the bytes written, and the total.
func (p *Progress) Bytes() (done, total int64) {
	return p.done.Load(), p.total.Load()
}

// Size returns the bytes of the regular files Extract writes of the entry
// at rel of root, those a directory holds too, leaving out what can't be
// read, as Extract does. It stops early once ctx is done.
func (d *Dir) Size(ctx context.Context, root source.Root, rel string) (int64, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	e, err := root.Entry(rel, false)
	if err != nil {
		return 0, nil
	}
	switch e.Mode & unix.S_IFMT {
	case unix.S_IFREG:
		if e.Size >= 0 {
			return e.Size, nil
		}
		st, err := root.Stat(rel)
		if err != nil {
			return 0, nil
		}
		return st.Size, nil
	case unix.S_IFDIR:
		// Of the names listed, with an error those before it, as of
		// damage after them.
		names, _ := root.ReadDir(rel)
		var n int64
		for _, name := range names {
			if d.isSelf(root, path.Join(rel, name)) {
				continue
			}
			m, err := d.Size(ctx, root, path.Join(rel, name))
			if err != nil {
				return 0, err
			}
			n += m
		}
		return n, nil
	}
	return 0, nil
}

// Result is what extracting wrote, and left out.
type Result struct {
	// Entries counts what was written, and Bytes the files' bytes.
	Entries int
	Bytes   int64
	// Skipped are the paths, relative to the side, of the entries not
	// written, as devices, FIFOs, sockets and submodules.
	Skipped []string
	// Failed are why entries could not be read, each naming its path, of
	// which a file is left out, and a directory written empty.
	Failed []error
	// Made are the directories made on the way to the name, as paths in
	// the directory, for Remove to remove too.
	Made []string
}

// readError is an error reading the side, which leaves the entry out, but
// not the others, as one writing does.
type readError struct{ err error }

func (e *readError) Error() string { return e.err.Error() }
func (e *readError) Unwrap() error { return e.err }

// writeError is an error writing the entry at path, as shown, which stops
// extracting.
type writeError struct {
	path string
	err  error
}

func (e *writeError) Error() string { return e.path + ": " + e.err.Error() }
func (e *writeError) Unwrap() error { return e.err }

// Extract writes the entry at rel of root to name, cleaned, in the
// directory, a directory with all it holds, and adds the bytes of files
// written to p. It is written under a temporary name beside name, and
// only once whole put in place of what name held, which is then removed.
// An entry that can't be read is left out, and said in the result, but
// failing to write stops it, and removes what it wrote, and the
// directories it made on its way, as does stopping early once ctx is
// done. What name held is then kept, as it is if nothing was written, as
// of a file that can't be read.
func (d *Dir) Extract(ctx context.Context, root source.Root, rel, name string, p *Progress) (Result, error) {
	var res Result
	if err := ctx.Err(); err != nil {
		return res, err
	}
	if d.Inside(root, rel) {
		return res, fmt.Errorf("%s: %w", root.Path(rel), errInside)
	}
	top, base, made, err := d.walk(name, true)
	res.Made = made
	if err != nil {
		d.prune(made)
		return res, fmt.Errorf("%s: %w", d.Path(name), err)
	}
	defer func() { _ = unix.Close(top) }()
	tmp, err := tempName(top)
	if err != nil {
		d.prune(made)
		return res, fmt.Errorf("%s: %w", d.Path(name), err)
	}
	w := &writer{d: d, ctx: ctx, root: root, res: &res, p: p}
	err = w.write(top, tmp, rel, name)
	if ctx.Err() != nil {
		// Canceled too as the last entry was written, which is then
		// removed with the rest.
		err = ctx.Err()
	}
	if err == nil && res.Entries > 0 {
		if err = replace(top, tmp, base); err != nil {
			err = fmt.Errorf("%s: %w", d.Path(name), err)
		}
	}
	switch {
	case err != nil:
		_ = removeAll(top, tmp)
		d.prune(made)
	case res.Entries == 0:
		// Nothing written, as of a file that can't be read, which
		// leaves no directory made for it either.
		d.prune(made)
	}
	return res, err
}

// tempName returns a name not taken in fd, to write an entry under until
// it is whole.
func tempName(fd int) (string, error) {
	for {
		name := fmt.Sprintf(".binate-%012x", rand.Uint64()>>16)
		var st unix.Stat_t
		switch err := unix.Fstatat(fd, name, &st, unix.AT_SYMLINK_NOFOLLOW); {
		case errors.Is(err, unix.ENOENT):
			return name, nil
		case err != nil:
			return "", err
		}
	}
}

// replace puts tmp in fd in place of base, and then removes what base
// held, if anything. A directory can't be renamed over one that isn't
// empty, which base's is moved aside for, and back if tmp can't be put in
// its place. Each rename stays in fd, as Landlock refuses one between
// directories without a rule allowing it.
func replace(fd int, tmp, base string) error {
	var st unix.Stat_t
	old := ""
	switch err := unix.Fstatat(fd, base, &st, unix.AT_SYMLINK_NOFOLLOW); {
	case err == nil:
		if old, err = tempName(fd); err != nil {
			return err
		}
		if err := unix.Renameat(fd, base, fd, old); err != nil {
			return err
		}
	case !errors.Is(err, unix.ENOENT):
		return err
	}
	if err := unix.Renameat(fd, tmp, fd, base); err != nil {
		if old != "" {
			_ = unix.Renameat(fd, old, fd, base)
		}
		return err
	}
	if old != "" {
		// What is extracted is in place, whether or not this fails.
		_ = removeAll(fd, old)
	}
	return nil
}

// writer writes the entries of a side.
type writer struct {
	d    *Dir
	ctx  context.Context
	root source.Root
	res  *Result
	p    *Progress
}

// write writes the entry at rel of the side to base in the directory open
// as fd, shown as name.
func (w *writer) write(fd int, base, rel, name string) error {
	if err := w.ctx.Err(); err != nil {
		return err
	}
	e, err := w.root.Entry(rel, false)
	if err != nil {
		w.failed(rel, err)
		return nil
	}
	switch e.Mode & unix.S_IFMT {
	case unix.S_IFREG:
		err = w.file(fd, base, rel, e)
	case unix.S_IFDIR:
		err = w.dir(fd, base, rel, name, e)
	case unix.S_IFLNK:
		if err = unix.Symlinkat(e.Target, fd, base); err == nil {
			err = setTimes(fd, base, e)
		}
	default:
		w.res.Skipped = append(w.res.Skipped, rel)
		return nil
	}
	var re *readError
	var we *writeError
	switch {
	case errors.Is(err, context.Canceled):
		return err
	case errors.As(err, &we):
		// Of an entry in a directory, which names it.
		return err
	case errors.As(err, &re):
		// A file is left out, not written in part.
		_ = unix.Unlinkat(fd, base, 0)
		w.failed(rel, re.err)
		return nil
	case err != nil:
		return &writeError{path: w.d.Path(name), err: files.UnwrapPath(err)}
	}
	w.res.Entries++
	return nil
}

// failed says that the entry at rel could not be read, for err, named by
// its path as its side shows it.
func (w *writer) failed(rel string, err error) {
	w.res.Failed = append(w.res.Failed, fmt.Errorf("%s: %w", w.root.Path(rel), files.UnwrapPath(err)))
	w.p.failed.Add(1)
}

// file writes the regular file e at rel to base in fd.
func (w *writer) file(fd int, base, rel string, e source.Entry) error {
	w.p.current.Store(&rel)
	src, err := w.root.Open(rel, false)
	if err != nil {
		return &readError{err}
	}
	defer func() { _ = src.Close() }()
	out, err := unix.Openat(fd, base, unix.O_WRONLY|unix.O_CREAT|unix.O_EXCL|unix.O_NOFOLLOW|unix.O_CLOEXEC, w.perm(rel, e, 0o644))
	if err != nil {
		return err
	}
	f := os.NewFile(uintptr(out), base)
	defer func() { _ = f.Close() }()
	n, err := io.Copy(f, &ctxReader{ctx: w.ctx, r: src, p: w.p})
	if err != nil {
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if err := setTimes(fd, base, e); err != nil {
		return err
	}
	// Only now, as a file failing is removed.
	w.res.Bytes += n
	return nil
}

// dir writes the directory e at rel to base in fd, with what it holds,
// giving it its mode and time once they are written.
func (w *writer) dir(fd int, base, rel, name string, e source.Entry) error {
	// Writable until done, as a mode without it would refuse the entries.
	if err := unix.Mkdirat(fd, base, 0o700); err != nil {
		return err
	}
	sub, err := openDir(fd, base)
	if err != nil {
		return err
	}
	defer func() { _ = unix.Close(sub) }()
	names, err := w.root.ReadDir(rel)
	if err != nil {
		// Written with the names listed before the error, as of damage
		// after them, which a copy written before then keeps, or else
		// empty, as what it holds can't be known.
		w.failed(rel, err)
	}
	names = slices.Clone(names)
	slices.Sort(names)
	for _, n := range names {
		if w.d.isSelf(w.root, path.Join(rel, n)) {
			continue
		}
		if err := w.write(sub, n, path.Join(rel, n), name+"/"+n); err != nil {
			return err
		}
	}
	if err := unix.Fchmodat(fd, base, w.perm(rel, e, 0o755), 0); err != nil {
		return err
	}
	return setTimes(fd, base, e)
}

// perm returns the permissions e, at rel, is created with: its own,
// without setuid, setgid and sticky, or def if it records none, as the
// umask allows. Those of an entry on disk are its file's, as a work
// tree's entries have the modes git records, 0644 for a file of 0600.
func (w *writer) perm(rel string, e source.Entry, def uint32) uint32 {
	p := e.Mode & 0o777
	if e.Implied {
		p = def
	}
	if _, ok := w.root.(source.DiskRoot); ok {
		var st unix.Stat_t
		if unix.Lstat(w.root.Path(rel), &st) == nil && st.Mode&unix.S_IFMT == e.Mode&unix.S_IFMT {
			p = st.Mode & 0o777
		}
	}
	return p &^ w.d.umask
}

// mtime returns e's modification time, if it records one.
func mtime(e source.Entry) (time.Time, bool) {
	return e.Mtime, !e.Implied && !e.Mtime.IsZero()
}

// setTimes gives base in fd, not followed, the access and modification
// times of e's modification time, if it records one.
func setTimes(fd int, base string, e source.Entry) error {
	t, ok := mtime(e)
	if !ok {
		return nil
	}
	// From seconds, as nanoseconds since 1970 overflow before 1678 and
	// after 2262.
	ts := unix.Timespec{Sec: t.Unix(), Nsec: int64(t.Nanosecond())}
	return unix.UtimesNanoAt(fd, base, []unix.Timespec{ts, ts}, unix.AT_SYMLINK_NOFOLLOW)
}

// removeAll removes base in fd, a directory with all it holds, if there,
// whatever its mode.
func removeAll(fd int, base string) error {
	var st unix.Stat_t
	if err := unix.Fstatat(fd, base, &st, unix.AT_SYMLINK_NOFOLLOW); err != nil {
		if errors.Is(err, unix.ENOENT) {
			return nil
		}
		return err
	}
	if st.Mode&unix.S_IFMT != unix.S_IFDIR {
		return unix.Unlinkat(fd, base, 0)
	}
	if st.Mode&0o700 != 0o700 {
		// Made readable, writable and searchable, as one extracted of a
		// mode without may be, to remove what it holds.
		if err := unix.Fchmodat(fd, base, st.Mode&0o7777|0o700, 0); err != nil {
			return err
		}
	}
	dir, err := unix.Openat(fd, base, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return err
	}
	f := os.NewFile(uintptr(dir), base)
	defer func() { _ = f.Close() }()
	names, err := f.Readdirnames(-1)
	if err != nil {
		return err
	}
	for _, n := range names {
		if err := removeAll(dir, n); err != nil {
			return err
		}
	}
	return unix.Unlinkat(fd, base, unix.AT_REMOVEDIR)
}

// ctxReader reads r until ctx is done, adding what it reads to p.
type ctxReader struct {
	ctx context.Context
	r   io.Reader
	p   *Progress
}

func (c *ctxReader) Read(b []byte) (int, error) {
	if err := c.ctx.Err(); err != nil {
		return 0, err
	}
	n, err := c.r.Read(b)
	c.p.done.Add(int64(n))
	if err != nil && err != io.EOF {
		err = &readError{err}
	}
	return n, err
}
