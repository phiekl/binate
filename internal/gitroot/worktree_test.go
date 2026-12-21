// SPDX-FileCopyrightText: 2026 Philip Eklöf
//
// SPDX-License-Identifier: MIT

package gitroot

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"testing/fstest"
	"time"

	"golang.org/x/sys/unix"
	"pxy.se/go/git"

	"pxy.se/go/binate/internal/files"
	"pxy.se/go/binate/internal/scan"
	"pxy.se/go/binate/internal/source"
)

// TestWorkTreeStatusUnmerged checks that a "DD" is unmerged where both
// sides of a merge deleted the path, and not where git add -N added it
// again after it was deleted from the index and from disk.
func TestWorkTreeStatusUnmerged(t *testing.T) {
	r := newTestRepo(t, git.SHA1)
	r.write(map[string]string{"both": "both\n", "added": "added\n"})
	r.commit()
	r.git("checkout", "-q", "-b", "other")
	r.git("mv", "both", "theirs")
	r.commit()
	r.git("checkout", "-q", "-")
	r.git("mv", "both", "ours")
	r.commit()
	if err := r.command("merge", "-q", "other").Run(); err == nil {
		t.Fatal("merge without a conflict")
	}
	r.git("rm", "-q", "--cached", "added")
	r.git("add", "-N", "added")
	if err := os.Remove(filepath.Join(r.dir, "added")); err != nil {
		t.Fatal(err)
	}
	want := gitStatus(t, r)
	tree := openWorkTree(t, r, git.GlobalConfig{})
	for name, unmerged := range map[string]bool{"both": true, "added": false} {
		if want[name] != "DD" {
			t.Fatalf("git status of %s = %q, want DD", name, want[name])
		}
		st, err := tree.Status(context.Background(), name, nil)
		if err != nil {
			t.Fatal(err)
		}
		if st.String() != "DD" || st.Unmerged() != unmerged {
			t.Errorf("status of %s = %q, unmerged %v, want DD, unmerged %v", name, st, st.Unmerged(), unmerged)
		}
	}
}

// TestWorkTreeStatusFromEntry checks that a status is of the entry as
// Entry read it, which isn't read again, and that an entry Entry didn't
// read is.
func TestWorkTreeStatusFromEntry(t *testing.T) {
	r := newTestRepo(t, git.SHA1)
	r.write(map[string]string{"f": "one\n"})
	r.commit()
	settle(t, r)
	tree := openWorkTree(t, r, git.GlobalConfig{})
	e, err := tree.Entry("f", false)
	if err != nil {
		t.Fatal(err)
	}
	r.write(map[string]string{"f": "changed\n"})
	for _, tc := range []struct {
		name string
		e    *source.Entry
		want string
	}{
		{"as read", &e, ""},
		{"read again", &source.Entry{Mode: unix.S_IFREG | 0o644}, " M"},
		{"missing", nil, " D"},
	} {
		st, err := tree.Status(context.Background(), "f", tc.e)
		if err != nil || st.String() != tc.want {
			t.Errorf("%s: status %q, %v, want %q", tc.name, st.String(), err, tc.want)
		}
	}
	// The top, named "" here and "." in the library, has no status.
	top, err := tree.Entry("", false)
	if err != nil {
		t.Fatal(err)
	}
	if st, err := tree.Status(context.Background(), "", &top); err != nil || !st.IsZero() {
		t.Errorf("status of the top = %q, %v", st.String(), err)
	}
}

// TestWorkTreeContentIDs checks that a file unchanged since staged has its
// blob's ID, the same a tree gives it, and one changed has none.
func TestWorkTreeContentIDs(t *testing.T) {
	r := newTestRepo(t, git.SHA1)
	r.write(map[string]string{"same": "same\n", "changed": "one\n"})
	r.commit()
	settle(t, r)
	r.write(map[string]string{"changed": "two\n"})
	tree := openWorkTree(t, r, git.GlobalConfig{})
	id, ok := tree.ContentID("same")
	if !ok || id.Scheme != "git-sha1" || id.Sum != string(r.id("HEAD:same").Bytes()) {
		t.Errorf("same: ID %s %x, %v", id.Scheme, id.Sum, ok)
	}
	if head, _ := headTree(t, r).ContentID("same"); head != id {
		t.Errorf("same: ID %v, HEAD gives %v", id, head)
	}
	for _, rel := range []string{"changed", ""} {
		if _, ok := tree.ContentID(rel); ok {
			t.Errorf("ContentID(%q) of no file unchanged", rel)
		}
	}
}

// TestWorkTreeRecorded checks that the entries the index and HEAD record
// in a directory have the modes git records, and that a directory says it
// has entries below it.
func TestWorkTreeRecorded(t *testing.T) {
	r := newTestRepo(t, git.SHA1)
	r.write(map[string]string{"keep": "k\n"})
	r.commit()
	r.write(map[string]string{"later": "l\n", "dir/f": "f\n"})
	r.commit()
	r.git("rm", "-q", "later", "dir/f")
	r.write(map[string]string{"ad": "a\n"})
	r.git("add", "ad")
	if err := os.Remove(filepath.Join(r.dir, "ad")); err != nil {
		t.Fatal(err)
	}
	tree := openWorkTree(t, r, git.GlobalConfig{})
	recorded, err := tree.Recorded("")
	if err != nil {
		t.Fatal(err)
	}
	slices.SortFunc(recorded, func(a, b source.Recorded) int { return strings.Compare(a.Name, b.Name) })
	want := []source.Recorded{
		{Name: "ad", Mode: unix.S_IFREG | 0o644, Tracked: true},
		{Name: "dir", Mode: unix.S_IFDIR | 0o755, Below: true},
		{Name: "keep", Mode: unix.S_IFREG | 0o644, Tracked: true},
		{Name: "later", Mode: unix.S_IFREG | 0o644},
	}
	if !slices.Equal(recorded, want) {
		t.Errorf("Recorded(\"\") = %+v, want %+v", recorded, want)
	}
}

// TestWorkTreeUnlistedDirectory checks that the tracked entries of a
// directory that can be searched but not read are scanned with the
// statuses git status gives them, while the directory is still marked as
// not listed, as its untracked files are unknown. A file only HEAD
// records, whose deletion is staged, is missing there, as git takes it,
// though it is on disk. In a directory that can't be searched either, they
// stay unknown.
func TestWorkTreeUnlistedDirectory(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root reads everything")
	}
	r := newTestRepo(t, git.SHA1)
	r.write(map[string]string{"t/mod": "m\n", "t/same": "s\n", "t/del": "d\n", "t/sub/f": "f\n", "t/staged": "st\n"})
	r.commit()
	// The deletion of t/staged is staged, and it is ignored on disk.
	r.git("rm", "-q", "--cached", "t/staged")
	r.write(map[string]string{"t/mod": "changed\n", "t/new": "n\n", ".gitignore": "staged\n"})
	if err := os.Remove(filepath.Join(r.dir, "t", "del")); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(r.dir, "t")
	t.Cleanup(func() { _ = os.Chmod(dir, 0o755) })
	for _, tc := range []struct {
		name string
		perm os.FileMode
		// kinds are the kinds the scan gives the work tree's entries.
		kinds map[string]scan.Kind
	}{
		{"searchable", 0o111, map[string]scan.Kind{
			"t/mod": scan.File, "t/same": scan.File, "t/del": scan.Missing, "t/sub": scan.Dir, "t/sub/f": scan.File,
			"t/staged": scan.Missing,
		}},
		{"not searchable", 0, map[string]scan.Kind{
			"t/mod": scan.Unknown, "t/same": scan.Unknown, "t/del": scan.Unknown, "t/sub": scan.Unknown, "t/sub/f": scan.Unknown,
			"t/staged": scan.Unknown,
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := os.Chmod(dir, tc.perm); err != nil {
				t.Fatal(err)
			}
			want := gitStatus(t, r)
			if tc.perm == 0 {
				// Git can't tell the statuses, and none is shown.
				want = map[string]string{}
			}
			s := scanWait(t, headTree(t, r), openWorkTree(t, r, git.GlobalConfig{}), scan.Options{})
			if n := s.Root.Find("t"); !errors.Is(n.R.Err, unix.EACCES) {
				t.Errorf("t: error %v, want EACCES", n.R.Err)
			}
			if n := s.Root.Find("t/new"); n != nil {
				t.Errorf("t/new, untracked, is shown as %v", n.R.Kind)
			}
			for p, kind := range tc.kinds {
				n := s.Root.Find(p)
				if n == nil {
					t.Errorf("%s isn't shown", p)
					continue
				}
				var nl scan.NotListedError
				if n.R.Kind != kind || (kind == scan.Unknown) != errors.As(n.R.Err, &nl) {
					t.Errorf("%s: %v, error %v, want %v", p, n.R.Kind, n.R.Err, kind)
				}
				if got := n.Status.String(); got != want[p] {
					t.Errorf("status of %s = %q, git status gives %q", p, got, want[p])
				}
			}
			if tc.perm == 0 {
				return
			}
			// Read again, as after an edit, t/staged stays missing,
			// though it can be read by its name.
			s.Recheck("t/staged")
			if n := s.Root.Find("t/staged"); n == nil || n.R.Kind != scan.Missing || n.Status.String() != want["t/staged"] {
				t.Errorf("t/staged read again = %+v, want missing with status %q", n, want["t/staged"])
			}
		})
	}
}

// TestWorkTreeUnlistedRecheck checks that entries in a directory that
// can be searched but not read are as the scan gave them when read again,
// as after an edit, with the work tree on either side. A file whose
// deletion is staged in an untracked directory there is missing, as git
// doesn't find the directory. A file the index and HEAD don't record is
// unknown, as the listing's failure leaves it, also in an untracked
// directory there, though both can be read by their names.
func TestWorkTreeUnlistedRecheck(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root reads everything")
	}
	r := newTestRepo(t, git.SHA1)
	r.write(map[string]string{"t/keep": "k\n", "t/u/staged": "s\n", "t/new": "n\n", "t/v/new": "n\n"})
	old := r.commit()
	r.git("rm", "-q", "--cached", "t/new", "t/v/new")
	r.git("commit", "-q", "-m", "untrack")
	r.git("rm", "-q", "--cached", "t/u/staged")
	dir := filepath.Join(r.dir, "t")
	if err := os.Chmod(dir, 0o111); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o755) })
	want := gitStatus(t, r)
	if want["t/u/staged"] != "D " || want["t/new"] != "" || want["t/v/new"] != "" {
		t.Fatalf("git status gives %q", want)
	}
	kinds := map[string]scan.Kind{"t/keep": scan.File, "t/u/staged": scan.Missing, "t/new": scan.Unknown, "t/v/new": scan.Unknown}
	for _, workRight := range []bool{true, false} {
		t.Run(fmt.Sprintf("work tree right %v", workRight), func(t *testing.T) {
			left, right := source.Root(commitTree(t, r.open(), old, "old")), source.Root(openWorkTree(t, r, git.GlobalConfig{}))
			if !workRight {
				left, right = right, left
			}
			s := scanWait(t, left, right, scan.Options{})
			check := func(when string) {
				t.Helper()
				s.Lock()
				defer s.Unlock()
				for p, kind := range kinds {
					n := s.Root.Find(p)
					if n == nil {
						t.Errorf("%s: %s isn't shown", when, p)
						continue
					}
					var nl scan.NotListedError
					if sd := n.Side(workRight); sd.Kind != kind || (kind == scan.Unknown) != errors.As(sd.Err, &nl) {
						t.Errorf("%s: %s is %v, error %v, want %v", when, p, sd.Kind, sd.Err, kind)
					}
					if got := n.Status.String(); got != want[p] {
						t.Errorf("%s: status of %s = %q, git status gives %q", when, p, got, want[p])
					}
				}
			}
			check("scanned")
			for p := range kinds {
				s.Recheck(p)
			}
			check("read again")
		})
	}
}

// TestWorkTreeRecheckParentGone checks that an untracked file is missing
// when read again, as after an edit, once its directory is removed or
// replaced by a file or a symlink, as a new scan shows it, with the work
// tree on either side.
func TestWorkTreeRecheckParentGone(t *testing.T) {
	for _, change := range []string{"removed", "file", "symlink"} {
		for _, workRight := range []bool{true, false} {
			t.Run(fmt.Sprintf("%s, work tree right %v", change, workRight), func(t *testing.T) {
				r := newTestRepo(t, git.SHA1)
				r.write(map[string]string{"keep": "k\n", "d/new": "n\n"})
				old := r.commit()
				r.git("rm", "-q", "--cached", "d/new")
				r.git("commit", "-q", "-m", "untrack")
				start := func() *scan.Scan {
					left, right := source.Root(commitTree(t, r.open(), old, "old")), source.Root(openWorkTree(t, r, git.GlobalConfig{}))
					if !workRight {
						left, right = right, left
					}
					return scanWait(t, left, right, scan.Options{})
				}
				kind := func(s *scan.Scan) scan.Kind {
					s.Lock()
					defer s.Unlock()
					n := s.Root.Find("d/new")
					if n == nil {
						t.Fatal("d/new isn't shown")
					}
					return n.Side(workRight).Kind
				}
				s := start()
				if k := kind(s); k != scan.File {
					t.Fatalf("d/new scanned as %v, want a file", k)
				}
				if err := os.RemoveAll(filepath.Join(r.dir, "d")); err != nil {
					t.Fatal(err)
				}
				switch change {
				case "file":
					r.write(map[string]string{"d": "d\n"})
				case "symlink":
					r.write(map[string]string{"d": "->keep"})
				}
				s.Recheck("d/new")
				if k := kind(s); k != scan.Missing {
					t.Errorf("d/new read again is %v, want missing", k)
				}
				if k := kind(start()); k != scan.Missing {
					t.Errorf("d/new scanned again is %v, want missing", k)
				}
			})
		}
	}
}

// TestWorkTreeUnlistedRecheckGone checks that an untracked file in a
// directory that can be searched but not read, unknown when scanned, is
// missing when read again once it is gone, as a new scan finds it, where
// the directory can be read by then or one it is below is removed or
// replaced by a file, with the work tree on either side.
func TestWorkTreeUnlistedRecheckGone(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root reads everything")
	}
	for _, change := range []string{"readable", "removed", "file"} {
		for _, workRight := range []bool{true, false} {
			t.Run(fmt.Sprintf("%s, work tree right %v", change, workRight), func(t *testing.T) {
				r := newTestRepo(t, git.SHA1)
				r.write(map[string]string{"t/keep": "k\n", "t/new": "n\n", "t/v/new": "n\n"})
				old := r.commit()
				r.git("rm", "-q", "--cached", "t/new", "t/v/new")
				r.git("commit", "-q", "-m", "untrack")
				dir := filepath.Join(r.dir, "t")
				if err := os.Chmod(dir, 0o111); err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { _ = os.Chmod(dir, 0o755) })
				start := func() *scan.Scan {
					left, right := source.Root(commitTree(t, r.open(), old, "old")), source.Root(openWorkTree(t, r, git.GlobalConfig{}))
					if !workRight {
						left, right = right, left
					}
					return scanWait(t, left, right, scan.Options{})
				}
				kinds := func(s *scan.Scan) map[string]scan.Kind {
					s.Lock()
					defer s.Unlock()
					got := map[string]scan.Kind{}
					for _, p := range []string{"t/new", "t/v/new"} {
						if n := s.Root.Find(p); n != nil {
							got[p] = n.Side(workRight).Kind
						}
					}
					return got
				}
				s := start()
				if got := kinds(s); got["t/new"] != scan.Unknown || got["t/v/new"] != scan.Unknown {
					t.Fatalf("scanned as %v, want unknown", got)
				}
				if err := os.Chmod(dir, 0o755); err != nil {
					t.Fatal(err)
				}
				switch change {
				case "readable":
					for _, p := range []string{"t/new", "t/v/new"} {
						if err := os.Remove(filepath.Join(r.dir, p)); err != nil {
							t.Fatal(err)
						}
					}
				case "removed":
					if err := os.RemoveAll(dir); err != nil {
						t.Fatal(err)
					}
				case "file":
					if err := os.RemoveAll(dir); err != nil {
						t.Fatal(err)
					}
					r.write(map[string]string{"t": "t\n"})
				}
				for _, p := range []string{"t/new", "t/v/new"} {
					s.Recheck(p)
				}
				want := map[string]scan.Kind{"t/new": scan.Missing, "t/v/new": scan.Missing}
				if got := kinds(s); !maps.Equal(got, want) {
					t.Errorf("read again as %v, want missing", got)
				}
				if got := kinds(start()); !maps.Equal(got, want) {
					t.Errorf("scanned again as %v, want missing", got)
				}
			})
		}
	}
}

// TestWorkTreeRecheckIgnored checks that a file whose deletion is staged
// and that is ignored on disk stays missing when read again, as after an
// edit, as git status leaves it out and the listing does. One shown is
// read again as it is.
func TestWorkTreeRecheckIgnored(t *testing.T) {
	r := newTestRepo(t, git.SHA1)
	r.write(map[string]string{"staged": "s\n", "kept": "k\n"})
	r.commit()
	r.git("rm", "-q", "--cached", "staged")
	r.write(map[string]string{".gitignore": "staged\n", "kept": "changed\n"})
	want := gitStatus(t, r)
	if want["staged"] != "D " || want["kept"] != " M" {
		t.Fatalf("git status gives %q", want)
	}
	s := scanWait(t, headTree(t, r), openWorkTree(t, r, git.GlobalConfig{}), scan.Options{})
	for _, p := range []string{"staged", "kept"} {
		s.Recheck(p)
	}
	for p, kind := range map[string]scan.Kind{"staged": scan.Missing, "kept": scan.File} {
		if n := s.Root.Find(p); n == nil || n.R.Kind != kind || n.Status.String() != want[p] {
			t.Errorf("%s read again = %+v, want %v with status %q", p, n, kind, want[p])
		}
	}
}

// TestWorkTreeStatSize checks that Entry and Stat give a file the work
// tree reads from the index the size of its blob, for a quick comparison
// and the panels, and a file on disk the size it has there. Where the
// blob is missing, as in a partial clone, Entry leaves the size unknown
// and Stat fails. A file read from the index has the mode the index
// records, and opens from its blob.
func TestWorkTreeStatSize(t *testing.T) {
	r := newTestRepo(t, git.SHA1)
	r.write(map[string]string{"assumed": "assumed\n", "skipped": "skipped file\n", "disk": "disk\n", "missing": "missing blob\n"})
	r.commit()
	r.git("update-index", "--assume-unchanged", "assumed", "missing")
	r.git("update-index", "--skip-worktree", "skipped")
	r.write(map[string]string{"assumed": "changed on disk\n", "disk": "longer on disk\n"})
	if err := os.Remove(filepath.Join(r.dir, "skipped")); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(filepath.Join(r.dir, "assumed"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(loosePath(filepath.Join(r.dir, ".git", "objects"), r.id("HEAD:missing"))); err != nil {
		t.Fatal(err)
	}

	tree := openWorkTree(t, r, git.GlobalConfig{})
	for _, tc := range []struct{ rel, data string }{
		{"assumed", "assumed\n"},
		{"skipped", "skipped file\n"},
		{"disk", "longer on disk\n"},
	} {
		t.Run(tc.rel, func(t *testing.T) {
			e, err := tree.Entry(tc.rel, false)
			if err != nil || e.Mode != 0o100644 || e.Size != int64(len(tc.data)) {
				t.Errorf("Entry = %+v, %v, want size %d", e, err, len(tc.data))
			}
			st, err := tree.Stat(tc.rel)
			if err != nil || st.Mode != 0o100644 || st.Size != int64(len(tc.data)) {
				t.Errorf("Stat = %+v, %v, want size %d", st, err, len(tc.data))
			}
		})
	}
	if e, err := tree.Entry("missing", false); err != nil || e.Size != -1 {
		t.Errorf("Entry of a missing blob = %+v, %v, want size -1", e, err)
	}
	if _, err := tree.Stat("missing"); !errors.Is(err, git.ErrNotFound) {
		t.Errorf("Stat of a missing blob: %v", err)
	}
	if got := readFile(t, tree, "skipped"); got != "skipped file\n" {
		t.Errorf("skipped file deleted from disk = %q", got)
	}
}

// TestWorkTreeSubmodule checks that a submodule checked out is its
// commit, as git records it, and no file.
func TestWorkTreeSubmodule(t *testing.T) {
	sub := newTestRepo(t, git.SHA1)
	sub.write(map[string]string{"data": "one"})
	one := sub.commit()
	r := newTestRepo(t, git.SHA1)
	r.git("-c", "protocol.file.allow=always", "submodule", "add", sub.dir, "sub")
	r.commit()
	tree := openWorkTree(t, r, git.GlobalConfig{})
	entry, err := tree.Entry("sub", false)
	if err != nil || entry.Mode != source.ModeGitlink || entry.Target != one.String() {
		t.Errorf("gitlink = %+v, %v", entry, err)
	}
	if st, err := tree.Stat("sub"); err != nil || st.Mode != source.ModeGitlink || st.Target != one.String() {
		t.Errorf("gitlink stat = %+v, %v", st, err)
	}
	if _, err := tree.Open("sub", false); !errors.Is(err, files.ErrNotRegular) {
		t.Errorf("Open of a submodule = %v", err)
	}
	// The git package lists a submodule as an empty directory.
	if names, err := tree.ReadDir("sub"); !errors.Is(err, unix.ENOTDIR) {
		t.Errorf("ReadDir of a submodule = %q, %v, want ENOTDIR", names, err)
	}
	if _, ok := tree.ContentID("sub"); ok {
		t.Error("ContentID of a submodule")
	}
}

// TestWorkTreeOpen checks that a file on disk is opened as an *os.File,
// which binate's archive code relies on, and that what is no regular file
// is refused unopened, without waiting on a FIFO.
func TestWorkTreeOpen(t *testing.T) {
	r := newTestRepo(t, git.SHA1)
	r.write(map[string]string{"file": "data\n", "dir/f": "f\n", "link": "->file"})
	r.commit()
	if err := unix.Mkfifo(filepath.Join(r.dir, "fifo"), 0o644); err != nil {
		t.Fatal(err)
	}
	tree := openWorkTree(t, r, git.GlobalConfig{})
	sub, err := tree.Sub("dir")
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name string
		root source.Root
		rel  string
		want string
	}{
		{"file", tree, "file", "data\n"},
		{"file of a directory", sub, "f", "f\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, err := tc.root.Open(tc.rel, false)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = f.Close() }()
			// Archives in the work tree are read in place from the file,
			// and known again by what the disk records of it.
			if _, ok := f.(*os.File); !ok {
				t.Errorf("opened a %T, want an *os.File", f)
			}
			if fi, err := f.Stat(); err != nil {
				t.Error(err)
			} else if _, ok := fi.Sys().(*syscall.Stat_t); !ok {
				t.Errorf("Sys of its stat is a %T, want a *syscall.Stat_t", fi.Sys())
			}
			if data, err := io.ReadAll(f); err != nil || string(data) != tc.want {
				t.Errorf("read %q, %v, want %q", data, err, tc.want)
			}
		})
	}

	for _, tc := range []struct {
		rel string
		// regular is set where the error must be files.ErrNotRegular.
		regular bool
	}{
		{"", true},
		{"dir", true},
		{"link", true},
		{"fifo", true},
		{"missing", false},
	} {
		t.Run(tc.rel, func(t *testing.T) {
			type result struct {
				f   source.File
				err error
			}
			done := make(chan result, 1)
			go func() {
				f, err := tree.Open(tc.rel, false)
				done <- result{f, err}
			}()
			select {
			case res := <-done:
				if res.f != nil {
					_ = res.f.Close()
				}
				if res.err == nil || res.f != nil {
					t.Errorf("Open = %v, %v, want an error", res.f, res.err)
				}
				if tc.regular && !errors.Is(res.err, files.ErrNotRegular) {
					t.Errorf("Open = %v, want ErrNotRegular", res.err)
				}
			case <-time.After(5 * time.Second):
				// The goroutine waits on the FIFO until this opens it
				// for writing, which lets it finish.
				_, _ = os.OpenFile(filepath.Join(r.dir, tc.rel), os.O_WRONLY|unix.O_NONBLOCK, 0)
				t.Fatal("Open blocked")
			}
		})
	}
}

// TestWorkTreeSymlink checks that a symlink of the work tree, which is
// never followed, is no directory to read or to open as a root.
func TestWorkTreeSymlink(t *testing.T) {
	r := newTestRepo(t, git.SHA1)
	r.write(map[string]string{"dir/f": "f\n", "file": "x\n", "link": "->dir"})
	r.commit()
	tree := openWorkTree(t, r, git.GlobalConfig{})
	if e, err := tree.Entry("link", true); err != nil || e.Mode != unix.S_IFLNK|0o777 || e.Target != "dir" {
		t.Errorf("Entry(\"link\", true) = %+v, %v", e, err)
	}
	for _, rel := range []string{"link", "file"} {
		if names, err := tree.ReadDir(rel); !errors.Is(err, unix.ENOTDIR) {
			t.Errorf("ReadDir(%q) = %q, %v, want ENOTDIR", rel, names, err)
		}
		if sub, err := tree.Sub(rel); sub != nil || !errors.Is(err, unix.ENOTDIR) {
			t.Errorf("Sub(%q) = %v, %v, want ENOTDIR", rel, sub, err)
		}
	}
}

// partialDir is a directory whose listing fails after the entries it
// holds, and which is gone when it is looked up after that.
type partialDir struct{ ents []fs.DirEntry }

func (partialDir) Entry(string) (git.Entry, error) { return git.Entry{}, unix.ENOENT }

func (d partialDir) ReadDir(string) ([]fs.DirEntry, error) { return d.ents, unix.EIO }

// TestReadDirPartial checks that an error listing a directory keeps the
// names read before it, as source.Root asks, even if the directory is
// removed before it could be looked up again.
func TestReadDirPartial(t *testing.T) {
	ents, err := fs.ReadDir(fstest.MapFS{"a": {}, "b": {}}, ".")
	if err != nil {
		t.Fatal(err)
	}
	got, err := names(partialDir{ents}, "d", func(string) string { return "HEAD:d" })
	if !errors.Is(err, unix.EIO) || !slices.Equal(got, []string{"a", "b"}) {
		t.Errorf("names = %q, %v, want a and b with EIO", got, err)
	}
}

// TestWorkTreeRecordedBrokenIndex checks that an index that can't be read
// leaves nothing recorded, and that Recorded, listing and statuses fail
// with it.
func TestWorkTreeRecordedBrokenIndex(t *testing.T) {
	r := newTestRepo(t, git.SHA1)
	r.write(map[string]string{"keep": "k\n"})
	r.commit()
	tree := openWorkTree(t, r, git.GlobalConfig{})
	if err := os.WriteFile(filepath.Join(r.dir, ".git", "index"), []byte("broken"), 0o644); err != nil {
		t.Fatal(err)
	}
	root, err := tree.Reload()
	if err != nil {
		t.Fatal(err)
	}
	reloaded := root.(*WorkTree)
	if got, err := reloaded.Recorded(""); len(got) != 0 || err == nil {
		t.Errorf("Recorded(\"\") = %+v, %v with a broken index", got, err)
	}
	if names, err := reloaded.ReadDir(""); err == nil {
		t.Errorf("listed %q with a broken index", names)
	}
	if _, err := reloaded.Status(context.Background(), "keep", nil); err == nil {
		t.Error("read a status with a broken index")
	}
}

// TestWorkTreeRecordedMissingTree checks that a directory only HEAD
// records, whose tree can't be read, shows the error in a scan.
func TestWorkTreeRecordedMissingTree(t *testing.T) {
	r := newTestRepo(t, git.SHA1)
	r.write(map[string]string{"keep": "k\n"})
	r.commit()
	r.write(map[string]string{"dir/f": "f\n"})
	r.commit()
	r.git("rm", "-q", "-r", "dir")
	if err := os.Remove(loosePath(filepath.Join(r.dir, ".git", "objects"), r.id("HEAD:dir"))); err != nil {
		t.Fatal(err)
	}
	repo := r.open()
	s := scanWait(t, resolveTree(t, repo, "HEAD~1"), openWorkTree(t, r, git.GlobalConfig{}), scan.Options{})
	s.Lock()
	defer s.Unlock()
	if n := s.Root.Find("dir"); n == nil {
		t.Error("no dir")
	} else if !errors.Is(n.R.Err, git.ErrNotFound) {
		t.Errorf("dir: %v (%v), want the error of its missing tree", n.R.Kind, n.R.Err)
	}
}

// TestWorkTreeRecordedMissingRootTree checks that where HEAD's top tree
// can't be read, a scan still shows a file the index tracks that is
// deleted from disk, and the top has the error, which only reading what
// it records gives.
func TestWorkTreeRecordedMissingRootTree(t *testing.T) {
	r := newTestRepo(t, git.SHA1)
	r.git("commit", "-q", "--allow-empty", "-m", "empty")
	r.write(map[string]string{"f": "f\n"})
	r.commit()
	if err := os.Remove(filepath.Join(r.dir, "f")); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(loosePath(filepath.Join(r.dir, ".git", "objects"), r.id("HEAD^{tree}"))); err != nil {
		t.Fatal(err)
	}
	repo := r.open()
	s := scanWait(t, resolveTree(t, repo, "HEAD~1"), openWorkTree(t, r, git.GlobalConfig{}), scan.Options{})
	s.Lock()
	defer s.Unlock()
	if !errors.Is(s.Root.R.Err, git.ErrNotFound) {
		t.Errorf("top: error %v, want the missing tree's", s.Root.R.Err)
	}
	if n := s.Root.Find("f"); n == nil {
		t.Error("f, deleted from disk, isn't shown")
	} else if n.R.Kind != scan.Missing || !errors.Is(n.R.Err, git.ErrNotFound) {
		t.Errorf("f: %v, error %v, want missing with the missing tree's error", n.R.Kind, n.R.Err)
	}
}

// TestWorkTreeReload checks that a work tree reloaded after files are
// changed, staged and ignored is scanned with the statuses git status
// gives by then, where the work tree before had none.
func TestWorkTreeReload(t *testing.T) {
	r := newTestRepo(t, git.SHA1)
	r.write(map[string]string{"mod": "m\n", "staged": "s\n", "keep": "k\n"})
	r.commit()
	head := headTree(t, r)
	tree := openWorkTree(t, r, git.GlobalConfig{})
	statuses := func(s *scan.Scan) map[string]string {
		s.Lock()
		defer s.Unlock()
		got := map[string]string{}
		for _, c := range s.Root.Children {
			if !c.Status.IsZero() {
				got[c.Name] = c.Status.String()
			}
		}
		return got
	}
	if got := statuses(scanWait(t, head, tree, scan.Options{})); len(got) != 0 {
		t.Fatalf("statuses before the changes: %v", got)
	}
	r.write(map[string]string{"mod": "changed\n", "staged": "changed too\n", "new": "n\n", "ignored": "i\n", ".gitignore": "ignored\n"})
	r.git("add", "staged")
	root, err := tree.Reload()
	if err != nil {
		t.Fatal(err)
	}
	// These are the statuses git status gives.
	want := map[string]string{"mod": " M", "staged": "M ", "new": "??", ".gitignore": "??"}
	if got := statuses(scanWait(t, head, root, scan.Options{})); !maps.Equal(got, want) {
		t.Errorf("statuses after reloading: %v, git status gives %v", got, want)
	}
}
