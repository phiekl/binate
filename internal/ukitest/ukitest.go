// SPDX-FileCopyrightText: 2026 Philip Eklöf
//
// SPDX-License-Identifier: MIT

// Package ukitest builds unified kernel images for tests, without a stub
// or ukify installed.
package ukitest

import (
	"encoding/binary"
	"slices"

	gouki "pxy.se/go/uki"
)

// Section is a section of an image built by Image.
type Section struct {
	Name, Data string
}

// Stub is the sections of the stub of the images of UKI, as of
// systemd-stub.
var Stub = []Section{{"text", "code"}, {"sbat", "sbat,1\n"}, {"sdmagic", "#### LoaderInfo: systemd-stub 999 ####"}}

// Image returns a PE32+ image of the x86-64 of the sections, their data
// padded to its file alignment of 0x200.
func Image(sections ...Section) []byte {
	const optSize, tableOffset, align = 112 + 16*8, 0x40 + 24 + 112 + 16*8, 0x200
	headers := int(gouki.RoundUp(uint32(tableOffset+gouki.SectionHeaderSize*len(sections)), align))
	b := make([]byte, headers)
	le := binary.LittleEndian
	copy(b, "MZ")
	le.PutUint32(b[0x3c:], 0x40)
	copy(b[0x40:], "PE\x00\x00")
	le.PutUint16(b[0x44:], 0x8664)
	le.PutUint16(b[0x46:], uint16(len(sections)))
	le.PutUint16(b[0x54:], optSize)
	opt := b[0x58:]
	le.PutUint16(opt, 0x20b)
	le.PutUint32(opt[32:], 0x1000)
	le.PutUint32(opt[36:], align)
	le.PutUint32(opt[gouki.OptSizeOfHeaders:], uint32(headers))
	le.PutUint32(opt[108:], 16)
	va := uint32(0x1000)
	for i, s := range sections {
		h := b[tableOffset+gouki.SectionHeaderSize*i:]
		copy(h[:8], "."+s.Name)
		raw := gouki.RoundUp(uint32(len(s.Data)), align)
		le.PutUint32(h[8:], uint32(len(s.Data)))
		le.PutUint32(h[12:], va)
		le.PutUint32(h[16:], raw)
		le.PutUint32(h[20:], uint32(len(b)))
		b = append(b, s.Data...)
		b = append(b, make([]byte, int(raw)-len(s.Data))...)
		va += gouki.RoundUp(max(raw, 1), 0x1000)
	}
	return b
}

// UKI returns a UKI of the stub of Stub and the sections.
func UKI(sections ...Section) []byte {
	return Image(append(slices.Clone(Stub), sections...)...)
}
