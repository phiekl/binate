// SPDX-FileCopyrightText: 2026 Philip Eklöf
//
// SPDX-License-Identifier: MIT

// Package erofs reads an EROFS image as a side of the comparison, as Linux
// mounts it: its files decompressed, their contents copied to the blob,
// which the root reads from then. Changes to the image after it is read
// are not seen.
package erofs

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
	goerofs "pxy.se/go/erofs"

	"pxy.se/go/binate/internal/formats/archive"
)

// Read reads the EROFS image in r, as a root shown as name: of a file
// where it is, and anything else, as a pipe, copied to blob first (see
// archive.Root.ReaderAt). The contents of its files are written to blob
// after, all after what blob holds of the archives read into it before,
// and Close closes it. If p is set, Read reports to it how far it has
// got.
//
// Read treats an image with extra devices as flattened. It reads device
// data from the ranges in the device table, including any padding in
// those ranges. It marks a regular file unreadable if its extra device
// has no address, the input ends before the file's device data can be
// read, or its contents use an unsupported EROFS feature. An unsupported
// feature in an inode itself makes Read fail.
func Read(r io.Reader, blob *os.File, name string, p *archive.Progress) (*archive.Root, error) {
	if p == nil {
		p = new(archive.Progress)
	}
	root := archive.New(name, "erofs", blob, nil)
	ra, size, err := root.ReaderAt(r, p)
	if err != nil {
		return nil, err
	}
	if size == 0 {
		// As from a command that failed before writing anything.
		return nil, errors.New("empty, not an EROFS image")
	}
	image, err := goerofs.Open(ra)
	if err != nil {
		return nil, err
	}
	dir, err := image.Open(".")
	if err != nil {
		return nil, err
	}
	if err := readEntry(root, dir, "", p, make(map[uint64]*archive.Entry)); err != nil {
		return nil, err
	}
	if err := root.Finish(); err != nil {
		return nil, err
	}
	return root, nil
}

// readEntry adds an open inode and any children to the comparison tree.
func readEntry(root *archive.Root, f fs.File, rel string, p *archive.Progress, first map[uint64]*archive.Entry) error {
	defer func() { _ = f.Close() }()
	if err := root.Stopped(); err != nil {
		return err
	}
	p.Begin(root.Path(rel))
	info, err := f.Stat()
	if err != nil {
		return err
	}
	st := info.Sys().(*goerofs.Stat)
	e := newEntry(st)
	if t, ok := first[st.Ino]; ok {
		archive.Link(e, t)
		root.Put(rel, e)
		return nil
	}
	first[st.Ino] = e
	switch e.Stat.Mode & unix.S_IFMT {
	case unix.S_IFREG:
		if err := store(root, f, rel, e); err != nil {
			return err
		}
	case unix.S_IFLNK:
		target, err := io.ReadAll(f)
		if err != nil {
			return fmt.Errorf("%s: %w", rel, err)
		}
		e.Stat.Target = string(target)
	}
	root.Put(rel, e)
	if !info.IsDir() {
		return nil
	}
	children, err := f.(fs.ReadDirFile).ReadDir(-1)
	if err != nil {
		return err
	}
	for _, child := range children {
		name := path.Join(rel, child.Name())
		// Open by directory entry so names keep their original bytes.
		file, err := child.(*goerofs.DirEntry).Open()
		if err != nil {
			return fmt.Errorf("%s: %w", name, err)
		}
		if err := readEntry(root, file, name, p, first); err != nil {
			return err
		}
	}
	return nil
}

// newEntry returns an archive entry with the inode's metadata.
func newEntry(st *goerofs.Stat) *archive.Entry {
	e := &archive.Entry{}
	e.Stat.Mode = uint32(st.UnixMode)
	e.Stat.Uid, e.Stat.Gid = st.UID, st.GID
	// Recorded to the nanosecond.
	e.Stat.Mtime = time.Unix(st.Mtime, int64(st.MtimeNs))
	e.Stat.Size = st.Size
	switch e.Stat.Mode & unix.S_IFMT {
	case unix.S_IFCHR, unix.S_IFBLK:
		// As Linux's new_decode_dev.
		dev := st.Rdev
		e.Stat.Rdev = unix.Mkdev(uint32(dev&0xfff00>>8), uint32(dev&0xff|dev>>12&0xfff00))
	}
	return e
}

// store copies a regular file's contents into the blob. It marks the file
// unreadable if its extra device data is unavailable or its contents use
// an unsupported EROFS feature.
func store(root *archive.Root, f fs.File, name string, e *archive.Entry) error {
	err := root.Store(e, f)
	switch {
	case errors.Is(err, goerofs.ErrNoDevice):
		e.Err = errors.New("its data is on an extra device that the image doesn't hold")
	case errors.Is(err, goerofs.ErrNotImplemented):
		e.Err = fmt.Errorf("its data uses an unsupported EROFS feature: %w", err)
	case err != nil:
		return fmt.Errorf("%s: %w", name, err)
	}
	return nil
}

// superMagic is the magic number of an EROFS super block, which starts
// at superOffset.
const (
	superMagic  = 0xe0f5e1e2
	superOffset = 1024
)

// Detect reports whether r is an EROFS image, by the magic number of its
// super block and its block size, of 512 bytes to 64 KiB.
func Detect(r io.Reader) (bool, error) {
	b := make([]byte, superOffset+16)
	if _, err := io.ReadFull(r, b); err != nil {
		return false, nil
	}
	bits := b[superOffset+12]
	return binary.LittleEndian.Uint32(b[superOffset:]) == superMagic && bits >= 9 && bits <= 16, nil
}
