// SPDX-FileCopyrightText: 2026 Philip Eklöf
//
// SPDX-License-Identifier: MIT

package gitroot

import (
	"context"
	"errors"
	"maps"
	"strings"
	"testing"

	"golang.org/x/sys/unix"
	"pxy.se/go/git"

	"pxy.se/go/binate/internal/scan"
	"pxy.se/go/binate/internal/source"
)

// TestSub checks that a directory of a commit's tree, the index or the
// work tree, as a root of its own, holds what is below it, named as in
// the whole, with the same history, statuses and repository paths, and
// compares as it does in the whole.
func TestSub(t *testing.T) {
	r := newTestRepo(t, git.SHA1)
	r.write(map[string]string{
		"dir/same":   "committed",
		"dir/staged": "committed",
		"dir/sub/b":  "committed",
		"top":        "committed",
	})
	r.commit()
	r.write(map[string]string{"dir/staged": "staged", "dir/same": "committed"})
	r.git("add", "dir/staged")
	r.write(map[string]string{"dir/new": "untracked", "dir/staged": "staged, then changed"})

	repo := r.open()
	target, err := repo.Resolve("HEAD")
	if err != nil {
		t.Fatal(err)
	}
	head, err := NewTree(repo.Objects(), target, "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	index := openIndex(t, r)
	work := openWorkTree(t, r, git.GlobalConfig{})
	roots := map[string]source.Subtree{"head": head, "index": index, "work": work}

	subs := map[string]source.Root{}
	for name, root := range roots {
		sub, err := root.Sub("dir")
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		subs[name] = sub
		if same, err := root.Sub(""); err != nil || same != root {
			t.Errorf("%s: Sub(\"\") = %v, %v, want the root", name, same, err)
		}
		if _, err := root.Sub("top"); !errors.Is(err, unix.ENOTDIR) {
			t.Errorf("%s: Sub(\"top\") = %v, want ENOTDIR", name, err)
		}
		if got, want := sub.Path("sub/b"), root.Path("dir/sub/b"); got != want {
			t.Errorf("%s: Path(\"sub/b\") = %q, want %q", name, got, want)
		}
		if p, ok := sub.(source.RepoPaths); ok {
			if got, ok := p.RepoPath("sub/b"); !ok || got != "dir/sub/b" {
				t.Errorf("%s: RepoPath(\"sub/b\") = %q, %t", name, got, ok)
			}
		}
		if c, ok := sub.(source.ContentIDs); ok {
			got, gok := c.ContentID("same")
			want, wok := root.(source.ContentIDs).ContentID("dir/same")
			if got != want || gok != wok {
				t.Errorf("%s: ContentID(\"same\") = %v, %t, want %v, %t", name, got, gok, want, wok)
			}
		}
		if r, ok := sub.(source.Reloadable); ok {
			again, err := r.Reload()
			if err != nil {
				t.Fatal(err)
			}
			if got, want := again.Path("sub/b"), sub.Path("sub/b"); got != want {
				t.Errorf("%s: reloaded, Path(\"sub/b\") = %q, want %q", name, got, want)
			}
		}
	}
	if _, ok := subs["index"].(source.Index); !ok {
		t.Error("the index's dir is no index")
	}
	if _, ok := subs["work"].(source.DiskRoot); !ok {
		t.Error("the work tree's dir is not on disk")
	}
	if h, ok := subs["head"].(source.History); !ok || !h.HasHistory() {
		t.Error("HEAD:dir has no history")
	} else if c, err := h.LastChange(context.Background(), "same"); err != nil || c.ID != target.Commit.String() {
		t.Errorf("HEAD:dir's same last changed in %v, %v", c.ID, err)
	}
	st := subs["work"].(source.Statuses)
	for _, rel := range []string{"same", "staged", "new"} {
		e, err := subs["work"].Entry(rel, false)
		if err != nil {
			t.Fatal(err)
		}
		got, _ := st.Status(context.Background(), rel, &e)
		want, _ := work.Status(context.Background(), "dir/"+rel, &e)
		if got != want {
			t.Errorf("the work tree's dir/%s has status %q, want %q", rel, got, want)
		}
	}

	for _, pair := range [][2]string{{"head", "work"}, {"head", "index"}, {"index", "work"}} {
		t.Run(pair[0]+" "+pair[1], func(t *testing.T) {
			whole := scanned(t, roots[pair[0]], roots[pair[1]], scan.DefaultAttrs)
			want := map[string]rune{}
			for p, mark := range whole {
				if rel, ok := strings.CutPrefix(p, "dir/"); ok {
					want[rel] = mark
				}
			}
			if len(want) < 4 {
				t.Fatalf("dir holds %q", want)
			}
			if got := scanned(t, subs[pair[0]], subs[pair[1]], scan.DefaultAttrs); !maps.Equal(got, want) {
				t.Errorf("%q, want %q", got, want)
			}
		})
	}
}
