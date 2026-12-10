// SPDX-FileCopyrightText: 2026 Philip Eklöf
//
// SPDX-License-Identifier: MIT

package app

import (
	"slices"
	"time"

	"pxy.se/go/binate/internal/display"
	"pxy.se/go/binate/internal/scan"
	"pxy.se/go/binate/internal/term"
	"pxy.se/go/binate/internal/view"
)

// The menu that Enter opens on an entry is titled with the entry's path.
// These are the title of its Git submenu and the footer of the menu. The
// Actions submenu is titled view.ActionsTitle.
const (
	gitTitle   = "Git"
	menuFooter = "Enter or a key chooses, Esc closes"
)

// The keys of the menu's rows.
const (
	menuActions = 'a'
	menuDiff    = 'd'
	menuEdit    = 'e'
	menuGit     = 'g'
	menuOpen    = 'o'
	menuExtract = 'x'
	// menuView is the key of Diff when a single side is shown, as it is
	// then named View.
	menuView = 'v'
)

// entryMenu is the menu open on the selected entry, and the submenu
// opened from it, if any, which is shown in its place until Esc goes back.
type entryMenu struct {
	top *view.ActionPopup
	sub *view.ActionPopup
	// subKey is the key of the row of top that opened sub.
	subKey rune
	// path is the path of the entry the menu was opened on, and guesses
	// what was known then about whether each side is an archive, when the
	// sides had the types in kinds. A row chosen acts on that entry only
	// while it is still the one selected and the row still applies to it,
	// as a recheck may hide or change it while the menu is open.
	path    string
	guesses sideGuesses
	kinds   [2]scan.Kind
}

// popup returns the popup shown, the submenu if one is open.
func (m *entryMenu) popup() *view.ActionPopup {
	if m.sub != nil {
		return m.sub
	}
	return m.top
}

// archiveGuess is what the menu knows about whether a side of the
// selected entry, or the entry as a whole, is an archive.
type archiveGuess int

const (
	// archiveUnknown means that the side's file was not read, as when the
	// entry has no regular file. A directory, which opens as itself, is
	// unknown too.
	// For the entry, it means that no side is known to be an archive and a
	// side is unknown.
	archiveUnknown archiveGuess = iota
	// archiveNone means that the side's file was read and doesn't start as
	// an archive does, or that the side is neither a regular file nor a
	// directory while the other side's file was read. For the entry, it
	// means that no side is an archive.
	archiveNone
	// archiveFound means that the side's file starts as an archive does.
	// For the entry, it means that a side does.
	archiveFound
	// archiveFailed means that the side's file couldn't be read, or that
	// its start couldn't be told, as of a compressed stream that needs a
	// dictionary over the limit. Opening it would fail too. It is never
	// what the menu knows about the entry as a whole, which is unknown
	// instead, as Open is still shown to say why it fails.
	archiveFailed
)

// sideGuesses holds what the menu knows about each side of the selected
// entry, the left first.
type sideGuesses [2]archiveGuess

// sideKinds returns the types of n's sides, the left first.
func sideKinds(n *scan.Node) [2]scan.Kind {
	return [2]scan.Kind{n.L.Kind, n.R.Kind}
}

// still returns g, the guesses made while n's sides had the types in
// kinds, with the guess of each side whose type has changed since then
// unknown, as when a recheck found that a file has become a directory.
// The guess of a side whose type is unchanged is kept.
func (g sideGuesses) still(kinds [2]scan.Kind, n *scan.Node) sideGuesses {
	now := sideKinds(n)
	for i := range 2 {
		if now[i] != kinds[i] {
			g[i] = archiveUnknown
		}
	}
	return g
}

// entry returns what the menu knows about the entry as a whole.
func (g sideGuesses) entry() archiveGuess {
	switch {
	case g[0] == archiveFound || g[1] == archiveFound:
		return archiveFound
	case g[0] == archiveUnknown || g[1] == archiveUnknown,
		g[0] == archiveFailed || g[1] == archiveFailed:
		return archiveUnknown
	}
	return archiveNone
}

// detection tells in the background whether the selected entry's regular
// files are archives, for the menu to select the row that opens them.
type detection struct {
	path  string
	start time.Time
	// Closing stop asks the goroutine to give up. The goroutine closes done
	// when it has finished, after setting guesses, made while the entry's
	// sides had the types in kinds.
	stop    chan struct{}
	done    chan struct{}
	guesses sideGuesses
	kinds   [2]scan.Kind
	// queue holds the keys pressed while the files are read. They are
	// handled once the menu opens, as though pressed after it.
	queue []term.Key
}

// detectNoteAfter is how long telling whether a file is an archive runs
// before the status bar says so.
const detectNoteAfter = 200 * time.Millisecond

// detectNote is what the status bar says while telling whether the
// selected entry is an archive.
const detectNote = "checking whether it is an archive…"

// startMenu opens the menu on the entry acted on. If the entry has regular
// files, they are first read in the background to find out which is an
// archive, and the menu opens when that is done. Both are read, for Open
// to offer the side that is an archive. A file opposite a directory is
// read too. Open is selected anyway, but the popup asking which sides to
// open selects the directory alone when the file is no archive. The scan's
// lock must be held.
func (e *entryActions) startMenu() {
	t := e.tree
	n := e.entry()
	if n == nil {
		return
	}
	var sides [2]sideKey
	var read, dir [2]bool
	if t.app != nil && t.app.IsArchive != nil {
		for i := range 2 {
			switch n.Side(i == 1).Kind {
			case scan.File:
				sides[i], read[i] = t.sideKey(n, i == 1), true
			case scan.Dir:
				dir[i] = true
			}
		}
	}
	if read == [2]bool{} {
		e.openMenu(n, sideGuesses{})
		return
	}
	d := &detection{
		path: n.Path(), kinds: sideKinds(n), start: time.Now(),
		stop: make(chan struct{}), done: make(chan struct{}),
	}
	isArchive, a := t.app.IsArchive, t.app
	go func() {
		defer func() {
			close(d.done)
			a.Wake()
		}()
		var guesses sideGuesses
		for i, sk := range sides {
			if !read[i] {
				if !dir[i] {
					guesses[i] = archiveNone
				}
				continue
			}
			select {
			case <-d.stop:
				return
			default:
			}
			// A file that can't be read, or whose start can't be told,
			// as of a compressed stream over the dictionary limit, is
			// not taken for an archive. Open is still shown for it, as
			// the error that opening it gives says what to do.
			f, err := sk.root.Open(sk.rel, false)
			if err != nil {
				guesses[i] = archiveFailed
				continue
			}
			found, err := isArchive(f, d.stop)
			_ = f.Close()
			switch {
			case found:
				guesses[i] = archiveFound
			case err != nil:
				guesses[i] = archiveFailed
			default:
				guesses[i] = archiveNone
			}
		}
		d.guesses = guesses
	}()
	e.detecting = d
}

// stopDetecting stops reading the selected entry's files, and drops the
// menu that would have opened and the keys queued for it.
func (e *entryActions) stopDetecting() {
	close(e.detecting.stop)
	e.detecting = nil
	if *e.message == detectNote {
		*e.message = ""
	}
}

// detectTick opens the menu once the selected entry's files have been
// read, and then handles the keys pressed meanwhile. While the files are
// read, the status bar says so if it takes a moment. It returns how long
// the loop may wait before calling it again, or -1 if it needn't be called
// before a wake.
func (e *entryActions) detectTick() time.Duration {
	t := e.tree
	d := e.detecting
	if d == nil {
		return -1
	}
	select {
	case <-d.done:
		e.detecting = nil
		if *e.message == detectNote {
			*e.message = ""
		}
		t.scan.Lock()
		n := e.entry()
		opened := n != nil && n.Path() == d.path
		if opened {
			e.openMenu(n, d.guesses.still(d.kinds, n))
		}
		t.scan.Unlock()
		if !opened || len(d.queue) == 0 {
			return -1
		}
		// The keys go through the app, as one of them may open another
		// screen, which the keys after it then reach. No key is handled
		// after one that quits.
		for _, k := range d.queue {
			if t.app == nil {
				e.host.Key(k)
				continue
			}
			if t.app.quit {
				break
			}
			t.app.key(k)
		}
		// The loop is to call Tick again at once, as the screen shown may
		// have changed.
		return 0
	default:
	}
	if wait := detectNoteAfter - time.Since(d.start); wait > 0 {
		return wait
	}
	*e.message = detectNote
	return -1
}

// openMenu opens the menu on the selected entry n, with only the rows that
// apply to it. The guesses say which of n's regular files is an archive,
// which decides whether Open is shown and the row selected (see
// defaultRow), and which side Open offers first. When no row applies, the
// status bar says so instead. The scan's lock must be held.
func (e *entryActions) openMenu(n *scan.Node, guesses sideGuesses) {
	rows := e.menuRows(n, guesses.entry())
	if len(rows) == 0 {
		*e.message = "nothing can be done with this entry"
		return
	}
	selected := view.NoSelection
	if key := defaultRow(n, guesses.entry(), rows); key != 0 {
		selected = slices.IndexFunc(rows, func(r view.ActionRow) bool { return r.Key == key })
	}
	e.menu = &entryMenu{
		top:  view.NewMenuPopup(display.Name(n.Path()), menuFooter, rows, selected),
		path: n.Path(), guesses: guesses, kinds: sideKinds(n),
	}
}

// menuRows returns the rows of the menu on n that apply to it, in the
// menu's order. Open is left out when guess says that none of n's regular
// files is an archive, and Diff when the host shows n's files already.
func (e *entryActions) menuRows(n *scan.Node, guess archiveGuess) []view.ActionRow {
	t := e.tree
	diff := view.ActionRow{Key: menuDiff, Name: "Diff", What: "Compare files in the diff view"}
	open := view.ActionRow{Key: menuOpen, Name: "Open", What: "Open as a comparison of its own"}
	if t.single {
		diff.Key, diff.Name, diff.What = menuView, "View", "Show the file in the file view"
		open.What = "Open in a view of its own"
	}
	// The rows that act on the entry come first, and the submenus last.
	var rows []view.ActionRow
	if opensInDiff(n) && e.at == "" {
		rows = append(rows, diff)
	}
	if edit := t.editRow(n); edit.Key != 0 {
		rows = append(rows, edit)
	}
	dir := n.L.Kind == scan.Dir || n.R.Kind == scan.Dir
	if canOpen(n) && (dir || guess != archiveNone) {
		rows = append(rows, open)
	}
	if t.canExtract(n) {
		rows = append(rows, extractRow)
	}
	if t.mayHaveCommit(n) {
		rows = append(rows, view.ActionRow{Key: menuGit, Name: "Git", What: "Inspect last commit", Submenu: true})
	}
	if anyAction(n, t.single) {
		rows = append(rows, view.ActionRow{Key: menuActions, Name: "Actions", What: "Other actions, checksums", Submenu: true})
	}
	return rows
}

// defaultRow returns the key of the row to select when the menu opens on
// n, or 0 if no row is to be selected. Open is selected when a side is a
// directory, or when guess says that a regular file is an archive.
// Otherwise Diff, named View when a single side is shown, is selected if
// it is among rows, or else Edit if it is.
// No row is selected when none of these is shown, as for a pair of
// symlinks.
func defaultRow(n *scan.Node, guess archiveGuess, rows []view.ActionRow) rune {
	shown := func(key rune) bool {
		return slices.ContainsFunc(rows, func(r view.ActionRow) bool { return r.Key == key })
	}
	switch {
	case guess == archiveFound || n.L.Kind == scan.Dir || n.R.Kind == scan.Dir:
		if shown(menuOpen) {
			return menuOpen
		}
	case shown(menuDiff):
		return menuDiff
	case shown(menuView):
		return menuView
	case shown(menuEdit):
		return menuEdit
	}
	return 0
}

// canOpen reports whether a side of n opens as a comparison of its own:
// a directory, or a regular file, which is read as an archive.
func canOpen(n *scan.Node) bool {
	for _, k := range [2]scan.Kind{n.L.Kind, n.R.Kind} {
		if k == scan.Dir || k == scan.File {
			return true
		}
	}
	return false
}

// anyAction reports whether one of the actions can run on n. When single
// is set, only the left side is shown.
func anyAction(n *scan.Node, single bool) bool {
	return slices.ContainsFunc(actions, func(a action) bool { return a.why(n, single) == "" })
}

// editRow offers Edit when any side can be edited in place, or Edit
// (read-only) when the only available sides open as copies.
func (t *TreeScreen) editRow(n *scan.Node) view.ActionRow {
	var row view.ActionRow
	if t.app == nil || !t.app.HasEditor {
		return row
	}
	for i := range 2 {
		side := t.editSide(n, i)
		if side.Why != "" {
			continue
		}
		if side.copyFrom == nil {
			return view.ActionRow{Key: menuEdit, Name: "Edit", What: "Edit file in external editor"}
		}
		row = view.ActionRow{Key: menuEdit, Name: "Edit (read-only)", What: "Open a copy in external editor"}
	}
	return row
}

// mayHaveCommit reports whether the commit actions may apply to n, in git
// mode. They do unless no side of n is in a git commit, or the commits
// have been looked up and neither side has one. While the lookup runs,
// they may still apply.
func (t *TreeScreen) mayHaveCommit(n *scan.Node) bool {
	if !hasCommits(t.roots[0], t.roots[1]) {
		return false
	}
	ckey := t.changeKey(n)
	if ckey == (changeKey{}) {
		return false
	}
	res, done := t.changes.read(ckey)
	if !done {
		return true
	}
	sides, _ := commitSides(ckey, res, done)
	return sides[0].root != nil || sides[1].root != nil
}

// actionsMenu returns the Actions submenu on n, listing the actions that
// can run on n, with its first row selected.
func (e *entryActions) actionsMenu(n *scan.Node) *view.ActionPopup {
	single := e.tree.single
	var rows []view.ActionRow
	for i := range actions {
		a := &actions[i]
		if a.why(n, single) != "" {
			continue
		}
		row := view.ActionRow{Key: a.key, Name: a.name, What: a.what}
		if single {
			row.What = a.whatOne
		}
		rows = append(rows, row)
	}
	return view.NewMenuPopup(display.Plain(view.ActionsTitle), view.SubmenuFooter, rows, 0)
}

// gitMenu returns the Git submenu, listing the commit actions, with its
// first row selected. The menu shows Git only when the selected entry is
// in a git commit, and then every commit action applies.
func gitMenu() *view.ActionPopup {
	return view.NewMenuPopup(display.Plain(gitTitle), view.SubmenuFooter, commitRows(), 0)
}

// menuKey handles a key while the menu is open. Its keys work as
// actionPopupKey says, and g opens the Git submenu rather than waiting for
// a second g. Esc goes back from a submenu to the menu, or closes the
// menu. When Edit is chosen, it returns the entry to edit, which the
// caller edits once the scan's lock, which must be held, is released, and
// otherwise nil.
func (e *entryActions) menuKey(k term.Key) *editTarget {
	m := e.menu
	p := m.popup()
	row, esc := actionPopupKey(p, e.last, k)
	switch {
	case esc && m.sub != nil:
		m.sub = nil
	case esc:
		e.menu = nil
	}
	if row < 0 {
		return nil
	}
	n := e.selectedAt(m.path)
	if n == nil {
		e.menu = nil
		return nil
	}
	if !e.stillApplies(m, p.Rows[row].Key, n) {
		e.menu = nil
		*e.message = noLongerApplies
		return nil
	}
	if m.sub != nil {
		e.chooseSub(m, p.Rows[row], n)
		return nil
	}
	return e.chooseTop(m, p.Rows[row], n)
}

// What the status bar says when a popup opened on an entry closes without
// acting, as the entry was hidden or changed while it was open.
const (
	entryGone       = "the entry is no longer shown"
	noLongerApplies = "that can no longer be done with this entry"
)

// selectedAt returns the entry acted on (see entry) if its path is path,
// that of the entry a popup was opened on. A recheck may have hidden that
// entry while the popup was open, and the tree's selection then moved to
// another. In that case the status bar says so, and selectedAt returns
// nil. The scan's lock must be held.
func (e *entryActions) selectedAt(path string) *scan.Node {
	n := e.entry()
	if n == nil || n.Path() != path {
		*e.message = entryGone
		return nil
	}
	return n
}

// chosenEntry returns the entry at path that a popup choosing its sides
// was opened on, if it is still selected and can still act on each side
// marked in want, as sides reports. Otherwise the status bar says why,
// and chosenEntry returns nil. The scan's lock must be held.
func (e *entryActions) chosenEntry(path string, want [2]bool, sides func(*scan.Node) [2]bool) *scan.Node {
	n := e.selectedAt(path)
	if n == nil {
		return nil
	}
	if can := sides(n); want[0] && !can[0] || want[1] && !can[1] {
		*e.message = noLongerApplies
		return nil
	}
	return n
}

// stillApplies reports whether the row with the given key of the popup
// shown in m still applies to n, the entry m was opened on, which may have
// changed since. A submenu's row applies if the menu's row that opened
// the submenu does too. The scan's lock must be held.
func (e *entryActions) stillApplies(m *entryMenu, key rune, n *scan.Node) bool {
	has := func(rows []view.ActionRow, key rune) bool {
		return slices.ContainsFunc(rows, func(r view.ActionRow) bool { return r.Key == key })
	}
	top := e.menuRows(n, m.guesses.still(m.kinds, n).entry())
	switch {
	case m.sub == nil:
		return has(top, key)
	case !has(top, m.subKey):
		return false
	case m.subKey == menuGit:
		return has(gitMenu().Rows, key)
	default:
		return has(e.actionsMenu(n).Rows, key)
	}
}

// chooseTop runs the menu's row r on n, or opens its submenu, and returns
// n as the entry to edit when r is Edit (see menuKey).
func (e *entryActions) chooseTop(m *entryMenu, r view.ActionRow, n *scan.Node) *editTarget {
	switch r.Key {
	case menuActions, menuGit:
		if r.Key == menuGit {
			m.sub = gitMenu()
		} else {
			m.sub = e.actionsMenu(n)
		}
		m.subKey = r.Key
		return nil
	}
	e.menu = nil
	switch r.Key {
	case menuDiff, menuView:
		e.tree.openFile(n)
	case menuEdit:
		return e.editTargetOf(n)
	case menuOpen:
		e.startOpen(n, m.guesses.still(m.kinds, n))
	case menuExtract:
		e.startExtract(n)
	}
	return nil
}

// chooseSub runs the row r of the submenu open in m on n. Going back from
// a commit action opens the menu again, at the Git submenu.
func (e *entryActions) chooseSub(m *entryMenu, r view.ActionRow, n *scan.Node) {
	e.menu = nil
	if m.subKey == menuGit {
		for _, a := range commitActions {
			if a.key == r.Key {
				e.startCommit(a, n, func() { e.menu = m })
			}
		}
		return
	}
	for i := range actions {
		if actions[i].key == r.Key {
			e.runAction(&actions[i], n)
		}
	}
}
