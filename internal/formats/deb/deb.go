// SPDX-FileCopyrightText: 2026 Philip Eklöf
//
// SPDX-License-Identifier: MIT

// Package deb reads a Debian binary package as a side of the comparison,
// in the layout that dpkg-deb -R extracts and dpkg-deb -b packs. The files
// of the data member are where dpkg installs them, and those of the control
// member are in the directory DEBIAN. pxy.se/go/deb reads the package. The
// data member is decompressed to the blob, and the contents of the files
// are copied there after it. Changes to the package after it is read are
// not seen.
package deb

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"time"

	"golang.org/x/sys/unix"
	godeb "pxy.se/go/deb"

	"pxy.se/go/binate/internal/formats/archive"
	"pxy.se/go/binate/internal/stat"
)

// controlDir is the directory that the files of the control member are in.
const controlDir = "DEBIAN"

// Read reads the package in r, as a root shown as name. A file is read
// where it is, and anything else, such as a pipe, is copied to blob first
// (see archive.Root.ReaderAt). The data member and the contents of the
// files are written to blob after what it holds of the archives read into
// it before, and Close closes it. If p is set, Read reports to it how far
// it has got. A package whose control file is missing, damaged or without a
// Package or Version fails, as in dpkg. The values of the fields and the
// triggers file aren't checked, and one that dpkg refuses gives no warning.
// Most of what else dpkg is likely to fail on or can install differently is
// warned of (see archive.Root.Warn).
func Read(r io.Reader, blob *os.File, name string, p *archive.Progress) (*archive.Root, error) {
	if p == nil {
		p = new(archive.Progress)
	}
	root := archive.New(name, "deb", blob, nil)
	ra, size, err := root.ReaderAt(r, p)
	if err != nil {
		return nil, err
	}
	if size == 0 {
		// This is what a command that failed before writing anything gives.
		return nil, errors.New("empty, not a Debian package")
	}
	ctx := context.Background()
	pkg, err := godeb.OpenWith(ctx, ra, size, godeb.Options{MaxWindow: archive.MaxWindow()})
	if err != nil {
		return nil, limitErr(err)
	}
	// Nothing shown depends on the fields, but dpkg refuses a package without
	// a control file that it can read.
	fields, err := pkg.ControlFields()
	if errors.Is(err, fs.ErrNotExist) {
		return nil, errors.New("the package has no control file")
	}
	if err != nil {
		return nil, err
	}
	// The data member has to be decompressed before any file is stored, as
	// Scratch requires.
	data, err := pkg.Data(ctx, func() (godeb.Temp, error) { return root.Scratch(), nil })
	if err != nil {
		return nil, limitErr(err)
	}
	w := &warner{root: root}
	// dpkg-deb -R fails on such a package. This comes before the other
	// warnings, for it to always be shown, as nothing else tells that
	// something is left out.
	switch _, err := data.Lstat(controlDir); {
	case err == nil:
		w.warn(fmt.Sprintf("the package installs a %s of its own, which is not shown, as the control files are there", controlDir))
	case !errors.Is(err, fs.ErrNotExist):
		return nil, err
	}
	for _, warning := range fields.Warnings() {
		w.dpkg(warning, controlDir)
	}
	for _, m := range []struct {
		fsys *godeb.FS
		dir  string
	}{{data, ""}, {pkg.Control(), controlDir}} {
		if err := put(root, m.fsys, m.dir, w, p); err != nil {
			return nil, err
		}
	}
	w.finish()
	if err := root.Finish(); err != nil {
		return nil, err
	}
	return root, nil
}

// limitErr returns err, as an archive.DictLimitError if a member is over
// the dictionary limit. Only an ErrLimit can be of that limit, as the
// ErrCorrupt of a damaged zstd block larger than its window wraps the same
// error of the decompressor.
func limitErr(err error) error {
	if errors.Is(err, godeb.ErrLimit) {
		return archive.DictLimitErr(err)
	}
	return err
}

// put puts the entries of the member fsys in the directory dir of root,
// and gives the warnings about them to w.
func put(root *archive.Root, fsys *godeb.FS, dir string, w *warner, p *archive.Progress) error {
	top, err := fsys.Open(".")
	if err != nil {
		return err
	}
	m := &member{root: root, p: p, files: map[uint64]*archive.Entry{}}
	if err := m.entry(top, dir); err != nil {
		return err
	}
	list, cut := fsys.Warnings()
	for _, warning := range list {
		w.dpkg(warning, dir)
	}
	w.cut = w.cut || cut
	return nil
}

// member puts the entries of a member in root. files has the entry of each
// file that was put, by its inode number, for the hard links to it.
type member struct {
	root  *archive.Root
	p     *archive.Progress
	files map[uint64]*archive.Entry
}

// entry puts the open entry f at rel, with the entries in it if it is a
// directory, and closes f.
func (m *member) entry(f fs.File, rel string) error {
	defer func() { _ = f.Close() }()
	// The files are read from the blob, which isn't stopped.
	if err := m.root.Stopped(); err != nil {
		return err
	}
	info, err := f.Stat()
	if err != nil {
		return err
	}
	m.p.Begin(m.root.Path(rel))
	st := info.Sys().(*godeb.Stat)
	e := newEntry(st)
	if info.IsDir() {
		m.root.Put(rel, e)
		return m.children(f, rel)
	}
	if first, ok := m.files[st.Ino]; ok {
		archive.Link(e, first)
		m.root.Put(rel, e)
		return nil
	}
	m.files[st.Ino] = e
	switch info.Mode().Type() {
	case 0:
		err = m.root.Store(e, f)
	case fs.ModeSymlink:
		// A symlink reads as its target.
		var target []byte
		target, err = io.ReadAll(f)
		e.Stat.Target = string(target)
	}
	if err != nil {
		return err
	}
	m.root.Put(rel, e)
	return nil
}

// children puts the entries of the open directory f, which is at rel.
func (m *member) children(f fs.File, rel string) error {
	children, err := f.(fs.ReadDirFile).ReadDir(-1)
	if err != nil {
		return err
	}
	for _, d := range children {
		if rel == "" && d.Name() == controlDir {
			// Only the data member is put at the top. The control files are
			// there instead, which Read warned of.
			continue
		}
		child, err := d.(*godeb.DirEntry).Open()
		if err != nil {
			return err
		}
		if err := m.entry(child, path.Join(rel, d.Name())); err != nil {
			return err
		}
	}
	return nil
}

// newEntry returns the entry that st describes, without the target of a
// symlink.
func newEntry(st *godeb.Stat) *archive.Entry {
	e := &archive.Entry{Stat: stat.Stat{
		Mode: st.UnixMode, Size: st.Size, Uid: st.UID, Gid: st.GID, User: st.Uname, Group: st.Gname,
		Mtime: st.Mtime, MtimePrecision: time.Second, Implied: st.Implicit,
	}}
	if st.Mode&fs.ModeDevice != 0 {
		e.Stat.Rdev = unix.Mkdev(st.Major, st.Minor)
	}
	return e
}

// maxWarnings is how many warnings are shown, for the popup of them to stay
// short.
const maxWarnings = 5

// warner gives the first maxWarnings warnings to root, and counts them all
// in n. cut is set where go-deb left out some, which n doesn't count.
type warner struct {
	root *archive.Root
	n    int
	cut  bool
}

// warn warns of text.
func (w *warner) warn(text string) {
	if w.n++; w.n <= maxWarnings {
		w.root.Warn(text)
	}
}

// dpkg warns of what dpkg does with an entry of the member in the directory
// dir, with the whole member, or with a field of the control file.
func (w *warner) dpkg(warning godeb.Warning, dir string) {
	what, differs := "the package", "may install"
	switch {
	case warning.Path != "":
		what = fmt.Sprintf("%q", path.Join(dir, warning.Path))
	case warning.Field != "":
		what, differs = fmt.Sprintf("the field %q", warning.Field), "reads"
	}
	does := "dpkg is likely to fail on " + what
	if warning.Kind == godeb.DpkgDiffers {
		does = "dpkg " + differs + " " + what + " differently"
	}
	w.warn(does + ", as " + warning.Message)
}

// finish warns of how many warnings weren't shown.
func (w *warner) finish() {
	if w.n <= maxWarnings {
		return
	}
	more := fmt.Sprintf("%d more warnings about the package are not shown", w.n-maxWarnings)
	if w.cut {
		more = "more than " + more
	}
	w.root.Warn(more)
}

// Detect reports whether r is a Debian package, by the start of its ar
// archive.
func Detect(r io.Reader) (bool, error) {
	head, _ := io.ReadAll(io.LimitReader(r, int64(godeb.DetectSize)))
	return godeb.Detect(head), nil
}
