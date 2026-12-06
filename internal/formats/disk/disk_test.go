// SPDX-FileCopyrightText: 2026 Philip Eklöf
//
// SPDX-License-Identifier: MIT

package disk

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"golang.org/x/sys/unix"

	"pxy.se/go/binate/internal/disktest"
	"pxy.se/go/binate/internal/formats/archive"
	"pxy.se/go/binate/internal/stat"
)

func tryRead(t *testing.T, r io.Reader) (*archive.Root, error) {
	t.Helper()
	blob, err := archive.NewBlob(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	root, err := Read(r, blob, "disk.img", nil)
	if err != nil {
		_ = blob.Close()
		return nil, err
	}
	t.Cleanup(func() { _ = root.Close() })
	return root, nil
}

func read(t *testing.T, r io.Reader) *archive.Root {
	t.Helper()
	root, err := tryRead(t, r)
	if err != nil {
		t.Fatal(err)
	}
	return root
}

// tree returns the entries of root, all files, as lines of their names,
// modes, "-" of none recorded, and contents, without the zeros after.
func tree(t *testing.T, root *archive.Root) []string {
	t.Helper()
	names, err := root.ReadDir("")
	if err != nil {
		t.Fatal(err)
	}
	var lines []string
	for _, name := range names {
		e, err := root.Entry(name, false)
		if err != nil {
			t.Fatal(err)
		}
		mode := "-"
		if !e.Implied {
			mode = "recorded"
		}
		f, err := root.Open(name, false)
		if err != nil {
			t.Fatal(err)
		}
		data, err := io.ReadAll(f)
		_ = f.Close()
		if err != nil {
			t.Fatal(err)
		}
		if e.Mode != unix.S_IFREG|0o644 || int64(len(data)) != e.Size {
			t.Errorf("%s: mode %o, size %d of %d bytes", name, e.Mode, e.Size, len(data))
		}
		lines = append(lines, name+" "+mode+" "+strings.TrimRight(string(data), "\x00"))
	}
	return lines
}

// TestRead reads an MBR disk's partitions as files named by their
// numbers, recording no modes, of a file, a file of another archive and
// a pipe, and sees changes to a file after it is read.
func TestRead(t *testing.T) {
	data := disktest.MBR("first", strings.Repeat("x", 600))
	path := filepath.Join(t.TempDir(), "disk.img")
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
	want := []string{"p1 - first", "p2 - " + strings.Repeat("x", 600)}
	for _, tc := range []struct {
		name string
		src  func() io.Reader
	}{
		{"file", func() io.Reader {
			f, err := os.Open(path)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = f.Close() })
			return f
		}},
		{"sized", func() io.Reader { return bytes.NewReader(data) }},
		{"pipe", func() io.Reader { return struct{ io.Reader }{bytes.NewReader(data)} }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := read(t, tc.src())
			if got := tree(t, root); !slices.Equal(got, want) {
				t.Errorf("got %q, want %q", got, want)
			}
			if w := root.Warnings(); w != nil {
				t.Errorf("warnings %q", w)
			}
		})
	}
	// The file given closed once read, as binate closes it.
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	root := read(t, f)
	_ = f.Close()
	changed := bytes.Clone(data)
	copy(changed[512:], "FIRST")
	if err := os.WriteFile(path, changed, 0o644); err != nil {
		t.Fatal(err)
	}
	if got := tree(t, root)[0]; got != "p1 - FIRST" {
		t.Errorf("once changed, got %q", got)
	}
}

// checkDetails checks the note and details of the entry at rel of root.
func checkDetails(t *testing.T, root *archive.Root, rel, note string, details []stat.Detail) {
	t.Helper()
	e, err := root.Entry(rel, false)
	if err != nil {
		t.Fatal(err)
	}
	st, err := root.Stat(rel)
	if err != nil {
		t.Fatal(err)
	}
	if e.Note != note || st.Note != note || !slices.Equal(st.Details, details) || !st.Bare {
		t.Errorf("%s: note %q, %q, details %q, want %q, %q", rel, e.Note, st.Note, st.Details, note, details)
	}
}

// TestDetails notes an MBR partition's type and gives its details, its
// boot flag where set.
func TestDetails(t *testing.T) {
	data := disktest.MBR("first", "second")
	data[0x1be] = 0x80
	data[0x1be+16+4] = 0x9c
	root := read(t, bytes.NewReader(data))
	checkDetails(t, root, "p1", "Linux (83)", []stat.Detail{
		{Label: "part", Value: "Linux (83)"}, {Label: "boot", Value: "yes"}, {Label: "start", Value: "512 (sector 1)"},
	})
	checkDetails(t, root, "p2", "type 9c", []stat.Detail{
		{Label: "part", Value: "type 9c"}, {Label: "start", Value: "1024 (sector 2)"},
	})
}

// TestLogical reads the logical partitions of an MBR disk, numbered from
// 5, leaving out the extended partition that holds them.
func TestLogical(t *testing.T) {
	data := make([]byte, 8*512)
	disktest.Entry(data, 0, 0x83, 1, 1)
	disktest.Entry(data, 1, 0x05, 2, 6)
	disktest.Sign(data)
	copy(data[512:], "primary")
	// The EBR, of a partition after it and no link to another.
	disktest.Entry(data[2*512:], 0, 0x83, 1, 1)
	disktest.Sign(data[2*512:])
	copy(data[3*512:], "logical")
	got := tree(t, read(t, bytes.NewReader(data)))
	if want := []string{"p1 - primary", "p5 - logical"}; !slices.Equal(got, want) {
		t.Errorf("got %q, want %q", got, want)
	}
}

// TestWarnings shows a partition cut short by the end of the image as
// truncated, saying so, and leaves out one beyond it.
func TestWarnings(t *testing.T) {
	data := disktest.MBR("first", strings.Repeat("x", 1024), "third")
	root := read(t, bytes.NewReader(data[:2*512+100]))
	if got, want := tree(t, root), []string{"p1 - first", "p2 - " + strings.Repeat("x", 100)}; !slices.Equal(got, want) {
		t.Errorf("got %q, want %q", got, want)
	}
	want := []string{
		"Partition 2 extends beyond the end of the disk, truncated",
		"Partition 3 starts beyond the end of the disk, left out",
	}
	if w := root.Warnings(); !slices.Equal(w, want) {
		t.Errorf("warnings %q, want %q", w, want)
	}
}

// TestGPT reads a GPT disk that sfdisk makes, of sectors of each size,
// skipped without sfdisk, and of 4096 bytes without its --sector-size.
func TestGPT(t *testing.T) {
	if _, err := exec.LookPath("sfdisk"); err != nil {
		t.Skip("sfdisk not found")
	}
	for _, ss := range []string{"512", "4096"} {
		t.Run(ss, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "disk.img")
			if err := os.WriteFile(path, make([]byte, 16<<20), 0o644); err != nil {
				t.Fatal(err)
			}
			// 512 bytes is the default, which an older sfdisk takes
			// without the option, and its only size.
			args := []string{"--quiet"}
			if ss != "512" {
				help, err := exec.Command("sfdisk", "--help").Output()
				if err != nil {
					t.Fatalf("sfdisk --help: %v", err)
				}
				if !strings.Contains(string(help), "--sector-size") {
					t.Skip("sfdisk without --sector-size")
				}
				args = append(args, "--sector-size", ss)
			}
			cmd := exec.Command("sfdisk", append(args, path)...)
			cmd.Stdin = strings.NewReader("label: gpt\nstart=1MiB, size=1MiB, name=a\n" +
				"start=4MiB, size=2MiB, name=b, type=4F68BCE3-E8CD-4DB1-96E7-FBCAF984B709, attrs=GUID:60, uuid=9EDCAA5C-0445-DE3B-3917-79B048E5CF0E\n")
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("sfdisk: %v\n%s", err, out)
			}
			data, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			copy(data[1<<20:], "first")
			copy(data[4<<20:], "second")
			if ok, err := Detect(bytes.NewReader(data)); !ok || err != nil {
				t.Error("not detected")
			}
			root := read(t, bytes.NewReader(data))
			got := tree(t, root)
			if want := []string{"p1 - first", "p2 - second"}; !slices.Equal(got, want) {
				t.Errorf("got %q, want %q", got, want)
			}
			sector := map[string]int64{"512": 8192, "4096": 1024}[ss]
			checkDetails(t, root, "p2", "Linux root (x86-64)", []stat.Detail{
				{Label: "part", Value: "Linux root (x86-64)"},
				{Label: "name", Value: "b"},
				{Label: "uuid", Value: "9EDCAA5C-0445-DE3B-3917-79B048E5CF0E"},
				{Label: "start", Value: fmt.Sprintf("4194304 (sector %d)", sector)},
				{Label: "attrs", Value: "read-only"},
			})
		})
	}
}

// TestNotDisk fails an empty image and one without a partition table, and
// Detect tells neither, nor a table without partitions, nor an ISO 9660
// image of a table to boot from a USB stick, which reads as a disk image
// given as one. A disk image whose ISO 9660 identifier comes without
// volume descriptors Linux mounts, or with them cut short, is one.
func TestNotDisk(t *testing.T) {
	if _, err := tryRead(t, bytes.NewReader(nil)); err == nil || !strings.Contains(err.Error(), "empty") {
		t.Errorf("empty: %v", err)
	}
	zeros := make([]byte, 1<<20)
	if _, err := tryRead(t, bytes.NewReader(zeros)); err == nil || !strings.Contains(err.Error(), "no partition table") {
		t.Errorf("zeros: %v", err)
	}
	for name, data := range map[string][]byte{"zeros": zeros, "no partitions": disktest.MBR(), "short": disktest.MBR("x")[:511]} {
		if ok, _ := Detect(bytes.NewReader(data)); ok {
			t.Errorf("%s detected", name)
		}
	}
	if ok, err := Detect(bytes.NewReader(disktest.MBR("x"))); !ok || err != nil {
		t.Error("MBR not detected")
	}
	hybrid := disktest.MBR(strings.Repeat("\x00", 40<<10))
	copy(hybrid[16*2048+1:], "CD001")
	if ok, err := Detect(bytes.NewReader(hybrid)); !ok || err != nil {
		t.Errorf("disk image of an ISO 9660 identifier alone not detected, %v", err)
	}
	hybrid[16*2048] = 1
	binary.LittleEndian.PutUint16(hybrid[16*2048+128:], 2048)
	if ok, err := Detect(bytes.NewReader(hybrid[:17*2048])); !ok || err != nil {
		t.Errorf("disk image cut short after a primary volume descriptor not detected, %v", err)
	}
	copy(hybrid[17*2048:], "\xffCD001")
	if ok, err := Detect(bytes.NewReader(hybrid)); ok || err != nil {
		t.Errorf("hybrid ISO 9660 image detected, %v", err)
	}
	if _, err := tryRead(t, bytes.NewReader(hybrid)); err != nil {
		t.Errorf("hybrid ISO 9660 image: %v", err)
	}
}

func FuzzRead(f *testing.F) {
	f.Add([]byte{})
	f.Add(disktest.MBR("first", "second"))
	dir := f.TempDir()
	f.Fuzz(func(t *testing.T, data []byte) {
		Detect(bytes.NewReader(data))
		blob, err := archive.NewBlob(dir)
		if err != nil {
			t.Fatal(err)
		}
		r, err := Read(bytes.NewReader(data), blob, "disk.img", nil)
		if err != nil {
			_ = blob.Close()
			return
		}
		defer func() { _ = r.Close() }()
		names, _ := r.ReadDir("")
		for _, name := range names {
			if f, err := r.Open(name, false); err == nil {
				_, _ = io.Copy(io.Discard, f)
				_ = f.Close()
			}
		}
	})
}

// TestBackupGPT detects a GPT disk whose primary header is corrupt and reads
// it from the backup, saying so, skipped without sfdisk.
func TestBackupGPT(t *testing.T) {
	if _, err := exec.LookPath("sfdisk"); err != nil {
		t.Skip("sfdisk not found")
	}
	path := filepath.Join(t.TempDir(), "disk.img")
	if err := os.WriteFile(path, make([]byte, 4<<20), 0o644); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("sfdisk", "--quiet", path)
	cmd.Stdin = strings.NewReader("label: gpt\nstart=1MiB, size=1MiB\n")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("sfdisk: %v\n%s", err, out)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	copy(data[1<<20:], "first")
	data[512+60] ^= 0xff
	if ok, err := Detect(bytes.NewReader(data)); !ok || err != nil {
		t.Error("not detected")
	}
	root := read(t, bytes.NewReader(data))
	if got, want := tree(t, root), []string{"p1 - first"}; !slices.Equal(got, want) {
		t.Errorf("got %q, want %q", got, want)
	}
	if w := root.Warnings(); !slices.Equal(w, []string{"The primary GPT is corrupt, read the backup"}) {
		t.Errorf("warnings %q", w)
	}
}
