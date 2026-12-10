// SPDX-FileCopyrightText: 2026 Philip Eklöf
//
// SPDX-License-Identifier: MIT

package main

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"pxy.se/go/binate/internal/ptytest"
)

// TestEditArchiveCopies checks the read-only editor copy from a tree and
// from a file view inside a nested archive, with extraction turned off.
func TestEditArchiveCopies(t *testing.T) {
	const first = "the outer file is longer\n"
	const second = "nested\n"
	inner := writeFiles(t, map[string]string{"b.txt": second})
	outer := writeFiles(t, map[string]string{"a.txt": first})
	writeFile(t, filepath.Join(outer, "inner.tar.gz"), gzipped(t, tarOf(t, inner, nil)))
	data := zipOf(t, outer, nil)
	archive := writeFile(t, filepath.Join(t.TempDir(), "outer.zip"), data)
	tmp := t.TempDir()
	e := newFakeEditor(t)
	e.do("inspect")
	cmd := spectate(t, "--extract-dir", "", archive)
	cmd.Env = append(cmd.Env, "TMPDIR="+tmp, "VISUAL="+filepath.Join(e.dir, "edit"))
	pt, offset := startSpectate(t, cmd)
	screen := func(want string) string { return pt.WaitScreen(100, 30, offset, want) }
	checkEdit := func(name, contents string, replace bool) {
		t.Helper()
		chooseInMenu(t, pt, offset, "")
		screen("Edit (read-only)")
		start := len(pt.Output())
		pt.Write("e")
		offset = pt.Wait(start, "editor ready")
		log := e.log()
		if len(log) == 0 {
			t.Fatal("the editor did not log its argument")
		}
		copyFile := log[len(log)-1]
		info, err := os.Stat(copyFile)
		if err != nil {
			t.Fatal(err)
		}
		if filepath.Ext(copyFile) != filepath.Ext(name) || info.Mode().Perm() != 0o400 {
			t.Errorf("the editor opened %s with mode %v", copyFile, info.Mode())
		}
		if got, err := os.ReadFile(copyFile); err != nil || string(got) != contents {
			t.Errorf("the editor opened %q, want %q (error %v)", got, contents, err)
		}
		if replace {
			// Simulate a forced save by renaming a new file into place.
			newFile := writeFile(t, copyFile+".new", []byte("replacement\n"))
			if err := os.Rename(newFile, copyFile); err != nil {
				t.Fatal(err)
			}
		}
		pt.Write("\r")
		offset = pt.Wait(offset, enterScreen)
		if _, err := os.Stat(copyFile); !os.IsNotExist(err) {
			t.Errorf("editor copy after exit: %v", err)
		}
	}
	screen("a.txt")
	checkEdit("a.txt", first, true)
	pt.Write("/inner\r")
	chooseInMenu(t, pt, offset, "o")
	screen("b.txt")
	chooseInMenu(t, pt, offset, "v")
	screen("[1 line]")
	checkEdit("b.txt", second, false)
	screen("[1 line]")
	quit(t, pt, offset, "x")
	if code := pt.Exit(); code != 0 {
		t.Errorf("exit status %d", code)
	}
	if got, err := os.ReadFile(archive); err != nil || !bytes.Equal(got, data) {
		t.Errorf("the archive changed (error %v)", err)
	}
	if entries, err := os.ReadDir(tmp); err != nil || len(entries) != 0 {
		t.Errorf("temporary directory after exit: %v, %v", entries, err)
	}
}

// TestOpenNested checks archives opened in the tree, one inside another:
// a gzipped tar archive in a zip archive, read as a stream, and a zip
// archive in it, read from where it is stored, each compared with the
// directory on the other side, and going back from each. It also checks
// that the menu on a file that is no archive leaves Open out.
func TestOpenNested(t *testing.T) {
	deep := writeFiles(t, map[string]string{"same": "x\n", "changed": "one\n"})
	other := writeFiles(t, map[string]string{"same": "x\n", "changed": "two\n", "extra": "e\n"})
	tmp := t.TempDir()
	inner := writeFiles(t, map[string]string{"notes": "n\n", "more": "m\n"})
	writeFile(t, filepath.Join(inner, "deep.zip"), zipOf(t, deep, nil))
	outer := writeFiles(t, map[string]string{"readme": "r\n"})
	writeFile(t, filepath.Join(outer, "inner.tar.gz"), gzipped(t, tarOf(t, inner, nil)))
	archive := writeFile(t, filepath.Join(tmp, "outer.zip"), zipOf(t, outer, nil))

	pt, offset := startInTerminal(t, "zip:"+archive, other)
	screen := func(want string) string { return pt.WaitScreen(100, 30, offset, want) }
	screen("[2 left] [3 right]")
	// The menu on a file that is no archive leaves Open out.
	pt.Write("/readme\r")
	menuWithout(t, pt, offset, "Open")
	screen("[2 left] [3 right]")
	pt.Write("/inner\r")
	chooseInMenu(t, pt, offset, "o")
	screen("[3 left] [3 right]")
	screen("zip:inner.tar.gz")
	pt.Write("/deep\r")
	chooseInMenu(t, pt, offset, "o")
	screen("[1 identical] [1 right] [1 contents]")
	screen("inner.tar.gz:deep.zip")
	// Back, then the search ended, then back again.
	pressEsc(pt)
	screen("[3 left] [3 right]")
	pressEsc(pt)
	pressEsc(pt)
	screen("[2 left] [3 right]")
	quit(t, pt, offset, "x")
	if code := pt.Exit(); code != 0 {
		t.Errorf("exit status %d", code)
	}
}

// TestOpenGit checks archives in two git revisions opened on both sides,
// read as streams, and a directory opened on one side only, compared with
// the other side's whole tree.
func TestOpenGit(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}
	repo := t.TempDir()
	run := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = repo
		cmd.Env = append(os.Environ(), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null",
			"GIT_AUTHOR_NAME=a", "GIT_AUTHOR_EMAIL=a@example.org", "GIT_COMMITTER_NAME=a", "GIT_COMMITTER_EMAIL=a@example.org")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	first := writeFiles(t, map[string]string{"same": "x\n", "changed": "one\n"})
	second := writeFiles(t, map[string]string{"same": "x\n", "changed": "two\n", "added": "a\n"})
	run("init", "-q", "-b", "main")
	writeFile(t, filepath.Join(repo, "a.tar"), tarOf(t, first, nil))
	if err := os.Mkdir(filepath.Join(repo, "dir"), 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(repo, "dir", "same"), []byte("x\n"))
	run("add", "-A")
	run("commit", "-q", "-m", "first")
	writeFile(t, filepath.Join(repo, "a.tar"), tarOf(t, second, nil))
	run("commit", "-q", "-a", "-m", "second")

	pt := startIn(t, repo, "-g", "HEAD~", "HEAD")
	offset := pt.Wait(0, enterScreen)
	screen := func(want string) string { return pt.WaitScreen(100, 30, offset, want) }
	screen("[1 identical] [1 contents]")
	pt.Write("*/a.tar\r")
	chooseInMenu(t, pt, offset, "o")
	screen("Select sides to open")
	pt.Write("o")
	screen("HEAD~:a.tar")
	screen("[1 identical] [1 right] [1 contents]")
	pressEsc(pt)
	pressEsc(pt)
	screen("[2 items total] [1 identical] [1 contents]")
	pt.Write("/dir\r")
	chooseInMenu(t, pt, offset, "o")
	screen("Select sides to open")
	pt.Write("h")
	screen("HEAD~:dir")
	screen("[1 left] [2 right]")
	pressEsc(pt)
	pressEsc(pt)
	screen("[2 items total] [1 identical] [1 contents]")
	quit(t, pt, offset, "x")
	if code := pt.Exit(); code != 0 {
		t.Errorf("exit status %d", code)
	}
}

// TestArchiveWithin checks what to compare in an archive given after it
// and a colon, as the tree's titles show it: a directory in it, and an
// archive in another, opened as the o key opens them, given with their
// formats and as imaginate takes them.
func TestArchiveWithin(t *testing.T) {
	v1 := writeFiles(t, map[string]string{"app-1.0/same": "x\n", "app-1.0/changed": "one\n", "app-1.0/old": "o\n"})
	v2 := writeFiles(t, map[string]string{"app-1.1/same": "x\n", "app-1.1/changed": "two\n", "app-1.1/new": "n\n", "app-1.1/extra": "e\n"})
	tmp := t.TempDir()
	one := writeFile(t, filepath.Join(tmp, "one.tar"), tarOf(t, v1, nil))
	nest := writeFiles(t, nil)
	writeFile(t, filepath.Join(nest, "two.tgz"), gzipped(t, tarOf(t, v2, nil)))
	outer := writeFile(t, filepath.Join(tmp, "outer.zip"), zipOf(t, nest, nil))
	for _, tc := range []struct {
		name string
		cmd  *exec.Cmd
		want []string
	}{
		{"directories", binate(t, "tar:"+one+":app-1.0", "zip:"+outer+":two.tgz:app-1.1/"),
			[]string{"[1 identical] [1 left] [2 right] [1 contents]", "one.tar:app-1.0 ", "zip:two.tgz:app-1.1 "}},
		{"imaginate", imaginate(t, outer+":two.tgz:app-1.1", filepath.Join(v2, "app-1.1")),
			[]string{"[4 identical]"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			pt := ptytest.Open(t, 100, 30)
			pt.Start(tc.cmd)
			offset := pt.Wait(0, enterScreen)
			for _, want := range tc.want {
				pt.WaitScreen(100, 30, offset, want)
			}
			quit(t, pt, offset, "x")
			if code := pt.Exit(); code != 0 {
				t.Errorf("exit status %d", code)
			}
		})
	}
}

// TestArchiveWithinErrors checks the errors of what to compare in an
// archive.
func TestArchiveWithinErrors(t *testing.T) {
	dir := t.TempDir()
	one := writeFile(t, filepath.Join(dir, "one.tar"), tarOf(t, writeFiles(t, map[string]string{"app/f": "x\n"}), nil))
	for _, tc := range []struct {
		args []string
		want string
		// popup is whether it fails reading, on the screen.
		popup bool
	}{
		{[]string{"tar:" + one + ":none", dir}, one + ":none: no such file or directory", true},
		{[]string{"tar:" + one + ":app/f", dir}, one + ":app/f: not a *archive by its start", true},
		{[]string{"tar:" + one + ":app/f:x", dir}, one + ":app/f: not a *archive by its start", true},
		{[]string{"tar:" + dir + "/none.tar:app", dir}, dir + "/none.tar:app: no such file", false},
	} {
		code, out := failing(t, binateWithin(t, 10*time.Second, tc.args...), tc.popup)
		// A * stands for the formats, in order, as they are added to.
		start, end, _ := strings.Cut(tc.want, "*")
		at := strings.Index(out, start)
		if code != 2 || at < 0 || !strings.Contains(out[at:], end) {
			t.Errorf("%q: exit status %d, output %q, want %q", tc.args, code, out, tc.want)
		}
	}
}

// TestMenuSelectsOpen checks that the menu that Enter opens on an archive
// has Open selected, though the archive's name doesn't tell what it is. It
// also checks that the menu on a file that is no archive has Diff
// selected.
func TestMenuSelectsOpen(t *testing.T) {
	inner := writeFiles(t, map[string]string{"f": "x\n"})
	left := writeFiles(t, map[string]string{"text": "one\n"})
	right := writeFiles(t, map[string]string{"text": "two\n"})
	writeFile(t, filepath.Join(left, "packed"), tarOf(t, inner, nil))
	writeFile(t, filepath.Join(right, "packed"), gzipped(t, tarOf(t, inner, nil)))
	pt, offset := startInTerminal(t, left, right)
	screen := func(want string) string { return pt.WaitScreen(100, 30, offset, want) }
	screen("[2 contents]")
	// The tree lists packed and then text. Enter runs the row selected.
	chooseInMenu(t, pt, offset, "\r")
	screen("Select sides to open")
	pt.Write("o")
	screen("[1 items total] [1 identical]")
	pressEsc(pt)
	screen("[2 contents]")
	pt.Write("j")
	chooseInMenu(t, pt, offset, "\r")
	screen("| │1 two")
	pressEsc(pt)
	screen("[2 contents]")
	quit(t, pt, offset, "x")
	if code := pt.Exit(); code != 0 {
		t.Errorf("exit status %d", code)
	}
}
