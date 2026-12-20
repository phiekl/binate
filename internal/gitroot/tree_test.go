// SPDX-FileCopyrightText: 2026 Philip Eklöf
//
// SPDX-License-Identifier: MIT

package gitroot

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"golang.org/x/sys/unix"
	"pxy.se/go/git"

	"pxy.se/go/binate/internal/files"
	"pxy.se/go/binate/internal/scan"
	"pxy.se/go/binate/internal/source"
)

// twoCommits makes a repository with two commits differing in every way a
// tree can, and returns them.
func twoCommits(t *testing.T) (*testRepo, git.ID, git.ID) {
	t.Helper()
	r := newTestRepo(t, git.SHA1)
	r.write(testFiles)
	first := r.commit()
	r.git("rm", "-q", "empty")
	r.write(map[string]string{
		"a.txt":     "hello, changed\n",
		"new.txt":   "new\n",
		"run.sh":    "#!/bin/sh\n", // no longer executable
		"link":      "->dir",
		"dir/sub/d": strings.Repeat("large\n", 99999) + "LARGE\n", // same size
	})
	if err := os.Chmod(filepath.Join(r.dir, "run.sh"), 0o644); err != nil {
		t.Fatal(err)
	}
	r.git("add", "-A")
	// A submodule only has a commit's name in the tree.
	r.git("update-index", "--add", "--cacheinfo", "160000,"+first.String()+",sub")
	r.git("commit", "-q", "-m", "second")
	return r, first, r.id("HEAD")
}

// TestTree checks a tree's entries as the scan compares them, with the
// modes git records, no times and a file's size left to Stat, and its
// content IDs.
func TestTree(t *testing.T) {
	r, first, second := twoCommits(t)
	root := commitTree(t, r.open(), second, "HEAD")
	var _ source.Root = root

	if got := root.Path("dir/b.txt"); got != "HEAD:dir/b.txt" {
		t.Errorf("path %q", got)
	}
	for _, tc := range []struct {
		rel    string
		mode   uint32
		size   int64
		target string
	}{
		{"", unix.S_IFDIR | 0o755, 0, ""},
		{"a.txt", unix.S_IFREG | 0o644, 15, ""},
		{"dir", unix.S_IFDIR | 0o755, 0, ""},
		{"link", unix.S_IFLNK | 0o777, 3, "dir"},
	} {
		// A file's size is left to Stat, as the scan compares its ID.
		size := tc.size
		if tc.mode&unix.S_IFMT == unix.S_IFREG {
			size = -1
		}
		e, err := root.Entry(tc.rel, false)
		if err != nil || e.Mode != tc.mode || e.Size != size || e.Target != tc.target || !e.Mtime.IsZero() {
			t.Errorf("Entry(%q): %+v, %v", tc.rel, e, err)
		}
		st, err := root.Stat(tc.rel)
		if err != nil || st.Mode != tc.mode || st.Size != tc.size || st.Target != tc.target {
			t.Errorf("Stat(%q): %+v, %v", tc.rel, st, err)
		}
	}
	// A submodule is its commit, of another repository, and no file.
	if e, err := root.Entry("sub", false); err != nil || e.Mode != source.ModeGitlink || e.Target != first.String() {
		t.Errorf("Entry of a submodule: %+v, %v", e, err)
	}
	if st, err := root.Stat("sub"); err != nil || st.Mode != source.ModeGitlink || st.Target != first.String() {
		t.Errorf("Stat of a submodule: %+v, %v", st, err)
	}
	for _, rel := range []string{"", "dir", "link", "sub"} {
		if f, err := root.Open(rel, false); f != nil || !errors.Is(err, files.ErrNotRegular) {
			t.Errorf("Open(%q): %v, %v", rel, f, err)
		}
	}

	id, ok := root.ContentID("a.txt")
	if want := r.id("HEAD:a.txt"); !ok || id.Scheme != "git-sha1" || id.Sum != string(want.Bytes()) {
		t.Errorf("ContentID: %+v, %v", id, ok)
	}
	for _, rel := range []string{"", "dir", "link", "sub", "nope"} {
		if _, ok := root.ContentID(rel); ok {
			t.Errorf("ContentID(%q) of no file", rel)
		}
	}
}

// TestTreePath checks that an entry is named as git names it, after the
// name the tree was given.
func TestTreePath(t *testing.T) {
	r := newTestRepo(t, git.SHA1)
	r.write(map[string]string{"d/e/f": "f\n", "a": "a\n"})
	r.commit()
	r.git("branch", "-M", "main")
	repo := r.open()
	for _, tc := range []struct {
		rev, rel, want string
	}{
		{"HEAD", "", "HEAD"},
		{"HEAD", "a", "HEAD:a"},
		{"main", "d/e/f", "main:d/e/f"},
		{"HEAD:", "a", "HEAD:a"},
		{"HEAD:d", "e/f", "HEAD:d/e/f"},
		{"HEAD:d/", "e/f", "HEAD:d/e/f"},
		{"HEAD:./d", "e/f", "HEAD:./d/e/f"},
	} {
		t.Run(tc.rev+" "+tc.rel, func(t *testing.T) {
			if got := resolveTree(t, repo, tc.rev).Path(tc.rel); got != tc.want {
				t.Errorf("Path(%q) = %q, want %q", tc.rel, got, tc.want)
			}
		})
	}
}

// TestTreeSymlink checks that a symlink of a tree, which names nothing
// the tree can resolve for sure, is not followed, and is no directory.
func TestTreeSymlink(t *testing.T) {
	r := newTestRepo(t, git.SHA1)
	r.write(map[string]string{"dir/f": "f\n", "file": "x\n", "link": "->dir", "flink": "->file"})
	r.commit()
	checkRecordedSymlinks(t, map[string]source.Subtree{
		"tree":  headTree(t, r),
		"index": openIndex(t, r),
	})
}

// checkRecordedSymlinks checks roots holding the directory "dir", the
// file "file", the symlink "link" to "dir" and the symlink "flink" to
// "file". Following a symlink gives errFollow, and a symlink or a file is
// no directory to read or to open as a root.
func checkRecordedSymlinks(t *testing.T, roots map[string]source.Subtree) {
	t.Helper()
	for name, root := range roots {
		t.Run(name, func(t *testing.T) {
			for _, rel := range []string{"link", "flink"} {
				if _, err := root.Entry(rel, true); !errors.Is(err, errFollow) {
					t.Errorf("Entry(%q, true) = %v, want errFollow", rel, err)
				}
				if f, err := root.Open(rel, true); f != nil || !errors.Is(err, errFollow) {
					t.Errorf("Open(%q, true) = %v, %v, want errFollow", rel, f, err)
				}
				if e, err := root.Entry(rel, false); err != nil || e.Mode != unix.S_IFLNK|0o777 {
					t.Errorf("Entry(%q, false) = %+v, %v", rel, e, err)
				}
			}
			for _, rel := range []string{"link", "flink", "file", "dir/f"} {
				if names, err := root.ReadDir(rel); !errors.Is(err, unix.ENOTDIR) {
					t.Errorf("ReadDir(%q) = %q, %v, want ENOTDIR", rel, names, err)
				}
				if sub, err := root.Sub(rel); sub != nil || !errors.Is(err, unix.ENOTDIR) {
					t.Errorf("Sub(%q) = %v, %v, want ENOTDIR", rel, sub, err)
				}
			}
		})
	}
}

// TestSymlinkOnPath checks that a symlink partway along a path is no
// directory in a tree, the index or the work tree, and isn't followed to
// what is below its target. Each read of a path below it fails with
// ENOTDIR, which names the path as the root shows it.
func TestSymlinkOnPath(t *testing.T) {
	r := newTestRepo(t, git.SHA1)
	r.write(map[string]string{"dir/f": "f\n", "dir/sub/g": "g\n", "link": "->dir"})
	r.commit()
	roots := map[string]source.Subtree{
		"tree":      headTree(t, r),
		"index":     openIndex(t, r),
		"work tree": openWorkTree(t, r, git.GlobalConfig{}),
	}
	for name, root := range roots {
		t.Run(name, func(t *testing.T) {
			for _, rel := range []string{"link/f", "link/sub", "link/sub/g"} {
				check := func(op string, err error) {
					t.Helper()
					var pe *os.PathError
					if !errors.As(err, &pe) || pe.Path != root.Path(rel) || !errors.Is(err, unix.ENOTDIR) {
						t.Errorf("%s(%q) = %v, want ENOTDIR of %s", op, rel, err, root.Path(rel))
					}
				}
				e, err := root.Entry(rel, false)
				check("Entry", err)
				if e.Mode != 0 {
					t.Errorf("Entry(%q) has mode %o", rel, e.Mode)
				}
				st, err := root.Stat(rel)
				check("Stat", err)
				if st != nil {
					t.Errorf("Stat(%q) = %+v", rel, st)
				}
				f, err := root.Open(rel, false)
				check("Open", err)
				if f != nil {
					_ = f.Close()
				}
				names, err := root.ReadDir(rel)
				check("ReadDir", err)
				if len(names) != 0 {
					t.Errorf("ReadDir(%q) = %q", rel, names)
				}
				sub, err := root.Sub(rel)
				check("Sub", err)
				if sub != nil {
					t.Errorf("Sub(%q) = %v", rel, sub)
				}
			}
		})
	}
}

// TestScanSymlinkOnPath checks that a directory on disk in place of a
// symlink of HEAD and the index has nothing below it there, not even what
// is below the symlink's target. The scan finds the directory's file on
// the disk's side alone, and read again, the file is missing on the other
// side, as below a file on disk.
func TestScanSymlinkOnPath(t *testing.T) {
	r := newTestRepo(t, git.SHA1)
	r.write(map[string]string{"x": "->y", "y/file": "f\n"})
	r.commit()
	if err := os.Remove(filepath.Join(r.dir, "x")); err != nil {
		t.Fatal(err)
	}
	r.write(map[string]string{"x/file": "disk\n"})
	work := openWorkTree(t, r, git.GlobalConfig{})
	roots := map[string]source.Root{"tree": headTree(t, r), "index": openIndex(t, r)}
	for name, root := range roots {
		t.Run(name, func(t *testing.T) {
			// Neither the index nor a tree records owners or times.
			compare := scan.Left | scan.Right | scan.Type | scan.Content | scan.Target | scan.Mode
			s := scanWait(t, root, work, scan.Options{Compare: compare})
			for p, m := range map[string]rune{"x": '!', "x/file": '+', "y": '=', "y/file": '='} {
				if n := s.Root.Find(p); n == nil {
					t.Errorf("no %s", p)
				} else if n.Mark() != m {
					t.Errorf("%s is %c, want %c", p, n.Mark(), m)
				}
			}
			s.Recheck("x/file")
			s.Lock()
			defer s.Unlock()
			if n := s.Root.Find("x/file"); n == nil {
				t.Error("read again: no x/file")
			} else if n.L.Kind != scan.Missing || n.L.Err != nil || n.R.Kind != scan.File || n.Mark() != '+' {
				t.Errorf("read again: x/file is %v (%v) and %v, %c, want missing and a file", n.L.Kind, n.L.Err, n.R.Kind, n.Mark())
			}
		})
	}
}

// TestScanSubmoduleUnreadable checks that a submodule whose git directory
// is named below a file is an error on the disk's side, not missing, as
// ENOTDIR from reading its metadata isn't from the submodule's own path.
// It is checked at the top and in a directory, as only in a directory
// does the scan read the parent to tell whether the ENOTDIR came from the
// submodule's own path.
func TestScanSubmoduleUnreadable(t *testing.T) {
	for _, sub := range []string{"sub", "a/sub"} {
		t.Run(sub, func(t *testing.T) {
			r := newTestRepo(t, git.SHA1)
			r.write(map[string]string{"f": "f\n"})
			one := r.commit()
			r.git("update-index", "--add", "--cacheinfo", "160000,"+one.String()+","+sub)
			r.git("commit", "-q", "-m", "submodule")
			up := strings.Repeat("../", strings.Count(sub, "/")+1)
			r.write(map[string]string{"meta": "a file\n", sub + "/.git": "gitdir: " + up + "meta/x\n"})
			work := openWorkTree(t, r, git.GlobalConfig{})
			if e, err := work.Entry(sub, false); !errors.Is(err, unix.ENOTDIR) {
				t.Fatalf("Entry = %+v, %v, want ENOTDIR", e, err)
			}
			s := scanWait(t, headTree(t, r), work, scan.Options{Compare: scan.Left | scan.Right | scan.Type | scan.Target})
			check := func(when string) {
				t.Helper()
				s.Lock()
				defer s.Unlock()
				if n := s.Root.Find(sub); n == nil {
					t.Errorf("%s: no %s", when, sub)
				} else if n.R.Kind != scan.Unknown || !errors.Is(n.R.Err, unix.ENOTDIR) {
					t.Errorf("%s: %s is %v (%v) on disk, want unknown with ENOTDIR", when, sub, n.R.Kind, n.R.Err)
				}
			}
			check("scanned")
			s.Recheck(sub)
			check("read again")
		})
	}
}

// TestTreeMissingSymlinkBlob checks that a symlink whose blob is missing,
// as from a partial clone, is still a symlink, with the error of reading
// its target.
func TestTreeMissingSymlinkBlob(t *testing.T) {
	r := newTestRepo(t, git.SHA1)
	r.write(map[string]string{"link": "->target", "f": "f\n"})
	r.commit()
	if err := os.Remove(loosePath(filepath.Join(r.dir, ".git", "objects"), r.id("HEAD:link"))); err != nil {
		t.Fatal(err)
	}
	roots := map[string]source.Root{"tree": headTree(t, r), "index": openIndex(t, r)}
	for name, root := range roots {
		t.Run(name, func(t *testing.T) {
			e, err := root.Entry("link", false)
			if err == nil || e.Mode != unix.S_IFLNK|0o777 || e.Target != "" {
				t.Errorf("Entry = %+v, %v, want a symlink with an error", e, err)
			}
			if !errors.Is(err, git.ErrNotFound) {
				t.Errorf("Entry = %v, want ErrNotFound", err)
			}
			if st, err := root.Stat("link"); err == nil {
				t.Errorf("Stat = %+v without an error", st)
			}
		})
	}
	// The scan compares it still, its target unknown.
	s := scanWait(t, roots["tree"], roots["index"], scan.Options{})
	if n := s.Root.Find("link"); n == nil {
		t.Error("the scan has no link")
	}
}

// TestErrorPaths checks that the errors of a tree, the index and the work
// tree name the entry as the root shows it.
func TestErrorPaths(t *testing.T) {
	r := newTestRepo(t, git.SHA1)
	r.write(map[string]string{"dir/f": "f\n", "file": "x\n"})
	r.commit()
	work := openWorkTree(t, r, git.GlobalConfig{})
	for _, tc := range []struct {
		name  string
		root  source.Root
		rel   string
		shown string
	}{
		{"tree", headTree(t, r), "missing", "HEAD:missing"},
		{"tree below", headTree(t, r), "dir/missing", "HEAD:dir/missing"},
		{"index", openIndex(t, r), "missing", ":missing"},
		{"index below", openIndex(t, r), "dir/missing", ":dir/missing"},
		{"work tree", work, "missing", filepath.Join(r.dir, "missing")},
		{"work tree below", work, "dir/missing", filepath.Join(r.dir, "dir", "missing")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.root.Path(tc.rel); got != tc.shown {
				t.Errorf("Path = %q, want %q", got, tc.shown)
			}
			_, entryErr := tc.root.Entry(tc.rel, false)
			_, statErr := tc.root.Stat(tc.rel)
			_, readErr := tc.root.ReadDir(tc.rel)
			_, openErr := tc.root.Open(tc.rel, false)
			for op, err := range map[string]error{"Entry": entryErr, "Stat": statErr, "ReadDir": readErr, "Open": openErr} {
				var pe *os.PathError
				if !errors.As(err, &pe) || pe.Path != tc.shown || !errors.Is(err, unix.ENOENT) {
					t.Errorf("%s = %v, want ENOENT of %s", op, err, tc.shown)
				}
			}
			if sub, ok := tc.root.(source.Subtree); ok {
				_, err := sub.Sub(tc.rel)
				var pe *os.PathError
				if !errors.As(err, &pe) || pe.Path != tc.shown || !errors.Is(err, unix.ENOENT) {
					t.Errorf("Sub = %v, want ENOENT of %s", err, tc.shown)
				}
			}
		})
	}
}

// TestScanCommits checks that two commits compare as their trees differ,
// by the blobs' IDs, without reading blobs that are missing, as from a
// partial clone.
func TestScanCommits(t *testing.T) {
	r, first, second := twoCommits(t)
	repo := r.open()
	left := commitTree(t, repo, first, "first")
	right := commitTree(t, repo, second, "second")
	got := scanned(t, left, right, scan.DefaultAttrs)
	want := map[string]rune{
		"a.txt": '|', "empty": '-', "new.txt": '+', "run.sh": '~', "link": '|',
		"sub": '+',
		"dir": '=', "dir/b.txt": '=', "dir/sub": '=', "dir/sub/c.bin": '=', "dir/sub/d": '|',
	}
	for p, m := range want {
		if got[p] != m {
			t.Errorf("%s: %c, want %c", p, got[p], m)
		}
	}
	if len(got) != len(want) {
		t.Errorf("entries %v", got)
	}

	for _, rev := range []string{"HEAD:a.txt", "HEAD~:a.txt", "HEAD:dir/b.txt"} {
		if err := os.Remove(loosePath(filepath.Join(r.dir, ".git", "objects"), r.id(rev))); err != nil {
			t.Fatal(err)
		}
	}
	repo = r.open()
	left = commitTree(t, repo, first, "first")
	right = commitTree(t, repo, second, "second")
	got = scanned(t, left, right, scan.DefaultAttrs)
	if got["a.txt"] != '|' || got["dir/b.txt"] != '=' {
		t.Errorf("marks with blobs missing %v", got)
	}
	if _, err := right.Stat("a.txt"); !errors.Is(err, git.ErrNotFound) {
		t.Errorf("Stat of a missing blob: %v", err)
	}
}

// TestScanCheckout checks that a commit compared with its checkout differs
// in nothing git records.
func TestScanCheckout(t *testing.T) {
	r := newTestRepo(t, git.SHA1)
	r.write(testFiles)
	commit := r.commit()
	tree := commitTree(t, r.open(), commit, "HEAD")
	got := scanned(t, tree, source.Disk(r.dir), scan.Left|scan.Type|scan.Content|scan.Target|scan.Mode)
	for p, m := range got {
		switch {
		case p == ".git" || strings.HasPrefix(p, ".git/"):
		case m != '=':
			t.Errorf("%s: %c", p, m)
		}
	}
	if got["dir/sub/d"] != '=' {
		t.Errorf("entries %v", got)
	}
}

// TestScanSubmodules checks that submodules are compared by their
// commits.
func TestScanSubmodules(t *testing.T) {
	r := newTestRepo(t, git.SHA1)
	r.write(map[string]string{"f": "f\n"})
	base := r.commit()
	other := r.commit()
	gitlink := func(path string, id git.ID) {
		r.git("update-index", "--add", "--cacheinfo", "160000,"+id.String()+","+path)
	}
	gitlink("same", base)
	gitlink("moved", base)
	gitlink("became", base)
	r.git("commit", "-q", "-m", "left")
	left := r.id("HEAD")
	gitlink("moved", other)
	r.git("rm", "-q", "--cached", "became")
	r.write(map[string]string{"became": "a file\n"})
	r.git("add", "became")
	r.git("commit", "-q", "-m", "right")
	right := r.id("HEAD")

	repo := r.open()
	l := commitTree(t, repo, left, "left")
	rr := commitTree(t, repo, right, "right")
	got := scanned(t, l, rr, scan.DefaultAttrs)
	for p, m := range map[string]rune{"same": '=', "moved": '|', "became": '!'} {
		if got[p] != m {
			t.Errorf("%s: %c, want %c", p, got[p], m)
		}
	}
	// Without contents compared, a submodule's commit isn't either.
	if got := scanned(t, l, rr, scan.DefaultAttrs&^scan.Content); got["moved"] != '=' {
		t.Errorf("moved without contents compared: %c", got["moved"])
	}
}

// historyRepo makes a history of branches and merges: a merge taking one
// side's file, one resolving a conflict anew, a mode changed, a file
// deleted and added again the same, a symlink and an empty commit, each
// commit authored a day after the last, in format f.
func historyRepo(t *testing.T, f *git.Format) *testRepo {
	t.Helper()
	r := newTestRepo(t, f)
	day := 0
	commit := func(files map[string]string, remove ...string) {
		t.Helper()
		r.write(files)
		for _, p := range remove {
			if err := os.Remove(filepath.Join(r.dir, p)); err != nil {
				t.Fatal(err)
			}
		}
		day++
		r.git("add", "-A")
		r.git("commit", "-q", "--allow-empty", "-m", "c", fmt.Sprintf("--date=2026-01-%02dT12:00:00+0130", day),
			fmt.Sprintf("--author=Author Number %d <author%d@example.org>", day, day))
	}
	commit(map[string]string{"a": "a\n", "d/b": "b\n", "d/e/f": "f\n", "x": "x\n", "y": "y\n", "l": "->a"})
	commit(map[string]string{"d/b": "b2\n"})
	r.git("checkout", "-q", "-b", "side")
	commit(map[string]string{"a": "a side\n", "s": "s\n", "c": "side\n"})
	commit(map[string]string{"d/e/g": "g\n"})
	r.git("checkout", "-q", "-")
	commit(map[string]string{"x": "x2\n", "c": "main\n"})
	commit(map[string]string{"d/e/f": "*f\n"})
	commit(nil, "y")
	// The merge conflicts in c, which fails, and is resolved as neither
	// side.
	if out, err := r.command("merge", "-q", "--no-commit", "side").CombinedOutput(); !strings.Contains(string(out), "CONFLICT") {
		t.Fatalf("merge: %v\n%s", err, out)
	}
	r.write(map[string]string{"c": "merged\n"})
	commit(nil)
	commit(map[string]string{"y": "y\n"})
	commit(nil)
	r.git("checkout", "-q", "-b", "other", "HEAD~3")
	commit(map[string]string{"o": "o\n"})
	r.git("checkout", "-q", "-")
	r.git("merge", "-q", "--no-edit", "other")
	return r
}

// TestTreeHistory checks that a tree of a commit has the history of the
// commit, and a tree named alone has none.
func TestTreeHistory(t *testing.T) {
	r := historyRepo(t, git.SHA1)
	repo := r.open()
	for _, tc := range []struct {
		rev, rel string
		history  bool
	}{
		{"HEAD", "d/b", true},
		{"HEAD", "", true},
		{"HEAD^{tree}", "d/b", false},
	} {
		t.Run(tc.rev+" "+tc.rel, func(t *testing.T) {
			root := resolveTree(t, repo, tc.rev)
			var _ source.Changes = root
			if root.HasHistory() != tc.history {
				t.Errorf("history %v", root.HasHistory())
			}
			if !tc.history {
				if _, err := root.LastChange(context.Background(), tc.rel); err == nil {
					t.Error("LastChange without history")
				}
				return
			}
			spec := tc.rel
			if spec == "" {
				spec = "."
			}
			out := r.git("log", "-1", "--format=%H%x00%an%x00%ae%x00%at%x00%ct%x00%s", "--", spec)
			want := strings.Split(strings.TrimSuffix(out, "\n"), "\x00")
			ch, err := root.LastChange(context.Background(), tc.rel)
			if err != nil {
				t.Fatal(err)
			}
			got := []string{
				ch.ID, ch.AuthorName, ch.AuthorEmail, fmt.Sprint(ch.Authored.Unix()),
				fmt.Sprint(ch.Committed.Unix()), ch.Subject,
			}
			if !slices.Equal(got, want) {
				t.Errorf("LastChange = %q, want %q", got, want)
			}
		})
	}
	root := resolveTree(t, repo, "HEAD")
	_, err := root.LastChange(context.Background(), "nope")
	if err == nil || !strings.Contains(err.Error(), "HEAD:nope") {
		t.Errorf("LastChange of a path missing = %v", err)
	}
}

// TestRepoPath checks that an entry of a tree of a commit has its path
// from the top of the repository.
func TestRepoPath(t *testing.T) {
	r := historyRepo(t, git.SHA1)
	repo := r.open()
	for _, tc := range []struct {
		rev, rel, want string
	}{
		{"HEAD", "d/e/f", "d/e/f"},
		{"HEAD", "", "."},
		{"HEAD:d", "e/f", "d/e/f"},
		{"HEAD:d", "", "d"},
		// Where a tree named alone is in the repository isn't known.
		{"HEAD^{tree}", "d", ""},
	} {
		t.Run(tc.rev+" "+tc.rel, func(t *testing.T) {
			root := resolveTree(t, repo, tc.rev)
			if p, ok := root.RepoPath(tc.rel); p != tc.want || ok != (tc.want != "") {
				t.Errorf("RepoPath(%q) = %q %v, want %q", tc.rel, p, ok, tc.want)
			}
		})
	}
}

func TestChangeTrees(t *testing.T) {
	r := historyRepo(t, git.SHA1)
	repo := r.open()
	head := r.id("HEAD")
	root := commitTree(t, repo, head, "HEAD")
	for _, tc := range []struct {
		rev, before string
		parents     int
	}{
		{"HEAD", "HEAD^", 2},
		{"HEAD^", "HEAD^^", 1},
		{"ROOT", "", 0},
	} {
		t.Run(tc.rev, func(t *testing.T) {
			if tc.rev == "ROOT" {
				tc.rev = strings.TrimSpace(r.git("rev-list", "--max-parents=0", "HEAD"))
			}
			id := r.id(tc.rev)
			before, after, parents, err := root.ChangeTrees(id.String())
			if err != nil {
				t.Fatal(err)
			}
			if parents != tc.parents {
				t.Errorf("%d parents, want %d", parents, tc.parents)
			}
			abbrev := repo.Objects().Abbrev(id)
			if got := after.Path("a"); got != abbrev+":a" {
				t.Errorf("after is %s", got)
			}
			wantNames := strings.Fields(r.git("ls-tree", "--name-only", tc.rev))
			if names, err := after.ReadDir(""); err != nil || strings.Join(names, " ") != strings.Join(wantNames, " ") {
				t.Errorf("after has %q, %v, want %q", names, err, wantNames)
			}
			if h, ok := after.(source.History); !ok || !h.HasHistory() {
				t.Error("after has no history")
			}
			names, err := before.ReadDir("")
			if tc.before == "" {
				if err != nil || len(names) != 0 || before.Path("") != "(no parent)" {
					t.Errorf("before is %s with %q, %v", before.Path(""), names, err)
				}
				if _, err := before.Entry("a", false); err == nil {
					t.Error("a is before a commit without parents")
				}
				return
			}
			wantNames = strings.Fields(r.git("ls-tree", "--name-only", tc.before))
			if err != nil || strings.Join(names, " ") != strings.Join(wantNames, " ") {
				t.Errorf("before has %q, %v, want %q", names, err, wantNames)
			}
			if got := before.Path("a"); got != abbrev+"^:a" {
				t.Errorf("before is %s", got)
			}
			if h, ok := before.(source.History); !ok || !h.HasHistory() {
				t.Error("before has no history")
			}
		})
	}
	if _, _, _, err := root.ChangeTrees(r.id("HEAD^{tree}").String()); err == nil {
		t.Error("a tree's trees as a commit's")
	}
}

// TestShowChange checks that a commit is shown, and its diff stat
// written, as git show writes them, and that a name that is no commit's
// ID gives an error.
func TestShowChange(t *testing.T) {
	r := historyRepo(t, git.SHA1)
	root := headTree(t, r)
	rev := r.id("HEAD").String()
	show, err := root.ShowChange(rev)
	if err != nil {
		t.Fatal(err)
	}
	render, err := root.ChangeStat(context.Background(), rev)
	if err != nil {
		t.Fatal(err)
	}
	got := show + "\n" + strings.Join(render(80), "\n") + "\n"
	want := r.git("-c", "log.mailmap=false", "show", "--stat=80", "--summary", "--no-decorate",
		"--format=medium", "--diff-merges=first-parent", rev)
	if got != want {
		t.Errorf("got\n%s\nwant\n%s", got, want)
	}
	for _, id := range []string{"", "HEAD", rev[:7], r.id("HEAD^{tree}").String()} {
		if got, err := root.ShowChange(id); err == nil {
			t.Errorf("ShowChange(%q) = %q without an error", id, got)
		}
	}
}
