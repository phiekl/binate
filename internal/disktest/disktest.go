// SPDX-FileCopyrightText: 2026 Philip Eklöf
//
// SPDX-License-Identifier: MIT

// Package disktest builds disk images for tests, without sfdisk
// installed.
package disktest

import (
	"encoding/binary"
)

// SectorSize is the size of the sectors of the images built.
const SectorSize = 512

// MBR returns a disk image of an MBR of a partition of type 0x83 of each
// of parts, at most four, in its slot from the first, in that order on
// the disk after the MBR, each padded with zeros to whole sectors.
func MBR(parts ...string) []byte {
	b := make([]byte, SectorSize)
	for i, data := range parts {
		start := len(b) / SectorSize
		b = append(b, data...)
		b = append(b, make([]byte, (SectorSize-len(b)%SectorSize)%SectorSize)...)
		Entry(b, i, 0x83, uint32(start), uint32(len(b)/SectorSize-start))
	}
	Sign(b)
	return b
}

// Entry sets entry i of the table of the MBR or EBR at the start of b,
// its type, start and size in sectors.
func Entry(b []byte, i int, typ byte, start, sectors uint32) {
	e := b[0x1be+16*i:]
	e[4] = typ
	binary.LittleEndian.PutUint32(e[8:], start)
	binary.LittleEndian.PutUint32(e[12:], sectors)
}

// Sign gives the MBR or EBR at the start of b its signature.
func Sign(b []byte) {
	b[510], b[511] = 0x55, 0xaa
}
