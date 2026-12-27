// SPDX-FileCopyrightText: 2026 Philip Eklöf
//
// SPDX-License-Identifier: MIT

package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"pxy.se/go/binate/internal/ptytest"
)

// spectate returns a command that runs binate under the name spectate.
func spectate(t *testing.T, args ...string) *exec.Cmd {
	t.Helper()
	cmd := binate(t, args...)
	cmd.Args[0] = "/usr/local/bin/" + singleName
	return cmd
}

// startSpectate runs cmd in a new 100x30 pseudo-terminal and waits until
// binate has taken over the screen.
func startSpectate(t *testing.T, cmd *exec.Cmd) (*ptytest.Term, int) {
	t.Helper()
	pt := ptytest.Open(t, 100, 30)
	pt.Start(cmd)
	return pt, pt.Wait(0, enterScreen)
}

// TestSingleNameSession checks what spectate shows for a directory, for an
// archive file given without its format prefix, and for the same archive
// read from a pipe. Each is shown on its own in a single box, and the
// status bar counts its entries by type.
func TestSingleNameSession(t *testing.T) {
	dir := writeFiles(t, map[string]string{"a.txt": "one\ntwo\n", "sub/b.txt": "b\n"})
	if err := os.Symlink("a.txt", filepath.Join(dir, "link")); err != nil {
		t.Fatal(err)
	}
	// The counts leave out the symlink, as tarOf doesn't archive it.
	tgz := writeFile(t, filepath.Join(t.TempDir(), "dir.bin"), gzipped(t, tarOf(t, dir, nil)))
	const counts = "[2 files, 10 bytes] [1 directory]"
	for _, tc := range []struct {
		name string
		arg  string
		want string
	}{
		{"directory", dir, counts + " [1 symlink]"},
		{"archive", tgz, counts},
		{"with tar:", "tar:" + tgz, counts},
	} {
		t.Run(tc.name, func(t *testing.T) {
			pt, offset := startSpectate(t, spectate(t, tc.arg))
			screen := pt.WaitScreen(100, 30, offset, tc.want)
			lines := strings.Split(screen, "\n")
			// A single box spans the screen, with no mark column.
			if top := lines[0]; strings.Count(top, "┌") != 1 || !strings.HasSuffix(top, "┐") {
				t.Errorf("not one box:\n%s", screen)
			}
			if !strings.Contains(screen, "│ file │   a.txt ") || strings.Contains(screen, " - ") {
				t.Errorf("marks shown:\n%s", screen)
			}
			quit(t, pt, offset, "x")
			if code := pt.Exit(); code != 0 {
				t.Errorf("exit status %d", code)
			}
		})
	}

	// An archive from a pipe is read on the loading screen first.
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	data := gzipped(t, tarOf(t, dir, nil))
	go func() {
		_, _ = w.Write(data)
		_ = w.Close()
	}()
	cmd := spectate(t, "/dev/fd/3")
	cmd.ExtraFiles = []*os.File{r}
	pt, offset := startSpectate(t, cmd)
	_ = r.Close()
	pt.WaitScreen(100, 30, offset, counts)
	quit(t, pt, offset, "x")
	if code := pt.Exit(); code != 0 {
		t.Errorf("from a pipe: exit status %d", code)
	}
}

// TestSingleNameKeys checks that in spectate, the menu that Enter opens on
// a file names its row of the diff view View, selected, and that v shows
// the file on its own with its lines counted. It also checks that the keys
// for comparing do nothing and that Help doesn't list them.
func TestSingleNameKeys(t *testing.T) {
	dir := writeFiles(t, map[string]string{"a.txt": "one\ntwo\n", "b.txt": "b\n"})
	pt, offset := startSpectate(t, spectate(t, dir))
	screen := func(want string) string { return pt.WaitScreen(100, 30, offset, want) }
	screen("[2 files, 10 bytes]")
	pt.Write("\r")
	if got := screen(menuFooter); !regexp.MustCompile(`│  View +Show the file in the file view`).MatchString(got) {
		t.Errorf("menu without View:\n%s", got)
	}
	pt.Write("v")
	got := screen("[2 lines]")
	if !strings.Contains(got, "(viewing) "+dir+"/a.txt") || !strings.Contains(got, "│1 one ") {
		t.Errorf("file view:\n%s", got)
	}
	pt.Write("?")
	got = screen("open the file's menu, to edit, open, extract and more")
	for _, unwanted := range []string{"next change", "Comparison marks"} {
		if strings.Contains(got, unwanted) {
			t.Errorf("file view's help with %q:\n%s", unwanted, got)
		}
	}
	pt.Write("q")
	pressEsc(pt)
	// c must not open the Compare popup, and n must not jump to a
	// difference.
	pt.Write("cn?")
	got = screen("open the entry's menu, to view, open, extract and more")
	for _, unwanted := range []string{"Compare", "no differences", "next difference", "choose what to compare"} {
		if strings.Contains(got, unwanted) {
			t.Errorf("tree with %q:\n%s", unwanted, got)
		}
	}
	quit(t, pt, offset, "x")
	if code := pt.Exit(); code != 0 {
		t.Errorf("exit status %d", code)
	}
}

// TestSingleNameExtract checks how spectate extracts. The session's
// directory is named after the single side. It must stay separate from the
// input even when the input sits in the extract directory itself. An entry
// is offered its own name as the destination.
func TestSingleNameExtract(t *testing.T) {
	src := writeFiles(t, map[string]string{"app/f": "f\n"})
	out := src
	pt, offset := startSpectate(t, spectate(t, "--extract-dir", out, filepath.Join(src, "app")))
	screen := func(want string) string { return pt.WaitScreen(100, 30, offset, want) }
	screen("[1 file, 2 bytes]")
	chooseInMenu(t, pt, offset, "x")
	screen("to │ f")
	pt.Write("\r")
	screen("1 entry, 2 bytes")
	pt.Write("q")
	matches, err := filepath.Glob(filepath.Join(out, "app@", "*", "f"))
	if err != nil || len(matches) != 1 {
		t.Errorf("extracted: %q, %v", matches, err)
	}
	quit(t, pt, offset, "x")
	if code := pt.Exit(); code != 0 {
		t.Errorf("exit status %d", code)
	}
	if entries, err := os.ReadDir(filepath.Join(src, "app")); err != nil || len(entries) != 1 {
		t.Errorf("the side itself: %v, %v", entries, err)
	}
}

func TestSingleNameErrors(t *testing.T) {
	dir := t.TempDir()
	text := writeFile(t, filepath.Join(dir, "notes.txt"), []byte("not an archive\n"))
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{text}, text + ": not a cpio, deb, disk, erofs, fat, iso, tar, uki or zip archive by its start"},
		{[]string{"/dev/null"}, "/dev/null: nothing to show: give a directory or an archive"},
		{[]string{dir, dir}, "unexpected argument after path"},
		{[]string{"-q", dir}, "--quick as spectate"},
	} {
		cmd := binateWithin(t, 10*time.Second, tc.args...)
		cmd.Args[0] = singleName
		cmd.Stdin = nil
		pt := ptytest.Open(t, 100, 30)
		pt.Start(cmd)
		code := pt.Exit()
		if out := pt.Output(); code != 2 || !strings.Contains(out, tc.want) {
			t.Errorf("%q: exit status %d, output %q, want %q", tc.args, code, out, tc.want)
		}
	}
}
