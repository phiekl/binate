// SPDX-FileCopyrightText: 2026 Philip Eklöf
//
// SPDX-License-Identifier: MIT

package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"pxy.se/go/binate/internal/ptytest"
)

// erofsOf returns an EROFS image of the tree at dir, as mkfs.erofs makes
// it with args, skipping the test without mkfs.erofs.
func erofsOf(t *testing.T, dir string, args ...string) []byte {
	t.Helper()
	if _, err := exec.LookPath("mkfs.erofs"); err != nil {
		t.Skip("mkfs.erofs not found")
	}
	img := filepath.Join(t.TempDir(), "image.erofs")
	args = append(append([]string{"--quiet"}, args...), img, dir)
	if out, err := exec.Command("mkfs.erofs", args...).CombinedOutput(); err != nil {
		t.Fatalf("mkfs.erofs: %v\n%s", err, out)
	}
	data, err := os.ReadFile(img)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

// TestErofsArchives checks EROFS images compared with the tree they were
// made of, with a directory, with each other, as imaginate tells them, in
// a tar archive and read from a pipe.
func TestErofsArchives(t *testing.T) {
	dir := writeFiles(t, map[string]string{"same": "x\n", "changed": "one\n", "sub/f": "f\n"})
	other := writeFiles(t, map[string]string{"same": "x\n", "changed": "two\n", "sub/f": "f\n", "new": "n\n"})
	tmp := t.TempDir()
	own := writeFile(t, filepath.Join(tmp, "dir.erofs"), erofsOf(t, dir))
	changedData := erofsOf(t, other, "-zlz4hc", "-Eztailpacking,fragments")
	changed := writeFile(t, filepath.Join(tmp, "other.erofs"), changedData)
	outer := writeFiles(t, map[string]string{"boot/other.erofs": string(changedData)})
	tarred := writeFile(t, filepath.Join(tmp, "boot.tar"), tarOf(t, outer, nil))
	for _, tc := range []struct {
		name string
		cmd  *exec.Cmd
		want string
	}{
		{"same as its tree", binate(t, "erofs:"+own, dir), "[3 identical]"},
		{"compressed, with a directory", binate(t, "erofs:"+changed, dir), "[2 identical] [1 left] [1 contents]"},
		{"with each other", binate(t, "erofs:"+changed, "erofs:"+own), "[2 identical] [1 left] [1 contents]"},
		{"told by imaginate", imaginate(t, changed, own), "[2 identical] [1 left] [1 contents]"},
		{"in a tar archive", binate(t, "tar:"+tarred+":boot/other.erofs", dir), "[2 identical] [1 left] [1 contents]"},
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
		cmd := binate(t, dir, "erofs:/dev/fd/3")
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
