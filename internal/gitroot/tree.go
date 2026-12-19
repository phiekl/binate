// SPDX-FileCopyrightText: 2026 Philip Eklöf
//
// SPDX-License-Identifier: MIT

package gitroot

import (
	"cmp"
	"context"
	"path"
	"strings"

	"golang.org/x/sys/unix"
	"pxy.se/go/git"

	"pxy.se/go/binate/internal/source"
	"pxy.se/go/binate/internal/stat"
)

// Tree is a tree of a repository as a side of the comparison. Its entries
// have the modes git records, and no times or owners. No symlink is
// followed in it, as its target names nothing the tree can resolve for
// sure.
type Tree struct {
	objs *git.Objects
	t    *git.Tree
	name string
}

// NewTree returns the tree t in objs, shown as name, with the history of
// t's commit, if any. A target with the zero ID is the empty tree.
func NewTree(objs *git.Objects, t git.Target, name string) (*Tree, error) {
	tree, err := objs.TargetTree(t)
	if err != nil {
		return nil, err
	}
	return &Tree{objs: objs, t: tree.NoFollow(), name: name}, nil
}

// Path returns the path of the entry at rel as git names it. That is the
// root's name followed by a colon and rel, or by a slash and rel if the
// name has a path already.
func (r *Tree) Path(rel string) string {
	switch {
	case rel == "":
		return r.name
	case strings.HasSuffix(r.name, ":") || strings.HasSuffix(r.name, "/"):
		return r.name + rel
	case strings.Contains(r.name, ":"):
		return r.name + "/" + rel
	}
	return r.name + ":" + rel
}

func (r *Tree) Entry(rel string, follow bool) (source.Entry, error) {
	return recordedEntry(r.t, rel, r.Path, follow)
}

func (r *Tree) Stat(rel string) (*stat.Stat, error) {
	return recordedStat(r.t, rel, r.Path)
}

func (r *Tree) ReadDir(rel string) ([]string, error) {
	return names(r.t, rel, r.Path)
}

func (r *Tree) Open(rel string, follow bool) (source.File, error) {
	return openRecorded(r.t, rel, r.Path, follow)
}

// ContentID returns the ID of the blob of the regular file at rel.
func (r *Tree) ContentID(rel string) (source.ContentID, bool) {
	if rel == "" {
		return source.ContentID{}, false
	}
	e, err := r.t.Entry(rel)
	if err != nil || !isFile(e.Mode) {
		return source.ContentID{}, false
	}
	return contentID(r.objs.Format(), e.ID), true
}

// Sub returns the directory at rel as a root, with the history of the
// root's commit, for source.Subtree.
func (r *Tree) Sub(rel string) (source.Root, error) {
	if rel == "" {
		return r, nil
	}
	e, err := r.t.Entry(rel)
	switch {
	case err != nil && e.Mode != git.ModeSymlink:
		return nil, pathError("open", r.Path(rel), err)
	case e.Mode != git.ModeTree:
		return nil, pathError("open", r.Path(rel), unix.ENOTDIR)
	}
	sub, err := r.t.Sub(rel)
	if err != nil {
		return nil, pathError("open", r.Path(rel), err)
	}
	return &Tree{objs: r.objs, t: sub.(*git.Tree), name: r.Path(rel)}, nil
}

// RepoPath returns the path of the entry at rel from the top of the
// repository, "." for the top. It is known for a root of a commit, whose
// path in its tree is known.
func (r *Tree) RepoPath(rel string) (string, bool) {
	if !r.HasHistory() {
		return "", false
	}
	return cmp.Or(path.Join(r.t.Prefix(), rel), "."), true
}

// HasHistory reports whether the root is of a commit.
func (r *Tree) HasHistory() bool { return !r.t.Commit().IsZero() }

// LastChange returns the commit that last changed the entry at rel, as
// "git log -1" finds it.
func (r *Tree) LastChange(ctx context.Context, rel string) (source.Change, error) {
	id, c, err := r.t.LastChange(ctx, fsName(rel))
	if err != nil {
		return source.Change{}, pathError("log", r.Path(rel), err)
	}
	return source.Change{
		ID: id.String(), AuthorName: c.Author.Name, AuthorEmail: c.Author.Email,
		Authored: c.Author.When, Committed: c.Committer.When, Subject: c.Subject(),
	}, nil
}

// ShowChange returns the commit id as "git show --no-patch" shows it.
func (r *Tree) ShowChange(id string) (string, error) {
	cid, err := git.ParseID(r.objs.Format(), id)
	if err != nil {
		return "", err
	}
	return r.objs.Show(cid)
}

// ChangeTrees returns the trees before and after the commit id. They are
// its first parent's, or an empty one named "(no parent)" if it has none,
// and its own, each with its commit's history, named by the commit
// abbreviated, with a ^ for the parent. parents is the number of parents.
func (r *Tree) ChangeTrees(id string) (before, after source.Root, parents int, err error) {
	cid, err := git.ParseID(r.objs.Format(), id)
	if err != nil {
		return nil, nil, 0, err
	}
	c, err := r.objs.ReadCommit(cid)
	if err != nil {
		return nil, nil, 0, err
	}
	name := r.objs.Abbrev(cid)
	a, err := NewTree(r.objs, git.Target{ID: c.Tree, Mode: git.ModeTree, Commit: cid}, name)
	if err != nil {
		return nil, nil, 0, err
	}
	if len(c.Parents) == 0 {
		b, err := NewTree(r.objs, git.Target{Mode: git.ModeTree}, "(no parent)")
		if err != nil {
			return nil, nil, 0, err
		}
		return b, a, 0, nil
	}
	p := c.Parents[0]
	pc, err := r.objs.ReadCommit(p)
	if err != nil {
		return nil, nil, 0, err
	}
	b, err := NewTree(r.objs, git.Target{ID: pc.Tree, Mode: git.ModeTree, Commit: p}, name+"^")
	if err != nil {
		return nil, nil, 0, err
	}
	return b, a, len(c.Parents), nil
}

// ChangeStat counts the lines the commit id changed from its first
// parent's tree, or an empty one if it has none. It returns the lines "git
// show --stat --summary" writes of them for a width (see git.FormatStat).
// It is canceled with ctx.
func (r *Tree) ChangeStat(ctx context.Context, id string) (func(width int) []string, error) {
	cid, err := git.ParseID(r.objs.Format(), id)
	if err != nil {
		return nil, err
	}
	c, err := r.objs.ReadCommit(cid)
	if err != nil {
		return nil, err
	}
	var before git.ID
	if len(c.Parents) > 0 {
		pc, err := r.objs.ReadCommit(c.Parents[0])
		if err != nil {
			return nil, err
		}
		before = pc.Tree
	}
	files, err := r.objs.DiffStat(ctx, before, c.Tree)
	if err != nil {
		return nil, err
	}
	return func(width int) []string { return git.FormatStat(files, width) }, nil
}

var (
	_ source.Changes    = (*Tree)(nil)
	_ source.ContentIDs = (*Tree)(nil)
	_ source.Subtree    = (*Tree)(nil)
)
