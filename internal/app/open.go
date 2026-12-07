// SPDX-FileCopyrightText: 2026 Philip Eklöf
//
// SPDX-License-Identifier: MIT

package app

import (
	"errors"
	"fmt"
	"sync"
	"syscall"
	"time"

	"pxy.se/go/binate/internal/formats/archive"
	"pxy.se/go/binate/internal/scan"
	"pxy.se/go/binate/internal/source"
	"pxy.se/go/binate/internal/term"
	"pxy.se/go/binate/internal/view"
)

// ArchiveOpener reads the regular file f of side i, 0 for the left, shown
// as name, as an archive, its format told by its start, and reports how
// far it has got to p. It stops early, failing, once stop is closed. The
// root it returns is kept for the rest of the session (see App.archives).
type ArchiveOpener func(i int, f source.File, name string, p *archive.Progress, stop <-chan struct{}) (source.Root, error)

// archiveKey is an archive opened, as App.archives keeps it: its path as
// shown, and its file's size, modification time and content ID, where
// known, which tell whether the file changed since it was read, and the
// read of the archive holding it, if any, as an archive changed in it may
// keep all three. A file on disk has its device, inode and change time
// too, as a file copied in its place with its time kept, by cp -p or
// rsync -a, may have the same size and modification time, and its change
// time can't be set back.
type archiveKey struct {
	name     string
	size     int64
	mtime    time.Time
	dev, ino uint64
	ctime    syscall.Timespec
	id       source.ContentID
	in       *archive.ReadID
}

// openedArchive returns the key of the file f, at rel in root, shown as
// name, and the archive read of it before, if any.
func (a *App) openedArchive(root source.Root, rel, name string, f source.File) (archiveKey, source.Root) {
	key := archiveKey{name: name, size: -1}
	if info, err := f.Stat(); err == nil {
		key.size, key.mtime = info.Size(), info.ModTime()
		if st, ok := info.Sys().(*syscall.Stat_t); ok {
			key.dev, key.ino, key.ctime = uint64(st.Dev), st.Ino, st.Ctim // uint32 on mips64
		}
	}
	if c, ok := root.(source.ContentIDs); ok {
		key.id, _ = c.ContentID(rel)
	}
	if ar, ok := root.(*archive.Root); ok {
		key.in = ar.ReadID()
	}
	return key, a.archives[key]
}

// keepArchive keeps the archive read of the file of key, to open it again
// without reading it.
func (a *App) keepArchive(key archiveKey, root source.Root) {
	if a.archives == nil {
		a.archives = map[archiveKey]source.Root{}
	}
	a.archives[key] = root
}

// unableToOpenSides is the title of the error popup of opening sides of
// the selected entry.
const unableToOpenSides = "Unable to open"

// startOpen opens the selected entry n's sides that are directories or
// files, each read as an archive, as the sides of a comparison of their
// own, asking which if both are. The scan's lock must be held.
func (t *TreeScreen) startOpen() {
	n := t.model.SelectedNode()
	if n == nil {
		return
	}
	var can [2]bool
	for i := range 2 {
		k := n.Side(i == 1).Kind
		can[i] = k == scan.Dir || k == scan.File
	}
	switch {
	case can[0] && can[1]:
		path := n.Path()
		t.opener = view.NewOpenPopup(t.home, t.roots[0].Path(path), t.roots[1].Path(path))
	case can[0] || can[1]:
		t.open(n, can)
	default:
		t.app.ShowError(unableToOpenSides, whyNotOpenable(n, t.single)...)
	}
}

// whyNotOpenable says why neither side of n opens, for the error popup:
// only a directory or a regular file, read as an archive, does. When
// single is set, only the left side is shown, and the reason talks about
// the entry rather than the sides.
func whyNotOpenable(n *scan.Node, single bool) []string {
	l, r := n.L.Kind, n.R.Kind
	const only = "Only directories and archives can be opened"
	switch {
	case single:
		return []string{fmt.Sprintf("%s (this is %s).", only, kindName(l))}
	case l == r:
		return []string{fmt.Sprintf("%s (both sides are %s).", only, kindPlural(l))}
	case l == scan.Missing:
		return []string{fmt.Sprintf("%s (the right side is %s).", only, kindName(r))}
	case r == scan.Missing:
		return []string{fmt.Sprintf("%s (the left side is %s).", only, kindName(l))}
	}
	return []string{
		only + ":",
		fmt.Sprintf("The left side is %s.", kindName(l)),
		fmt.Sprintf("The right side is %s.", kindName(r)),
	}
}

// openerKey handles a key while the Open popup is open, and reports
// whether it's still open: o opens both sides, h and l, or Left and
// Right, one, the keys that move through Help move the selection, and
// Enter or Space open the selected row's. Esc closes it. The scan's lock
// must be held.
func (t *TreeScreen) openerKey(k term.Key) bool {
	p := t.opener
	which := -1
	switch {
	case k == term.Key{Code: term.KeyEnter} || k == term.Rune(' '):
		which = p.Side()
	case listKey(p.Help, t.last, k):
	case k == term.Rune('o'):
		which = view.BothSides
	case k == term.Rune('h') || k == term.Key{Code: term.KeyLeft}:
		which = 0
	case k == term.Rune('l') || k == term.Key{Code: term.KeyRight}:
		which = 1
	case k.Code == term.KeyEsc:
		return false
	}
	if which < 0 {
		return true
	}
	if n := t.model.SelectedNode(); n != nil {
		t.open(n, [2]bool{which != 1, which != 0})
	}
	return false
}

// open opens the sides of n marked in which as the sides of a comparison
// of its own, opened over the tree, each side not opened as it is: a
// directory as itself, and a regular file read as an archive, while a
// screen shows how far, unless read before and unchanged since. The
// scan's lock must be held.
func (t *TreeScreen) open(n *scan.Node, which [2]bool) {
	path := n.Path()
	roots, within := t.roots, t.within
	// at are where the directories opened are in this tree.
	var at [2]string
	var files [2]source.File
	var names [2]string
	var keys [2]archiveKey
	var archives [2]bool
	closeFiles := func() {
		for _, f := range files {
			if f != nil {
				_ = f.Close()
			}
		}
	}
	for i := range 2 {
		if !which[i] {
			continue
		}
		var err error
		switch n.Side(i == 1).Kind {
		case scan.Dir:
			roots[i], err = subtree(t.roots[i], path)
			within[i] = subPath(within[i], path)
			at[i] = path
		case scan.File:
			if t.app.OpenArchive == nil {
				err = errors.New("archives can't be opened here")
				break
			}
			names[i] = t.roots[i].Path(path)
			within[i] = ""
			archives[i] = true
			if files[i], err = t.roots[i].Open(path, false); err != nil {
				break
			}
			var kept source.Root
			if keys[i], kept = t.app.openedArchive(t.roots[i], path, names[i], files[i]); kept != nil {
				_ = files[i].Close()
				files[i], roots[i] = nil, kept
			}
		default:
			err = fmt.Errorf("it is %s, not a directory or an archive", kindName(n.Side(i == 1).Kind))
		}
		if err != nil {
			closeFiles()
			title := [2]string{"Unable to open the left side", "Unable to open the right side"}[i]
			if t.single {
				title = unableToOpenSides
			}
			t.app.ShowError(title, errorTexts(err)...)
			return
		}
	}
	if files == [2]source.File{} {
		t.app.Main = t.opened(withModes(roots, archives), within, at, archives)
		// Shown again, as when they were read.
		if title, texts := warningTexts(archiveWarnings(roots, archives), t.single); title != "" {
			t.app.ShowError(title, texts...)
		}
		return
	}
	t.readOpened(roots, within, at, archives, files, names, keys)
}

// withModes returns roots, those of archives opened, as marked in
// archives, with the modes git records opposite a side of git, or one
// compared as one, as an archive given there has. Those are copies, as
// the archives are kept, to open again opposite other sides.
func withModes(roots [2]source.Root, archives [2]bool) [2]source.Root {
	out := roots
	for i, root := range roots {
		other := roots[1-i]
		if !archives[i] || !inRevision(other) && !asGit(other) {
			continue
		}
		if copied, err := subtree(root, ""); err == nil {
			if g, ok := copied.(gitModer); ok {
				g.SetGitModes()
				out[i] = copied
			}
		}
	}
	return out
}

// readOpened reads files, of the sides opened from the tree as archives,
// shown as names, while the read screen shows how far, then opens the
// tree of roots with them, of which archives are archives opened, read
// now or before, and the others directories opened at at, or kept. Those
// read are kept as keys, even if the other fails, or reading is canceled.
func (t *TreeScreen) readOpened(roots [2]source.Root, within, at [2]string, archives [2]bool, files [2]source.File, names [2]string, keys [2]archiveKey) {
	var (
		progress [2]archive.Progress
		sizes    [2]int64
		// read are written while reading, and read once done.
		read [2]source.Root
	)
	stop := make(chan struct{})
	keep := func() {
		for i, root := range read {
			if root != nil {
				t.app.keepArchive(keys[i], root)
			}
		}
	}
	titles := [2]string{roots[0].Path(""), roots[1].Path("")}
	for i, f := range files {
		if f == nil {
			continue
		}
		titles[i] = names[i]
		if info, err := f.Stat(); err == nil {
			sizes[i] = info.Size()
		}
	}
	readAll := func() error {
		var failed error
		for i, f := range files {
			if f == nil {
				continue
			}
			if failed != nil {
				// Closed unread, as the other failed.
				_ = f.Close()
				continue
			}
			root, err := t.app.OpenArchive(i, f, names[i], &progress[i], stop)
			_ = f.Close()
			if err != nil {
				failed = &ReadError{Side: i, Path: names[i], Err: err}
				continue
			}
			read[i] = root
		}
		return failed
	}
	status := func() view.ReadStatus {
		var st view.ReadStatus
		for i, f := range files {
			if f == nil {
				continue
			}
			p := &progress[i]
			st.Entries += p.Entries()
			st.Read += p.Read()
			st.Total += sizes[i]
			if current := p.Current(); current != "" {
				st.Current = current
			}
		}
		return st
	}
	var once sync.Once
	t.app.Main = NewReadScreen(t.app, ReadConfig{
		Styles: t.styles, Home: t.home, Left: titles[0], Right: titles[1],
		Single: t.single, Read: readAll, Status: status,
		Next: func() Screen {
			keep()
			for i, root := range read {
				if root != nil {
					roots[i] = root
				}
			}
			return t.opened(withModes(roots, archives), within, at, archives)
		},
		Warnings: func() [2][]string { return archiveWarnings(roots, archives) },
		Back: func() {
			keep()
			t.app.Main = t
		},
		Cancel: func() { once.Do(func() { close(stop) }) },
	})
}

// warner is an archive's root, which may say what reading it left out.
type warner interface {
	Warnings() []string
}

// archiveWarnings returns what reading each of roots, those marked in
// archives as archives opened, left out.
func archiveWarnings(roots [2]source.Root, archives [2]bool) [2][]string {
	var w [2][]string
	for i, root := range roots {
		if r, ok := root.(warner); ok && archives[i] {
			w[i] = r.Warnings()
		}
	}
	return w
}

// gitModer is an archive's root, which can take the modes git records.
type gitModer interface {
	SetGitModes()
}

// opened returns the tree comparing roots, opened from this one, which
// going back returns to. It compares what this one does, and what it was
// asked to but its sides don't record, or nothing if that is nothing. Of
// roots, archives are archives opened, and the others directories opened
// at at in this one, or its own sides, at "". An entry edited there is
// compared again here, where it is on the side edited, which can't be an
// archive.
func (t *TreeScreen) opened(roots [2]source.Root, within, at [2]string, archives [2]bool) *TreeScreen {
	opts := t.opts
	opts.Compare = recorded(opts.Compare&^scan.None|t.asked&t.unrecorded, 0)
	return NewTreeScreen(t.app, TreeConfig{
		Styles: t.styles, Home: t.home,
		Left: roots[0], Right: roots[1], Within: within,
		Options: opts, Context: t.context, Single: t.single,
		Back: func() {
			t.app.Main = t
		},
		Edited: func(side int, rel string) {
			if !archives[side] {
				t.entryEdited(side, subPath(at[side], rel))
			}
		},
	})
}

// subtree returns the directory at rel of root as a root.
func subtree(root source.Root, rel string) (source.Root, error) {
	s, ok := root.(source.Subtree)
	if !ok {
		return nil, errors.New("its directories can't be opened")
	}
	return s.Sub(rel)
}

// subPath returns the path of the entry at rel of a directory at prefix.
func subPath(prefix, rel string) string {
	switch {
	case prefix == "":
		return rel
	case rel == "":
		return prefix
	}
	return prefix + "/" + rel
}
