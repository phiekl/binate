// SPDX-FileCopyrightText: 2026 Philip Eklöf
//
// SPDX-License-Identifier: MIT

package app

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"golang.org/x/sys/unix"

	"pxy.se/go/binate/internal/colors"
	"pxy.se/go/binate/internal/diff"
	"pxy.se/go/binate/internal/files"
	"pxy.se/go/binate/internal/scan"
	"pxy.se/go/binate/internal/source"
	"pxy.se/go/binate/internal/term"
	"pxy.se/go/binate/internal/view"
)

// Source is a side of the diff view.
type Source struct {
	// Root and Rel are where the side is: the entry at Rel in Root, read
	// unless the side is missing. Its path is shown.
	Root source.Root
	Rel  string
	// Missing is set for the absent side of a one-sided file: empty.
	Missing bool
}

// Path returns the side's path, as shown.
func (src Source) Path() string {
	return src.Root.Path(src.Rel)
}

// Load reads and splits the side. A file is read by path every time, so
// what an editor saved is read, even if it replaced the file.
func (src Source) Load() (diff.Text, error) {
	switch {
	case src.Missing:
		return diff.Text{}, nil
	}
	// As in the tree, a symlink put in the file's place isn't followed.
	f, err := src.Root.Open(src.Rel, false)
	if err != nil {
		return diff.Text{}, err
	}
	defer func() { _ = f.Close() }()
	data, err := diff.Read(f)
	if err != nil {
		return diff.Text{}, err
	}
	return diff.Split(data), nil
}

// DiffScreen is the diff view.
type DiffScreen struct {
	app         *App
	styles      colors.Styles
	view        *view.DiffView
	left, right Source
	// abs is each side's path as the panels show it (see panelPath).
	abs  [2]string
	help *view.Help
	last *term.Screen
	// back returns to the screen the diff view was opened from.
	back func()
	// pendingG is set after g, which goes to the start if repeated.
	pendingG bool
	// entry acts on the entry of the tree whose files are shown, if the
	// diff view was opened from a tree: the menu that Enter opens on it,
	// and what the menu starts.
	entry *entryActions
	// stats reads the files' metadata, again once statGen is raised, as
	// each time they are loaded.
	stats   statReader
	statGen int
	// changes reads the commits that last changed the files, of sides
	// with a history.
	changes changeReader
	// single shows the left file on its own.
	single bool
}

// DiffConfig configures the diff view.
type DiffConfig struct {
	Styles      colors.Styles
	Home        string
	Context     int
	Left, Right Source
	// Back returns to the screen the diff view was opened from.
	Back func()
	// Compare is the attributes whose differences the panels mark, the
	// tree's; 0 means the default.
	Compare scan.Attrs
	// Single shows Left on its own, with Right missing, and turns off the
	// keys for comparing.
	Single bool
}

// NewDiffScreen returns the diff view on two sides, not yet loaded. As in
// the tree, owners and times are not compared opposite a side of git.
func NewDiffScreen(a *App, cfg DiffConfig) *DiffScreen {
	if cfg.Compare == 0 {
		cfg.Compare = scan.DefaultAttrs
	}
	cfg.Compare = recorded(cfg.Compare, unrecordedAttrs(cfg.Left.Root, cfg.Right.Root))
	return &DiffScreen{
		abs:    [2]string{panelPath(cfg.Left.Root, cfg.Left.Rel), panelPath(cfg.Right.Root, cfg.Right.Rel)},
		app:    a,
		styles: cfg.Styles,
		view: &view.DiffView{
			Styles: cfg.Styles, Home: cfg.Home, Context: cfg.Context,
			Left: cfg.Left.Path(), Right: cfg.Right.Path(), Compare: cfg.Compare,
			Single: cfg.Single,
		},
		left:    cfg.Left,
		right:   cfg.Right,
		back:    cfg.Back,
		stats:   statReader{app: a},
		changes: changeReader{app: a},
		single:  cfg.Single,
	}
}

// Load reads both sides and compares them. A side missing before is read
// if it is there now, as when an editor created it. If whether it is can't
// be told, the error is returned, and the side stays missing for the next
// time.
func (d *DiffScreen) Load() error {
	d.statGen++
	for i, src := range []*Source{&d.left, &d.right} {
		if !src.Missing {
			continue
		}
		// A symlink whose target can't be read is there all the same.
		e, err := src.Root.Entry(src.Rel, false)
		switch {
		case e.Mode != 0:
			src.Missing = false
		case !errors.Is(err, unix.ENOENT) && !errors.Is(err, unix.ENOTDIR):
			return &sideError{right: i == 1, err: files.UnwrapPath(err)}
		}
	}
	l, leftErr := d.left.Load()
	r, rightErr := d.right.Load()
	if err := loadError(leftErr, rightErr); err != nil {
		var one *sideError
		if d.single && errors.As(err, &one) {
			one.single = true
		}
		return err
	}
	d.view.SetTexts(l, r)
	return nil
}

// loadError returns why the sides, whose errors loading them are left
// and right, can't be compared, or nil if both loaded.
func loadError(left, right error) error {
	switch {
	case left != nil && right != nil:
		return &bothSidesError{
			left:  &sideError{err: files.UnwrapPath(left)},
			right: &sideError{right: true, err: files.UnwrapPath(right)},
		}
	case left != nil:
		return &sideError{err: files.UnwrapPath(left)}
	case right != nil:
		return &sideError{right: true, err: files.UnwrapPath(right)}
	}
	return nil
}

// ShowError replaces the file contents with err. A session started on two
// files uses this to report a load failure on its only screen: in the box
// of each side that failed, and in the other's that it did.
func (d *DiffScreen) ShowError(err error) {
	if texts, ok := sideTexts(err); ok {
		// As "reading the input…", which would be shown instead.
		d.view.Message = ""
		d.view.SideErrors = texts
		return
	}
	d.view.Message = "Unable to compare files. " + errorText(err)
}

// sideTexts returns why each side that err says failed can't be shown,
// for its box, and whether err says that of any side.
func sideTexts(err error) ([2]string, bool) {
	var texts [2]string
	var both *bothSidesError
	var one *sideError
	switch {
	case errors.As(err, &both):
		texts = [2]string{both.left.text(), both.right.text()}
	case errors.As(err, &one) && one.right:
		texts[1] = one.text()
	case errors.As(err, &one):
		texts[0] = one.text()
	default:
		return texts, false
	}
	return texts, true
}

// sideError is the reason a side couldn't be read. When single is set,
// it is the left side, shown on its own, and the message doesn't mention
// sides.
type sideError struct {
	right, single bool
	err           error
}

func (e *sideError) side() string {
	if e.right {
		return "right"
	}
	return "left"
}

func (e *sideError) Error() string { return e.side() + ": " + e.err.Error() }

func (e *sideError) Unwrap() error { return e.err }

// Sentence describes the error as a sentence, for the error popup.
func (e *sideError) Sentence() string {
	switch {
	case e.single && errors.Is(e.err, diff.ErrBinary):
		return "Only UTF-8 encoded text files can be opened."
	case e.single && errors.Is(e.err, diff.ErrTooLarge):
		return fmt.Sprintf("Only files up to %d MiB can be opened.", diff.MaxSize>>20)
	case e.single && errors.Is(e.err, files.ErrNotRegular):
		return fmt.Sprintf("The file is %v.", e.err)
	case e.single:
		return fmt.Sprintf("Failed reading the file (%v).", e.err)
	case errors.Is(e.err, diff.ErrBinary):
		return fmt.Sprintf("Only UTF-8 encoded text files can be opened (the %s side is not).", e.side())
	case errors.Is(e.err, diff.ErrTooLarge):
		return fmt.Sprintf("Only files up to %d MiB can be opened (the %s side is larger).", diff.MaxSize>>20, e.side())
	case errors.Is(e.err, files.ErrNotRegular):
		return fmt.Sprintf("The %s side is %v.", e.side(), e.err)
	}
	return fmt.Sprintf("Failed reading the %s side (%v).", e.side(), e.err)
}

// text describes the error as a sentence, for the side's box.
func (e *sideError) text() string {
	switch {
	case errors.Is(e.err, diff.ErrBinary):
		return "Unable to show data that is not UTF-8 encoded."
	case errors.Is(e.err, diff.ErrTooLarge):
		return fmt.Sprintf("Unable to show files larger than %d MiB.", diff.MaxSize>>20)
	case errors.Is(e.err, files.ErrNotRegular):
		return fmt.Sprintf("Unable to show this file, as it is %v.", e.err)
	}
	return fmt.Sprintf("Failed reading this file (%v).", e.err)
}

// bothSidesError reports why neither side could be read.
type bothSidesError struct {
	left, right *sideError
}

func (e *bothSidesError) Error() string { return e.left.Error() + "; " + e.right.Error() }

func (e *bothSidesError) Unwrap() []error { return []error{e.left, e.right} }

// Sentence describes the errors as sentences, one for both sides where
// they failed alike.
func (e *bothSidesError) Sentence() string {
	return strings.Join(e.Sentences(), " ")
}

// Sentences describes the errors for the error popup: one sentence for
// both sides where they failed alike, or one for each.
func (e *bothSidesError) Sentences() []string {
	switch {
	case errors.Is(e.left, diff.ErrBinary) && errors.Is(e.right, diff.ErrBinary):
		return []string{"Only UTF-8 encoded text files can be opened (neither side is)."}
	case errors.Is(e.left, diff.ErrTooLarge) && errors.Is(e.right, diff.ErrTooLarge):
		return []string{fmt.Sprintf("Only files up to %d MiB can be opened (both sides are larger).", diff.MaxSize>>20)}
	}
	return []string{e.left.Sentence(), e.right.Sentence()}
}

// hostEntry has the diff view act on the entry at path of the tree t,
// whose files it shows, for Enter to open the entry's menu.
func (d *DiffScreen) hostEntry(t *TreeScreen, path string) {
	d.entry = &entryActions{tree: t, host: d, message: &d.view.Notice, at: path, edited: d.reload}
}

// hosted returns what acts on the entry shown, or nil if the diff view
// wasn't opened from a tree.
func (d *DiffScreen) hosted() *entryActions {
	return d.entry
}

// reload reads both sides again after an edit. Whether or not the editor
// changed anything, the diff view shows what is on disk now.
func (d *DiffScreen) reload() {
	if err := d.Load(); err != nil {
		d.ShowError(err)
	}
	d.view.Notice = ""
}

// Tick follows what the entry's menu started, as an extraction or a
// checksum, and starts the tree's rechecks queued by an edit. The sides
// themselves are read at once.
func (d *DiffScreen) Tick() time.Duration {
	if d.entry == nil {
		return -1
	}
	d.entry.tree.recheckTick()
	return d.entry.Tick()
}

// Draw draws the diff view, with an action's result in place of the
// panels, and Help, the entry's menu or a popup it opened over it.
func (d *DiffScreen) Draw(s *term.Screen) {
	d.last = s
	d.view.Stats = d.panelStats()
	d.view.Action = nil
	if e := d.entry; e != nil {
		e.tree.scan.Lock()
		d.view.Action = e.actionResult(e.entry())
		e.tree.scan.Unlock()
	}
	d.view.Draw(s)
	if d.help != nil {
		d.help.Draw(s, d.styles)
	}
	if d.entry != nil {
		d.entry.Draw(s, d.styles)
	}
}

// panelStats returns what the panels show of the two sides.
func (d *DiffScreen) panelStats() [2]view.StatSide {
	srcs := [2]*Source{&d.left, &d.right}
	key := statKey{gen: d.statGen}
	for i, src := range srcs {
		if !src.Missing {
			key.sides[i] = sideKey{src.Root, src.Rel}
		}
	}
	got, done := d.stats.read(key)
	ckey := d.changeKey()
	var changes [2]changeResult
	changesDone := true
	if ckey != (changeKey{}) {
		changes, changesDone = d.changes.read(ckey)
	}
	var sides [2]view.StatSide
	for i, src := range srcs {
		switch {
		case src.Missing:
			sides[i] = view.StatSide{Missing: true, Entries: -1}
		default:
			sides[i] = statSide(got[i], done, d.app.Names)
		}
		sides[i].Path = d.abs[i]
		sides[i].InRevision = inRevision(src.Root)
		sides[i].InArchive = isArchive(src.Root)
		sides[i].BesideGit = !sides[i].InRevision && srcs[1-i].Root != nil && besideGit(src.Root, srcs[1-i].Root)
		sides[i].Unrecorded = rootUnrecorded(src.Root)
		if !src.Missing {
			sides[i].RepoPath = repoPath(src.Root, src.Rel)
		}
		sides[i].Change = changeSide(ckey.sides[i], changes[i], changesDone)
	}
	return sides
}

// changeKey returns the request for the commits that last changed the
// sides.
func (d *DiffScreen) changeKey() changeKey {
	var ckey changeKey
	for i, src := range [2]*Source{&d.left, &d.right} {
		if !src.Missing {
			ckey.sides[i] = historyKey(src.Root, src.Rel)
		}
	}
	return ckey
}

// Key handles a key.
func (d *DiffScreen) Key(k term.Key) bool {
	v := d.view
	v.Notice = ""
	if d.entry != nil && d.entry.Key(k) {
		// The menu or a popup it opened took the key. Neither is open
		// while Help is.
		return true
	}
	if d.help != nil {
		return helpKey(&d.help, d.last, k)
	}
	// g waits for a second g.
	g := d.pendingG
	d.pendingG = false
	switch {
	case k == term.Rune('j') || k == term.Key{Code: term.KeyDown}:
		v.Scroll(1)
	case k == term.Rune('k') || k == term.Key{Code: term.KeyUp}:
		v.Scroll(-1)
	case k == term.Key{Code: term.KeyPgDn} || k == term.Ctrl('f'):
		v.Scroll(v.Page())
	case k == term.Key{Code: term.KeyPgUp} || k == term.Ctrl('b'):
		v.Scroll(-v.Page())
	case k == term.Key{Code: term.KeyHome} || k == term.Rune('g') && g:
		v.ScrollTo(true)
	case k == term.Key{Code: term.KeyEnd} || k == term.Rune('G'):
		v.ScrollTo(false)
	case k == term.Rune('g'):
		d.pendingG = true
	case k == term.Key{Code: term.KeyRight}:
		if v.Wrap {
			v.Notice = "no sideways scrolling with wrap on"
		}
		v.ScrollSideways(8)
	case k == term.Key{Code: term.KeyLeft}:
		v.ScrollSideways(-8)
	case k == term.Rune('w'):
		v.Wrap = !v.Wrap
		v.HScroll = 0
	case d.single && (k == term.Rune('f') || k == term.Rune('n') || k == term.Rune('N') ||
		k == term.Key{Code: term.KeyDown, Shift: true} || k == term.Key{Code: term.KeyUp, Shift: true}):
		// These keys do nothing here. The whole file is always shown, and
		// none of it counts as a change.
		return false
	case k == term.Rune('f'):
		v.Full = !v.Full
	case k == term.Rune('n') || k == term.Key{Code: term.KeyDown, Shift: true}:
		if !v.Jump(true) {
			v.Notice = "no more changes below"
		}
	case k == term.Rune('N') || k == term.Key{Code: term.KeyUp, Shift: true}:
		if !v.Jump(false) {
			v.Notice = "no more changes above"
		}
	case k == term.Rune('?'):
		d.help = view.NewHelp(view.DiffHelp(d.single))
	case k.Code == term.KeyEnter && d.entry != nil:
		d.entry.tree.scan.Lock()
		d.entry.startMenu()
		d.entry.tree.scan.Unlock()
	case k.Code == term.KeyEsc && d.entry != nil && d.entry.action != nil:
		// Esc closes an action's result before going back.
		d.entry.stopAction()
	case k.Code == term.KeyEsc:
		d.back()
	default:
		return false
	}
	return true
}

// helpKey handles a key while Help is open: the keys that move through a
// list move its selection, and any other key closes it, by setting *help
// to nil, without acting on the screen behind it.
func helpKey(help **view.Help, s *term.Screen, k term.Key) bool {
	if !listKey(*help, s, k) {
		// Any other key closes Help, and goes no further.
		*help = nil
	}
	return true
}

// listKey moves the selection of h, Help or a popup like it, if k is one
// of the keys that move through a list, and reports whether it was.
func listKey(h *view.Help, s *term.Screen, k term.Key) bool {
	g := h.PendingG
	h.PendingG = false
	page := 1
	if s != nil {
		page = max(s.H-4, 1)
	}
	switch {
	case k == term.Rune('j') || k == term.Key{Code: term.KeyDown}:
		h.Move(s, 1)
	case k == term.Rune('k') || k == term.Key{Code: term.KeyUp}:
		h.Move(s, -1)
	case k == term.Key{Code: term.KeyPgDn} || k == term.Ctrl('f'):
		h.Move(s, page)
	case k == term.Key{Code: term.KeyPgUp} || k == term.Ctrl('b'):
		h.Move(s, -page)
	case k == term.Key{Code: term.KeyHome} || k == term.Rune('g') && g:
		h.MoveTo(s, true)
	case k == term.Key{Code: term.KeyEnd} || k == term.Rune('G'):
		h.MoveTo(s, false)
	case k == term.Rune('g'):
		h.PendingG = true
	default:
		return false
	}
	return true
}
