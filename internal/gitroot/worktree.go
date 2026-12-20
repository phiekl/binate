// SPDX-FileCopyrightText: 2026 Philip Eklöf
//
// SPDX-License-Identifier: MIT

package gitroot

import (
	"context"

	"golang.org/x/sys/unix"
	"pxy.se/go/git"

	"pxy.se/go/binate/internal/files"
	"pxy.se/go/binate/internal/source"
	"pxy.se/go/binate/internal/stat"
)

// WorkTree is the work tree of a repository as a side of the comparison,
// with the entries git status lists and their statuses. Its entries have
// the modes git would record and what the disk records of them. No
// symlink is followed in it.
type WorkTree struct {
	w      *git.WorkTree
	format *git.Format
}

// NewWorkTree returns the work tree w of a repository of format f, as
// git.Repository.OpenWorkTree returns it, at the top of the repository.
// Close closes w.
func NewWorkTree(w *git.WorkTree, f *git.Format) *WorkTree {
	return &WorkTree{w: w.NoFollow(), format: f}
}

// Close closes the work tree, which it shares with those Reload and Sub
// return. Call it once all of them are done with.
func (r *WorkTree) Close() error { return r.w.Close() }

// Editable reports false, as the supervising process has no edit target
// for the work tree's files.
func (r *WorkTree) Editable() bool { return false }

// Path returns the path of the entry at rel on disk. A name the work
// tree can't hold is shown after its top as given.
func (r *WorkTree) Path(rel string) string {
	if p, err := r.w.DiskPath(fsName(rel)); err == nil {
		return p
	}
	top, _ := r.w.DiskPath(".")
	return top + "/" + rel
}

// Entry returns the entry at rel, which keeps the library's entry as Raw
// where it was read without an error, for Status to compare. A file read
// from the index has the size of its blob, as Stat gives it, for a quick
// comparison to tell by, or -1 where the blob can't be read, as in a
// partial clone, which the comparison then can't tell by.
func (r *WorkTree) Entry(rel string, _ bool) (source.Entry, error) {
	e, err := r.w.Entry(fsName(rel))
	st, err := r.stat(rel, e, err)
	if st == nil {
		return source.Entry{}, err
	}
	if err == nil && st.Size < 0 {
		if size, sizeErr := r.blobSize(rel); sizeErr == nil {
			st.Size = size
		}
	}
	out := source.Entry{
		Mode: st.Mode, Size: st.Size, Uid: st.Uid, Gid: st.Gid, Rdev: st.Rdev,
		Mtime: st.Mtime, Target: st.Target, Ino: st.Ino,
	}
	if err == nil {
		out.Raw = &e
	}
	return out, err
}

// Stat returns the entry at rel as Entry does, but fails where the blob
// of a file read from the index can't be read for its size, as
// recordedStat fails for a tree or the index.
func (r *WorkTree) Stat(rel string) (*stat.Stat, error) {
	e, err := r.w.Entry(fsName(rel))
	st, err := r.stat(rel, e, err)
	if err != nil || st.Size >= 0 {
		return st, err
	}
	if st.Size, err = r.blobSize(rel); err != nil {
		return nil, err
	}
	return st, nil
}

// blobSize returns the size of the blob of the file at rel, which the
// work tree reads from the index and whose entry leaves the size -1.
func (r *WorkTree) blobSize(rel string) (int64, error) {
	info, err := r.w.Lstat(fsName(rel))
	if err != nil {
		return 0, pathError("lstat", r.Path(rel), err)
	}
	return info.Size(), nil
}

// stat returns the entry e at rel as Stat does, with err from reading it.
func (r *WorkTree) stat(rel string, e git.Entry, err error) (*stat.Stat, error) {
	switch {
	case err != nil && e.Mode == git.ModeSymlink:
		// Read from the index, without its target.
		return &stat.Stat{Mode: unixMode(e.Mode)}, pathError("readlink", r.Path(rel), err)
	case err != nil:
		return nil, pathError("lstat", r.Path(rel), err)
	}
	st := &stat.Stat{Size: e.Size}
	if e.Disk != nil {
		st = stat.FromStatx(e.Disk)
	}
	switch e.Mode {
	case 0:
		// A device or a socket, which git doesn't record, keeps the mode
		// the disk records.
	case git.ModeSubmodule:
		st.Mode, st.Target = source.ModeGitlink, e.ID.String()
	default:
		st.Mode, st.Target = unixMode(e.Mode), e.Target
	}
	return st, nil
}

func (r *WorkTree) ReadDir(rel string) ([]string, error) {
	return names(r.w, rel, r.Path)
}

// Open opens the regular file at rel on disk, without following a
// symlink, or from its blob where git reads it from the index. A file on
// disk is returned as the *os.File it is open as, which is what Stat
// describes and readers of archives read in place.
func (r *WorkTree) Open(rel string, _ bool) (source.File, error) {
	f, err := r.w.Open(rel)
	if err == nil {
		// Stat gives the entry the file was opened by, without reading
		// it again.
		if info, sErr := f.Stat(); sErr == nil && info.Mode().IsRegular() {
			if wf, ok := f.(*git.WorkFile); ok {
				return wf.File, nil
			}
			return f, nil
		}
		_ = f.Close()
	}
	// The entry tells a directory, a symlink or a device, which aren't
	// opened, from a file. It is read only here, as a file that opens
	// would otherwise be looked up twice.
	e, eErr := r.w.Entry(fsName(rel))
	switch {
	case eErr != nil:
		return nil, pathError("open", r.Path(rel), eErr)
	case !isFile(e.Mode) || err == nil:
		return nil, pathError("open", r.Path(rel), files.ErrNotRegular)
	}
	return nil, pathError("open", r.Path(rel), err)
}

// ContentID returns the ID of the blob of the regular file at rel where
// it is known without reading the file (see git.WorkTree.BlobID).
func (r *WorkTree) ContentID(rel string) (source.ContentID, bool) {
	if rel == "" {
		return source.ContentID{}, false
	}
	id, ok := r.w.BlobID(rel)
	if !ok {
		return source.ContentID{}, false
	}
	return contentID(r.format, id), true
}

// Status returns the status of the entry at rel, as git status --short
// gives it, from e as Entry read it, or as missing on disk where e is
// nil. An entry Entry read with an error is read again.
func (r *WorkTree) Status(ctx context.Context, rel string, e *source.Entry) (source.Status, error) {
	var s git.Status
	var err error
	switch raw, ok := rawEntry(e); {
	case e == nil:
		s, err = r.w.StatusOf(ctx, fsName(rel), nil)
	case ok:
		s, err = r.w.StatusOf(ctx, fsName(rel), raw)
	default:
		s, err = r.w.Status(ctx, fsName(rel))
	}
	if err != nil {
		return source.Status{}, pathError("status", r.Path(rel), err)
	}
	return source.Status{Staged: s.Staged, Unstaged: s.Unstaged, Conflict: s.Unmerged()}, nil
}

// rawEntry returns the library's entry Entry kept in e, if it kept one.
func rawEntry(e *source.Entry) (*git.Entry, bool) {
	if e == nil {
		return nil, false
	}
	raw, ok := e.Raw.(*git.Entry)
	return raw, ok
}

// Recorded returns the entries of the directory at rel in the index and
// in HEAD, which may have statuses though not on disk. Where a tree of
// HEAD can't be read, it returns those of the index with the error, and
// where the index can't be read, none.
func (r *WorkTree) Recorded(rel string) ([]source.Recorded, error) {
	in, err := r.w.Recorded(fsName(rel))
	out := make([]source.Recorded, len(in))
	for i, e := range in {
		out[i] = source.Recorded{Name: e.Name, Mode: unixMode(e.Mode), Below: e.Below, Tracked: e.Tracked}
	}
	if err != nil {
		return out, pathError("recorded", r.Path(rel), err)
	}
	return out, nil
}

// Listed reports whether git status shows the entry at rel, as the
// listing of its directory would have it now. An ignored file isn't
// shown, nor, in a directory that can be searched but not listed, an
// entry the index doesn't track, though Entry finds either by its name.
func (r *WorkTree) Listed(rel string) (bool, error) {
	listed, err := r.w.Listed(fsName(rel))
	if err != nil {
		return false, pathError("listed", r.Path(rel), err)
	}
	return listed, nil
}

// Reload returns the work tree to be read again, with the index, the
// repository's configuration and its ignore rules as they are by then.
// The user's and the system's configuration are kept as first read.
func (r *WorkTree) Reload() (source.Root, error) {
	return &WorkTree{w: r.w.Reload(), format: r.format}, nil
}

// Sub returns the directory at rel as a root, for source.Subtree. Its
// entries have the statuses they have in the work tree.
func (r *WorkTree) Sub(rel string) (source.Root, error) {
	if rel == "" {
		return r, nil
	}
	e, err := r.w.Entry(rel)
	switch {
	case err != nil:
		return nil, pathError("open", r.Path(rel), err)
	case e.Mode != git.ModeTree:
		return nil, pathError("open", r.Path(rel), unix.ENOTDIR)
	}
	sub, err := r.w.Sub(rel)
	if err != nil {
		return nil, pathError("open", r.Path(rel), err)
	}
	return &WorkTree{w: sub.(*git.WorkTree), format: r.format}, nil
}

var (
	_ source.ContentIDs = (*WorkTree)(nil)
	_ source.DiskRoot   = (*WorkTree)(nil)
	_ source.Reloadable = (*WorkTree)(nil)
	_ source.Statuses   = (*WorkTree)(nil)
	_ source.Subtree    = (*WorkTree)(nil)
)
