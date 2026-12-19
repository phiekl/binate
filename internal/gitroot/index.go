// SPDX-FileCopyrightText: 2026 Philip Eklöf
//
// SPDX-License-Identifier: MIT

package gitroot

import (
	"cmp"

	"golang.org/x/sys/unix"
	"pxy.se/go/git"

	"pxy.se/go/binate/internal/source"
	"pxy.se/go/binate/internal/stat"
)

// Index is the repository's index as a side of the comparison. It holds
// what is staged, as git diff --cached compares it with a commit and git
// diff with the work tree. Its entries have the modes git records, and no
// times or owners. No symlink is followed in it.
type Index struct {
	x      *git.Index
	format *git.Format
}

// NewIndex returns the index x of a repository of format f.
func NewIndex(x *git.Index, f *git.Format) *Index {
	return &Index{x: x.NoFollow(), format: f}
}

// IsIndex reports true, as the index is no revision.
func (x *Index) IsIndex() bool { return true }

// Path returns how git names the entry at rel in the index, as :rel, or
// "(index)" for the top of the index.
func (x *Index) Path(rel string) string {
	full := subPath(x.x.Prefix(), rel)
	if full == "" {
		return "(index)"
	}
	return ":" + full
}

func (x *Index) Entry(rel string, follow bool) (source.Entry, error) {
	return recordedEntry(x.x, rel, x.Path, follow)
}

func (x *Index) Stat(rel string) (*stat.Stat, error) {
	return recordedStat(x.x, rel, x.Path)
}

func (x *Index) ReadDir(rel string) ([]string, error) {
	return names(x.x, rel, x.Path)
}

func (x *Index) Open(rel string, follow bool) (source.File, error) {
	return openRecorded(x.x, rel, x.Path, follow)
}

// ContentID returns the ID of the blob staged for the regular file at
// rel.
func (x *Index) ContentID(rel string) (source.ContentID, bool) {
	if rel == "" {
		return source.ContentID{}, false
	}
	e, err := x.x.Entry(rel)
	if err != nil || !isFile(e.Mode) {
		return source.ContentID{}, false
	}
	return contentID(x.format, e.ID), true
}

// RepoPath returns the path of the entry at rel from the top of the
// repository, as the index's paths are.
func (x *Index) RepoPath(rel string) (string, bool) {
	return cmp.Or(subPath(x.x.Prefix(), rel), "."), true
}

// Reload returns the index to be read again.
func (x *Index) Reload() (source.Root, error) {
	return &Index{x: x.x.Reload(), format: x.format}, nil
}

// Sub returns the directory at rel as a root, for source.Subtree.
func (x *Index) Sub(rel string) (source.Root, error) {
	if rel == "" {
		return x, nil
	}
	e, err := x.x.Entry(rel)
	switch {
	case err != nil && e.Mode != git.ModeSymlink:
		return nil, pathError("open", x.Path(rel), err)
	case e.Mode != git.ModeTree:
		return nil, pathError("open", x.Path(rel), unix.ENOTDIR)
	}
	sub, err := x.x.Sub(rel)
	if err != nil {
		return nil, pathError("open", x.Path(rel), err)
	}
	return &Index{x: sub.(*git.Index), format: x.format}, nil
}

var (
	_ source.ContentIDs = (*Index)(nil)
	_ source.Index      = (*Index)(nil)
	_ source.RepoPaths  = (*Index)(nil)
	_ source.Reloadable = (*Index)(nil)
	_ source.Subtree    = (*Index)(nil)
)
