// SPDX-FileCopyrightText: 2026 Philip Eklöf
//
// SPDX-License-Identifier: MIT

package uki

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"golang.org/x/sys/unix"
	gouki "pxy.se/go/uki"

	"pxy.se/go/binate/internal/formats/archive"
	"pxy.se/go/binate/internal/ukitest"
)

// section is a section of an image of image or testUKI.
type section struct {
	name, data string
}

// sections returns the sections as ukitest takes them.
func sections(ss []section) []ukitest.Section {
	out := make([]ukitest.Section, len(ss))
	for i, s := range ss {
		out[i] = ukitest.Section{Name: s.name, Data: s.data}
	}
	return out
}

// image returns an image of the sections (see ukitest.Image).
func image(ss ...section) []byte {
	return ukitest.Image(sections(ss)...)
}

// testUKI returns a UKI of the sections (see ukitest.UKI).
func testUKI(ss ...section) []byte {
	return ukitest.UKI(sections(ss)...)
}

func tryRead(t *testing.T, r io.Reader) (*archive.Root, error) {
	t.Helper()
	blob, err := archive.NewBlob(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	root, err := Read(r, blob, "uki.efi", nil)
	if err != nil {
		_ = blob.Close()
		return nil, err
	}
	t.Cleanup(func() { _ = root.Close() })
	return root, nil
}

func read(t *testing.T, data []byte) *archive.Root {
	t.Helper()
	root, err := tryRead(t, bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	return root
}

// tree returns the entries of root as lines of their paths, types, modes,
// "-" of none recorded, and contents of files but the stub.
func tree(t *testing.T, root *archive.Root) []string {
	t.Helper()
	var lines []string
	var walk func(rel string)
	walk = func(rel string) {
		names, err := root.ReadDir(rel)
		if err != nil {
			t.Fatal(err)
		}
		for _, name := range names {
			p := name
			if rel != "" {
				p = rel + "/" + name
			}
			st, err := root.Stat(p)
			if err != nil {
				t.Fatal(err)
			}
			mode := fmt.Sprintf("%04o", st.Mode&0o7777)
			if st.Implied {
				mode = "-"
			}
			l := p + " " + map[uint32]string{unix.S_IFREG: "file", unix.S_IFDIR: "dir"}[st.Mode&unix.S_IFMT] + " " + mode
			if st.Mode&unix.S_IFMT == unix.S_IFREG && p != "stub" {
				l += " " + fmt.Sprintf("%q", contents(t, root, p))
			}
			lines = append(lines, l)
			if st.Mode&unix.S_IFMT == unix.S_IFDIR {
				walk(p)
			}
		}
	}
	walk("")
	return lines
}

func contents(t *testing.T, root *archive.Root, rel string) string {
	t.Helper()
	f, err := root.Open(rel, false)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	b, err := io.ReadAll(f)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func checkTree(t *testing.T, root *archive.Root, want ...string) {
	t.Helper()
	if got := tree(t, root); !slices.Equal(got, want) {
		t.Errorf("got\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

// TestRead checks the tree of a UKI, of the stub, its .sbat, and the
// numbered sections, of normalized text, and of initrds left packed.
func TestRead(t *testing.T) {
	data := testUKI(
		section{"osrel", "ID=x"},
		section{"cmdline", "quiet  root=/dev/sda\n\x00"},
		section{"uname", "6.1\x00"},
		section{"linux", "kernel\x00"},
		section{"ucode", "070701ucode"},
		section{"initrd", "\x1f\x8binitrd\x00"},
		section{"sbat", "uki,1\n"},
	)
	root := read(t, data)
	checkTree(t, root,
		`00.osrel file - "ID=x\n"`,
		`01.cmdline file - "quiet\nroot=/dev/sda\n"`,
		`02.uname file - "6.1\n"`,
		`03.linux file - "kernel\x00"`,
		`04.ucode file - "070701ucode"`,
		`05.initrd file - "\x1f\x8binitrd\x00"`,
		`06.sbat file - "uki,1\n"`,
		`stub file -`,
		`stub.sbat file - "sbat,1\n"`,
	)
	im, err := gouki.Parse(bytes.NewReader(data), int64(len(data)), "")
	if err != nil {
		t.Fatal(err)
	}
	stub, err := im.Stub(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	if got := contents(t, root, "stub"); got != string(stub) {
		t.Errorf("stub of %d bytes, want %d", len(got), len(stub))
	}
	if st, err := root.Stat("stub"); err != nil || st.Size != int64(len(stub)) {
		t.Errorf("stub: %v, %v", st, err)
	}
}

// TestReadUnexpectedCmdline checks that a command line a stub could change
// is shown as it is, rather than failing.
func TestReadUnexpectedCmdline(t *testing.T) {
	for _, cmdline := range []string{"a\x01b\x00", `a="b`} {
		root := read(t, testUKI(section{"linux", "kernel"}, section{"cmdline", cmdline}))
		if got := contents(t, root, "01.cmdline"); got != cmdline {
			t.Errorf("got %q, want %q", got, cmdline)
		}
	}
}

// TestReadAddon checks that an addon, of no kernel, is read.
func TestReadAddon(t *testing.T) {
	root := read(t, image(section{"text", "code"}, section{"sdmagic", "#### LoaderInfo: systemd-addon 999 ####"}, section{"cmdline", "quiet"}))
	checkTree(t, root, `00.cmdline file - "quiet\n"`, `stub file -`)
}

// TestReadPipe checks that a UKI from a pipe, copied to the blob, reads as
// one from a file, of which
// progress is counted, all of a pipe, and of a file what is read of it,
// not the padding of its sections.
func TestReadPipe(t *testing.T) {
	data := testUKI(section{"linux", "kernel"}, section{"initrd", strings.Repeat("b", 100000)})
	path := filepath.Join(t.TempDir(), "uki.efi")
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	for name, src := range map[string]io.Reader{"file": f, "pipe": struct{ io.Reader }{bytes.NewReader(data)}} {
		blob, err := archive.NewBlob(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		var p archive.Progress
		root, err := Read(src, blob, "uki.efi", &p)
		if err != nil {
			t.Fatal(err)
		}
		if got := contents(t, root, "01.initrd"); got != strings.Repeat("b", 100000) || contents(t, root, "00.linux") != "kernel" {
			t.Errorf("%s: b holds %d bytes", name, len(got))
		}
		read := p.Read() == int64(len(data))
		if name == "file" {
			read = p.Read() > 0 && p.Read() < int64(len(data))
		}
		if !read || p.Entries() != 4 || p.Current() != "uki.efi:01.initrd" {
			t.Errorf("%s: read %d of %d, %d entries, current %q", name, p.Read(), len(data), p.Entries(), p.Current())
		}
		_ = root.Close()
	}
}

func TestReadErrors(t *testing.T) {
	truncated := testUKI(section{"linux", strings.Repeat("k", 1000)})
	truncated = truncated[:len(truncated)-0x200]
	for _, tc := range []struct {
		name string
		data []byte
		want string
	}{
		{"empty", nil, "empty, not a UKI"},
		{"text", []byte("hello\n"), "the image is not a PE file"},
		{"no kernel", testUKI(section{"cmdline", "quiet"}), "the image has no .linux section, and isn't an addon (of systemd-addon)"},
		{"truncated", truncated, "section .linux of the image exceeds the end of the file"},
		{"bad name", testUKI(section{"linux", "kernel"}, section{"a/b", "x"}), `unsupported section name ".a/b"`},
	} {
		if _, err := tryRead(t, bytes.NewReader(tc.data)); err == nil || !strings.HasPrefix(err.Error(), tc.want) {
			t.Errorf("%s: got %v, want %q", tc.name, err, tc.want)
		}
	}
}

// withSymbols returns the image with a COFF symbol table of n symbols at
// offset at, padded up to it, and an empty string table after them.
func withSymbols(data []byte, at, n int) []byte {
	le := binary.LittleEndian
	ptr := le.Uint32(data[0x3c:]) + gouki.COFFPointerToSymbolTable
	data = append(data, make([]byte, at-len(data)+18*n)...)
	le.PutUint32(data[ptr:], uint32(at))
	le.PutUint32(data[ptr+4:], uint32(n))
	// Of a string table of only its length.
	return le.AppendUint32(data, 4)
}

// longNames returns the image with its section of the index named "/16",
// of a string table after a COFF symbol table at offset at, as of a debug
// section of a stub not stripped of its symbols. It's the table's second
// name, as debug/pe takes the first, at 4, to be "" without the table.
func longNames(data []byte, i, at int) []byte {
	le := binary.LittleEndian
	table := int(le.Uint32(data[0x3c:])) + 24 + int(le.Uint16(data[0x54:]))
	copy(data[table+gouki.SectionHeaderSize*i:], "/16\x00\x00\x00\x00\x00")
	data = withSymbols(data, at, 0)
	// The string table, of its length and two names.
	data = le.AppendUint32(data[:len(data)-4], 4+12+14)
	return append(data, ".debug_info\x00.debug_abbrev\x00"...)
}

// truncatedSymbols returns the image with a COFF symbol table past its
// end.
func truncatedSymbols(data []byte) []byte {
	ptr := binary.LittleEndian.Uint32(data[0x3c:]) + gouki.COFFPointerToSymbolTable
	binary.LittleEndian.PutUint32(data[ptr:], uint32(len(data)+100))
	return data
}

func TestDetect(t *testing.T) {
	for _, tc := range []struct {
		name string
		data []byte
		want bool
	}{
		{"uki", testUKI(section{"linux", "kernel"}), true},
		{"addon", image(section{"text", "code"}, section{"sdmagic", "#### LoaderInfo: systemd-addon 999 ####"}), true},
		// As ukify leaves the stub's at the end, past what Detect reads.
		{"symbols past the start", withSymbols(testUKI(section{"linux", "kernel"}), 2*detectLimit, 0), true},
		{"strings past the start", withSymbols(testUKI(section{"linux", "kernel"}), detectLimit-18, 1), true},
		{"long names past the start", longNames(testUKI(section{"debug", "dwarf"}, section{"linux", "kernel"}), 3, 2*detectLimit), true},
		// The symbol table isn't read, as Read doesn't need it either.
		{"symbols past the end", truncatedSymbols(testUKI(section{"linux", "kernel"})), true},
		{"stub", ukitest.Image(ukitest.Stub...), false},
		{"cpio", []byte("070701" + strings.Repeat("0", 104) + "TRAILER!!!\x00"), false},
		{"empty", nil, false},
	} {
		if got, err := Detect(bytes.NewReader(tc.data)); got != tc.want || err != nil {
			t.Errorf("%s: got %v, %v", tc.name, got, err)
		}
	}
}

func FuzzRead(f *testing.F) {
	f.Add([]byte{})
	f.Add(testUKI(section{"linux", "kernel"}, section{"cmdline", "quiet"}, section{"initrd", "070701"}))
	dir := f.TempDir()
	f.Fuzz(func(t *testing.T, data []byte) {
		Detect(bytes.NewReader(data))
		blob, err := archive.NewBlob(dir)
		if err != nil {
			t.Fatal(err)
		}
		r, err := Read(bytes.NewReader(data), blob, "uki.efi", nil)
		if err != nil {
			_ = blob.Close()
			return
		}
		defer func() { _ = r.Close() }()
		var walk func(rel string)
		walk = func(rel string) {
			if _, err := r.Stat(rel); err != nil {
				return
			}
			if f, err := r.Open(rel, false); err == nil {
				_, _ = io.Copy(io.Discard, f)
				_ = f.Close()
			}
			names, _ := r.ReadDir(rel)
			for _, name := range names {
				if rel != "" {
					name = rel + "/" + name
				}
				walk(name)
			}
		}
		walk("")
	})
}
