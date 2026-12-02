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

// fatOf returns an image of a FAT file system of the tree at dir, of 4
// MiB, made by mkfs.vfat with args and mcopy, keeping the files' mtimes,
// skipping the test without them.
func fatOf(t *testing.T, dir string, args ...string) []byte {
	t.Helper()
	run := func(name string, args ...string) {
		t.Helper()
		if _, err := exec.LookPath(name); err != nil {
			t.Skipf("%s not found", name)
		}
		cmd := exec.Command(name, args...)
		cmd.Env = append(os.Environ(), "MTOOLS_SKIP_CHECK=1")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%s: %v\n%s", name, err, out)
		}
	}
	img := filepath.Join(t.TempDir(), "fat.img")
	run("mkfs.vfat", append(append([]string{"-C"}, args...), img, "4096")...)
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		run("mcopy", "-s", "-m", "-i", img, filepath.Join(dir, e.Name()), "::/")
	}
	data, err := os.ReadFile(img)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

// TestFatImages checks FAT file systems compared with the tree they were
// made of, with each other, as imaginate tells them, in a partition of a
// disk image and read from a pipe.
func TestFatImages(t *testing.T) {
	// mtools writes local times, which binate reads as UTC, as Linux does
	// with its time zone unset.
	t.Setenv("TZ", "UTC")
	dir := writeFiles(t, map[string]string{"same": "x\n", "changed": "one\n", "Long Name.efi": "uki\n"})
	other := writeFiles(t, map[string]string{"same": "x\n", "changed": "two\n", "Long Name.efi": "uki\n", "new": "n\n"})
	tmp := t.TempDir()
	own := writeFile(t, filepath.Join(tmp, "own.img"), fatOf(t, dir))
	changedData := fatOf(t, other, "-F", "16", "-s", "1")
	changed := writeFile(t, filepath.Join(tmp, "changed.img"), changedData)
	disk := writeFile(t, filepath.Join(tmp, "disk.img"), disktest.MBR(string(changedData)))
	for _, tc := range []struct {
		name string
		cmd  *exec.Cmd
		want string
	}{
		{"same as its tree", binate(t, "fat:"+own, dir), "[3 identical]"},
		{"with each other", binate(t, "fat:"+changed, "fat:"+own), "[2 identical] [1 left] [1 contents]"},
		{"told by imaginate", imaginate(t, changed, own), "[2 identical] [1 left] [1 contents]"},
		{"in a partition", binate(t, "disk:"+disk+":p1", dir), "[2 identical] [1 left] [1 contents]"},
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
		cmd := binate(t, dir, "fat:/dev/fd/3")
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

// TestFatImagesRescanned checks that rescanning reads a FAT image again
// once it has changed in place, its directories and its files' clusters
// as they are then, with no files before too.
func TestFatImagesRescanned(t *testing.T) {
	t.Setenv("TZ", "UTC")
	dir := writeFiles(t, map[string]string{"same": "x\n", "changed": "one\n", "Long Name.efi": "uki\n"})
	other := writeFiles(t, map[string]string{"same": "x\n", "changed": "two\n", "Long Name.efi": "uki\n", "new": "n\n"})
	tmp := t.TempDir()
	left := writeFile(t, filepath.Join(tmp, "left.img"), fatOf(t, dir))
	right := writeFile(t, filepath.Join(tmp, "right.img"), fatOf(t, other))
	pt, offset := startInTerminal(t, "fat:"+left, "fat:"+right)
	screen := func(want string) string { return pt.WaitScreen(100, 30, offset, want) }
	screen("[2 identical] [1 right] [1 contents]")
	// Past the clock's tick, for the change time to differ, the left
	// image gets the right's files, of the same size, in place.
	time.Sleep(20 * time.Millisecond)
	if err := os.WriteFile(left, fatOf(t, other), 0o644); err != nil {
		t.Fatal(err)
	}
	pt.Write("r")
	screen("[4 identical]")
	// One emptied, then given files again, is read again too.
	rewrite := func(data []byte) {
		time.Sleep(20 * time.Millisecond)
		if err := os.WriteFile(left, data, 0o644); err != nil {
			t.Fatal(err)
		}
		pt.Write("r")
	}
	rewrite(fatOf(t, t.TempDir()))
	screen("[4 right]")
	rewrite(fatOf(t, other))
	screen("[4 identical]")
	quit(t, pt, offset, "x")
	if code := pt.Exit(); code != 0 {
		t.Errorf("exit status %d", code)
	}
}
