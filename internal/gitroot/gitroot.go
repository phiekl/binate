// SPDX-FileCopyrightText: 2026 Philip Eklöf
//
// SPDX-License-Identifier: MIT

// Package gitroot makes the trees, the index and the work tree of a git
// repository, as pxy.se/go/git reads them, sides of the comparison.
package gitroot

import (
	"errors"
	"io/fs"

	"golang.org/x/sys/unix"
	"pxy.se/go/git"

	"pxy.se/go/binate/internal/files"
	"pxy.se/go/binate/internal/source"
	"pxy.se/go/binate/internal/stat"
)

// errFollow is the error of following a symlink, which in a tree names
// nothing the tree can resolve for sure.
var errFollow = errors.New("symlinks are not followed in a git tree")

// unixMode returns the mode of a file of mode m, as checked out with no
// umask but git's.
func unixMode(m git.Mode) uint32 {
	switch m {
	case git.ModeFile:
		return unix.S_IFREG | 0o644
	case git.ModeExecutable:
		return unix.S_IFREG | 0o755
	case git.ModeSymlink:
		return unix.S_IFLNK | 0o777
	case git.ModeTree:
		return unix.S_IFDIR | 0o755
	case git.ModeSubmodule:
		return source.ModeGitlink
	}
	return 0
}

// isFile reports whether m is the mode of a regular file.
func isFile(m git.Mode) bool { return m == git.ModeFile || m == git.ModeExecutable }

// fsName returns rel as a name in a file system of the git package, "."
// for the top.
func fsName(rel string) string {
	if rel == "" {
		return "."
	}
	return rel
}

// subPath returns the path of the entry at rel of a directory at prefix.
func subPath(prefix, rel string) string {
	switch {
	case rel == "":
		return prefix
	case prefix == "":
		return rel
	}
	return prefix + "/" + rel
}

// pathError returns err of op as an error of the entry shown as shown, in
// place of the name the git package gave it.
func pathError(op, shown string, err error) error {
	if pe, ok := err.(*fs.PathError); ok {
		err = pe.Err
	}
	return &fs.PathError{Op: op, Path: shown, Err: err}
}

// contentID returns the content ID of the file whose blob is id, of
// format f, the same for every root of the repository.
func contentID(f *git.Format, id git.ID) source.ContentID {
	return source.ContentID{Scheme: "git-" + f.String(), Sum: string(id.Bytes())}
}

// recorded is a file system of the git package whose entries git records,
// as a tree or the index.
type recorded interface {
	Entry(name string) (git.Entry, error)
	Lstat(name string) (fs.FileInfo, error)
	ReadDir(name string) ([]fs.DirEntry, error)
	Open(name string) (fs.File, error)
}

// recordedEntry returns the entry at rel of v, as the scan compares it,
// following a final symlink if follow, which gives an error. An error
// names the entry as shown names it, which is called only for an error,
// as most entries read have none.
func recordedEntry(v recorded, rel string, shown func(string) string, follow bool) (source.Entry, error) {
	e, err := v.Entry(fsName(rel))
	if err != nil && e.Mode != git.ModeSymlink {
		return source.Entry{}, pathError("lstat", shown(rel), err)
	}
	out := source.Entry{Mode: unixMode(e.Mode)}
	switch e.Mode {
	case git.ModeSubmodule:
		// The commit, of another repository, is all there is of it.
		out.Target = e.ID.String()
	case git.ModeSymlink:
		if follow {
			return source.Entry{}, pathError("stat", shown(rel), errFollow)
		}
		out.Target, out.Size = e.Target, int64(len(e.Target))
		if err != nil {
			return out, pathError("readlink", shown(rel), err)
		}
	case git.ModeFile, git.ModeExecutable:
		// A file is compared by its blob's ID. Its size, which in a pack
		// takes inflating the start of its delta, would take most of the
		// time of comparing two trees.
		out.Size = -1
	}
	return out, nil
}

// recordedStat returns the entry at rel of v with a file's size. An error
// names the entry as shown names it.
func recordedStat(v recorded, rel string, shown func(string) string) (*stat.Stat, error) {
	e, err := recordedEntry(v, rel, shown, false)
	if err != nil {
		return nil, err
	}
	if e.Size < 0 {
		info, err := v.Lstat(fsName(rel))
		if err != nil {
			return nil, pathError("lstat", shown(rel), err)
		}
		e.Size = info.Size()
	}
	return &stat.Stat{Mode: e.Mode, Size: e.Size, Target: e.Target}, nil
}

// names returns the names in the directory at rel of v. A symlink to a
// directory is no directory. An error names the directory as shown names
// it.
func names(v interface {
	Entry(name string) (git.Entry, error)
	ReadDir(name string) ([]fs.DirEntry, error)
}, rel string, shown func(string) string) ([]string, error) {
	// Most directories list, and the entry is read only when no names
	// came back, to tell why or to tell a submodule, which lists as
	// empty, from an empty directory. Names read before an error already
	// show a directory, and are kept even if it is gone by then. A work
	// tree would otherwise look each one up twice.
	entries, err := v.ReadDir(fsName(rel))
	if rel != "" && len(entries) == 0 {
		e, eErr := v.Entry(rel)
		if eErr != nil && e.Mode != git.ModeSymlink {
			return nil, pathError("open", shown(rel), eErr)
		}
		if e.Mode != git.ModeTree {
			return nil, pathError("open", shown(rel), unix.ENOTDIR)
		}
	}
	out := make([]string, len(entries))
	for i, e := range entries {
		out[i] = e.Name()
	}
	if err != nil {
		return out, pathError("open", shown(rel), err)
	}
	return out, nil
}

// openRecorded opens the regular file at rel of v, following a final
// symlink if follow, which gives an error. An error names the file as
// shown names it.
func openRecorded(v recorded, rel string, shown func(string) string, follow bool) (source.File, error) {
	if rel == "" {
		return nil, pathError("open", shown(rel), files.ErrNotRegular)
	}
	e, err := v.Entry(rel)
	switch {
	case e.Mode == git.ModeSymlink && follow:
		return nil, pathError("open", shown(rel), errFollow)
	case err != nil:
		return nil, pathError("open", shown(rel), err)
	case !isFile(e.Mode):
		return nil, pathError("open", shown(rel), files.ErrNotRegular)
	}
	f, err := v.Open(rel)
	if err != nil {
		return nil, pathError("open", shown(rel), err)
	}
	return f, nil
}
