// SPDX-FileCopyrightText: 2026 Philip Eklöf
//
// SPDX-License-Identifier: MIT

package gitroot

import (
	"bytes"
	"errors"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"
	"pxy.se/go/git"

	"pxy.se/go/binate/internal/scan"
	"pxy.se/go/binate/internal/source"
)

// testRepo is a repository made by git for a test, which is skipped if git
// is not installed. binate never runs git, and only its tests do.
type testRepo struct {
	t      testing.TB
	dir    string
	format *git.Format
}

// newTestRepo makes an empty repository of format f, its work tree in a
// temporary directory.
func newTestRepo(t testing.TB, f *git.Format) *testRepo {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}
	r := &testRepo{t: t, dir: t.TempDir(), format: f}
	r.git("init", "-q", "--object-format="+f.String())
	return r
}

// TestMain unsets Git's variables before the tests, as a Git hook running
// them sets GIT_DIR and GIT_INDEX_FILE, which would point the git they run
// at another repository than their fixture's.
func TestMain(m *testing.M) {
	for _, kv := range os.Environ() {
		if name, _, _ := strings.Cut(kv, "="); strings.HasPrefix(name, "GIT_") {
			_ = os.Unsetenv(name)
		}
	}
	// The modes of the files that the tests make depend on the umask.
	unix.Umask(0o022)
	os.Exit(m.Run())
}

// git runs git in the repository and returns its output.
func (r *testRepo) git(args ...string) string {
	r.t.Helper()
	cmd := r.command(args...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		r.t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, stderr.String())
	}
	return string(out)
}

// command returns the command running git in the repository.
func (r *testRepo) command(args ...string) *exec.Cmd {
	cmd := exec.Command("git", args...)
	cmd.Dir = r.dir
	home := r.t.TempDir()
	cmd.Env = append(os.Environ(),
		"HOME="+home, "XDG_CONFIG_HOME="+home, "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null",
		"GIT_AUTHOR_NAME=a", "GIT_AUTHOR_EMAIL=a@example.org", "GIT_AUTHOR_DATE=2026-01-01T00:00:00Z",
		"GIT_COMMITTER_NAME=a", "GIT_COMMITTER_EMAIL=a@example.org", "GIT_COMMITTER_DATE=2026-01-01T00:00:00Z",
	)
	return cmd
}

// write writes files into the work tree, as tree in scan's tests does. A
// trailing "/" makes a directory, "->target" a symlink and "*" before the
// contents an executable.
func (r *testRepo) write(files map[string]string) {
	r.t.Helper()
	for p, contents := range files {
		full := filepath.Join(r.dir, p)
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			r.t.Fatal(err)
		}
		var err error
		switch {
		case strings.HasSuffix(p, "/"):
			err = os.MkdirAll(full, 0o755)
		case strings.HasPrefix(contents, "->"):
			_ = os.Remove(full)
			err = os.Symlink(contents[2:], full)
		case strings.HasPrefix(contents, "*"):
			err = os.WriteFile(full, []byte(contents[1:]), 0o755)
		default:
			err = os.WriteFile(full, []byte(contents), 0o644)
		}
		if err != nil {
			r.t.Fatal(err)
		}
	}
}

// commit commits everything in the work tree and returns the commit.
func (r *testRepo) commit() git.ID {
	r.t.Helper()
	r.git("add", "-A")
	r.git("commit", "-q", "--allow-empty", "-m", "c")
	return r.id("HEAD")
}

// id returns the object rev names.
func (r *testRepo) id(rev string) git.ID {
	r.t.Helper()
	id, err := git.ParseID(r.format, strings.TrimSpace(r.git("rev-parse", "--verify", rev)))
	if err != nil {
		r.t.Fatal(err)
	}
	return id
}

// open opens the repository with the library, found from its work tree's
// top as binate finds it, and closes it when the test ends.
func (r *testRepo) open() *git.Repository {
	r.t.Helper()
	noEnv := func(string) string { return "" }
	top, err := git.FindTop(r.dir, noEnv)
	if err != nil {
		r.t.Fatal(err)
	}
	loc, err := git.Discover(top, r.dir)
	if err != nil {
		r.t.Fatal(err)
	}
	repo, err := git.Open(loc)
	if err != nil {
		r.t.Fatal(err)
	}
	r.t.Cleanup(func() {
		if err := repo.Close(); err != nil {
			r.t.Error(err)
		}
	})
	return repo
}

// loosePath returns the path of the loose object id in the objects
// directory dir.
func loosePath(dir string, id git.ID) string {
	hex := id.String()
	return filepath.Join(dir, hex[:2], hex[2:])
}

// testFiles are files of every kind a tree records.
var testFiles = map[string]string{
	"a.txt":         "hello\n",
	"empty":         "",
	"run.sh":        "*#!/bin/sh\n",
	"link":          "->a.txt",
	"dir/b.txt":     "b\n",
	"dir/sub/c.bin": "\x00\x01\x02",
	"dir/sub/d":     strings.Repeat("large\n", 100000),
}

// commitTree returns the tree of commit, with its history, shown as name.
func commitTree(t *testing.T, repo *git.Repository, commit git.ID, name string) *Tree {
	t.Helper()
	tree, err := repo.Objects().PeelTree(commit)
	if err != nil {
		t.Fatal(err)
	}
	root, err := NewTree(repo.Objects(), git.Target{ID: tree, Mode: git.ModeTree, Commit: commit}, name)
	if err != nil {
		t.Fatal(err)
	}
	return root
}

// resolveTree returns the tree rev names in repo, shown as rev.
func resolveTree(t *testing.T, repo *git.Repository, rev string) *Tree {
	t.Helper()
	target, err := repo.Resolve(rev)
	if err != nil {
		t.Fatalf("%s: %v", rev, err)
	}
	root, err := NewTree(repo.Objects(), target, rev)
	if err != nil {
		t.Fatalf("%s: %v", rev, err)
	}
	return root
}

// headTree returns the tree of r's HEAD, shown as "HEAD".
func headTree(t *testing.T, r *testRepo) *Tree {
	t.Helper()
	return resolveTree(t, r.open(), "HEAD")
}

// openIndex returns r's index as a root.
func openIndex(t *testing.T, r *testRepo) *Index {
	t.Helper()
	repo := r.open()
	x, err := repo.OpenIndex()
	if err != nil {
		t.Fatal(err)
	}
	return NewIndex(x, repo.Objects().Format())
}

// openWorkTree returns r's work tree as a root, read with the user's and
// the system's configuration global, and closes it when the test ends.
func openWorkTree(t *testing.T, r *testRepo, global git.GlobalConfig) *WorkTree {
	t.Helper()
	repo := r.open()
	w, err := repo.OpenWorkTree(global)
	if err != nil {
		t.Fatal(err)
	}
	tree := NewWorkTree(w, repo.Objects().Format())
	t.Cleanup(func() { _ = tree.Close() })
	return tree
}

// listFiles returns the paths of the entries of root that are no
// directories, sorted. An unmerged entry of the index, which has no
// stat, is among them.
func listFiles(t *testing.T, root source.Root) []string {
	t.Helper()
	var out []string
	var walk func(string)
	walk = func(dir string) {
		names, err := root.ReadDir(dir)
		if err != nil {
			t.Fatal(err)
		}
		for _, name := range names {
			rel := path.Join(dir, name)
			st, err := root.Stat(rel)
			switch {
			case errors.Is(err, git.ErrUnmerged):
				out = append(out, rel)
			case err != nil:
				t.Fatal(err)
			case st.Mode&0o170000 == 0o040000:
				walk(rel)
			default:
				out = append(out, rel)
			}
		}
	}
	walk("")
	slices.Sort(out)
	return out
}

// readFile returns the contents of the file at rel of root.
func readFile(t *testing.T, root source.Root, rel string) string {
	t.Helper()
	f, err := root.Open(rel, false)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	data, err := io.ReadAll(f)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// scanWait scans left and right with opts and waits for the scan to
// finish, failing the test if it takes too long.
func scanWait(t *testing.T, left, right source.Root, opts scan.Options) *scan.Scan {
	t.Helper()
	s := scan.Start(left, right, opts, nil)
	done := make(chan struct{})
	go func() { s.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("the scan did not finish")
	}
	return s
}

// scanned scans left and right, comparing compare, and returns the mark
// of each entry by path.
func scanned(t *testing.T, left, right source.Root, compare scan.Attrs) map[string]rune {
	t.Helper()
	s := scanWait(t, left, right, scan.Options{Compare: compare})
	marks := map[string]rune{}
	var walk func(n *scan.Node)
	walk = func(n *scan.Node) {
		if n.Parent != nil {
			marks[n.Path()] = n.Mark()
		}
		for _, c := range n.Children {
			walk(c)
		}
	}
	walk(s.Root)
	return marks
}

// gitStatus returns the status git gives each path, as two letters, with
// a path both deleted and untracked as deleted.
func gitStatus(t *testing.T, r *testRepo) map[string]string {
	t.Helper()
	out := r.git("status", "--porcelain=v1", "-z", "--no-renames", "--untracked-files=all")
	want := map[string]string{}
	for line := range strings.SplitSeq(strings.TrimSuffix(out, "\x00"), "\x00") {
		if line == "" {
			continue
		}
		code, name := line[:2], line[3:]
		if _, ok := want[name]; !ok || code != "??" {
			want[name] = code
		}
	}
	return want
}

// settle dates r's work tree files an hour back and refreshes the index's
// stat data of them, as for files staged well before the index was last
// written, which aren't read to tell they are unchanged.
func settle(t *testing.T, r *testRepo) {
	t.Helper()
	past := time.Now().Add(-time.Hour)
	err := filepath.WalkDir(r.dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.Name() == ".git" {
			if err == nil {
				err = filepath.SkipDir
			}
			return err
		}
		if d.Type().IsRegular() {
			return os.Chtimes(p, past, past)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	// This exits 1 with files changed since staged, which stay so.
	_ = r.command("update-index", "-q", "--refresh").Run()
}
