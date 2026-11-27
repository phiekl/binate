// SPDX-FileCopyrightText: 2026 Philip Eklöf
//
// SPDX-License-Identifier: MIT

package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// TestOpenNested checks archives opened in the tree, one inside another:
// a gzipped tar archive in a zip archive, read as a stream, and a zip
// archive in it, read from where it is stored, each compared with the
// directory on the other side, and going back from each, and a file
// opened that is no archive.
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
	// A file that is no archive says so, then the tree is back.
	pt.Write("/readme\r")
	pt.Write("o")
	screen("archive by its start.")
	pt.Write("x")
	screen("[2 left] [3 right]")
	pt.Write("/inner\r")
	pt.Write("o")
	screen("[3 left] [3 right]")
	screen("zip:inner.tar.gz")
	pt.Write("/deep\r")
	pt.Write("o")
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
	pt.Write("o")
	screen("Select sides to open")
	pt.Write("o")
	screen("HEAD~:a.tar")
	screen("[1 identical] [1 right] [1 contents]")
	pressEsc(pt)
	pressEsc(pt)
	screen("[2 items total] [1 identical] [1 contents]")
	pt.Write("/dir\r")
	pt.Write("o")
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
