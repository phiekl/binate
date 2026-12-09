// SPDX-FileCopyrightText: 2026 Philip Eklöf
//
// SPDX-License-Identifier: MIT

package app

import (
	"time"

	"pxy.se/go/binate/internal/colors"
	"pxy.se/go/binate/internal/scan"
	"pxy.se/go/binate/internal/term"
	"pxy.se/go/binate/internal/view"
)

// entryActions is what acts on an entry of a tree. That is the popups
// choosing the sides to open, extract or edit, the extraction, the popup
// choosing whose commit to show, and the Actions popup and the action run
// from it. A screen hosts it. The host draws its popups with Draw, passes
// it keys with Key, and calls Tick from its own Tick.
type entryActions struct {
	// tree is the tree whose entries are acted on. Its roots, scan and
	// readers are used, and the entry acted on is its selection.
	tree *TreeScreen
	// host is the screen that shows the popups, which going back from a
	// screen opened from them returns to. message is the host's status bar
	// message.
	host    Screen
	message *string
	// last is the screen last drawn on, for scrolling the popups.
	last *term.Screen

	// actions is the Actions popup on the entry.
	actions *view.ActionPopup
	// action is the action run on the entry, if any.
	action *actionRun
	// edit is the popup choosing the side to edit.
	edit *editor
	// commit is the popup choosing whose commit a commit action shows.
	commit *commitPicker
	// opener is the popup choosing which sides to open.
	opener *view.SidePopup
	// extractor is the popup choosing which sides to extract, and
	// extracting the Extract box, asking where to and extracting.
	extractor  *view.SidePopup
	extracting *extraction
}

// back shows the host again, as when going back from a screen opened from
// the popups.
func (e *entryActions) back() {
	e.tree.app.Main = e.host
}

// entry returns the entry acted on, the tree's selection, or nil if
// nothing is selected. The scan's lock must be held.
func (e *entryActions) entry() *scan.Node {
	return e.tree.model.SelectedNode()
}

// Draw draws the popup open, if any, and the Actions popup over it, in
// st.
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
	if e.actions != nil {
		e.actions.Draw(s, st)
	}
}

// Key handles the key k while a popup is open, and reports whether it
// did. The scan's lock must not be held, as Key takes it where needed.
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
	case e.actions != nil:
		t.scan.Lock()
		defer t.scan.Unlock()
		e.actionKey(k)
	default:
		return false
	}
	return true
}

// Tick follows the extraction running, if any. It returns how long the
// loop may wait before calling it again, or -1 if it needn't be called
// before a wake.
func (e *entryActions) Tick() time.Duration {
	extracting := e.extractTick()
	if extracting || e.actionRunning() {
		return actionRefresh
	}
	return -1
}

// startCommit runs the commit action a, chosen in the Actions popup, on
// the entry n. Going back from the action calls reopen, which opens the
// popup again. The scan's lock must be held.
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

// startEdit edits the entry acted on. The scan's lock must not be held,
// as the entry is compared again afterwards.
func (e *entryActions) startEdit() {
	t := e.tree
	t.scan.Lock()
	n := e.entry()
	var sides [2]EditSide
	var path string
	if n != nil {
		path = n.Path()
		for i := range 2 {
			sides[i] = EditSide{
				Path: t.roots[i].Path(path), Rel: subPath(t.within[i], path),
				Why: whyNotEditable(t.roots[i], n.Side(i == 1).Kind),
			}
		}
	}
	t.scan.Unlock()
	if n == nil {
		return
	}
	ed, why := t.app.Edit(sides, t.home, t.single, func(side int) { t.entryEdited(side, path) })
	e.edit = ed
	if why != nil {
		t.app.ShowError(unableToEdit, why...)
	}
}
