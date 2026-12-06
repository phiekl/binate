// SPDX-FileCopyrightText: 2026 Philip Eklöf
//
// SPDX-License-Identifier: MIT

// Package fat reads a FAT file system, FAT12, FAT16 or FAT32, as of an EFI
// system partition, as a side of the comparison, as Linux's vfat mounts
// it. Its files are read where they are rather than copied (see
// archive.Root.ReferExtents).
package fat

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"strings"
	"sync"
	"time"

	"golang.org/x/sys/unix"
	"pxy.se/go/fatfs"

	"pxy.se/go/binate/internal/formats/archive"
	"pxy.se/go/binate/internal/stat"
)

// Read reads the FAT file system in r, as a root shown as name: of a file
// where it is, and anything else, as a pipe, copied to blob first (see
// archive.Root.ReaderAt), its files read from there. Close closes blob.
// If p is set, Read reports to it how far it has got. A file or directory
// the file system's damage keeps from being read, as a cluster chain that
// breaks, is shown as one that can't be read.
func Read(r io.Reader, blob *os.File, name string, p *archive.Progress) (_ *archive.Root, err error) {
	if p == nil {
		p = new(archive.Progress)
	}
	root := archive.New(name, "fat", blob, nil)
	defer func() {
		if err != nil {
			root.Abandon()
		}
	}()
	ra, size, err := root.ReaderAt(r, p)
	if err != nil {
		return nil, err
	}
	if size == 0 {
		// As from a command that failed before writing anything.
		return nil, errors.New("empty, not a FAT file system")
	}
	fsys, err := fatfs.Open(io.NewSectionReader(ra, 0, size))
	if err != nil {
		return nil, err
	}
	// Linux gives every entry the same owner and modes, of how the file
	// system is mounted, but a read-only file's, which its attributes
	// show.
	root.SetUnrecorded(true, true)
	dir, err := fsys.Open(".")
	if err != nil {
		return nil, err
	}
	rd := &reader{root: root, p: p, size: size, dirs: map[uint32]string{}}
	if err := rd.dir(dir, ""); err != nil {
		return nil, err
	}
	// Read again once changed, with no files too.
	if err := root.InPlace(); err != nil {
		return nil, err
	}
	if err := root.Finish(); err != nil {
		return nil, err
	}
	return root, nil
}

// reader reads the entries of a file system of size bytes into root.
// dirs are the directories read, by their first clusters, to tell one the
// file system has at two paths, which is read once. kept is the file
// system opened again on the archive as root keeps it, once a file is
// referred to later (see later).
type reader struct {
	root *archive.Root
	p    *archive.Progress
	size int64
	dirs map[uint32]string

	once    sync.Once
	kept    *fatfs.FS
	keptErr error
}

// dir adds the open directory f, at rel, and its entries.
func (rd *reader) dir(f fs.File, rel string) error {
	defer func() { _ = f.Close() }()
	info, err := f.Stat()
	if err != nil {
		return err
	}
	st := info.Sys().(*fatfs.Stat)
	e := newEntry(st, path.Base(rel), rel == "")
	if prev, ok := rd.dirs[st.Cluster]; ok && rel != "" {
		e.Err = fmt.Errorf("the same directory as %s, which the file system has at two paths", rd.root.Path(prev))
		rd.root.Put(rel, e)
		return nil
	}
	rd.dirs[st.Cluster] = rel
	children, err := f.(fs.ReadDirFile).ReadDir(-1)
	if err != nil {
		if !unreadable(err) {
			return err
		}
		e.Err = unwrap(err)
	}
	rd.root.Put(rel, e)
	for _, child := range children {
		if err := rd.entry(child.(*fatfs.DirEntry), path.Join(rel, child.Name())); err != nil {
			return err
		}
	}
	return nil
}

// entry adds the entry d at rel.
func (rd *reader) entry(d *fatfs.DirEntry, rel string) error {
	if err := rd.root.Stopped(); err != nil {
		return err
	}
	rd.p.Begin(rd.root.Path(rel))
	f, err := d.Open()
	switch {
	case unreadable(err):
		// One Linux lists but can't look up, as a directory whose chain
		// breaks, or an entry of no short name.
		e := &archive.Entry{Stat: stat.Stat{Mode: unix.S_IFREG | 0o644, Implied: true}, Err: unwrap(err)}
		if d.IsDir() {
			e.Stat.Mode = unix.S_IFDIR | 0o755
		}
		rd.root.Put(rel, e)
		return nil
	case err != nil:
		return fmt.Errorf("%s: %w", rel, err)
	case d.IsDir():
		return rd.dir(f, rel)
	}
	defer func() { _ = f.Close() }()
	info, err := f.Stat()
	if err != nil {
		return err
	}
	st := info.Sys().(*fatfs.Stat)
	e := newEntry(st, d.Name(), false)
	if !rd.root.ExtentsFit(1) {
		return rd.referLater(e, st, rel)
	}
	extents, err := d.Extents()
	switch {
	case unreadable(err):
		e.Err = unwrap(err)
	case err != nil:
		return fmt.Errorf("%s: %w", rel, err)
	default:
		parts := parts(extents)
		for _, x := range extents {
			if x.Offset >= 0 && x.Offset+x.Size > rd.size {
				// Of an image cut short, which Linux fails to read
				// too.
				e.Err = errBeyond
			}
		}
		if e.Err == nil && !rd.root.ExtentsFit(len(parts)) {
			return rd.referLater(e, st, rel)
		}
		if e.Err == nil {
			if err := rd.root.ReferExtents(e, parts); err != nil {
				return fmt.Errorf("%s: %w", rel, err)
			}
		}
	}
	rd.root.Put(rel, e)
	return nil
}

// referLater adds e at rel, of st, whose extents are found as it is read
// (see later).
func (rd *reader) referLater(e *archive.Entry, st *fatfs.Stat, rel string) error {
	if err := rd.root.ReferLater(e, rd.later(st.Cluster, st.Size)); err != nil {
		return fmt.Errorf("%s: %w", rel, err)
	}
	rd.root.Put(rel, e)
	return nil
}

// parts returns the extents of the archive of a file's extents, those of
// zeros, of a file of no clusters, as Linux reads it, made as they are
// read.
func parts(extents []fatfs.Extent) []archive.Extent {
	parts := make([]archive.Extent, len(extents))
	for i, x := range extents {
		parts[i] = archive.Extent{Off: x.Offset, Size: x.Size}
		if x.Offset < 0 {
			parts[i].Off = archive.Hole
		}
	}
	return parts
}

// later returns what finds the extents of a file of its first cluster and
// size as it is read, once the files referred to take as much memory as
// they should (see archive.Root.ReferLater), as an image can have many
// files of the same clusters, each of many extents. They are found on the
// file system opened again on the archive as the root keeps it, as the
// one read may be stopped.
func (rd *reader) later(cluster uint32, size int64) func(io.ReaderAt) ([]archive.Extent, error) {
	return func(src io.ReaderAt) ([]archive.Extent, error) {
		rd.once.Do(func() {
			rd.kept, rd.keptErr = fatfs.Open(io.NewSectionReader(src, 0, rd.size))
		})
		if rd.keptErr != nil {
			return nil, rd.keptErr
		}
		extents, err := rd.kept.FileExtents(cluster, size)
		if err != nil {
			return nil, unwrap(err)
		}
		return parts(extents), nil
	}
}

// unreadable reports whether err is of damage to the file system, or of
// its image cut short, which keeps an entry from being read, as on Linux,
// rather than of reading the image, as its being stopped.
func unreadable(err error) bool {
	return errors.Is(err, fatfs.ErrCorrupt) || errors.Is(err, io.ErrUnexpectedEOF)
}

// errBeyond is the error of an entry of an image cut short.
var errBeyond = errors.New("beyond the end of the image")

// unwrap returns err without the path fatfs gives it, as the tree shows
// the entry's own, and of an image cut short, says so.
func unwrap(err error) error {
	if errors.Is(err, io.ErrUnexpectedEOF) {
		return errBeyond
	}
	var pathErr *fs.PathError
	if errors.As(err, &pathErr) {
		return pathErr.Err
	}
	return err
}

// newEntry returns an archive entry of what the file system records of
// an entry, of name: of the root, nothing.
func newEntry(st *fatfs.Stat, name string, root bool) *archive.Entry {
	// The file system records no mode, but the read-only attribute,
	// which the details show. An entry gets the mode of one an archive
	// records none of, which extraction gives it, rather than Linux's,
	// which makes every file executable.
	e := &archive.Entry{Stat: stat.Stat{Mode: unix.S_IFREG | 0o644, Size: st.Size}}
	if st.Mode.IsDir() {
		// A directory's size is of its clusters, which aren't compared.
		e.Stat.Mode, e.Stat.Size = unix.S_IFDIR|0o755, 0
	}
	if root {
		e.Stat.Implied = true
		return e
	}
	// The modification time is recorded to two seconds, the access time
	// as a date, and Linux gives the modification time as the change
	// time.
	e.Stat.Mtime, e.Stat.MtimePrecision = st.Mtime, 2*time.Second
	e.Stat.Ctime, e.Stat.Atime, e.Stat.Btime = st.Mtime, st.Atime, st.Btime
	e.Stat.Details = details(st, name)
	return e
}

// attrNames are the names of the attributes shown, in the order shown.
var attrNames = []struct {
	attr byte
	name string
}{
	{fatfs.AttrReadOnly, "read-only"},
	{fatfs.AttrHidden, "hidden"},
	{fatfs.AttrSystem, "system"},
	{fatfs.AttrArchive, "archive"},
}

// details returns what the file system records of an entry of name
// besides, for the panel: its short name, where name is its long name,
// and its attributes, or none.
func details(st *fatfs.Stat, name string) []stat.Detail {
	var d []stat.Detail
	if st.ShortName != name {
		d = append(d, stat.Detail{Label: "short", Value: st.ShortName})
	}
	var attrs []string
	for _, a := range attrNames {
		if st.Attr&a.attr != 0 {
			attrs = append(attrs, a.name)
		}
	}
	// Always, as a detail opposite none isn't compared.
	value := "none"
	if len(attrs) > 0 {
		value = strings.Join(attrs, ", ")
	}
	return append(d, stat.Detail{Label: "attrs", Value: value})
}

// Detect reports whether r is a FAT file system, by its boot sector.
func Detect(r io.Reader) (bool, error) {
	head, _ := io.ReadAll(io.LimitReader(r, 512))
	return fatfs.Detect(head), nil
}
