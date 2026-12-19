// SPDX-FileCopyrightText: 2026 Philip Eklöf
//
// SPDX-License-Identifier: MIT

package gitroot

import (
	"slices"
	"testing"

	"pxy.se/go/git"

	"pxy.se/go/binate/internal/source"
)

// TestIndex checks the index's entries as the scan compares them, their
// content IDs and names, and that it reloads as an index.
func TestIndex(t *testing.T) {
	r := newTestRepo(t, git.SHA1)
	r.write(map[string]string{"staged": "committed", "dir/sub/deep": "committed", "link": "->staged"})
	r.commit()
	r.write(map[string]string{"staged": "staged", "added": "*new and executable"})
	r.git("add", "staged", "added")

	x := openIndex(t, r)
	var _ source.Index = x
	if e, err := x.Entry("added", false); err != nil || e.Mode != 0o100755 || e.Size != -1 {
		t.Errorf("added = %+v, %v", e, err)
	}
	if st, err := x.Stat("added"); err != nil || st.Mode != 0o100755 || st.Size != int64(len("new and executable")) {
		t.Errorf("added stat = %+v, %v", st, err)
	}
	if e, err := x.Entry("link", false); err != nil || e.Mode != 0o120777 || e.Target != "staged" {
		t.Errorf("link = %+v, %v", e, err)
	}
	if id, ok := x.ContentID("staged"); !ok || id.Scheme != "git-sha1" || id.Sum != string(r.id(":staged").Bytes()) {
		t.Errorf("staged content ID = %v, %v", id, ok)
	}
	for _, rel := range []string{"", "dir", "link", "untracked"} {
		if _, ok := x.ContentID(rel); ok {
			t.Errorf("ContentID(%q) of no file", rel)
		}
	}
	for rel, want := range map[string]string{"": "(index)", "dir/sub/deep": ":dir/sub/deep"} {
		if got := x.Path(rel); got != want {
			t.Errorf("Path(%q) = %q, want %q", rel, got, want)
		}
	}
	for rel, want := range map[string]string{"": ".", "dir/sub/deep": "dir/sub/deep"} {
		if got, ok := x.RepoPath(rel); !ok || got != want {
			t.Errorf("RepoPath(%q) = %q, %v, want %q", rel, got, ok, want)
		}
	}

	// A rescan reads what was staged since.
	r.write(map[string]string{"untracked": "now staged"})
	r.git("add", "untracked")
	reloaded, err := x.Reload()
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(listFiles(t, reloaded), "untracked") {
		t.Error("reloaded index misses a newly staged file")
	}
	if _, ok := reloaded.(source.Index); !ok {
		t.Error("reloaded index is no index")
	}
}
