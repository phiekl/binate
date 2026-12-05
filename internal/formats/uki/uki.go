// SPDX-FileCopyrightText: 2026 Philip Eklöf
//
// SPDX-License-Identifier: MIT

// Package uki reads a unified kernel image as a side of the comparison, of
// the stub as "stub", its .sbat as "stub.sbat", and the UKI's sections
// numbered from 0, as "00.osrel". Initrds are files, left packed. Text
// sections are normalized for editing. Changes to the image after it is
// read are not seen.
package uki

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"

	"golang.org/x/sys/unix"
	gouki "pxy.se/go/uki"

	"pxy.se/go/binate/internal/formats/archive"
	"pxy.se/go/binate/internal/stat"
)

// Read reads the UKI in r, as a root shown as name: of a file where it is,
// and anything else, as a pipe, copied to blob first (see
// archive.Root.ReaderAt). The contents of its files are written to blob
// after, all after what blob holds of the archives read into it before,
// and Close closes it. If p is set, Read reports to it how far it has got.
func Read(r io.Reader, blob *os.File, name string, p *archive.Progress) (*archive.Root, error) {
	if p == nil {
		p = new(archive.Progress)
	}
	root := archive.New(name, "uki", blob, nil)
	ra, size, err := root.ReaderAt(r, p)
	if err != nil {
		return nil, err
	}
	if size == 0 {
		// As from a command that failed before writing anything.
		return nil, errors.New("empty, not a UKI")
	}
	// Errors are of the side, which they don't name again.
	im, err := gouki.Load(ra, size, "")
	if err != nil {
		return nil, err
	}

	numStub := im.NumStub()
	if numStub > 0 {
		p.Begin(root.Path("stub"))
		data, err := im.Stub(ra)
		if err != nil {
			return nil, err
		}
		if err := store(root, "stub", bytes.NewReader(data), int64(len(data))); err != nil {
			return nil, err
		}
	}
	for i := range im.Sections {
		s := &im.Sections[i]
		rel := "stub.sbat"
		if n, ok := gouki.SectionNumber(numStub, i); ok {
			rel = fmt.Sprintf("%02d.%s", n, s.Name)
		} else if s.Name != "sbat" {
			continue
		}
		if !gouki.ValidSectionName(s.Name) {
			return nil, fmt.Errorf("unsupported section name %q", "."+s.Name)
		}
		if int64(s.RawOffset)+s.Size() > size {
			return nil, im.SectionTruncated(s)
		}
		p.Begin(root.Path(rel))
		var src io.Reader = im.SectionReader(ra, s)
		size := s.Size()
		if gouki.IsText(s.Name) {
			data, err := im.SectionData(ra, s)
			if err != nil {
				return nil, err
			}
			// A command line a stub could change is left as it is.
			if text, err := gouki.TextFile(s.Name, data); err == nil {
				data = text
			}
			src, size = bytes.NewReader(data), int64(len(data))
		}
		if err := store(root, rel, src, size); err != nil {
			return nil, err
		}
	}
	if err := root.Finish(); err != nil {
		return nil, err
	}
	return root, nil
}

// store puts a file of the size, of the contents of src, at rel, recording
// no mode, owner or times, as the image has none of its sections.
func store(root *archive.Root, rel string, src io.Reader, size int64) error {
	e := &archive.Entry{Stat: stat.Stat{Mode: unix.S_IFREG | 0o644, Size: size, Implied: true}}
	if err := root.Store(e, src); err != nil {
		return err
	}
	root.Put(rel, e)
	return nil
}

// detectLimit is how much of the start of an image Detect reads, of its
// headers and the stub's .sdmagic, of an addon.
const detectLimit = 1 << 20

// Detect reports whether r is a UKI, by its start: a PE image of a .linux
// section, or a systemd-addon.
func Detect(r io.Reader) (bool, error) {
	// Of what was read, as of an image shorter than the limit. The COFF
	// symbol table, which may lie past it, isn't read.
	start, _ := io.ReadAll(io.LimitReader(r, detectLimit))
	_, err := gouki.Load(bytes.NewReader(start), int64(len(start)), "")
	return err == nil, nil
}
