// SPDX-FileCopyrightText: 2026 Philip Eklöf
//
// SPDX-License-Identifier: MIT

package main

import (
	"archive/tar"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"pxy.se/go/binate/internal/display"
	"pxy.se/go/binate/internal/ptytest"
)

// TestExtract checks that a directory of an archive and of a directory,
// on both sides, is extracted with what it holds, into the session's
// directory in the extract directory, under the names given, with modes
// and times, replacing what was extracted before once confirmed, and that
// a name outside it is refused.
func TestExtract(t *testing.T) {
	mtime := time.Date(2020, 1, 2, 3, 4, 5, 0, time.UTC)
	src := writeFiles(t, map[string]string{"app/f": "left\n", "app/sub/g": "g\n"})
	if err := os.Chmod(filepath.Join(src, "app/f"), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("f", filepath.Join(src, "app/link")); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{"app/f", "app/sub/g", "app/sub", "app"} {
		if err := os.Chtimes(filepath.Join(src, p), mtime, mtime); err != nil {
			t.Fatal(err)
		}
	}
	archive := writeFile(t, filepath.Join(t.TempDir(), "app.tar"), tarOf(t, src, func(h *tar.Header) {
		if h.Typeflag == tar.TypeSymlink {
			h.Linkname = "f"
		}
	}))
	other := writeFiles(t, map[string]string{"app/f": "right\n"})
	dir := t.TempDir()

	pt, offset := startInTerminal(t, "--extract-dir", dir, "tar:"+archive, other)
	screen := func(want string) string { return pt.WaitScreen(100, 30, offset, want) }
	screen("[1 contents]")
	pt.Write("/app\r")
	pt.Write("ax")
	screen("Select sides to extract")
	pt.Write("x")
	screen("Extract the left side")
	screen("to │ left/app")
	pt.Write("\r")
	screen("Extract the right side")
	screen("to │ right/app")
	pt.Write("\r")
	screen("│ 5 entries, ")
	screen("│ 2 entries, ")
	pt.Write("q")

	// Again, confirming the overwrites, and refusing a name outside.
	pt.Write("ax")
	screen("Select sides to extract")
	pt.Write("x")
	screen("Extract the left side")
	pt.Write("\r")
	screen("This exists, and is replaced with all it holds.")
	pt.Write("y")
	screen("Extract the right side")
	pt.Write("\x15../x\r")
	screen("not in the extract directory")
	pt.Write("q")
	pt.Write("\x15right/app\r")
	screen("This exists, and is replaced with all it holds.")
	pt.Write("y")
	screen("│ 2 entries, ")
	pt.Write("q")
	quit(t, pt, offset, "x")
	if code := pt.Exit(); code != 0 {
		t.Errorf("exit status %d", code)
	}

	sessions, err := filepath.Glob(filepath.Join(dir, "app.tar@*", "*"))
	if err != nil || len(sessions) != 1 {
		t.Fatalf("sessions %q, %v", sessions, err)
	}
	session := sessions[0]
	umask := unix.Umask(0)
	unix.Umask(umask)
	for p, want := range map[string]string{"left/app/f": "left\n", "left/app/sub/g": "g\n", "right/app/f": "right\n"} {
		if b, err := os.ReadFile(filepath.Join(session, p)); err != nil || string(b) != want {
			t.Errorf("%s: %q, %v, want %q", p, b, err, want)
		}
	}
	info, err := os.Stat(filepath.Join(session, "left/app/f"))
	if err != nil {
		t.Fatal(err)
	}
	if want := os.FileMode(0o750 &^ umask); info.Mode() != want || !info.ModTime().Equal(mtime) {
		t.Errorf("left/app/f: mode %v, mtime %v, want %v, %v", info.Mode(), info.ModTime(), want, mtime)
	}
	if info, err := os.Stat(filepath.Join(session, "left/app")); err != nil || !info.ModTime().Equal(mtime) {
		t.Errorf("left/app: %v, %v, want mtime %v", info, err, mtime)
	}
	if target, err := os.Readlink(filepath.Join(session, "left/app/link")); err != nil || target != "f" {
		t.Errorf("left/app/link: %q, %v", target, err)
	}
}

// TestExtractOff checks that an empty BINATE_EXTRACT_DIR, or an empty
// --extract-dir overriding the variable, turns extracting off, that x and
// the Actions popup then say so, and that a session that extracts nothing
// leaves no directory behind.
func TestExtractOff(t *testing.T) {
	src := writeFiles(t, map[string]string{"f": "x\n"})
	other := writeFiles(t, map[string]string{"f": "y\n"})
	dir := t.TempDir()
	tmp := t.TempDir()
	for _, args := range [][]string{{src, other}, {"--extract-dir", "", src, other}} {
		pt := ptytest.Open(t, 100, 30)
		cmd := binate(t, args...)
		cmd.Env = append(cmd.Env, "TMPDIR="+tmp)
		if len(args) > 2 {
			cmd.Env = append(cmd.Env, extractDirEnv+"="+dir)
		}
		pt.Start(cmd)
		offset := pt.Wait(0, enterScreen)
		pt.WaitScreen(100, 30, offset, "[1 contents]")
		for _, keys := range []string{"ax", "x"} {
			pt.Write(keys)
			pt.WaitScreen(100, 30, offset, "extracting is turned off by an empty --extract-dir or BINATE_EXTRACT_DIR")
			pt.Write("j")
			pt.WaitScreen(100, 30, offset, "[1 contents]")
		}
		quit(t, pt, offset, "x")
		if code := pt.Exit(); code != 0 {
			t.Errorf("%q: exit status %d", args, code)
		}
	}
	for _, d := range []string{dir, tmp} {
		if entries, err := os.ReadDir(d); err != nil || len(entries) != 0 {
			t.Errorf("%s used: %v, %v", d, entries, err)
		}
	}

	dir = t.TempDir()
	pt, offset := startInTerminal(t, "--extract-dir", dir, src, other)
	pt.WaitScreen(100, 30, offset, "[1 contents]")
	quit(t, pt, offset, "x")
	if code := pt.Exit(); code != 0 {
		t.Errorf("exit status %d", code)
	}
	if entries, err := os.ReadDir(dir); err != nil || len(entries) != 0 {
		t.Errorf("left in the extract directory: %v, %v", entries, err)
	}
}

// TestExtractDefault checks that without --extract-dir or
// BINATE_EXTRACT_DIR, extractions go to a new directory in TMPDIR, whose
// path is printed on exit, escaped, and that a session that extracts
// nothing leaves nothing there. When no directory can be made in TMPDIR,
// binate still starts, warns, and x says why extracting is off.
func TestExtractDefault(t *testing.T) {
	src := writeFiles(t, map[string]string{"f": "x\n"})
	// A line feed in the path must not reach the terminal as one.
	tmp := filepath.Join(realTempDir(t), "new\nline")
	if err := os.Mkdir(tmp, 0o700); err != nil {
		t.Fatal(err)
	}
	start := func(tmp string) (*ptytest.Term, int) {
		pt := ptytest.Open(t, 100, 30)
		cmd := binate(t, src, t.TempDir())
		cmd.Env = append(withoutEnv(cmd.Env, extractDirEnv), "TMPDIR="+tmp)
		pt.Start(cmd)
		return pt, pt.Wait(0, enterScreen)
	}

	pt, offset := start(tmp)
	pt.WaitScreen(100, 30, offset, "[1 left]")
	quit(t, pt, offset, "x")
	if code := pt.Exit(); code != 0 {
		t.Errorf("exit status %d", code)
	}
	if entries, err := os.ReadDir(tmp); err != nil || len(entries) != 0 {
		t.Errorf("left in TMPDIR: %v, %v", entries, err)
	}
	if strings.Contains(pt.Output(), "extracted into") {
		t.Error("printed a directory with nothing extracted")
	}

	pt, offset = start(tmp)
	screen := func(want string) string { return pt.WaitScreen(100, 30, offset, want) }
	screen("[1 left]")
	pt.Write("/f\r")
	pt.Write("x")
	screen("to │ left/f")
	pt.Write("\r")
	screen("any key closes")
	pt.Write("q")
	quit(t, pt, offset, "x")
	if code := pt.Exit(); code != 0 {
		t.Errorf("exit status %d", code)
	}
	sessions, err := filepath.Glob(filepath.Join(tmp, "binate-*"))
	if err != nil || len(sessions) != 1 {
		t.Fatalf("sessions %q, %v", sessions, err)
	}
	name := regexp.MustCompile(`^binate-\d{6}\.\d{6}-[0-9A-Za-z]{6}$`)
	if !name.MatchString(filepath.Base(sessions[0])) {
		t.Errorf("session named %s", filepath.Base(sessions[0]))
	}
	if b, err := os.ReadFile(filepath.Join(sessions[0], "left/f")); err != nil || string(b) != "x\n" {
		t.Errorf("left/f: %q, %v", b, err)
	}
	if out := pt.Output(); !strings.Contains(out, "extracted into "+display.Stderr(sessions[0])+"\r\n") {
		t.Errorf("the session's path is not printed on exit in %q", out[strings.LastIndex(out, leaveScreen):])
	}

	pt, offset = start(filepath.Join(src, "f"))
	screen("[1 left]")
	pt.Write("x")
	screen("extracting is off, as no directory could be made in TMPDIR")
	quit(t, pt, offset, "x")
	if code := pt.Exit(); code != 0 {
		t.Errorf("exit status %d", code)
	}
	if out := pt.Output(); !strings.Contains(out, "warning: extracting is off") {
		t.Errorf("no warning in %q", out)
	}
}

// TestExtractDefaultHidden checks that the session's directory, made at
// startup in TMPDIR, is not shown as a difference when TMPDIR is in a
// compared directory, and that extracting that directory still works,
// without the session's directory in it.
func TestExtractDefaultHidden(t *testing.T) {
	src := writeFiles(t, map[string]string{"tmp/f": "x\n"})
	other := writeFiles(t, map[string]string{"tmp/f": "x\n"})
	pt := ptytest.Open(t, 100, 30)
	cmd := binate(t, src, other)
	cmd.Env = append(withoutEnv(cmd.Env, extractDirEnv), "TMPDIR="+filepath.Join(src, "tmp"))
	pt.Start(cmd)
	offset := pt.Wait(0, enterScreen)
	screen := func(want string) string { return pt.WaitScreen(100, 30, offset, want) }
	if scr := screen("[1 identical]"); strings.Contains(scr, "binate-") || strings.Contains(scr, "left]") {
		t.Errorf("the session's directory is shown:\n%s", scr)
	}
	pt.Write("*")
	pt.Write("/tmp\r")
	pt.Write("x")
	screen("Select sides to extract")
	pt.Write("h")
	screen("to │ left/tmp")
	pt.Write("\r")
	screen("any key closes")
	pt.Write("q")
	quit(t, pt, offset, "x")
	if code := pt.Exit(); code != 0 {
		t.Errorf("exit status %d", code)
	}
	files, err := filepath.Glob(filepath.Join(src, "tmp/binate-*", "left/tmp/*"))
	if err != nil || len(files) != 1 || filepath.Base(files[0]) != "f" {
		t.Errorf("extracted %q, %v, want only f", files, err)
	}
}

// withoutEnv returns env without the variable name.
func withoutEnv(env []string, name string) []string {
	var kept []string
	for _, kv := range env {
		if n, _, _ := strings.Cut(kv, "="); n != name {
			kept = append(kept, kv)
		}
	}
	return kept
}

// TestExtractGit checks that a directory of a git revision is extracted
// in git mode, with x in the tree, where the session's directory is named for the revisions,
// and Landlock lets the child write beneath it only, in both its layers.
func TestExtractGit(t *testing.T) {
	repo := gitRepo(t)
	dir := t.TempDir()
	pt, offset := startInTerminal(t, "-g", "-C", repo, "--extract-dir", dir, "HEAD~1", "HEAD")
	screen := func(want string) string { return pt.WaitScreen(100, 30, offset, want) }
	screen("[1 contents]")
	pt.Write("/dir\r")
	// x in the tree, as in the Actions popup.
	pt.Write("x")
	screen("Select sides to extract")
	pt.Write("h")
	screen("to │ left/dir")
	pt.Write("\r")
	screen("│ 2 entries, ")
	pt.Write("q")
	quit(t, pt, offset, "x")
	if code := pt.Exit(); code != 0 {
		t.Errorf("exit status %d", code)
	}
	files, err := filepath.Glob(filepath.Join(dir, "HEAD~1@HEAD", "*", "left/dir/changed"))
	if err != nil || len(files) != 1 {
		t.Fatalf("extracted %q, %v", files, err)
	}
	if b, err := os.ReadFile(files[0]); err != nil || string(b) != "one\ntwo\n" {
		t.Errorf("%s: %q, %v", files[0], b, err)
	}
}

// TestExtractUnreadable checks that extracting a directory on disk that
// holds a file that can't be read extracts the rest, and says which
// could not be read, and why.
func TestExtractUnreadable(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root reads everything")
	}
	src := writeFiles(t, map[string]string{"lib/ok": "ok\n", "lib/secret": "s\n"})
	if err := os.Chmod(filepath.Join(src, "lib/secret"), 0); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	pt, offset := startInTerminal(t, "--extract-dir", dir, src, t.TempDir())
	screen := func(want string) string { return pt.WaitScreen(100, 30, offset, want) }
	screen("[2 left]")
	pt.Write("/lib\r")
	pt.Write("x")
	screen("to │ left/lib")
	pt.Write("\r")
	screen("Extracted, except 1 entry that could not be read")
	// The failure starts with the path, whose length varies with TMPDIR
	// and the random name of the temporary directory. The popup wraps it
	// anywhere, so it is read with the breaks and spaces taken out.
	scr := screen("any key closes")
	if got := boxValue(scr, "failed │ "); !strings.HasSuffix(got, "/lib/secret:permissiondenied") {
		t.Errorf("failure %q, want lib/secret's permission denied", got)
	}
	pt.Write("q")
	quit(t, pt, offset, "x")
	if code := pt.Exit(); code != 0 {
		t.Errorf("exit status %d", code)
	}
	files, err := filepath.Glob(filepath.Join(dir, "*", "*", "left/lib/*"))
	if err != nil || len(files) != 1 || filepath.Base(files[0]) != "ok" {
		t.Errorf("extracted %q, %v, want only ok", files, err)
	}
}

// boxValue returns the value after label on the screen and its wrapped
// continuation, the text up to the box's next │ on each line until one
// without any, joined with the spaces removed.
func boxValue(scr, label string) string {
	var b strings.Builder
	col := -1
	for _, line := range strings.Split(scr, "\n") {
		runes := []rune(line)
		if col < 0 {
			i := strings.Index(line, label)
			if i < 0 {
				continue
			}
			col = len([]rune(line[:i+len(label)]))
		}
		if col > len(runes) {
			break
		}
		text, _, _ := strings.Cut(string(runes[col:]), "│")
		text = strings.ReplaceAll(text, " ", "")
		if text == "" {
			break
		}
		b.WriteString(text)
	}
	return b.String()
}
