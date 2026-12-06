// SPDX-FileCopyrightText: 2026 Philip Eklöf
//
// SPDX-License-Identifier: MIT

// Package iso reads an ISO 9660 image, as of a CD or DVD, with its Rock
// Ridge or Joliet names, as a side of the comparison, as Linux's isofs
// mounts it. Its files are read where they are rather than copied (see
// archive.Root.ReferExtents), but those compressed with zisofs, which are
// decompressed into the blob.
package iso

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"time"

	"golang.org/x/sys/unix"
	"pxy.se/go/iso9660"

	"pxy.se/go/binate/internal/formats/archive"
	"pxy.se/go/binate/internal/stat"
)

// Read reads the ISO 9660 image in r, as a root shown as name: of a file
// where it is, and anything else, as a pipe, copied to blob first (see
// archive.Root.ReaderAt), its files read from there, and those compressed
// with zisofs stored in blob after. Close closes blob. If p is set, Read
// reports to it how far it has got. An entry the image's damage keeps
// from being read, as a directory record cut short, is shown as one that
// can't be read.
func Read(r io.Reader, blob *os.File, name string, p *archive.Progress) (_ *archive.Root, err error) {
	if p == nil {
		p = new(archive.Progress)
	}
	root := archive.New(name, "iso", blob, nil)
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
		return nil, errors.New("empty, not an ISO 9660 image")
	}
	fsys, err := iso9660.Open(io.NewSectionReader(ra, 0, size))
	if err != nil {
		return nil, err
	}
	rd := &reader{root: root, p: p, size: size, rock: fsys.RockRidge(), dirs: map[uint64]string{}}
	if !rd.rock {
		// Linux gives every entry of an image of no Rock Ridge the same
		// owner and mode, of how it is mounted.
		root.SetUnrecorded(true, true)
	}
	dir, err := fsys.Open(".")
	if err != nil {
		return nil, err
	}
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

// reader reads the entries of an image of size bytes into root, of Rock
// Ridge's modes and owners where rock is set. dirs are the directories
// read, by their inode numbers, to tell one the image has at two paths,
// which is read once.
type reader struct {
	root *archive.Root
	p    *archive.Progress
	size int64
	rock bool
	dirs map[uint64]string
}

// dir adds the open directory f, at rel, and its entries.
func (rd *reader) dir(f fs.File, rel string) error {
	defer func() { _ = f.Close() }()
	info, err := f.Stat()
	if err != nil {
		return err
	}
	st := info.Sys().(*iso9660.Stat)
	e := rd.newEntry(st, rel == "")
	if prev, ok := rd.dirs[st.Ino]; ok && rel != "" {
		e.Err = fmt.Errorf("the same directory as %s, which the image has at two paths", rd.root.Path(prev))
		rd.root.Put(rel, e)
		return nil
	}
	rd.dirs[st.Ino] = rel
	children, err := f.(fs.ReadDirFile).ReadDir(-1)
	if err != nil {
		if !unreadable(err) {
			return err
		}
		// Listed up to the damage, as Linux lists it.
		e.ListErr = unwrap(err)
	}
	rd.root.Put(rel, e)
	seen := make(map[string]bool, len(children))
	for _, child := range children {
		if seen[child.Name()] {
			// A name listed twice, as of Joliet names that differ in
			// their dots at the end, is looked up as the first of it,
			// as Linux looks it up, which is the one shown.
			continue
		}
		seen[child.Name()] = true
		if err := rd.entry(child.(*iso9660.DirEntry), path.Join(rel, child.Name())); err != nil {
			return err
		}
	}
	return nil
}

// entry adds the entry d at rel.
func (rd *reader) entry(d *iso9660.DirEntry, rel string) error {
	if err := rd.root.Stopped(); err != nil {
		return err
	}
	rd.p.Begin(rd.root.Path(rel))
	f, err := d.Open()
	switch {
	case unreadable(err):
		// One Linux lists but fails to read, as of a file type it
		// doesn't know.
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
	st := info.Sys().(*iso9660.Stat)
	e := rd.newEntry(st, false)
	switch {
	case info.Mode()&fs.ModeSymlink != 0:
		target, err := io.ReadAll(f)
		switch {
		case unreadable(err):
			e.Err = unwrap(err)
		case err != nil:
			return fmt.Errorf("%s: %w", rel, err)
		}
		e.Stat.Target = string(target)
	case !info.Mode().IsRegular():
	case st.Interleaved:
		e.Err = errors.New("recorded in interleaved units, which binate doesn't read, and Linux reads as empty")
	case st.Compressed:
		if err := rd.store(e, f, rel); err != nil {
			return err
		}
	default:
		if err := rd.refer(e, d, f, rel); err != nil {
			return err
		}
	}
	rd.root.Put(rel, e)
	return nil
}

// refer makes e read the data of the file d, open as f, where it is in
// the image, or where its parts take more memory than they should, from
// a copy stored in the blob.
func (rd *reader) refer(e *archive.Entry, d *iso9660.DirEntry, f fs.File, rel string) error {
	extents, err := d.Extents()
	switch {
	case unreadable(err):
		// Of a section of the file Linux can't map.
		e.Err = unwrap(err)
		return nil
	case err != nil:
		return fmt.Errorf("%s: %w", rel, err)
	}
	parts := make([]archive.Extent, len(extents))
	for i, x := range extents {
		if x.Offset+x.Size > rd.size {
			// Of an image cut short, which Linux fails to read too.
			e.Err = errBeyond
			return nil
		}
		parts[i] = archive.Extent{Off: x.Offset, Size: x.Size}
	}
	if !rd.root.ExtentsFit(len(parts)) {
		// Of a file of several sections, as of more than 4 GiB, among
		// many.
		return rd.store(e, f, rel)
	}
	if err := rd.root.ReferExtents(e, parts); err != nil {
		return fmt.Errorf("%s: %w", rel, err)
	}
	return nil
}

// store stores the data of the file open as f in the blob, as of one
// decompressed.
func (rd *reader) store(e *archive.Entry, f fs.File, rel string) error {
	err := rd.root.Store(e, f)
	switch {
	case unreadable(err):
		e.Err = unwrap(err)
	case err != nil:
		return fmt.Errorf("%s: %w", rel, err)
	}
	return nil
}

// unreadable reports whether err is of damage to the image, or of its
// being cut short, which keeps an entry from being read, as on Linux,
// rather than of reading the image, as its being stopped.
func unreadable(err error) bool {
	return errors.Is(err, iso9660.ErrCorrupt) || errors.Is(err, io.ErrUnexpectedEOF)
}

// errBeyond is the error of an entry of an image cut short.
var errBeyond = errors.New("beyond the end of the image")

// unwrap returns err without the path iso9660 gives it, as the tree shows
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

// newEntry returns an archive entry of what the image records of an
// entry, of root: the root directory.
func (rd *reader) newEntry(st *iso9660.Stat, root bool) *archive.Entry {
	e := &archive.Entry{Stat: stat.Stat{Mode: st.UnixMode, Size: st.Size, Uid: st.UID, Gid: st.GID}}
	if !rd.rock {
		// Of no Rock Ridge, Linux makes every file executable. An entry
		// gets the mode of one an archive records none of, which
		// extraction gives it, but keeps its type, as of a Rock Ridge
		// entry of an image that doesn't announce them.
		e.Stat.Mode, e.Stat.Uid, e.Stat.Gid = st.UnixMode&unix.S_IFMT|0o644, 0, 0
		switch st.Mode.Type() {
		case fs.ModeDir:
			e.Stat.Mode |= 0o755
		case fs.ModeSymlink:
			e.Stat.Mode |= 0o777
		}
	}
	if st.Mode.IsDir() {
		// A directory's size is of its records' blocks, which aren't
		// compared.
		e.Stat.Size = 0
	}
	if root && !rd.rock {
		e.Stat.Implied = true
		return e
	}
	switch st.Mode.Type() {
	case fs.ModeDevice, fs.ModeDevice | fs.ModeCharDevice:
		e.Stat.Rdev = unix.Mkdev(st.Major, st.Minor)
	}
	// Recorded to the second, or to the hundredth of one in Rock Ridge's
	// long form, which is rarely written.
	e.Stat.Mtime, e.Stat.MtimePrecision = st.Mtime, time.Second
	e.Stat.Ctime, e.Stat.Atime, e.Stat.Btime = st.Ctime, st.Atime, st.Btime
	e.Stat.Details = details(st)
	return e
}

// details returns what the image records of an entry besides, for the
// panel: whether its record hides it, and its compression.
func details(st *iso9660.Stat) []stat.Detail {
	var d []stat.Detail
	if st.Hidden {
		d = append(d, stat.Detail{Label: "hidden", Value: "yes"})
	}
	if st.Compressed {
		d = append(d, stat.Detail{Label: "compression", Value: "zisofs"})
	}
	return d
}

// Detect reports whether r is an ISO 9660 image, by the identifier of its
// first volume descriptor, 32 KiB in.
func Detect(r io.Reader) (bool, error) {
	head, _ := io.ReadAll(io.LimitReader(r, iso9660.DetectSize))
	return iso9660.Detect(head), nil
}

// MountSize is how much of the start of an image Mountable needs, up to
// the last sector Linux looks for volume descriptors in.
const MountSize = 100 * sectorSize

const sectorSize = 2048

// Mountable reports whether head, the start of an image Detect takes, has
// volume descriptors Linux mounts it by, which Detect doesn't check: up to
// their terminator, within MountSize, a primary one or one of Joliet
// names, of logical blocks of 1024 or 2048 bytes, as Linux mounts an
// image of its own by default. Where head ends before the scan does, at
// the terminator, a Joliet descriptor or MountSize, the image is cut short
// within them, which Linux fails to mount. Nothing past them is checked,
// as the root directory, which may lie anywhere in the image.
func Mountable(head []byte) bool {
	if !iso9660.Detect(head) {
		return false
	}
	var pri []byte
scan:
	for off := 16 * sectorSize; off < MountSize; off += sectorSize {
		if off+sectorSize > len(head) {
			return false
		}
		d := head[off : off+sectorSize]
		if string(d[1:6]) != "CD001" {
			// Passed over, as Linux passes over one it doesn't know.
			continue
		}
		switch d[0] {
		case 1:
			if pri == nil {
				pri = d
			}
		case 2:
			// Joliet's, which Linux takes at once, of its names where
			// no primary one came before.
			if d[88] == 0x25 && d[89] == 0x2f {
				if pri == nil && (d[90] == 0x40 || d[90] == 0x43 || d[90] == 0x45) {
					pri = d
				}
				break scan
			}
		case 255:
			break scan
		}
	}
	if pri == nil {
		return false
	}
	bs := binary.LittleEndian.Uint16(pri[128:])
	return bs == 1024 || bs == 2048
}
