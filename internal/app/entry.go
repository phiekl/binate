// SPDX-FileCopyrightText: 2026 Philip Eklöf
//
// SPDX-License-Identifier: MIT

package app

import (
	"time"

	"pxy.se/go/binate/internal/colors"
	"pxy.se/go/binate/internal/scan"
	"pxy.se/go/binate/internal/source"
	"pxy.se/go/binate/internal/term"
	"pxy.se/go/binate/internal/view"
)

// entryActions is what acts on an entry of a tree. That is the menu that
// Enter opens on the entry, and what its rows start, which are the popups
// choosing the sides to open, extract or edit, the extraction, the popup
// choosing whose commit to show, and the action run from the Actions
// submenu. A screen hosts it. The host draws its popups with Draw, passes
// it keys with Key, and calls Tick from its own Tick.
type entryActions struct {
	// tree is the tree whose entries are acted on. Its roots, scan and
	// readers are used.
	tree *TreeScreen
	// host is the screen that shows the popups, which going back from a
	// screen opened from them returns to. message is the host's status bar
	// message.
	host    Screen
	message *string
	// at, if set, is the path of the entry acted on, which the host shows,
	// as the diff view shows its files. The menu then leaves out Diff, as
	// the entry is shown already. Otherwise the entry acted on is the
	// tree's selection.
	at string
	// edited, if set, is called after an edit, once the tree has been told
	// of it, for the host to show the entry anew.
	edited func()
	// last is the screen last drawn on, for scrolling the popups.
	last *term.Screen

	// menu is the menu that Enter opens on the entry. Before it opens,
	// detecting reads the entry's files to find out whether one is an
	// archive.
	menu      *entryMenu
	detecting *detection
	// action is the action run on the entry, if any.
	action *actionRun
	// edit is the popup choosing the side to edit.
	edit *editor
	// beforeEdit, if set, runs after Edit is chosen in the menu and the
	// scan's lock is released, before the editor starts. Tests use it to
	// change the tree in between.
	beforeEdit func()
	// commit is the popup choosing whose commit a commit action shows.
	commit *commitPicker
	// opener is the popup choosing which sides to open, of the entry at
	// openerPath.
	opener     *view.SidePopup
	openerPath string
	// extractor is the popup choosing which sides to extract, of the entry
	// at extractorPath, and extracting the Extract box, asking where to
	// and extracting.
	extractor     *view.SidePopup
	extractorPath string
	extracting    *extraction
}

// entryHost is a screen that hosts what acts on an entry, which hosted
// returns, or nil if it hosts none.
type entryHost interface {
	hosted() *entryActions
}

// back shows the host again, as when going back from a screen opened from
// the menu.
func (e *entryActions) back() {
	e.tree.app.Main = e.host
}

// entry returns the entry acted on, the one at e.at or else the tree's
// selection, or nil if there is none. The scan's lock must be held.
func (e *entryActions) entry() *scan.Node {
	if e.at != "" {
		return e.tree.model.Root.Find(e.at)
	}
	return e.tree.model.SelectedNode()
}

// Draw draws the popup open, if any, and the menu over it, in st.
func (e *entryActions) Draw(s *term.Screen, st colors.Styles) {
	e.last = s
	if e.edit != nil {
		e.edit.Draw(s, st)
	}
	if e.commit != nil {
		e.commit.Draw(s, st)
	}
	if e.opener != nil {
		e.opener.Draw(s, st)
	}
	if e.extractor != nil {
		e.extractor.Draw(s, st)
	}
	if e.extracting != nil {
		e.extracting.box.Draw(s, st)
	}
	if e.menu != nil {
		e.menu.popup().Draw(s, st)
	}
}

// Key handles the key k while a popup is open, or while the menu waits to
// open, and reports whether it did. The scan's lock must not be held, as
// Key takes it where needed.
func (e *entryActions) Key(k term.Key) bool {
	t := e.tree
	switch {
	case e.edit != nil:
		if !e.edit.Key(k) {
			e.edit = nil
		}
	case e.commit != nil:
		if !e.commit.Key(e.last, k) {
			e.commit = nil
		}
	case e.opener != nil:
		t.scan.Lock()
		defer t.scan.Unlock()
		if !e.openerKey(k) {
			e.opener = nil
		}
	case e.extractor != nil:
		t.scan.Lock()
		defer t.scan.Unlock()
		if !e.extractorKey(k) {
			e.extractor = nil
		}
	case e.extracting != nil:
		e.extractKey(k)
	case e.detecting != nil:
		// Esc gives up opening the menu. Other keys are queued, and the
		// menu handles them once it opens, as Enter and a row's key typed
		// quickly would expect.
		if k.Code == term.KeyEsc {
			e.stopDetecting()
		} else {
			e.detecting.queue = append(e.detecting.queue, k)
		}
	case e.menu != nil:
		t.scan.Lock()
		edit := e.menuKey(k)
		t.scan.Unlock()
		if edit != nil {
			if e.beforeEdit != nil {
				e.beforeEdit()
			}
			e.startEdit(edit)
		}
	default:
		return false
	}
	return true
}

// Tick follows the extraction running and the files read to open the
// menu, if any. It returns how long the loop may wait before calling it
// again, or -1 if it needn't be called before a wake.
func (e *entryActions) Tick() time.Duration {
	extracting := e.extractTick()
	wait := e.detectTick()
	if extracting || e.actionRunning() {
		return actionRefresh
	}
	return wait
}

// startCommit runs the commit action a, chosen in the menu, on the entry
// n. Going back from the action calls reopen, which opens the menu again.
// The scan's lock must be held.
func (e *entryActions) startCommit(a commitAction, n *scan.Node, reopen func()) {
	t := e.tree
	cv := commitView{
		app: t.app, styles: t.styles, home: t.home,
		opts: t.opts, context: t.context,
		back:   e.back,
		repick: func(p *commitPicker) { e.commit = p },
		reopen: reopen,
	}
	e.commit, *e.message = cv.start(a, t.changeKey(n), &t.changes)
}

// editTarget is an entry to edit: its path and its sides, as the editor
// is offered them.
type editTarget struct {
	path  string
	sides [2]EditSide
}

// editTargetOf returns the entry n as an entry to edit. The scan's lock
// must be held.
func (e *entryActions) editTargetOf(n *scan.Node) *editTarget {
	t := e.tree
	target := &editTarget{path: n.Path()}
	for i := range 2 {
		target.sides[i] = t.editSide(n, i)
	}
	return target
}

// editSide offers a regular file in place when the parent has an edit
// target for its root. Other regular files are offered as read-only copies.
func (t *TreeScreen) editSide(n *scan.Node, i int) EditSide {
	root, rel := t.roots[i], n.Path()
	side := EditSide{Path: root.Path(rel), Rel: rel, Why: whyNotEditable(n.Side(i == 1).Kind)}
	if side.Why != "" {
		return side
	}
	switch disk, ok := root.(source.DiskRoot); {
	case ok && disk.Editable():
		side.Rel = subPath(t.within[i], rel)
	case t.app.EditCopy == nil:
		side.Why = noEditCopy
	default:
		side.copyFrom = root
	}
	return side
}

// startEdit edits the entry target, taken while the scan's lock was held,
// as the selection may change once it is released. The lock must not be
// held now, as the entry is compared again afterwards.
func (e *entryActions) startEdit(target *editTarget) {
	t := e.tree
	path := target.path
	ed, why := t.app.Edit(target.sides, t.home, t.single, func(side int) {
		t.entryEdited(side, path)
		if e.edited != nil {
			e.edited()
		}
	})
	e.edit = ed
	if why != nil {
		t.app.ShowError(unableToEdit, why...)
	}
}
