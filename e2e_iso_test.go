// SPDX-FileCopyrightText: 2026 Philip Eklöf
//
// SPDX-License-Identifier: MIT

package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"pxy.se/go/binate/internal/disktest"
	"pxy.se/go/binate/internal/ptytest"
)

// isoOf returns an ISO 9660 image of the tree at dir, of Rock Ridge
// unless args say otherwise, made by xorriso with args, skipping the test
// without it.
func isoOf(t *testing.T, dir string, args ...string) []byte {
	t.Helper()
	if _, err := exec.LookPath("xorriso"); err != nil {
		t.Skip("xorriso not found")
	}
	img := filepath.Join(t.TempDir(), "image.iso")
	cmd := exec.Command("xorriso", append([]string{"-no_rc", "-outdev", img, "-map", dir, "/"}, args...)...)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("xorriso: %v\n%s", err, out)
	}
	data, err := os.ReadFile(img)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

// hybrid returns the image data with an MBR of a partition of all of it,
// as an ISO 9660 image made to boot from a USB stick has.
func hybrid(data []byte) []byte {
	b := append([]byte(nil), data...)
	disktest.Entry(b, 0, 0x17, 0, uint32(len(b)/disktest.SectorSize))
	b[0x1be] = 0x80
	disktest.Sign(b)
	return b
}

// TestIsoImages checks ISO 9660 images compared with the tree they were
// made of, with each other, as imaginate tells them, a hybrid one too, in
// a partition of a disk image and read from a pipe.
func TestIsoImages(t *testing.T) {
	dir := writeFiles(t, map[string]string{"same": "x\n", "changed": "one\n", "Long Name.cfg": "cfg\n"})
	other := writeFiles(t, map[string]string{"same": "x\n", "changed": "two\n", "Long Name.cfg": "cfg\n", "new": "n\n"})
	tmp := t.TempDir()
	own := writeFile(t, filepath.Join(tmp, "own.iso"), isoOf(t, dir))
	changedData := isoOf(t, other, "-joliet", "on")
	changed := writeFile(t, filepath.Join(tmp, "changed.iso"), changedData)
	hybridImage := writeFile(t, filepath.Join(tmp, "hybrid.iso"), hybrid(changedData))
	disk := writeFile(t, filepath.Join(tmp, "disk.img"), disktest.MBR(string(changedData)))
	joliet := writeFile(t, filepath.Join(tmp, "joliet.iso"), isoOf(t, dir, "-rockridge", "off", "-joliet", "on"))
	for _, tc := range []struct {
		name string
		cmd  *exec.Cmd
		want string
	}{
		{"same as its tree", binate(t, "iso:"+own, dir), "[3 identical]"},
		{"with each other", binate(t, "iso:"+changed, "iso:"+own), "[2 identical] [1 left] [1 contents]"},
		{"told by imaginate", imaginate(t, changed, own), "[2 identical] [1 left] [1 contents]"},
		{"hybrid told by imaginate", imaginate(t, hybridImage, own), "[2 identical] [1 left] [1 contents]"},
		{"in a partition", binate(t, "disk:"+disk+":p1", dir), "[2 identical] [1 left] [1 contents]"},
		// Of Joliet names, and no modes or owners.
		{"joliet", binate(t, "iso:"+joliet, dir), "[3 identical]"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			pt := ptytest.Open(t, 100, 30)
			pt.Start(tc.cmd)
			offset := pt.Wait(0, enterScreen)
			pt.WaitScreen(100, 30, offset, tc.want)
			quit(t, pt, offset, "x")
			if code := pt.Exit(); code != 0 {
				t.Errorf("exit status %d", code)
			}
		})
	}

	t.Run("pipe", func(t *testing.T) {
		r, w, err := os.Pipe()
		if err != nil {
			t.Fatal(err)
		}
		go func() {
			_, _ = w.Write(changedData)
			_ = w.Close()
		}()
		pt := ptytest.Open(t, 100, 30)
		cmd := binate(t, dir, "iso:/dev/fd/3")
		cmd.ExtraFiles = []*os.File{r}
		pt.Start(cmd)
		_ = r.Close()
		offset := pt.Wait(0, enterScreen)
		pt.WaitScreen(100, 30, offset, "[2 identical] [1 right] [1 contents]")
		quit(t, pt, offset, "x")
		if code := pt.Exit(); code != 0 {
			t.Errorf("exit status %d", code)
		}
	})
}

// TestIsoImagesRescanned checks that rescanning reads an ISO 9660 image
// again once it has changed in place.
func TestIsoImagesRescanned(t *testing.T) {
	dir := writeFiles(t, map[string]string{"same": "x\n", "changed": "one\n"})
	other := writeFiles(t, map[string]string{"same": "x\n", "changed": "two\n", "new": "n\n"})
	tmp := t.TempDir()
	left := writeFile(t, filepath.Join(tmp, "left.iso"), isoOf(t, dir))
	right := writeFile(t, filepath.Join(tmp, "right.iso"), isoOf(t, other))
	pt, offset := startInTerminal(t, "iso:"+left, "iso:"+right)
	screen := func(want string) string { return pt.WaitScreen(100, 30, offset, want) }
	screen("[1 identical] [1 right] [1 contents]")
	// Past the clock's tick, for the change time to differ.
	time.Sleep(20 * time.Millisecond)
	if err := os.WriteFile(left, isoOf(t, other), 0o644); err != nil {
		t.Fatal(err)
	}
	pt.Write("r")
	screen("[3 identical]")
	quit(t, pt, offset, "x")
	if code := pt.Exit(); code != 0 {
		t.Errorf("exit status %d", code)
	}
}
