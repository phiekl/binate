// SPDX-FileCopyrightText: 2026 Philip Eklöf
//
// SPDX-License-Identifier: MIT

package git

import (
	"context"
	"io/fs"
	"path"

	"golang.org/x/sys/unix"

	"pxy.se/go/binate/internal/source"
	"pxy.se/go/binate/internal/stat"
)

// Sub returns the directory at rel as a root, with the history of the
// root's commit, for source.Subtree.
func (r *Root) Sub(rel string) (source.Root, error) {
	if rel == "" {
		return r, nil
	}
	e, err := r.lookup(rel)
	if err != nil {
		return nil, r.pathError("open", rel, err)
	}
	if e.Mode != ModeTree {
		return nil, r.pathError("open", rel, unix.ENOTDIR)
	}
	return &Root{
		repo: r.repo, tree: e.ID, name: r.Path(rel), dirs: map[string]*dir{},
		commit: r.commit, prefix: path.Join(r.prefix, rel),
	}, nil
}

// subPath returns the path of the entry at rel of a directory at prefix.
func subPath(prefix, rel string) string {
	if rel == "" {
		return prefix
	}
	return prefix + "/" + rel
}

// Sub returns the directory at rel as a root, for source.Subtree.
func (x *IndexRoot) Sub(rel string) (source.Root, error) {
	if rel == "" {
		return x, nil
	}
	_, dir, err := x.lookup(rel)
	switch {
	case err != nil:
		return nil, x.pathError("open", rel, err)
	case !dir:
		return nil, x.pathError("open", rel, unix.ENOTDIR)
	}
	return &indexDir{x: x, prefix: rel}, nil
}

// indexDir is a directory of the index as a root.
type indexDir struct {
	x      *IndexRoot
	prefix string
}

func (d *indexDir) full(rel string) string { return subPath(d.prefix, rel) }

func (d *indexDir) IsIndex() bool { return true }

func (d *indexDir) Path(rel string) string { return d.x.Path(d.full(rel)) }

func (d *indexDir) Entry(rel string, follow bool) (source.Entry, error) {
	return d.x.Entry(d.full(rel), follow)
}

func (d *indexDir) Stat(rel string) (*stat.Stat, error) { return d.x.Stat(d.full(rel)) }

func (d *indexDir) ReadDir(rel string) ([]string, error) { return d.x.ReadDir(d.full(rel)) }

func (d *indexDir) Open(rel string, follow bool) (source.File, error) {
	return d.x.Open(d.full(rel), follow)
}

func (d *indexDir) ContentID(rel string) (source.ContentID, bool) {
	return d.x.ContentID(d.full(rel))
}

func (d *indexDir) RepoPath(rel string) (string, bool) { return d.x.RepoPath(d.full(rel)) }

// Reload returns the directory of the index read again.
func (d *indexDir) Reload() (source.Root, error) {
	x, err := d.x.Reload()
	if err != nil {
		return nil, err
	}
	return &indexDir{x: x.(*IndexRoot), prefix: d.prefix}, nil
}

func (d *indexDir) Sub(rel string) (source.Root, error) { return d.x.Sub(d.full(rel)) }

// Sub returns the directory at rel as a root, for source.Subtree. Its
// entries have the statuses they have in the work tree.
func (w *WorkTree) Sub(rel string) (source.Root, error) {
	if rel == "" {
		return w, nil
	}
	st, err := w.Stat(rel)
	if err != nil {
		return nil, err
	}
	if st.Mode&unix.S_IFMT != unix.S_IFDIR {
		return nil, &fs.PathError{Op: "open", Path: w.Path(rel), Err: unix.ENOTDIR}
	}
	return &workDir{w: w, prefix: rel}, nil
}

// workDir is a directory of the work tree as a root.
type workDir struct {
	w      *WorkTree
	prefix string
}

func (d *workDir) full(rel string) string { return subPath(d.prefix, rel) }

func (d *workDir) Editable() bool { return d.w.Editable() }

func (d *workDir) Path(rel string) string { return d.w.Path(d.full(rel)) }

func (d *workDir) Entry(rel string, follow bool) (source.Entry, error) {
	return d.w.Entry(d.full(rel), follow)
}

func (d *workDir) Stat(rel string) (*stat.Stat, error) { return d.w.Stat(d.full(rel)) }

func (d *workDir) ReadDir(rel string) ([]string, error) { return d.w.ReadDir(d.full(rel)) }

func (d *workDir) Open(rel string, follow bool) (source.File, error) {
	return d.w.Open(d.full(rel), follow)
}

func (d *workDir) ContentID(rel string) (source.ContentID, bool) {
	return d.w.ContentID(d.full(rel))
}

func (d *workDir) Status(ctx context.Context, rel string, e *source.Entry) (source.Status, error) {
	return d.w.Status(ctx, d.full(rel), e)
}

func (d *workDir) Recorded(rel string) []source.Recorded { return d.w.Recorded(d.full(rel)) }

// Reload returns the directory of the work tree read again.
func (d *workDir) Reload() (source.Root, error) {
	w, err := d.w.Reload()
	if err != nil {
		return nil, err
	}
	return &workDir{w: w.(*WorkTree), prefix: d.prefix}, nil
}

func (d *workDir) Sub(rel string) (source.Root, error) { return d.w.Sub(d.full(rel)) }

var (
	_ source.Subtree    = (*Root)(nil)
	_ source.Subtree    = (*IndexRoot)(nil)
	_ source.Subtree    = (*WorkTree)(nil)
	_ source.Index      = (*indexDir)(nil)
	_ source.Reloadable = (*indexDir)(nil)
	_ source.ContentIDs = (*indexDir)(nil)
	_ source.RepoPaths  = (*indexDir)(nil)
	_ source.Subtree    = (*indexDir)(nil)
	_ source.DiskRoot   = (*workDir)(nil)
	_ source.Reloadable = (*workDir)(nil)
	_ source.Statuses   = (*workDir)(nil)
	_ source.ContentIDs = (*workDir)(nil)
	_ source.Subtree    = (*workDir)(nil)
)
