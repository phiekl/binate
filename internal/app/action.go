// SPDX-FileCopyrightText: 2026 Philip Eklöf
//
// SPDX-License-Identifier: MIT

package app

import (
	"cmp"
	"context"
	"fmt"
	"sync"
	"time"

	"pxy.se/go/binate/internal/scan"
	"pxy.se/go/binate/internal/source"
	"pxy.se/go/binate/internal/term"
	"pxy.se/go/binate/internal/view"
)

// action is something done to the selected entry, chosen in the Actions
// popup, whose result on each side is shown in place of the preview.
//
// To add one, define it in a file of its own, as sha256.go does, and add
// it to actions. This file runs actions and shows their results; an action
// only says what it accepts and computes one side's result.
type action struct {
	// key runs the action from the popup; name names it there and over
	// its result, and what says what it does.
	key  rune
	name string
	what string
	// whatOne says what the action does when a single side is shown on
	// its own.
	whatOne string
	// accepts reports whether the action runs on a side of kind k, and
	// needs names what it accepts, to say why it can't run.
	accepts func(k scan.Kind) bool
	needs   string
	// run returns the action's result on a side's entry at rel in root,
	// reporting to side as it goes. It stops early once ctx is done.
	run func(ctx context.Context, root source.Root, rel string, side *sideRun) view.ActionSide
	// cache keeps each side's result while the file is unchanged, for
	// an action whose result depends on the file alone and that reports
	// the file it reads to sideRun.Read (see actioncache.go).
	cache bool
}

// sideRun is what an action's run on a side reports to as it goes.
type sideRun struct {
	// progress is told how much is done, as a fraction.
	progress func(float64)
	// read, if set, is told of the file the result is computed from.
	read func(source.File)
}

// Progress reports that the fraction f of the work is done.
func (s *sideRun) Progress(f float64) {
	if s.progress != nil {
		s.progress(f)
	}
}

// Read reports the file the result is computed from, once opened and
// again once read through, so that a cache can tell it is the file it
// checked, and unchanged while read. A result whose file isn't reported
// both times is not cached.
func (s *sideRun) Read(f source.File) {
	if s.read != nil {
		s.read(f)
	}
}

// actions are the actions, in the popup's order.
var actions = []action{
	sha256Action,
	sha384Action,
	sha512Action,
}

// why returns the reason a can't run on n, or "" if it can. The action
// can run when either side is of a kind it accepts. When single is set,
// only the left side is shown, and the reason doesn't mention sides.
func (a *action) why(n *scan.Node, single bool) string {
	switch {
	case n == nil:
		return "nothing is selected"
	case a.accepts(n.L.Kind) || a.accepts(n.R.Kind):
		return ""
	case single:
		return a.name + " needs " + a.needs
	}
	return a.name + " needs " + a.needs + " on a side"
}

// actionRun is an action running, or done, on the selected entry. It is
// dropped once the selection moves or the entry may have changed.
type actionRun struct {
	act    *action
	path   string
	gen    int
	cancel context.CancelFunc

	mu      sync.Mutex
	sides   [2]view.ActionSide
	running int
}

// actionRefresh is how often the screen shows an action's progress.
const actionRefresh = 100 * time.Millisecond

// runAction starts a on the selected entry n, waking the app as each side is done. The scan's lock must be held.
func (e *entryActions) runAction(a *action, n *scan.Node) {
	t := e.tree
	e.stopAction()
	ctx, cancel := context.WithCancel(context.Background())
	run := &actionRun{act: a, path: n.Path(), gen: t.statGen, cancel: cancel}
	// Both sides are set up before either starts, as a side done at once
	// would otherwise change run while the other is set up.
	var sides [2]sideKey
	for i := range 2 {
		kind := n.Side(i == 1).Kind
		switch {
		case kind == scan.Missing:
			run.sides[i].Note = "missing"
		case !a.accepts(kind):
			run.sides[i].Note = "not " + a.needs
		default:
			run.sides[i].Note = "reading…"
			run.running++
			sides[i] = t.sideKey(n, i == 1)
		}
	}
	for i, sk := range sides {
		if sk.root == nil {
			continue
		}
		go func() {
			res := t.results.run(ctx, a, sk.root, sk.rel, func(f float64) {
				run.mu.Lock()
				run.sides[i].Note = fmt.Sprintf("reading… %d%%", int(f*100))
				run.mu.Unlock()
			})
			run.mu.Lock()
			// A cancelled run is dropped, and its result not shown.
			if ctx.Err() == nil {
				run.sides[i] = res
			}
			run.running--
			run.mu.Unlock()
			if t.app != nil {
				t.app.Wake()
			}
		}()
	}
	e.action = run
}

// stopAction drops the action's result, stopping it if it runs.
func (e *entryActions) stopAction() {
	if e.action != nil {
		e.action.cancel()
		e.action = nil
	}
}

// actionResult returns what the action shows, or nil if none runs on
// the selected entry n, dropping one for an entry no longer selected or
// that may have changed since. The scan's lock must be held.
func (e *entryActions) actionResult(n *scan.Node) *view.ActionResult {
	run := e.action
	if run == nil {
		return nil
	}
	if n == nil || n.Path() != run.path || e.tree.statGen != run.gen {
		e.stopAction()
		return nil
	}
	run.mu.Lock()
	defer run.mu.Unlock()
	return &view.ActionResult{Title: run.act.name, Sides: run.sides}
}

// actionRunning reports whether an action is still running.
func (e *entryActions) actionRunning() bool {
	if e.action == nil {
		return false
	}
	e.action.mu.Lock()
	defer e.action.mu.Unlock()
	return e.action.running > 0
}

// openActions opens the Actions popup for the selected entry. The scan's
// lock must be held.
func (e *entryActions) openActions() {
	t := e.tree
	n := e.entry()
	rows := make([]view.ActionRow, len(actions))
	for i := range actions {
		a := &actions[i]
		rows[i] = view.ActionRow{Key: a.key, Name: a.name, What: a.what, Why: a.why(n, t.single)}
		if t.single {
			rows[i].What = a.whatOne
		}
	}
	// Extracting follows, and in git mode, the commit actions.
	row := extractRow
	row.Why = t.whyNotExtract(n)
	rows = append(rows, row)
	if hasCommits(t.roots[0], t.roots[1]) {
		var ckey changeKey
		if n != nil {
			ckey = t.changeKey(n)
		}
		rows = append(rows, commitRows(ckey, t.single)...)
	}
	e.actions = view.NewActionPopup(rows)
}

// actionKey handles a key in the Actions popup, as actionPopupKey says.
// It closes the popup on Esc or once a row is chosen, and runs the chosen
// row. The scan's lock must be held.
func (e *entryActions) actionKey(k term.Key) {
	p := e.actions
	row, esc := actionPopupKey(p, e.last, k)
	if esc || row >= 0 {
		e.actions = nil
	}
	if row < 0 {
		return
	}
	n := e.entry()
	if row == len(actions) {
		e.startExtract(n)
		return
	}
	if i := row - len(actions) - 1; i >= 0 {
		if why := p.Rows[row].Why; why != "" || n == nil {
			*e.message = cmp.Or(why, "nothing is selected")
			return
		}
		e.startCommit(commitActions[i], n, func() { e.actions = p })
		return
	}
	a := &actions[row]
	if why := a.why(n, e.tree.single); why != "" {
		*e.message = why
		return
	}
	e.runAction(a, n)
}

// actionPopupKey handles the key k in p, a popup listing actions to
// choose from, on s. It returns the index in p.Rows of the row chosen, or
// -1 if none is, and reports whether k is Esc, for the caller to close the
// popup or go back. A row's key chooses the row at once, the keys that
// move through Help move the selection, and Enter chooses the selected
// row.
func actionPopupKey(p *view.ActionPopup, s *term.Screen, k term.Key) (row int, esc bool) {
	switch {
	// A row's key comes first, for g to choose its row at once rather than
	// wait for a second g.
	case k.Code == term.KeyRune && !k.Alt && p.SelectKey(k.Rune):
		return p.Row(), false
	case listKey(p.Help, s, k):
	case k.Code == term.KeyEnter:
		return p.Row(), false
	case k.Code == term.KeyEsc:
		return -1, true
	}
	return -1, false
}
