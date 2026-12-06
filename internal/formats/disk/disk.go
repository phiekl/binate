// SPDX-FileCopyrightText: 2026 Philip Eklöf
//
// SPDX-License-Identifier: MIT

// Package disk reads the partitions of a disk image, of a GPT or an MBR,
// as a side of the comparison: each a file named by its number as Linux
// numbers it, as "p1", its type noted after its name, and what the table
// records of it in its details. The partitions of an image in a file are read
// where they are, and changes to it after it is read are seen, while
// those of a pipe are read from its copy.
package disk

import (
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/sys/unix"
	"pxy.se/go/diskpart"

	"pxy.se/go/binate/internal/formats/archive"
	"pxy.se/go/binate/internal/formats/iso"
	"pxy.se/go/binate/internal/stat"
)

// Read reads the disk image in r, as a root shown as name: of a file
// where it is, and anything else, as a pipe, copied to blob first (see
// archive.Root.ReaderAt), its partitions read from there (see
// archive.Root.Refer). Close closes blob. If p is set, Read reports to it
// how far it has got. Extended partitions, which hold logical ones, are
// left out.
func Read(r io.Reader, blob *os.File, name string, p *archive.Progress) (_ *archive.Root, err error) {
	if p == nil {
		p = new(archive.Progress)
	}
	root := archive.New(name, "disk", blob, nil)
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
		return nil, errors.New("empty, not a disk image")
	}
	table, err := diskpart.Read(ra, size)
	if err != nil {
		return nil, err
	}
	for _, part := range table.Partitions {
		if part.Extended() {
			continue
		}
		rel := fmt.Sprintf("p%d", part.Number)
		p.Begin(root.Path(rel))
		// The table has no mode, owner, links or times.
		e := &archive.Entry{Stat: stat.Stat{
			Mode: unix.S_IFREG | 0o644, Size: part.Size, Implied: true, Bare: true,
			Note: part.TypeString(), Details: details(&part, table.SectorSize),
		}}
		if err := root.Refer(e, part.Start); err != nil {
			return nil, fmt.Errorf("%s: %w", rel, err)
		}
		root.Put(rel, e)
	}
	// Read again once changed, with no partitions too.
	if err := root.InPlace(); err != nil {
		return nil, err
	}
	for _, w := range table.Warnings {
		root.Warn(capitalize(w))
	}
	if err := root.Finish(); err != nil {
		return nil, err
	}
	return root, nil
}

// details returns what the table records of p, of sectors of ss bytes,
// for the panel: its type, a GPT partition's name, GUID and attributes,
// an MBR partition's boot flag, and its start.
func details(p *diskpart.Partition, ss int) []stat.Detail {
	d := []stat.Detail{{Label: "part", Value: p.TypeString()}}
	if p.TypeGUID != (diskpart.GUID{}) {
		if p.Name != "" {
			d = append(d, stat.Detail{Label: "name", Value: p.Name})
		}
		d = append(d, stat.Detail{Label: "uuid", Value: p.GUID.String()})
	} else if p.Bootable {
		d = append(d, stat.Detail{Label: "boot", Value: "yes"})
	}
	d = append(d, stat.Detail{Label: "start", Value: fmt.Sprintf("%d (sector %d)", p.Start, p.Start/int64(ss))})
	if attrs := p.AttributeNames(); len(attrs) > 0 {
		d = append(d, stat.Detail{Label: "attrs", Value: strings.Join(attrs, ", ")})
	}
	return d
}

// capitalize returns s with its first letter in upper case.
func capitalize(s string) string {
	r, n := utf8.DecodeRuneInString(s)
	return string(unicode.ToUpper(r)) + s[n:]
}

// detectLimit is how much of the start of an image Detect reads to tell
// its partition table, its first sector.
const detectLimit = 512

// Detect reports whether r is a disk image, by its first sector: a
// protective MBR, of a GPT that may be read from its backup where the
// primary is corrupt, or an MBR with partitions. An ISO 9660 image that
// has them too, to boot from a USB stick, as a Linux distribution's
// installer, is told as iso's where its volume descriptors are ones
// Linux mounts an image by (see iso.Mountable), as its files are what it
// holds.
func Detect(r io.Reader) (bool, error) {
	head, _ := io.ReadAll(io.LimitReader(r, detectLimit))
	if diskpart.Detect(head) == "" {
		return false, nil
	}
	rest, _ := io.ReadAll(io.LimitReader(r, iso.MountSize-detectLimit))
	return !iso.Mountable(append(head, rest...)), nil
}
