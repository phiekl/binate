// SPDX-FileCopyrightText: 2026 Philip Eklöf
//
// SPDX-License-Identifier: MIT

package main

import (
	"bytes"
	"compress/gzip"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"golang.org/x/sys/unix"
	"pxy.se/go/binate/internal/ukitest"
	"pxy.se/go/initrd/cpio"
)

// makeBootDisk makes a GPT image with a FAT32 ESP holding a demo UKI.
// The two versions differ in the initrd's release file.
func makeBootDisk(dir, name, version string) error {
	stamp := time.Date(2026, 11, 16, 12, 0, 0, 0, time.UTC)
	initrd, err := demoInitrd(version, stamp)
	if err != nil {
		return err
	}
	tree := filepath.Join(dir, name)
	linux := filepath.Join(tree, "EFI", "Linux")
	if err := os.MkdirAll(linux, 0o755); err != nil {
		return err
	}
	uki := filepath.Join(linux, "demo.efi")
	data := ukitest.UKI(
		ukitest.Section{Name: "linux", Data: "\x00Demo kernel\x00"},
		ukitest.Section{Name: "cmdline", Data: "root=PARTLABEL=root quiet"},
		ukitest.Section{Name: "initrd", Data: string(initrd)},
	)
	if err := os.WriteFile(uki, data, 0o644); err != nil {
		return err
	}
	for _, path := range []string{uki, linux, filepath.Dir(linux)} {
		if err := os.Chtimes(path, stamp, stamp); err != nil {
			return err
		}
	}

	image := filepath.Join(dir, name+".img")
	if err := run("truncate", "-s", "50M", image); err != nil {
		return err
	}
	const sectorSize, espStart, espSectors = 512, 2048, 81920
	// The root partition is empty and identical in both images.
	table := fmt.Sprintf(`label: gpt
label-id: 75F0651D-5ADA-4AB0-BA82-3AFD13B93015
start=%d, size=%d, type=uefi, uuid=50A61F94-72DA-4B71-A60B-A0ADFB3B5620, name="ESP"
start=%d, size=16384, type=4F68BCE3-E8CD-4DB1-96E7-FBCAF984B709, uuid=DF578D02-B392-495F-AA37-39C484D777D0, name="root"
`, espStart, espSectors, espStart+espSectors)
	cmd := exec.Command("sfdisk", "--quiet", image)
	cmd.Stdin = strings.NewReader(table)
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("partitioning %s: %w\n%s", name, err, out)
	}
	start := strconv.Itoa(espStart)
	blocks := strconv.Itoa(espSectors * sectorSize / 1024)
	esp := filepath.Join(tree, "esp.img")
	if err := run("mkfs.fat", "-C", "-F", "32", "-s", "1", "-n", "ESP", "-h", start,
		"--invariant", esp, blocks); err != nil {
		return err
	}
	if err := run("mcopy", "-s", "-m", "-i", esp, filepath.Join(tree, "EFI"), "::/"); err != nil {
		return err
	}
	return run("dd", "if="+esp, "of="+image, "bs="+strconv.Itoa(sectorSize), "seek="+start,
		"conv=notrunc,sparse", "status=none")
}

// demoInitrd writes a gzip-compressed newc archive with root-owned entries.
func demoInitrd(version string, stamp time.Time) ([]byte, error) {
	var buf bytes.Buffer
	compressed := gzip.NewWriter(&buf)
	w := cpio.NewWriter(compressed)
	files := []struct {
		name string
		mode uint32
		data string
	}{
		{name: ".", mode: unix.S_IFDIR | 0o755},
		{name: "etc", mode: unix.S_IFDIR | 0o755},
		{name: "etc/initrd-release", mode: unix.S_IFREG | 0o644,
			data: "NAME=\"Demo Linux\"\nID=demo\nVERSION_ID=" + version + "\n"},
		{name: "init", mode: unix.S_IFREG | 0o755, data: "#!/bin/sh\n"},
	}
	for i, f := range files {
		e := cpio.Entry{Name: f.name, Mode: f.mode, Inode: uint32(i + 1), Nlink: 1, Mtime: stamp.Unix(), Size: int64(len(f.data))}
		if err := w.WriteHeader(&e); err != nil {
			return nil, err
		}
		if _, err := io.WriteString(w, f.data); err != nil {
			return nil, err
		}
	}
	if err := w.Close(); err != nil {
		return nil, err
	}
	if err := compressed.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}
