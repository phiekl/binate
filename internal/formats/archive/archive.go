// SPDX-FileCopyrightText: 2026 Philip Eklöf
//
// SPDX-License-Identifier: MIT

// Package archive holds the entries of an archive, as a tar or zip file,
// placed as extracting it would place them, as a side of the comparison,
// their files' contents in a temporary file, or read from the archive
// where they are (see Root.Refer).
package archive

import (
	"bytes"
	"cmp"
	"container/list"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"golang.org/x/sys/unix"

	"pxy.se/go/binate/internal/files"
	"pxy.se/go/binate/internal/source"
	"pxy.se/go/binate/internal/stat"
)

// Reader reads an archive of one format from r, as a root shown as name,
// its files' contents written to blob after what it holds, and reports how
// far it has got to p if set. The archive is read from r as a stream, or
// through ReaderAt.
type Reader func(r io.Reader, blob *os.File, name string, p *Progress) (*Root, error)

// Format is a format of archives: how one is read, and how its start tells
// it from others, for an archive given without its format.
type Format struct {
	Read Reader
	// Detect reports whether the archive r reads from its start is of the
	// format, reading as little of it as it needs to tell, which may be
	// all of a compressed block. It fails if it can't tell, with a
	// DictLimitError of a stream over the dictionary limit.
	Detect func(r io.Reader) (bool, error)
	// Extension is what the names of its files end with, after a dot, if
	// not the format's name, as "efi" of UKIs.
	Extension string
	// Select, of a format of several archives in one, as an initrd's,
	// returns the Reader of those set selects, as "1" or "2-", or an error
	// if set is no selection. It is nil for a format of one archive.
	Select func(set string) (Reader, error)
}

// DetectLimit is the most of a pipe's start Format.Detect is given, kept
// to read the pipe from its start again.
const DetectLimit = 16 << 20

// Root is an archive as a side of the comparison, built as its entries
// are read, by Put, HardLink or Link and Store, then Finish. Its methods are safe
// for concurrent use once it is finished: it is not changed after.
type Root struct {
	name, format string
	blob         *os.File
	// base is where the root's space in the blob starts, after the roots
	// read into it before.
	base    int64
	entries map[string]*Entry
	// read tells this read of the archive from others (see ReadID).
	read *ReadID
	// prefix is the path in the archive of the directory the root is, as
	// Sub returns, or "".
	prefix string
	// follow reports whether a member is put through a symlink to target
	// put before it, to the directory it leads to, as extracting does.
	follow func(target string) bool
	// off is where the next file's contents go in the blob, and buf what
	// they are copied through. copied is how much of the root's space, from
	// its start, the archive was copied to, and its parts decompressed to
	// (see ReaderAt and Scratch).
	off, copied int64
	buf         []byte
	// stored is set once a file is stored, after which the start of the
	// root's space is no longer written (see ReaderAt and Scratch).
	stored bool
	// noModes and noOwners are set where some entry records no mode, or
	// no owner (see Unrecorded).
	noModes, noOwners bool
	// gitModes is set opposite a side of git (see SetGitModes).
	gitModes bool
	// stopper is the source given to ReaderAt, if a Stopper.
	stopper Stopper
	// src is the archive as given to ReaderAt where it is read in place,
	// a file or a file of another archive, and size its size. own is the
	// file's descriptor duplicated for entries referring to it, kept
	// open once the file given is closed, and shared with other roots of
	// the same file (see Refer). kept is set where
	// the archive was copied to the blob instead, and an entry refers to
	// the copy, which then stays.
	src  io.ReaderAt
	size int64
	own  *os.File
	kept bool
	// inPlace is set where an entry refers to the archive in place, and
	// status is the status of the file on disk it is in as it was read,
	// which tells whether Reload reads it again with reread.
	inPlace bool
	status  any
	reread  func(src io.Reader) (*Root, error)
	// extentBytes is the memory the extents of files referred to take
	// (see ExtentsFit), and later keeps the extents found of files
	// referred to later, of those read last (see ReferLater).
	extentBytes int64
	later       *laterCache
	// warnings are those of reading the archive (see Warn).
	warnings []string
	// keepDirs is set where a directory stays, empty too, in place of an
	// entry of another type (see KeepDirectories).
	keepDirs bool
}

// KeepDirectories keeps a directory, even an empty one, where a later
// entry of another type has its name, as unzip keeps it. Else only one
// with entries stays, as tar can't remove it.
func (r *Root) KeepDirectories() {
	r.keepDirs = true
}

// SetGitModes gives the entries the modes git records, as a directory
// has opposite a side of git (see source.GitModes).
func (r *Root) SetGitModes() {
	r.gitModes = true
}

// SetUnrecorded says whether some entry records no mode, or no owner:
// then none is compared, or shown, as none the archive records can be
// trusted to be what extracting it makes.
func (r *Root) SetUnrecorded(modes, owners bool) {
	r.noModes, r.noOwners = modes, owners
}

// Warn records a warning about the archive, as that reading left out part
// of it, said by text, which is shown once the sides are read, made a
// sentence.
func (r *Root) Warn(text string) {
	r.warnings = append(r.warnings, text)
}

// Warnings returns what Warn recorded.
func (r *Root) Warnings() []string {
	return r.warnings
}

// Unrecorded reports what SetUnrecorded set, for source.Recorder.
func (r *Root) Unrecorded() (modes, owners bool) {
	return r.noModes, r.noOwners
}

// SizedReaderAt is what can be read from at any offset, of a size, as a
// file of another archive.
type SizedReaderAt interface {
	io.ReaderAt
	Size() int64
}

// ReaderAt returns the archive in src to read from at any offset, as a
// format with its directory at its end is read, and its size: src itself
// if a regular file, or a SizedReaderAt, or else src copied to the start
// of the root's space in the blob, as a pipe. Files are then stored after
// it, and Finish frees its space. It must be called before any file is
// stored, and reports to p, if set, how much of the archive is read, each
// byte once. A src that is a Stopper is kept for Stopped.
func (r *Root) ReaderAt(src io.Reader, p *Progress) (io.ReaderAt, int64, error) {
	if p == nil {
		p = new(Progress)
	}
	if r.stored || r.off != r.base {
		return nil, 0, errOrder
	}
	r.stopper, _ = src.(Stopper)
	switch f := src.(type) {
	case *os.File:
		if info, err := f.Stat(); err == nil && info.Mode().IsRegular() {
			r.src, r.size, r.status = f, info.Size(), info.Sys()
			return p.CountAt(f), info.Size(), nil
		}
	case SizedReaderAt:
		r.src, r.size, r.status = f, f.Size(), backingStatus(f)
		return p.CountAt(f), f.Size(), nil
	}
	if r.buf == nil {
		r.buf = make([]byte, copyBuffer)
	}
	// Its blocks of zeros left as holes, as stored files' are, and those
	// at its end made by the blob's size.
	n, err := r.store(p.Count(src), r.base, r.buf)
	if err == nil {
		err = r.blob.Truncate(r.base + n)
	}
	var pathErr *fs.PathError
	switch {
	case errors.As(err, &pathErr) && (pathErr.Op == "write" || pathErr.Op == "truncate"):
		return nil, 0, fmt.Errorf("copying the archive to %s: %w", r.blob.Name(), pathErr.Err)
	case err != nil:
		return nil, 0, err
	}
	r.off, r.copied, r.size = r.base+n, n, n
	var ra io.ReaderAt = io.NewSectionReader(r.blob, r.base, n)
	if r.stopper != nil {
		ra = &stoppedAt{r: ra, s: r.stopper}
	}
	return ra, n, nil
}

// Stopped returns the error of the source given to ReaderAt once it is
// stopped, if a Stopper, for a format to stop going through its entries,
// or else nil.
func (r *Root) Stopped() error {
	if r.stopper == nil {
		return nil
	}
	return r.stopper.Stopped()
}

// Stopper is a source that can be stopped, as one whose reading is
// canceled, once Stopped returns an error. What ReaderAt copies of one
// fails to be read with that error too, and Root.Stopped returns it.
type Stopper interface {
	io.Reader
	Stopped() error
}

// stoppedAt reads r until s is stopped.
type stoppedAt struct {
	r io.ReaderAt
	s Stopper
}

func (s *stoppedAt) ReadAt(b []byte, off int64) (int, error) {
	if err := s.s.Stopped(); err != nil {
		return 0, err
	}
	return s.r.ReadAt(b, off)
}

// Scratch returns space in the blob to write from its start and read from,
// as a compressed part of an archive is decompressed to, after the archive
// copied there (see ReaderAt) and the space of Scratch before. One is
// written at a time, before any file is stored, and until the archive's
// source is stopped (see Stopped). Finish frees their space with the
// archive's.
func (r *Root) Scratch() *Scratch {
	return &Scratch{r: r, start: r.off}
}

// Scratch is space in the blob of a root (see Root.Scratch).
type Scratch struct {
	r           *Root
	start, size int64
}

func (s *Scratch) Write(b []byte) (int, error) {
	// A decompressor can write gigabytes for one read of the archive.
	if err := s.r.Stopped(); err != nil {
		return 0, err
	}
	// Else it would overwrite another's space, or stored files.
	if s.r.stored || s.r.off != s.start+s.size {
		return 0, errOrder
	}
	n, err := s.r.blob.WriteAt(b, s.start+s.size)
	s.size += int64(n)
	s.r.off, s.r.copied = s.start+s.size, s.start+s.size-s.r.base
	if err != nil {
		return n, fmt.Errorf("decompressing the archive to %s: %w", s.r.blob.Name(), files.UnwrapPath(err))
	}
	return n, nil
}

// ReadAt reads what was written, failing with io.EOF beyond it.
func (s *Scratch) ReadAt(b []byte, off int64) (int, error) {
	if off >= s.size {
		return 0, io.EOF
	}
	n, err := s.r.blob.ReadAt(b[:min(int64(len(b)), s.size-off)], s.start+off)
	if err == nil && n < len(b) {
		err = io.EOF
	}
	return n, err
}

// errOrder is of space at the root's start written out of the order of
// ReaderAt, Scratch and Store, which would overwrite what was written.
var errOrder = errors.New("archive space written out of order")

// New returns the root, empty, of an archive of format, as "tar", shown
// as name, whose files' contents are written to blob, after what it holds
// of the roots read into it before, which must be finished, and which
// Close closes. A member is put through a symlink put before it if follow
// reports true for its target (see FollowedByTar), or never if follow is
// nil.
func New(name, format string, blob *os.File, follow func(target string) bool) *Root {
	r := &Root{name: name, format: format, blob: blob, entries: map[string]*Entry{}, follow: follow, read: new(ReadID)}
	if info, err := blob.Stat(); err == nil {
		r.base = info.Size()
	}
	r.off = r.base
	r.entries[""] = implied()
	return r
}

// Entry is an entry of the archive, or a directory it implies, as one
// holding a file listed without its directory.
type Entry struct {
	// Stat is what the archive records of it, but for its links, which
	// Finish counts.
	Stat stat.Stat
	// children are a directory's entries by name as it is read, and names
	// the same once read. extracted counts those not marked as left out
	// (see Mark).
	children  map[string]struct{}
	names     []string
	extracted int
	// off is where a regular file's contents start in the blob, or in
	// src if set, the archive it refers to (see Refer).
	off int64
	src io.ReaderAt
	// links, shared by an entry and its hard links, counts their names in
	// the archive, or is nil for an entry with none. link is set for a
	// hard link not yet put, which counts once it is, and placed for an
	// entry in the tree, which a name counts for.
	links        *uint64
	link, placed bool
	// mark is set for an entry extracting leaves out (see Mark).
	mark bool
	// Err is why the entry can't be read, as a hard link to nothing.
	Err error
	// ListErr is why a directory's listing ends early, after the entries
	// it has, as of damage after them, which ReadDir returns with them.
	ListErr error
}

// ErrFollow is the error of following a symlink, which binate doesn't do
// in an archive.
var ErrFollow = errors.New("symlinks are not followed in an archive")

// NewBlob returns a temporary file in dir for the contents of an
// archive's files, with no name, so that it is gone once closed, even if
// binate is killed. Where the file system can't create one without a
// name, it is created with one, removed at once. The file's Name is dir.
func NewBlob(dir string) (*os.File, error) {
	fd, err := unix.Open(dir, unix.O_TMPFILE|unix.O_RDWR|unix.O_CLOEXEC, 0o600)
	if err == nil {
		return os.NewFile(uintptr(fd), dir), nil
	}
	if !errors.Is(err, unix.EOPNOTSUPP) && !errors.Is(err, unix.EISDIR) && !errors.Is(err, unix.EINVAL) {
		return nil, &os.PathError{Op: "create a temporary file in", Path: dir, Err: err}
	}
	f, err := os.CreateTemp(dir, ".binate-*")
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	if err := os.Remove(f.Name()); err != nil {
		return nil, err
	}
	fd, err = unix.FcntlInt(f.Fd(), unix.F_DUPFD_CLOEXEC, 0)
	if err != nil {
		return nil, &os.PathError{Op: "create a temporary file in", Path: dir, Err: err}
	}
	return os.NewFile(uintptr(fd), dir), nil
}

// Progress is how far reading an archive has got. Its methods may be
// called as it reads, from any goroutine.
type Progress struct {
	read, entries atomic.Int64
	current       atomic.Pointer[string]
	// size is the size of the archive's file that Total saw last, or nil.
	size atomic.Pointer[int64]
}

// Read returns how much of the archive has been read, as given, before
// it is decompressed.
func (p *Progress) Read() int64 {
	return p.read.Load()
}

// Total returns how much of the archive there is to read: the size of f,
// the file it is read from, which was size when it was opened and can change
// until it is read. Once f is closed, it is the size last seen. It is never
// less than what was read.
func (p *Progress) Total(f interface{ Stat() (fs.FileInfo, error) }, size int64) int64 {
	if info, err := f.Stat(); err == nil && info.Mode().IsRegular() {
		size = info.Size()
		p.size.Store(&size)
	} else if last := p.size.Load(); last != nil {
		size = *last
	}
	return max(size, p.read.Load())
}

// Entries returns the number of entries read.
func (p *Progress) Entries() int64 {
	return p.entries.Load()
}

// Current returns the path, as Root.Path gives it, of the entry being
// read, or "" before the first.
func (p *Progress) Current() string {
	if c := p.current.Load(); c != nil {
		return *c
	}
	return ""
}

// Begin counts an entry, as one being read, at path, as Root.Path gives
// it.
func (p *Progress) Begin(path string) {
	p.current.Store(&path)
	p.entries.Add(1)
}

// Count returns r, counting what is read from it as read of the archive.
func (p *Progress) Count(r io.Reader) io.Reader {
	return &counter{r: r, n: &p.read}
}

// CountAt returns r, counting what is read from it as read of the
// archive, each byte once, however often it is read, as archive/zip reads
// some again, for what is read not to exceed the archive's size.
func (p *Progress) CountAt(r io.ReaderAt) io.ReaderAt {
	return &counterAt{r: r, n: &p.read}
}

// counterAt counts the bytes read from r in n, each once.
type counterAt struct {
	r  io.ReaderAt
	n  *atomic.Int64
	mu sync.Mutex
	// read are the ranges read, from their starts to their ends, sorted
	// and apart.
	read [][2]int64
}

func (c *counterAt) ReadAt(b []byte, off int64) (int, error) {
	n, err := c.r.ReadAt(b, off)
	if n > 0 {
		c.n.Add(c.add(off, off+int64(n)))
	}
	return n, err
}

// add adds the range from start to end to those read, and returns how
// much of it wasn't.
func (c *counterAt) add(start, end int64) int64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	// The ranges it overlaps or touches, from i to j.
	i, _ := slices.BinarySearchFunc(c.read, start, func(r [2]int64, start int64) int { return cmp.Compare(r[1], start) })
	j, _ := slices.BinarySearchFunc(c.read, end, func(r [2]int64, end int64) int {
		if r[0] <= end {
			return -1
		}
		return 1
	})
	added := end - start
	merged := [2]int64{start, end}
	for _, r := range c.read[i:j] {
		added -= max(0, min(end, r[1])-max(start, r[0]))
		merged = [2]int64{min(merged[0], r[0]), max(merged[1], r[1])}
	}
	c.read = slices.Replace(c.read, i, j, merged)
	return added
}

// Count returns r, adding what is read from it to n.
func Count(r io.Reader, n *atomic.Int64) io.Reader {
	return &counter{r: r, n: n}
}

// counter counts the bytes read from r in n.
type counter struct {
	r io.Reader
	n *atomic.Int64
}

func (c *counter) Read(b []byte) (int, error) {
	n, err := c.r.Read(b)
	c.n.Add(int64(n))
	return n, err
}

// Close closes the blob, which frees it, with the space of every root
// read into it, and the archive's file if entries refer to it.
func (r *Root) Close() error {
	r.Abandon()
	return r.blob.Close()
}

// Abandon lets go of the archive's file, which entries referring to it
// hold, for a format whose reading fails after it has referred to the
// archive, as the root is never closed. It leaves the blob to the caller.
func (r *Root) Abandon() {
	if r.own != nil {
		release(r.own)
		r.own = nil
	}
}

// Refer makes e, a regular file of e.Stat.Size bytes, read its contents
// from the archive given to ReaderAt, at off, rather than from a copy
// stored in the blob, which would take as much space again: from the
// archive where ReaderAt reads it in place, or else from its copy in the
// blob, which then stays after Finish. A file archive, or a source
// reading one (see Filed), is read from a descriptor of its own, shared
// with other roots of the same file, which stays open with the root, and a
// source read until it is stopped, from what it reads (see Unstopped).
// Changes to that file after it is read are seen in e, unlike in files
// stored.
func (r *Root) Refer(e *Entry, off int64) error {
	if off < 0 {
		return fmt.Errorf("%d bytes at %d, before the archive's start", e.Stat.Size, off)
	}
	return r.ReferExtents(e, []Extent{{Off: off, Size: e.Stat.Size}})
}

// Extent is a part of a file's contents in an archive, of Size bytes at
// Off, or of zeros, not in the archive, at an Off of Hole.
type Extent struct {
	Off, Size int64
}

// Hole is the Off of an Extent of zeros.
const Hole = -1

// ReferExtents is Refer of a file whose contents are in parts, extents,
// in their order, of e.Stat.Size bytes in all, as a file of a file system
// in clusters. Its parts of zeros are made as they are read.
func (r *Root) ReferExtents(e *Entry, extents []Extent) error {
	pos, holes, err := checkExtents(extents, e.Stat.Size, r.size)
	if err != nil {
		return err
	}
	r.extentBytes += extentCost * int64(len(extents))
	if holes > 0 && holes == len(extents) {
		// Of zeros alone, read from nothing.
		e.src, e.off = &extentsAt{extents: extents, pos: pos}, 0
		return nil
	}
	src, base, err := r.referred()
	if err != nil {
		return err
	}
	if len(extents) <= 1 {
		e.src, e.off = src, base
		if len(extents) == 1 {
			e.off += extents[0].Off
		}
		return nil
	}
	x := r.extentsAt(src, base)
	x.extents, x.pos = extents, pos
	e.src, e.off = &x, 0
	return nil
}

// checkExtents checks the extents of a file of size bytes are of it and
// in an archive of archiveSize bytes, and returns where each starts in the
// file, and how many are of zeros.
func checkExtents(extents []Extent, size, archiveSize int64) ([]int64, int, error) {
	var total int64
	holes := 0
	for _, x := range extents {
		switch {
		case x.Size < 0 || x.Off != Hole && (x.Off < 0 || x.Off > archiveSize-x.Size):
			return nil, 0, fmt.Errorf("%d bytes at %d, beyond the archive's end", x.Size, x.Off)
		case x.Off == Hole:
			holes++
		}
		total += x.Size
	}
	if total != size {
		return nil, 0, fmt.Errorf("parts of %d bytes of a file of %d", total, size)
	}
	pos := make([]int64, len(extents))
	for i := 1; i < len(extents); i++ {
		pos[i] = pos[i-1] + extents[i-1].Size
	}
	return pos, holes, nil
}

// referred returns what a file referred to reads from, and where the
// archive starts in it: the archive where ReaderAt reads it in place, or
// nil of its copy in the blob, from the start of the root's space, which
// then stays (see Refer). One in place can be read again (see Reload).
func (r *Root) referred() (io.ReaderAt, int64, error) {
	src, err := r.readInPlace()
	if err != nil {
		return nil, 0, err
	}
	if src == nil {
		// Of the copy, from the start of the root's space in the blob,
		// which isn't backed by a file that may change.
		r.kept = true
		return nil, r.base, nil
	}
	return src, 0, nil
}

// extentsAt returns an extentsAt of no extents yet, reading what referred
// returned, src from base.
func (r *Root) extentsAt(src io.ReaderAt, base int64) extentsAt {
	if src == nil {
		return extentsAt{ra: r.blob, base: base}
	}
	return extentsAt{ra: src, base: base, backed: src}
}

// extentCost is the memory an extent of a file referred to takes, with
// where it starts in the file, and extentsBudget how much the extents of a
// root's files referred to should take, and again those ReferLater keeps.
const extentCost = 24

var extentsBudget int64 = 64 << 20

// ExtentsFit reports whether n more extents of files referred to take no
// more memory than they should, and no file has been referred to later. A
// format refers to a file of extents that don't with ReferLater instead,
// as a file system can have many files of the same clusters, each of
// millions of extents, which would take memory of their number. Once one
// has, the extents of the files after aren't found only to be dropped.
func (r *Root) ExtentsFit(n int) bool {
	return r.later == nil && r.extentBytes+extentCost*int64(n) <= extentsBudget
}

// ReferLater is ReferExtents of a file whose extents extents finds as it
// is read, of the archive from its start, src, rather than at once. The
// extents found are kept of the files read last, in as much memory as
// ExtentsFit allows those referred to at once, but always of the file
// read last, and found again once dropped. They are checked as
// ReferExtents checks them, and an error finding or checking them is one
// of reading the file.
func (r *Root) ReferLater(e *Entry, extents func(src io.ReaderAt) ([]Extent, error)) error {
	src, base, err := r.referred()
	if err != nil {
		return err
	}
	archive := src
	if src == nil {
		archive = io.NewSectionReader(r.blob, base, r.size)
	}
	if r.later == nil {
		r.later = &laterCache{list: list.New()}
	}
	size, archiveSize := e.Stat.Size, r.size
	e.src, e.off = &laterAt{
		cache:    r.later,
		template: r.extentsAt(src, base),
		find: func() ([]Extent, []int64, error) {
			x, err := extents(archive)
			if err != nil {
				return nil, nil, err
			}
			pos, _, err := checkExtents(x, size, archiveSize)
			return x, pos, err
		},
	}, 0
	return nil
}

// InPlace makes the root one read in place, as Refer does, where none of
// its entries refers to the archive, as a disk image with no partitions,
// for Reload to read it again once it has changed.
func (r *Root) InPlace() error {
	_, err := r.readInPlace()
	return err
}

// readInPlace returns what entries referring to the archive read from in
// place, as Refer describes, and marks the root as read in place, or nil
// if the archive was copied to the blob.
func (r *Root) readInPlace() (io.ReaderAt, error) {
	file, _ := r.src.(*os.File)
	if filed, ok := r.src.(Filed); ok {
		file = filed.File()
	}
	src := r.src
	if u, ok := src.(Unstopped); ok {
		src = u.Unstopped()
	}
	switch {
	case src == nil:
		return nil, nil
	case file != nil:
		if r.own == nil {
			own, err := hold(file)
			if err != nil {
				return nil, err
			}
			r.own = own
		}
		src = r.own
	}
	r.inPlace = true
	return src, nil
}

// laterCache keeps the extents found of files referred to later, of those
// read last before, within extentsBudget, but those of the file read last
// always. list holds the files whose extents it keeps, of the one read
// last at its back, and bytes is the memory their extents take.
type laterCache struct {
	mu    sync.Mutex
	list  *list.List
	bytes int64
}

// laterAt reads a file referred to later, finding its extents with find
// where cache doesn't keep them, as x, of what template reads.
type laterAt struct {
	cache    *laterCache
	template extentsAt
	find     func() ([]Extent, []int64, error)
	x        *extentsAt
	elem     *list.Element
}

// extents returns the extents of the file, kept or found.
func (l *laterAt) extents() (*extentsAt, error) {
	c := l.cache
	c.mu.Lock()
	defer c.mu.Unlock()
	if l.x != nil {
		c.list.MoveToBack(l.elem)
		return l.x, nil
	}
	extents, pos, err := l.find()
	if err != nil {
		return nil, err
	}
	x := l.template
	x.extents, x.pos = extents, pos
	l.x, l.elem = &x, c.list.PushBack(l)
	c.bytes += extentCost * int64(len(extents))
	for c.bytes > extentsBudget && c.list.Len() > 1 {
		old := c.list.Remove(c.list.Front()).(*laterAt)
		c.bytes -= extentCost * int64(len(old.x.extents))
		old.x, old.elem = nil, nil
	}
	return l.x, nil
}

func (l *laterAt) ReadAt(b []byte, off int64) (int, error) {
	x, err := l.extents()
	if err != nil {
		return 0, err
	}
	return x.ReadAt(b, off)
}

// Sys is that of the extents read (see extentsAt.Sys).
func (l *laterAt) Sys() any {
	return l.template.Sys()
}

// extentsAt reads a file's extents in ra, from base, as one, making those
// of zeros. backed is ra where it is read in place, for its status (see
// Backed).
type extentsAt struct {
	ra      io.ReaderAt
	base    int64
	extents []Extent
	// pos is where each extent starts in the file.
	pos    []int64
	backed io.ReaderAt
}

func (x *extentsAt) ReadAt(b []byte, off int64) (int, error) {
	read := 0
	// The extent off is in, the last that starts at off or before.
	i, _ := slices.BinarySearch(x.pos, off+1)
	for i--; len(b) > 0 && i >= 0 && i < len(x.extents); i++ {
		e, at := x.extents[i], off-x.pos[i]
		if at >= e.Size {
			continue
		}
		want := min(int64(len(b)), e.Size-at)
		if e.Off == Hole {
			clear(b[:want])
			read += int(want)
			b, off = b[want:], off+want
			continue
		}
		n, err := x.ra.ReadAt(b[:want], x.base+e.Off+at)
		read += n
		b, off = b[n:], off+int64(n)
		if int64(n) < want || (err != nil && err != io.EOF) {
			if err == nil || err == io.EOF {
				err = io.ErrUnexpectedEOF
			}
			return read, err
		}
	}
	if len(b) > 0 {
		return read, io.EOF
	}
	return read, nil
}

// Sys returns the status of the file the extents are read from in place,
// as it is now, or nil (see Backed).
func (x *extentsAt) Sys() any {
	switch s := x.backed.(type) {
	case *os.File:
		if info, err := s.Stat(); err == nil {
			return info.Sys()
		}
	case Backed:
		return s.Sys()
	}
	return nil
}

// Rereadable makes Reload read the root again with read, from its
// archive as it is then, as the format read it, where entries refer to
// it in place and the file on disk it is in has changed since.
func (r *Root) Rereadable(read func(src io.Reader) (*Root, error)) {
	r.reread = read
}

// Reload returns the root read again where Rereadable allows it, for
// source.Reloadable, as a disk image's partitions may have moved since, or
// else r. The directory a root of Sub is, opposite git too, is that of
// the root read again.
func (r *Root) Reload() (source.Root, error) {
	if r.reread == nil || !r.inPlace || r.status == nil {
		return r, nil
	}
	var base io.ReaderAt
	var size int64
	if r.own != nil {
		info, err := r.own.Stat()
		if err != nil {
			return nil, err
		}
		base, size = r.own, info.Size()
	} else {
		src := r.src
		if u, ok := src.(Unstopped); ok {
			src = u.Unstopped()
		}
		sized, ok := src.(SizedReaderAt)
		if !ok {
			return r, nil
		}
		base, size = sized, sized.Size()
	}
	if !changed(r.status, backingStatus(base)) {
		return r, nil
	}
	src := &rereadSource{SectionReader: io.NewSectionReader(base, 0, size)}
	src.file, _ = base.(*os.File)
	src.backed, _ = base.(Backed)
	root, err := r.reread(src)
	if err != nil {
		return nil, err
	}
	root.reread = r.reread
	if r.prefix != "" {
		sub, err := root.Sub(r.prefix)
		if err != nil {
			return nil, err
		}
		root = sub.(*Root)
	}
	root.gitModes = r.gitModes
	return root, nil
}

// rereadSource is an archive read again by Reload, in a section of the
// file it was read from, file, or of what else it was read from in place,
// which is backed by a file on disk.
type rereadSource struct {
	*io.SectionReader
	file   *os.File
	backed Backed
}

// File returns the file the archive is read from, if any, for Filed.
func (s *rereadSource) File() *os.File {
	return s.file
}

// Sys returns the status of the file on disk the archive is in, for
// Backed.
func (s *rereadSource) Sys() any {
	if s.backed == nil {
		return nil
	}
	return s.backed.Sys()
}

// backingStatus returns the status of the file on disk src reads in place,
// as fs.FileInfo.Sys gives it, or nil if none.
func backingStatus(src any) any {
	if filed, ok := src.(Filed); ok {
		if f := filed.File(); f != nil {
			src = f
		}
	}
	switch s := src.(type) {
	case *os.File:
		info, err := s.Stat()
		if err != nil {
			return nil
		}
		return info.Sys()
	case Unstopped:
		return backingStatus(s.Unstopped())
	case Backed:
		return s.Sys()
	}
	return nil
}

// changed reports whether the file on disk of status was, and now has,
// changed: another file, or of another size, modification or change
// time. One whose status can't be told now hasn't.
func changed(was, now any) bool {
	a, ok := was.(*syscall.Stat_t)
	b, ok2 := now.(*syscall.Stat_t)
	if !ok || !ok2 {
		return false
	}
	return a.Dev != b.Dev || a.Ino != b.Ino || a.Size != b.Size || a.Mtim != b.Mtim || a.Ctim != b.Ctim
}

// held are the descriptors duplicated of files archives are read from in
// place, one of each file, of its device and inode, shared by the roots
// read of it, as each version of an image opened again once changed, and
// how many hold each.
var held = struct {
	sync.Mutex
	files map[[2]uint64]*os.File
	count map[*os.File]int
}{files: map[[2]uint64]*os.File{}, count: map[*os.File]int{}}

// hold returns the descriptor of file held (see held), duplicated if none
// is yet.
func hold(file *os.File) (*os.File, error) {
	var st unix.Stat_t
	if err := unix.Fstat(int(file.Fd()), &st); err != nil {
		return nil, &os.PathError{Op: "stat", Path: file.Name(), Err: err}
	}
	id := [2]uint64{uint64(st.Dev), st.Ino} // Dev is uint32 on mips64
	held.Lock()
	defer held.Unlock()
	own := held.files[id]
	if own == nil {
		fd, err := unix.FcntlInt(file.Fd(), unix.F_DUPFD_CLOEXEC, 0)
		if err != nil {
			return nil, &os.PathError{Op: "duplicate", Path: file.Name(), Err: err}
		}
		own = os.NewFile(uintptr(fd), file.Name())
		held.files[id] = own
	}
	held.count[own]++
	return own, nil
}

// release closes own, held, once no root holds it.
func release(own *os.File) {
	held.Lock()
	defer held.Unlock()
	if held.count[own]--; held.count[own] > 0 {
		return
	}
	delete(held.count, own)
	for id, f := range held.files {
		if f == own {
			delete(held.files, id)
		}
	}
	_ = own.Close()
}

// Unstopped is a source given to ReaderAt that reads another until it is
// stopped, as reading an archive opened in the tree is when canceled:
// Unstopped returns that other, of the same offsets. Refer reads it, as an
// archive read whole is kept, and read from, after another being read with
// it is canceled.
type Unstopped interface {
	Unstopped() io.ReaderAt
}

// Filed is a source given to ReaderAt that reads a file from its start,
// as one read until it is stopped, which File returns, or nil if it reads
// none. Refer reads the file itself, as the source is closed with it.
type Filed interface {
	File() *os.File
}

// copyBuffer is how much of a file store reads at a time, and zeroBlock
// the blocks of zeros in it it leaves as holes.
const (
	copyBuffer = 1 << 20
	zeroBlock  = 64 << 10
)

// zeros is a block of zeros, to compare with.
var zeros = make([]byte, zeroBlock)

// Store copies the contents of e, a regular file, from src to the blob,
// after those stored before. An error reading src is returned as it is,
// and one writing the blob saying so. Blocks of zeros are left as holes,
// which take no space, as a sparse file's, which the archive would
// otherwise make take as much as it claims, however small itself.
func (r *Root) Store(e *Entry, src io.Reader) error {
	if r.buf == nil {
		r.buf = make([]byte, copyBuffer)
	}
	r.stored = true
	e.off = r.off
	n, err := r.store(src, r.off, r.buf)
	r.off += n
	return r.storeError(err)
}

// store copies from src to the blob at off, using buf, and returns how
// much it copied. It stops between chunks once Stopped returns an error,
// as src may be what isn't stopped, as the blob.
func (r *Root) store(src io.Reader, off int64, buf []byte) (int64, error) {
	var n int64
	for {
		if err := r.Stopped(); err != nil {
			return n, err
		}
		k, rerr := readFull(src, buf)
		for i := 0; i < k; {
			// Write the blocks up to the next of zeros at once.
			j := i
			for j < k && !bytes.Equal(buf[j:min(j+zeroBlock, k)], zeros[:min(zeroBlock, k-j)]) {
				j = min(j+zeroBlock, k)
			}
			if j > i {
				if _, err := r.blob.WriteAt(buf[i:j], off+n+int64(i)); err != nil {
					return n, err
				}
			}
			i = min(j+zeroBlock, k)
		}
		n += int64(k)
		switch {
		case rerr == io.EOF:
			return n, nil
		case rerr != nil:
			return n, rerr
		}
	}
}

// readFull reads from r until buf is full, r ends, with io.EOF, or an
// error, which it returns, unlike io.ReadFull, as it is.
func readFull(r io.Reader, buf []byte) (int, error) {
	n := 0
	for n < len(buf) {
		k, err := r.Read(buf[n:])
		n += k
		if err != nil {
			return n, err
		}
	}
	return n, nil
}

// storeError returns err of copying a file to the blob, which may be of
// reading the archive, or of writing the blob, saying where.
func (r *Root) storeError(err error) error {
	var pathErr *fs.PathError
	if err == nil || !errors.As(err, &pathErr) || pathErr.Op != "write" {
		return err
	}
	return fmt.Errorf("storing the archive's files in %s: %w", r.blob.Name(), pathErr.Err)
}

// Clean returns name, of an entry, as a path relative to the root, ""
// for the root itself, and false if it has a ".." in it, which each
// format takes as its tools do: tar refuses the entry, and unzip drops
// the "..". A leading "/" is dropped, as tar and unzip drop it
// extracting.
func Clean(name string) (string, bool) {
	name = strings.TrimLeft(name, "/")
	if slices.Contains(strings.Split(name, "/"), "..") {
		return "", false
	}
	rel := path.Clean(name)
	if rel == "." {
		rel = ""
	}
	return rel, true
}

// implied returns a directory the archive holds entries of but doesn't
// list, made with mode 0755 as tar and unzip make one, but recording
// none.
func implied() *Entry {
	return &Entry{Stat: stat.Stat{Mode: unix.S_IFDIR | 0o755, Implied: true}, children: map[string]struct{}{}}
}

// HardLink makes e, a hard link, the entry at target as read so far, as
// tar links to the file there when it extracts the link: of any type but
// a directory, which can't be linked to (see Link).
func (r *Root) HardLink(e *Entry, target string) {
	t, ok := r.resolve(target)
	if !ok || isDir(t) {
		e.Err = fmt.Errorf("a hard link to %s, where the archive has no file before it", target)
		return
	}
	Link(e, t)
}

// Link makes e a hard link to t, an entry put before it, its contents
// stored, however the format names it: by its path, as tar does (see
// HardLink), or else as by an inode number. Their names count the link,
// once Put puts it, and t's only while it is in the tree. A directory
// can't be linked to.
func Link(e, t *Entry) {
	switch {
	case isDir(t):
		e.Err = errors.New("a hard link to a directory")
		return
	case t.Err != nil:
		e.Err = t.Err
		return
	}
	if t.links == nil {
		t.links = new(uint64)
		if t.placed {
			*t.links = 1
		}
	}
	*e = *t
	e.link, e.placed = true, false
}

// maxSymlinks is how many symlinks walk follows, as Linux's 40, before it
// takes them for a loop.
const maxSymlinks = 40

// walk returns the path of the directory at rel, following symlinks on
// the way as extracting does, in the archive as read so far, and whether
// it is there: each part a directory, or a symlink that leads to one. A
// symlink that leads anywhere else, or nowhere, is no directory, and
// neither is one not followed (see New), nor one in a loop.
func (r *Root) walk(rel string) (string, bool) {
	hops := 0
	return r.walkFrom(rel, &hops)
}

// walkFrom is walk, counting the symlinks followed in hops, as one
// leads to another.
func (r *Root) walkFrom(rel string, hops *int) (string, bool) {
	if rel == "" {
		return "", true
	}
	dir, found := "", true
	for _, name := range strings.Split(rel, "/") {
		p := join(dir, name)
		e, ok := r.entries[p]
		switch {
		case !ok || e.mark:
			found = false
		case e.Stat.Mode&unix.S_IFMT == unix.S_IFLNK && r.follow != nil && r.follow(e.Stat.Target) && *hops < maxSymlinks:
			*hops++
			target := path.Join(dir, e.Stat.Target)
			if target == "." {
				target = ""
			}
			if to, ok := r.walkFrom(target, hops); ok {
				dir = to
				continue
			}
			found = false
		case !isDir(e):
			found = false
		}
		dir = p
	}
	return dir, found
}

// FollowedByTar reports whether a symlink to target is followed in
// extracting a tar archive, as GNU tar makes it at once: not to an
// absolute path, or through "..", which it makes only once all else is
// extracted, so that nothing extracted follows it, nor to nothing, as
// symlink(2) makes no symlink to "".
func FollowedByTar(target string) bool {
	return target != "" && !path.IsAbs(target) && !slices.Contains(strings.Split(target, "/"), "..")
}

// resolve returns the entry at rel, following symlinks in its directories
// but not at its end, as link(2) does tar's hard link (see walk).
func (r *Root) resolve(rel string) (*Entry, bool) {
	dir, ok := r.walk(dirOf(rel))
	if !ok {
		return nil, false
	}
	e, ok := r.entries[join(dir, path.Base(rel))]
	return e, ok
}

// Mark shows e, an entry extracting the archive leaves out, at rel, as
// one that can't be read, by e.Err, changing nothing else: in its
// directories as they are, through symlinks to them, or if one isn't
// there, as a directory in its place that can't be read either. Where an
// entry, or a file in place of a directory, is there, it isn't shown.
// Any entry put later takes its place, as does a directory for one in it.
func (r *Root) Mark(rel string, e *Entry) {
	if rel == "" {
		return
	}
	parts := strings.Split(rel, "/")
	dir := ""
	for i, name := range parts {
		p := join(dir, name)
		if _, ok := r.entries[p]; !ok {
			if i < len(parts)-1 {
				e = &Entry{Stat: stat.Stat{Mode: unix.S_IFDIR | 0o755, Implied: true}, Err: e.Err}
			}
			e.mark = true
			r.entries[dir].children[name] = struct{}{}
			r.entries[p] = e
			return
		}
		to, ok := r.walk(p)
		if i == len(parts)-1 || !ok {
			return
		}
		dir = to
	}
}

// Put adds e at rel, as extracting it would: in its directories, through
// symlinks to them (see walk), made if not listed before, in place of a
// file in their place, and in place of an entry at rel, but for a
// directory there. Another directory takes its place keeping its entries,
// and another type doesn't if it has any, or else if KeepDirectories was
// called.
func (r *Root) Put(rel string, e *Entry) {
	rel = r.place(rel)
	if old, ok := r.entries[rel]; ok {
		switch {
		case old.mark:
		case isDir(old) && isDir(e):
			old.Stat, old.Err, old.ListErr = e.Stat, e.Err, e.ListErr
			return
		case r.stays(rel, old):
			return
		}
		r.remove(rel)
	}
	if e.link {
		*e.links++
		e.link = false
	}
	if isDir(e) && e.children == nil {
		e.children = map[string]struct{}{}
	}
	r.addChild(rel)
	r.entries[rel] = e
	e.placed = true
}

// Puts reports whether Put puts e at rel, rather than leave what is there:
// if not, a file's contents needn't be stored.
func (r *Root) Puts(rel string, e *Entry) bool {
	rel = r.place(rel)
	old, ok := r.entries[rel]
	return !ok || old.mark || isDir(old) && isDir(e) || !r.stays(rel, old)
}

// place returns where Put puts an entry named rel: through symlinks to
// directories, else where the archive names it, a symlink or a file in
// the way replaced by a directory.
func (r *Root) place(rel string) string {
	// Without symlinks to follow, walk returns the path that it is given. It
	// takes long for a deep one, as it looks up each directory on the way.
	if rel == "" || r.follow == nil {
		return rel
	}
	dir, _ := r.walk(dirOf(rel))
	return join(dir, path.Base(rel))
}

// stays reports whether old, at rel, stays in place of an entry of
// another type: the root, which stays a directory, and a directory with
// entries extracted, as tar fails to replace one, not those marked as
// left out (see Mark), or any if KeepDirectories was called, as unzip
// fails to.
func (r *Root) stays(rel string, old *Entry) bool {
	if rel == "" || isDir(old) && r.keepDirs {
		return true
	}
	return isDir(old) && old.extracted > 0
}

// addChild adds the entry at rel, not marked, to its directory, made if
// missing (see dir).
func (r *Root) addChild(rel string) {
	parent := r.dir(dirOf(rel))
	parent.children[path.Base(rel)] = struct{}{}
	parent.extracted++
}

// dir returns the directory at rel, made if missing or in place of a
// file, and those it is in.
func (r *Root) dir(rel string) *Entry {
	if e, ok := r.entries[rel]; ok {
		if isDir(e) && !e.mark {
			return e
		}
		r.remove(rel)
	}
	e := implied()
	r.addChild(rel)
	r.entries[rel] = e
	return e
}

// remove removes the entry at rel, and what is beneath it if a directory.
func (r *Root) remove(rel string) {
	e, ok := r.entries[rel]
	if !ok {
		return
	}
	delete(r.entries, rel)
	e.placed = false
	if parent, ok := r.entries[dirOf(rel)]; ok {
		delete(parent.children, path.Base(rel))
		if !e.mark {
			parent.extracted--
		}
	}
	if e.links != nil {
		*e.links--
	}
	for name := range e.children {
		r.remove(join(rel, name))
	}
}

// join returns the path of name in the directory at rel.
func join(rel, name string) string {
	if rel == "" {
		return name
	}
	return rel + "/" + name
}

func isDir(e *Entry) bool {
	return e.Stat.Mode&unix.S_IFMT == unix.S_IFDIR
}

// Finish ends the blob after the files stored, and lists each
// directory's entries, and counts the links to each entry, as a file
// system would: a directory's from itself and those in it, a file's from
// each of its names.
func (r *Root) Finish() error {
	// Holes at the end are made by its size.
	if err := r.blob.Truncate(r.off); err != nil {
		return r.storeError(&fs.PathError{Op: "write", Path: r.blob.Name(), Err: files.UnwrapPath(err)})
	}
	start := r.base
	if r.kept {
		// Entries refer to the archive copied (see Refer).
		start += r.size
	}
	if end := r.base + r.copied; end > start {
		// The archive copied, and decompressed, is no longer needed: its
		// space is freed, where the file system can, as a hole.
		_ = unix.Fallocate(int(r.blob.Fd()), unix.FALLOC_FL_PUNCH_HOLE|unix.FALLOC_FL_KEEP_SIZE, start, end-start)
	}
	r.finish()
	return nil
}

func (r *Root) finish() {
	for rel, e := range r.entries {
		switch {
		case isDir(e):
			e.Stat.Nlink = 2
			e.names = make([]string, 0, len(e.children))
			for name := range e.children {
				e.names = append(e.names, name)
				if child := r.entries[join(rel, name)]; isDir(child) && !child.mark {
					e.Stat.Nlink++
				}
			}
			slices.Sort(e.names)
		case e.links != nil:
			e.Stat.Nlink = *e.links
		default:
			e.Stat.Nlink = 1
		}
	}
	for _, e := range r.entries {
		e.children = nil
	}
}

// dirOf returns the directory of rel, "" for the root.
func dirOf(rel string) string {
	if i := strings.LastIndexByte(rel, '/'); i >= 0 {
		return rel[:i]
	}
	return ""
}

// Path returns the path of the entry at rel as the archive's name, a
// colon and its path in the archive, or the name for the archive's root.
func (r *Root) Path(rel string) string {
	if full := r.key(rel); full != "" {
		return r.name + ":" + full
	}
	return r.name
}

// key returns the path in the archive of the entry at rel.
func (r *Root) key(rel string) string {
	switch {
	case r.prefix == "":
		return rel
	case rel == "":
		return r.prefix
	}
	return r.prefix + "/" + rel
}

// Sub returns the directory at rel as a root, for source.Subtree,
// sharing the entries, which it doesn't change.
func (r *Root) Sub(rel string) (source.Root, error) {
	e, err := r.lookup("open", rel)
	if err != nil {
		return nil, err
	}
	if !isDir(e) {
		return nil, r.pathError("open", rel, unix.ENOTDIR)
	}
	sub := *r
	sub.prefix = r.key(rel)
	return &sub, nil
}

// ReadID tells a read of an archive from another, of the same archive
// too. Its field only keeps two from being the same pointer.
type ReadID struct{ _ byte }

// ReadID returns what tells this read of the archive from others, the
// same for the directories Sub returns and copies made of the root, as
// for a file of it to be told from one of the archive read again.
func (r *Root) ReadID() *ReadID {
	return r.read
}

// Archive names the format, for source.Archive.
func (r *Root) Archive() string { return r.format }

// fileMode returns the permissions of a regular file of mode as Stat
// gives them, as an fs.FileMode, with setuid, setgid and sticky.
func (r *Root) fileMode(mode uint32) fs.FileMode {
	if r.gitModes {
		mode = source.GitMode(mode)
	}
	m := fs.FileMode(mode & 0o777)
	for _, bit := range []struct {
		unix uint32
		fs   fs.FileMode
	}{{unix.S_ISUID, fs.ModeSetuid}, {unix.S_ISGID, fs.ModeSetgid}, {unix.S_ISVTX, fs.ModeSticky}} {
		if mode&bit.unix != 0 {
			m |= bit.fs
		}
	}
	return m
}

func (r *Root) pathError(op, rel string, err error) error {
	return &fs.PathError{Op: op, Path: r.Path(rel), Err: err}
}

// lookup returns the entry at rel.
func (r *Root) lookup(op, rel string) (*Entry, error) {
	e, ok := r.entries[r.key(rel)]
	switch {
	case !ok:
		return nil, r.pathError(op, rel, unix.ENOENT)
	case e.Err != nil:
		return nil, r.pathError(op, rel, e.Err)
	}
	return e, nil
}

func (r *Root) Entry(rel string, follow bool) (source.Entry, error) {
	e, err := r.lookup("lstat", rel)
	if err != nil {
		return source.Entry{}, err
	}
	if follow && e.Stat.Mode&unix.S_IFMT == unix.S_IFLNK {
		return source.Entry{}, r.pathError("stat", rel, ErrFollow)
	}
	st := e.Stat
	if r.gitModes {
		st.Mode = source.GitMode(st.Mode)
	}
	return source.Entry{
		Mode: st.Mode, Size: st.Size, Uid: st.Uid, Gid: st.Gid, Rdev: st.Rdev,
		Mtime: st.Mtime, MtimePrecision: st.MtimePrecision, Target: st.Target,
		Implied: st.Implied, Note: st.Note,
	}, nil
}

func (r *Root) Stat(rel string) (*stat.Stat, error) {
	e, err := r.lookup("lstat", rel)
	if err != nil {
		return nil, err
	}
	st := e.Stat
	if r.gitModes {
		st.Mode = source.GitMode(st.Mode)
	}
	return &st, nil
}

func (r *Root) ReadDir(rel string) ([]string, error) {
	e, err := r.lookup("open", rel)
	if err != nil {
		return nil, err
	}
	if !isDir(e) {
		return nil, r.pathError("open", rel, unix.ENOTDIR)
	}
	if e.ListErr != nil {
		return e.names, r.pathError("readdir", rel, e.ListErr)
	}
	return e.names, nil
}

func (r *Root) Open(rel string, follow bool) (source.File, error) {
	e, err := r.lookup("open", rel)
	if err != nil {
		return nil, err
	}
	switch e.Stat.Mode & unix.S_IFMT {
	case unix.S_IFREG:
	case unix.S_IFLNK:
		if follow {
			return nil, r.pathError("open", rel, ErrFollow)
		}
		return nil, r.pathError("open", rel, files.ErrNotRegular)
	default:
		return nil, r.pathError("open", rel, files.ErrNotRegular)
	}
	info := fileInfo{name: path.Base(r.Path(rel)), size: e.Stat.Size, mode: r.fileMode(e.Stat.Mode), mtime: e.Stat.Mtime}
	var src io.ReaderAt = r.blob
	if e.src != nil {
		src = e.src
	}
	f := &file{SectionReader: io.NewSectionReader(src, e.off, e.Stat.Size), info: info}
	switch s := e.src.(type) {
	case *os.File:
		f.backing = func() any {
			if info, err := s.Stat(); err == nil {
				return info.Sys()
			}
			return nil
		}
	case Backed:
		f.backing = s.Sys
	}
	return f, nil
}

// Backed is a source read in place that reads a file on disk, which may
// change, as a partition of a disk image in a file: Sys returns that
// file's status as it is now, as fs.FileInfo.Sys does, or nil if it reads
// none. A file of an archive read from it is Backed too.
type Backed interface {
	Sys() any
}

// file is a regular file of the archive, open for reading. backing, if
// set, returns the status of the file on disk it is read from in place.
type file struct {
	*io.SectionReader
	info    fileInfo
	backing func() any
}

// Stat returns what the archive records of the file, and as its Sys the
// status of the file on disk it is read from in place, if any, as it is
// now, which tells whether it has changed since.
func (f *file) Stat() (fs.FileInfo, error) {
	info := f.info
	info.sys = f.Sys()
	return info, nil
}

// Sys returns the status of the file on disk f is read from in place, as
// it is now, or nil (see Backed).
func (f *file) Sys() any {
	if f.backing == nil {
		return nil
	}
	return f.backing()
}

// Close does nothing: the blob stays open for the root.
func (f *file) Close() error { return nil }

// fileInfo describes a regular file of the archive.
type fileInfo struct {
	name  string
	size  int64
	mode  fs.FileMode
	mtime time.Time
	sys   any
}

func (fi fileInfo) Name() string       { return fi.name }
func (fi fileInfo) Size() int64        { return fi.size }
func (fi fileInfo) Mode() fs.FileMode  { return fi.mode }
func (fi fileInfo) ModTime() time.Time { return fi.mtime }
func (fi fileInfo) IsDir() bool        { return false }
func (fi fileInfo) Sys() any           { return fi.sys }

var (
	_ source.Archive    = (*Root)(nil)
	_ source.Recorder   = (*Root)(nil)
	_ source.Subtree    = (*Root)(nil)
	_ source.Reloadable = (*Root)(nil)
	_ source.File       = (*file)(nil)
	_ Backed            = (*file)(nil)
)
