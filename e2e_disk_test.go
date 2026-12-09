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

// TestDiskImages checks disk images compared with each other, as
// imaginate tells them, read from a pipe, and with a directory, and an
// EROFS image in a partition compared with the tree it was made of.
func TestDiskImages(t *testing.T) {
	tmp := t.TempDir()
	own := writeFile(t, filepath.Join(tmp, "own.img"), disktest.MBR("same\n", "one\n"))
	changedData := disktest.MBR("same\n", "two\n", "new\n")
	changed := writeFile(t, filepath.Join(tmp, "changed.img"), changedData)
	dir := writeFiles(t, map[string]string{"p1": "same\n"})
	cases := []struct {
		name string
		cmd  func(t *testing.T) *exec.Cmd
		want string
	}{
		{"with each other", func(t *testing.T) *exec.Cmd { return binate(t, "disk:"+own, "disk:"+changed) }, "[1 identical] [1 right] [1 contents]"},
		{"told by imaginate", func(t *testing.T) *exec.Cmd { return imaginate(t, own, changed) }, "[1 identical] [1 right] [1 contents]"},
		{"with a directory", func(t *testing.T) *exec.Cmd { return binate(t, "disk:"+own, dir) }, "[1 left] [1 contents]"},
		{"erofs in a partition", func(t *testing.T) *exec.Cmd {
			tree := writeFiles(t, map[string]string{"etc/os-release": "ID=test\n", "bin/sh": "#!\n"})
			img := writeFile(t, filepath.Join(t.TempDir(), "erofs.img"), disktest.MBR("boot\n", string(erofsOf(t, tree))))
			return binate(t, "disk:"+img+":p2", tree)
		}, "[2 identical]"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cmd := tc.cmd(t)
			pt := ptytest.Open(t, 100, 30)
			pt.Start(cmd)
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
		cmd := binate(t, "disk:"+own, "disk:/dev/fd/3")
		cmd.ExtraFiles = []*os.File{r}
		pt.Start(cmd)
		_ = r.Close()
		offset := pt.Wait(0, enterScreen)
		pt.WaitScreen(100, 30, offset, "[1 identical] [1 right] [1 contents]")
		quit(t, pt, offset, "x")
		if code := pt.Exit(); code != 0 {
			t.Errorf("exit status %d", code)
		}
	})
}

// TestDiskImagesOpened checks disk images in directories opened with o,
// their partitions read once the images' files are closed, with their
// types after their names and their details in the panels.
func TestDiskImagesOpened(t *testing.T) {
	left := writeFiles(t, map[string]string{"x": "1\n"})
	right := writeFiles(t, map[string]string{"x": "1\n"})
	writeFile(t, filepath.Join(left, "d.img"), disktest.MBR("same\n", "one\n"))
	writeFile(t, filepath.Join(right, "d.img"), disktest.MBR("same\n", "two\n", "new\n"))
	pt, offset := startInTerminal(t, left, right)
	screen := func(want string) string { return pt.WaitScreen(100, 30, offset, want) }
	screen("[1 identical] [1 contents]")
	pt.Write("/d.img\r")
	chooseInMenu(t, pt, offset, "o")
	screen("Select sides")
	pt.Write("o")
	screen("[1 identical] [1 right] [1 contents]")
	// Each partition's type after its name, and its details in the panel.
	screen("p2  Linux (83)")
	screen("start │ 1024 (sector 2)")
	quit(t, pt, offset, "x")
	if code := pt.Exit(); code != 0 {
		t.Errorf("exit status %d", code)
	}
}

// TestDiskImagesReopened checks that a tar archive in a partition, opened
// again once its image has changed in place, is read again rather than
// shown as it was.
func TestDiskImagesReopened(t *testing.T) {
	tmp := t.TempDir()
	tarred := func(text string) string {
		return string(tarOf(t, writeFiles(t, map[string]string{"f": text}), nil))
	}
	left := writeFile(t, filepath.Join(tmp, "left.img"), disktest.MBR(tarred("old\n")))
	right := writeFile(t, filepath.Join(tmp, "right.img"), disktest.MBR(tarred("new\n")))
	pt, offset := startInTerminal(t, "disk:"+left, "disk:"+right)
	screen := func(want string) string { return pt.WaitScreen(100, 30, offset, want) }
	screen("[1 contents]")
	chooseInMenu(t, pt, offset, "o")
	screen("Select sides")
	pt.Write("o")
	screen("left.img:p1:f")
	screen("[1 contents]")
	pressEsc(pt)
	// Back, the outer panel showing the partition.
	screen("left.img:p1│")
	// Past the clock's tick, for the change time to differ, the left
	// image gets the right's archive, of the same size, in place.
	time.Sleep(20 * time.Millisecond)
	if err := os.WriteFile(left, disktest.MBR(tarred("new\n")), 0o644); err != nil {
		t.Fatal(err)
	}
	chooseInMenu(t, pt, offset, "o")
	screen("Select sides")
	pt.Write("o")
	screen("[1 identical]")
	quit(t, pt, offset, "x")
	if code := pt.Exit(); code != 0 {
		t.Errorf("exit status %d", code)
	}
}

// TestDiskImagesRescanned checks that rescanning reads a disk image's table
// again once the image has changed in place, as a partition moved without
// changing its contents is then still the same, at its new start, and as
// partitions are added to an empty table. A partition then left out is
// warned of, as when the image is opened.
func TestDiskImagesRescanned(t *testing.T) {
	tmp := t.TempDir()
	left := writeFile(t, filepath.Join(tmp, "left.img"), disktest.MBR("same\n"))
	right := writeFile(t, filepath.Join(tmp, "right.img"), disktest.MBR("same\n"))
	pt, offset := startInTerminal(t, "disk:"+left, "disk:"+right)
	screen := func(want string) string { return pt.WaitScreen(100, 30, offset, want) }
	screen("[1 identical]")
	pt.Write("*")
	screen("start │ 512 (sector 1)")
	// Past the clock's tick, for the change time to differ, p1 moves a
	// sector further in place.
	time.Sleep(20 * time.Millisecond)
	moved := make([]byte, 2*disktest.SectorSize)
	moved = append(moved, "same\n"...)
	moved = append(moved, make([]byte, disktest.SectorSize-len("same\n"))...)
	disktest.Entry(moved, 0, 0x83, 2, 1)
	disktest.Sign(moved)
	if err := os.WriteFile(left, moved, 0o644); err != nil {
		t.Fatal(err)
	}
	pt.Write("r")
	screen("start │ 1024 (sector 2)")
	screen("[1 identical]")
	// A table emptied, then given a partition again, is read again too.
	rewrite := func(data []byte) {
		time.Sleep(20 * time.Millisecond)
		if err := os.WriteFile(left, data, 0o644); err != nil {
			t.Fatal(err)
		}
		pt.Write("r")
	}
	rewrite(disktest.MBR())
	screen("[1 right]")
	rewrite(disktest.MBR("same\n"))
	screen("[1 identical]")
	// What reading it again leaves out is shown, as when opened.
	beyond := disktest.MBR("same\n")
	disktest.Entry(beyond, 0, 0x83, 4, 1)
	rewrite(beyond)
	screen("Warning about the left side")
	screen("Partition 1 starts beyond the end of the disk, left out")
	pt.Write("j")
	screen("[1 right]")
	quit(t, pt, offset, "x")
	if code := pt.Exit(); code != 0 {
		t.Errorf("exit status %d", code)
	}
}
