// SPDX-FileCopyrightText: 2026 Philip Eklöf
//
// SPDX-License-Identifier: MIT

package view

import (
	"errors"
	"fmt"
	"math"
	"strings"
	"time"
	"unicode/utf8"

	"pxy.se/go/binate/internal/colors"
	"pxy.se/go/binate/internal/display"
	"pxy.se/go/binate/internal/scan"
	"pxy.se/go/binate/internal/term"
	"pxy.se/go/binate/internal/tree"
)

// FilterBar is the filter, or with Search the search, being edited.
type FilterBar struct {
	Query     []rune
	Cursor    int
	DiffsOnly bool
	Search    bool
	// Literal matches Query as text, not a regular expression.
	Literal bool
}

// Valid reports whether the query compiles.
func (f *FilterBar) Valid() bool {
	_, err := tree.Compile(string(f.Query), f.Literal)
	return err == nil
}

// TreeStatus is the scan progress, status bar and panels beside the tree.
type TreeStatus struct {
	Scanning bool
	Scanned  int64
	Elapsed  time.Duration
	// Current is the path, relative to the roots, being read.
	Current string
	// Message, if set, replaces the counts until the next key.
	Message string
	// Filter is set while the filter or search bar is open.
	Filter *FilterBar
	// Stats returns what the panels show of the selected entry.
	Stats func(*scan.Node) [2]StatSide
	// Preview returns the selected entry's differences, nil while they are
	// read, and whether it has any to show above the panels. Where the
	// preview fits, its rows are kept for it whether or not it does, so
	// the tree keeps its height as the selection moves.
	Preview func(*scan.Node) (*DiffView, bool)
	// Action, if set, is an action's result on the selected entry, shown
	// in place of the preview, or of the panels where the preview doesn't
	// fit.
	Action *ActionResult
}

// TreeView draws the tree view.
type TreeView struct {
	Styles      colors.Styles
	Home        string
	Left, Right string
	// Compare is the attributes the scan compares, whose differences the
	// panels highlight.
	Compare scan.Attrs
	// Statuses is set if a side's entries have git statuses, shown before
	// their types, and StatusRight if that is the right side.
	Statuses, StatusRight bool
	// Single shows the left side on its own in a single box, without
	// marks. The status bar then counts entries by type instead of by
	// difference.
	Single bool
	top    int
	// The displayed count follows scan progress between frames, rather
	// than jumping by a whole directory's worth of entries.
	loading     bool
	loaded      int64
	loadElapsed time.Duration
	// rows is the number of tree rows last drawn.
	rows int
}

// Rows returns the number of tree rows last drawn, or 0 before any: fewer
// than TreeRows with a preview.
func (v *TreeView) Rows() int {
	return v.rows
}

// TreeRows is the number of tree rows shown on a screen of height h: all
// but the boxes' borders, the panels and the status bar.
func TreeRows(h int) int {
	rows, _ := paneRows(h)
	return rows
}

// Draw draws the tree in the two boxes, the selected entry's metadata in
// the panels below it, and the status bar or loading box.
func (v *TreeView) Draw(s *term.Screen, m *tree.Model, st TreeStatus) {
	p := layoutFor(s.W, v.Single)
	titles := [2][]display.Glyph{display.Name(HomePath(v.Left, v.Home)), display.Name(HomePath(v.Right, v.Home))}
	if st.Scanning {
		drawBoxes(s, p, boxHeight(s.H), nil, titles, [2]string{}, v.Styles)
		s.Fill(0, s.H-1, s.W, v.Styles.Plain)
		if st.Filter != nil {
			v.drawFilterBar(s, s.H-1, st.Filter)
		}
		v.drawLoading(s, st)
		return
	}
	v.loading = false
	rows := m.Rows()
	sel := m.Selected(rows)
	height, panel := paneRows(s.H)
	// The preview, where it fits, takes from the tree's rows.
	var preview int
	if panel > 0 && st.Preview != nil {
		height, preview = previewRows(height)
	}
	v.rows = height
	if sel < v.top {
		v.top = sel
	}
	if sel >= v.top+height {
		v.top = sel - height + 1
	}
	v.top = max(0, min(v.top, len(rows)-height))
	var label string
	if len(rows) > 0 {
		label = fmt.Sprintf("%d/%d", sel+1, len(rows))
	}
	drawBoxes(s, p, boxHeight(s.H), nil, titles, [2]string{label, label}, v.Styles)
	for y := 0; y < height && v.top+y < len(rows); y++ {
		i := v.top + y
		v.drawRow(s, p, 1+y, m, rows[i], i == sel)
	}
	if len(rows) == 0 {
		v.drawEmpty(s, p, height, m, st)
	}
	var selNode *scan.Node
	if len(rows) > 0 {
		selNode = rows[sel].Node
		panelY := 1 + height
		if preview > 0 {
			drawDividers(s, p, panelY, v.Styles)
			if st.Action != nil {
				drawAction(s, p, panelY+1, preview, st.Action, v.Styles)
			} else if pv, ok := st.Preview(selNode); ok {
				v.drawPreview(s, p, panelY+1, preview, pv)
			} else {
				text := dotted(noPreview(selNode, v.Compare), p.TextW())
				drawCentered(s, p, panelY+1, text, v.Styles)
			}
			panelY += 1 + preview
		}
		switch {
		case panel > 0 && st.Action != nil && preview == 0:
			drawDividers(s, p, panelY, v.Styles)
			drawAction(s, p, panelY+1, panel, st.Action, v.Styles)
		case panel > 0 && st.Stats != nil:
			drawPanels(s, p, panelY, panel, st.Stats(selNode), v.Compare, v.Home, v.rowStyle(selNode), v.Styles)
		}
	}
	if st.Action != nil && panel == 0 && st.Message == "" {
		st.Message = st.Action.Title + " needs a taller terminal"
	}
	// Without the panels, what could not be read shows in the status bar.
	if panel == 0 && selNode != nil && st.Message == "" {
		st.Message = sideErrors(selNode, v.Single)
	}
	if st.Filter != nil {
		v.drawFilterBar(s, s.H-1, st.Filter)
	} else {
		v.drawStatus(s, s.H-1, m, st)
	}
}

// drawLoading shows scan progress in a centered box over the tree: a
// spinner, the entry count, the elapsed time and the path being read.
func (v *TreeView) drawLoading(s *term.Screen, st TreeStatus) {
	const countEase = 150 * time.Millisecond
	if !v.loading || st.Elapsed < v.loadElapsed || st.Scanned < v.loaded {
		v.loaded = st.Scanned
	} else if dt := st.Elapsed - v.loadElapsed; dt > 0 && st.Scanned > v.loaded {
		gap := st.Scanned - v.loaded
		step := int64(float64(gap) * (1 - math.Exp(-float64(dt)/float64(countEase))))
		v.loaded += min(gap, max(step, 1))
	}
	v.loading, v.loadElapsed = true, st.Elapsed

	// A fixed size keeps the box still as the count and path change.
	w, h := min(52, max(s.W-4, 0)), min(6, max(s.H-2, 3))
	x, y := (s.W-w)/2, max((s.H-h)/2, 0)
	accent := v.Styles.Accent
	dim := v.Styles.Border.On(accent)
	Panel(s, v.Styles.Accent, x, y, w, h)

	// The spinner sits left of the count, the elapsed time at the right
	// end of its line, and the path, if there is room, below.
	frames := []rune(spinner)
	frame := frames[int(max(st.Elapsed, 0)/spinnerFrame)%len(frames)]
	textX, textW := x+6, max(w-9, 0)
	rows := min(2, h-2)
	top := y + 1 + (h-2-rows)/2
	s.Set(x+3, top, frame, 1, accent.With(term.Bold))
	elapsed := fmt.Sprintf("%.1fs", st.Elapsed.Seconds())
	count := ShortenEnd(display.Plain(entries(v.loaded)), max(textW-len(elapsed)-2, 0))
	s.Text(textX, top, textW, count, accent, accent)
	s.Label(textX+max(textW-len(elapsed), 0), top, min(len(elapsed), textW), elapsed, dim)
	if rows == 2 {
		path := ShortenMiddle(display.Name(st.Current), textW)
		s.Text(textX, top+1, textW, path, dim, rowEscape(v.Styles.Escape, accent))
	}
}

// spinner is the loading box's spinner, a frame each spinnerFrame.
const (
	spinner      = "⠋⠙⠹⠸⠼⠴⠦⠧⠇⠏"
	spinnerFrame = 80 * time.Millisecond
)

// entries counts entries in words.
func entries(n int64) string {
	if n == 1 {
		return "1 entry"
	}
	return groupDigits(n) + " entries"
}

// groupDigits writes n with commas between groups of three digits.
func groupDigits(n int64) string {
	digits := fmt.Sprint(n)
	if n < 0 {
		return "-" + groupDigits(-n)
	}
	for i := len(digits) - 3; i > 0; i -= 3 {
		digits = digits[:i] + "," + digits[i:]
	}
	return digits
}

// drawEmpty says why no rows are shown: in the left pane, or, for roots
// that could not be listed, each in its own pane.
func (v *TreeView) drawEmpty(s *term.Screen, p Panes, height int, m *tree.Model, st TreeStatus) {
	if m.Root.L.Err != nil || m.Root.R.Err != nil {
		for i, sd := range []*scan.Side{&m.Root.L, &m.Root.R} {
			if sd.Err != nil {
				x, w := p.LeftX, p.LeftW
				if i == 1 {
					x, w = p.RightX, p.RightW
				}
				drawNote(s, x, 1, w, height, "failed listing this directory ("+sd.Err.Error()+")", v.Styles)
			}
		}
		return
	}
	msg := "no differences"
	switch {
	case v.Single:
		msg = "empty"
	case !m.ShowSame:
		msg += " shown, * shows identical entries"
	}
	if m.Filtered {
		msg = "nothing matches the filter"
	}
	drawNote(s, p.LeftX, 1, p.LeftW, height, msg, v.Styles)
}

// drawRow draws a row across both panes and the mark column between them,
// or across the single pane when Single is set. Only the selected row gets
// a background.
func (v *TreeView) drawRow(s *term.Screen, p Panes, y int, m *tree.Model, row tree.Row, isSel bool) {
	n := row.Node
	var bg term.Style
	if isSel {
		bg = v.Styles.Select
	}
	v.drawSide(s, p.LeftX, p.LeftW, y, m, row, false, bg)
	v.drawSide(s, p.RightX, p.RightW, y, m, row, true, bg)
	if p.Single {
		return
	}
	gap := v.Styles.Plain.On(bg)
	markStyle := v.rowStyle(n)
	if n.IsDir() {
		markStyle = withoutBold(markStyle)
	}
	s.Set(p.Mark-1, y, ' ', 1, gap)
	s.Set(p.Mark, y, n.Mark(), 1, markStyle.On(bg))
	s.Set(p.Mark+1, y, ' ', 1, gap)
}

// markStyle returns the style of a pair's mark. One for more than one
// kind of difference takes the colour of the most significant: data, then
// attributes, then mtime. When Single is set, nothing is compared, and
// every entry is drawn in the plain style.
func (v *TreeView) markStyle(n *scan.Node) term.Style {
	if v.Single {
		return v.Styles.Plain
	}
	switch n.Mark() {
	case '|', '~', '#', '*':
		switch {
		case n.Own&scan.Data != 0:
			return v.Styles.Changed
		case n.Own&scan.Meta != 0:
			return v.Styles.Attrs
		case n.Own&scan.Mtime != 0:
			return v.Styles.Mtime
		}
		return v.Styles.Changed
	case '-':
		return v.Styles.LeftOnly
	case '+':
		return v.Styles.RightOnly
	case '?':
		return v.Styles.Unverified
	case '!':
		return v.Styles.Type
	}
	return v.Styles.Plain
}

// rowStyle uses the bright palette for differences involving a file or
// symlink.
func (v *TreeView) rowStyle(n *scan.Node) term.Style {
	style := v.markStyle(n)
	fileOrLink := func(k scan.Kind) bool { return k == scan.File || k == scan.Symlink }
	if n.State.IsDiff() && (fileOrLink(n.L.Kind) || fileOrLink(n.R.Kind)) {
		style = brighten(style)
	}
	return style
}

// brighten returns style in the bright palette if it is one of the eight
// ANSI colours, bold or not. Custom extended colours keep the values the
// user chose.
func brighten(style term.Style) term.Style {
	colour := strings.TrimPrefix(style.SGR, "1;")
	if len(colour) == 2 && colour[0] == '3' && colour[1] >= '0' && colour[1] <= '7' {
		style.SGR = "9" + colour[1:]
	}
	return style
}

// withoutBold resets bold set through Attr, SGR, or both.
func withoutBold(style term.Style) term.Style {
	style.Attr &^= term.Bold
	if style.SGR != "" {
		style.SGR += ";22"
	}
	return style
}

// typeLabelWidth is the width of the type labels, one more than the
// widest, so the rule lines up with the panels'.
const typeLabelWidth = 5

// typeColumn is the columns the type takes before a side's name: the
// label, right aligned, then " │ ".
const typeColumn = typeLabelWidth + 3

// typeLabel returns the label of sd's type, and its style: ls's colours.
func (v *TreeView) typeLabel(sd *scan.Side) (string, term.Style) {
	st := v.Styles
	switch sd.Kind {
	case scan.File:
		if sd.Executable() {
			return "file", st.Exec
		}
		return "file", st.Plain
	case scan.Dir:
		return "dir", withoutBold(st.Dir)
	case scan.Symlink:
		return "link", st.Link
	case scan.FIFO:
		return "pipe", st.Pipe
	case scan.CharDev:
		return "char", st.Device
	case scan.BlockDev:
		return "bdev", st.Device
	case scan.Socket:
		return "sock", st.Socket
	case scan.Submodule:
		return "sub", withoutBold(st.Dir)
	}
	return "?", st.Plain
}

// drawSide draws a side of a row, the left or right, over the row's
// background bg.
func (v *TreeView) drawSide(s *term.Screen, x, w, y int, m *tree.Model, row tree.Row, right bool, bg term.Style) {
	n := row.Node
	sd := n.Side(right)
	plain, esc := v.Styles.Plain.On(bg), rowEscape(v.Styles.Escape, bg)
	nameStyle := withoutBold(v.rowStyle(row.Node)).On(bg)
	s.Fill(x, y, w, plain)
	if w <= 0 {
		return
	}
	statusSide := v.Statuses && right == v.StatusRight
	if statusSide {
		// The letters, as git status --short shows them, before the
		// type.
		staged, unstaged := statusStyles(n.Status, v.Styles)
		if !n.Status.IsZero() && w >= statusWidth {
			s.Set(x+1, y, rune(n.Status.Staged), 1, staged.On(bg))
			s.Set(x+2, y, rune(n.Status.Unstaged), 1, unstaged.On(bg))
		}
		x, w = x+statusWidth, max(w-statusWidth, 0)
	}
	// An entry gone from both sides is shown on the work tree's, dimmed,
	// as recorded.
	gone := statusSide && n.Gone != scan.Missing
	if gone {
		sd = &scan.Side{Kind: n.Gone}
		nameStyle = v.Styles.Border.On(bg)
	}
	if sd.Kind == scan.Missing {
		// An empty cell says the status in words, dimmed: on the work
		// tree's side, as which column a lone letter is in is hard to
		// tell, and on the other, as for a file added. What is in an
		// untracked directory is said to be once, at the directory.
		inUntracked := n.Status.Untracked() && n.Parent != nil && n.Parent.Status.Untracked()
		if text := NodeStatusText(n, v.StatusRight); v.Statuses && text != "" && w > 1 && !inUntracked {
			s.Text(x+1, y, w-1, ShortenEnd(display.Plain(text), w-1), v.Styles.Border.On(bg), esc)
		}
		return
	}
	if w <= 0 {
		return
	}

	// The type, right aligned, and a rule before the name.
	label, labelStyle := v.typeLabel(sd)
	if gone {
		labelStyle = v.Styles.Border
	}
	labelStyle, rule := labelStyle.On(bg), v.Styles.Border.On(bg)
	s.Label(x+typeLabelWidth-len(label), y, len(label), label, labelStyle)
	s.Label(x+typeLabelWidth, y, w-typeLabelWidth, " │ ", rule)
	x, w = x+typeColumn, max(w-typeColumn, 0)

	var lead []display.Glyph
	switch {
	case row.Flat:
		if parent := n.Parent.Path(); parent != "" {
			lead = append(display.Name(parent), display.Plain(" › ")...)
		}
	default:
		lead = display.Plain(strings.Repeat("  ", row.Depth))
		switch {
		case sd.Kind != scan.Dir && (n.IsDir() || !n.HasEntries()):
			// One with entries below it, though not a directory, can
			// be expanded too.
			lead = append(lead, display.Plain("  ")...)
		case m.Expanded(n):
			lead = append(lead, display.Plain("▾ ")...)
		default:
			lead = append(lead, display.Plain("▸ ")...)
		}
	}
	name := display.Name(n.Name)
	if sd.Kind == scan.Dir {
		name = append(name, display.Glyph{R: '/', W: 1})
	}
	var tail []display.Glyph
	tailStyle := plain
	switch {
	case sd.Kind == scan.Symlink:
		tail = append(display.Plain(" -> "), display.Name(sd.Target)...)
	case sd.Kind == scan.Submodule:
		// The commit, abbreviated: the panel has it whole.
		tail = append(display.Plain(" @ "), submoduleCommit(sd.Target, 12)...)
	case sd.Note != "":
		// What the entry is, as a partition's type, dimmed as it isn't
		// compared.
		tail, tailStyle = append(display.Plain("  "), display.Name(sd.Note)...), v.Styles.Border.On(bg)
	}

	textW := w
	// The name matters most: shorten the parent path of a filter result
	// first, then the symlink target, then the name.
	nameW := display.Width(name)
	leadW := display.Width(lead)
	if row.Flat && leadW+nameW > textW {
		lead = ShortenMiddle(lead, max(textW-nameW, 0))
		leadW = display.Width(lead)
	}
	used := s.Text(x, y, textW, lead, plain, esc)
	if used < leadW {
		return
	}
	nameRoom := textW - used
	if nameW+display.Width(tail) > nameRoom {
		tail = ShortenEnd(tail, max(nameRoom-nameW, 0))
	}
	// Escapes in a reversed name, as one marked !, are underlined.
	nameEsc := esc
	if reverses(nameStyle) && !reverses(bg) {
		nameEsc = reverseEscape(v.Styles.Escape).On(bg)
	}
	used += s.Text(x+used, y, nameRoom, ShortenEnd(name, nameRoom), nameStyle, nameEsc)
	s.Text(x+used, y, textW-used, tail, tailStyle, esc)
}

// sideErrors describes what could not be read of n, or returns "" if
// nothing failed. When single is set, only the left side is described,
// without naming it.
func sideErrors(n *scan.Node, single bool) string {
	var parts []string
	switch {
	case single && n.L.Err != nil:
		return sideError("", n.L.Err)
	case n.L.Err != nil:
		parts = append(parts, sideError("left", n.L.Err))
	}
	if n.R.Err != nil {
		parts = append(parts, sideError("right", n.R.Err))
	}
	return strings.Join(parts, ", ")
}

// countItems shows counts as status bar items, each in the style of its
// mark in the tree, leaving out kinds that are zero.
func countItems(c tree.Counts, st colors.Styles) []barItem {
	items := []barItem{{text: fmt.Sprintf("%d items total", c.Total), style: st.Plain}}
	for _, k := range []struct {
		n     int
		label string
		style term.Style
	}{
		{c.Same, "identical", st.Plain},
		{c.LeftOnly, "left", st.LeftOnly},
		{c.RightOnly, "right", st.RightOnly},
		{c.Type, "type", st.Type},
		{c.Data, "contents", st.Changed},
		{c.Meta, "attrs", st.Attrs},
		{c.Mtime, "mtime", st.Mtime},
		{c.Unverified, "unverified", st.Unverified},
		{c.Pending, "pending", st.Plain},
		{c.Staged, "staged", st.Staged},
		{c.Unstaged, "unstaged", st.Unstaged},
		{c.Untracked, "untracked", st.Unstaged},
		{c.Unmerged, "unmerged", st.Unstaged},
	} {
		if k.n > 0 {
			items = append(items, barItem{text: fmt.Sprintf("%d %s", k.n, k.label), style: k.style})
		}
	}
	return items
}

// kindItems returns the status bar items for a side shown on its own. It
// counts the entries below root by type, as files, directories, symlinks
// and other entries, and leaves out any count that is zero. The file count
// includes the files' total size when every size is known. The git status
// counts follow.
func kindItems(root *scan.Node, st colors.Styles) []barItem {
	var files, dirs, links, others int
	var size int64
	// A file's size can be unknown until it is looked up, as for a file in
	// a git revision or the index. The total is then left out rather than
	// shown too small.
	sized := true
	var walk func(*scan.Node)
	walk = func(n *scan.Node) {
		for _, ch := range n.Children {
			// An entry that is gone is only shown for its git status, and
			// isn't counted.
			if ch.State == scan.Ignored || ch.Gone != scan.Missing {
				continue
			}
			switch ch.L.Kind {
			case scan.File:
				files++
				size += ch.L.Size
				sized = sized && ch.L.Size >= 0
			case scan.Dir:
				dirs++
			case scan.Symlink:
				links++
			case scan.Missing:
			default:
				others++
			}
			walk(ch)
		}
	}
	walk(root)
	var items []barItem
	add := func(n int, one, many string) {
		if n > 0 {
			items = append(items, barItem{text: fmt.Sprintf("%d %s", n, plural(n, one, many)), style: st.Plain})
		}
	}
	add(files, "file", "files")
	if files > 0 && sized {
		items[0].text += ", " + byteSize(size)
	}
	add(dirs, "directory", "directories")
	add(links, "symlink", "symlinks")
	add(others, "other", "others")
	if len(items) == 0 {
		items = append(items, barItem{text: "empty", style: st.Plain})
	}
	// Then come the git status counts, which only a work tree has.
	c := tree.Count(root)
	for _, k := range []struct {
		n     int
		label string
		style term.Style
	}{
		{c.Staged, "staged", st.Staged},
		{c.Unstaged, "unstaged", st.Unstaged},
		{c.Untracked, "untracked", st.Unstaged},
		{c.Unmerged, "unmerged", st.Unstaged},
	} {
		if k.n > 0 {
			items = append(items, barItem{text: fmt.Sprintf("%d %s", k.n, k.label), style: k.style})
		}
	}
	return items
}

// drawStatus draws the status bar: the counts, or a message instead, and
// the applied filter and search.
func (v *TreeView) drawStatus(s *term.Screen, y int, m *tree.Model, st TreeStatus) {
	var items []barItem
	switch {
	case st.Message != "":
		items = append(items, barItem{text: st.Message, style: v.Styles.Status, note: true})
	case v.Single:
		items = kindItems(m.Root, v.Styles)
	default:
		items = countItems(tree.Count(m.Root), v.Styles)
	}
	if m.Filtered {
		f := strings.ToLower(barLabel(false, m.DiffsOnly && !v.Single, m.Literal, true, true, v.Single))
		if m.Query != "" {
			f += ": " + m.Query
		}
		items = append(items, barItem{text: f, style: v.Styles.Status})
	}
	if m.Search != "" {
		f := strings.ToLower(barLabel(true, false, m.SearchLiteral, true, true, false))
		items = append(items, barItem{text: f + ": " + m.Search, style: v.Styles.Status})
	}
	drawBar(s, y, items, v.Styles)
}

// barLabel names the filter, saying which entries it filters, or the
// search, and how the query matches. With short, a regular expression,
// the usual, is not mentioned, to save room in the status bar. When single
// is set, the filter's label leaves out which entries it filters, as a
// side shown on its own has no modes to choose between.
func barLabel(search, diffsOnly, literal, valid, short, single bool) string {
	var modes []string
	if !search && !single {
		modes = append(modes, "all")
		if diffsOnly {
			modes[0] = "diffs"
		}
	}
	switch {
	case literal:
		modes = append(modes, "literal")
	case !valid:
		modes = append(modes, "invalid regex")
	case !short:
		modes = append(modes, "regex")
	}
	label := "Filter"
	if search {
		label = "Search"
	}
	if len(modes) > 0 {
		label += " (" + strings.Join(modes, ", ") + ")"
	}
	return label
}

func (v *TreeView) drawFilterBar(s *term.Screen, y int, f *FilterBar) {
	style := v.Styles.Accent
	esc := rowEscape(v.Styles.Escape, style)
	s.Fill(0, y, s.W, style)
	label := barLabel(f.Search, f.DiffsOnly, f.Literal, f.Valid(), false, v.Single) + ":"
	x := 1 + s.Label(1, y, len(label), label, style.With(term.Bold)) + 1
	drawInput(s, x, y, max(s.W-x-1, 1), f.Query, f.Cursor, style, esc)
}

// rawByte is where the runes standing for the bytes of invalid UTF-8 in
// text to edit start, as U+DCFF for 0xff. Never a character, being a low
// surrogate, it is never typed either.
const rawByte = 0xdc00

// EditRunes returns s as runes to edit, as a name a box offers, each byte
// of invalid UTF-8 a rune of its own (see rawByte), which EditText turns
// back into the byte, where converting it would replace it by U+FFFD.
func EditRunes(s string) []rune {
	var rs []rune
	for len(s) > 0 {
		r, n := utf8.DecodeRuneInString(s)
		if r == utf8.RuneError && n == 1 {
			r = rawByte + rune(s[0])
		}
		rs = append(rs, r)
		s = s[n:]
	}
	return rs
}

// EditText returns the text rs edited holds, as EditRunes made them.
func EditText(rs []rune) string {
	var b strings.Builder
	for _, r := range rs {
		if r >= rawByte+0x80 && r <= rawByte+0xff {
			b.WriteByte(byte(r - rawByte))
		} else {
			b.WriteRune(r)
		}
	}
	return b.String()
}

// drawInput draws text being edited at x, y, room wide, scrolled for the
// cursor, at rune cursor, to stay shown, and places the cursor.
func drawInput(s *term.Screen, x, y, room int, query []rune, cursor int, style, esc term.Style) {
	// Each rune of the text as shown, so the cursor can be placed.
	var glyphs [][]display.Glyph
	for _, r := range query {
		glyphs = append(glyphs, display.Name(EditText([]rune{r})))
	}
	cursorCol := 0
	for _, g := range glyphs[:cursor] {
		cursorCol += display.Width(g)
	}
	// Scroll so the cursor stays shown.
	skip := max(cursorCol-room+1, 0)
	col := 0
	for _, g := range glyphs {
		w := display.Width(g)
		if col >= skip && col-skip+w <= room {
			s.Text(x+col-skip, y, w, g, style, esc)
		}
		col += w
	}
	s.CursorOn, s.CursorX, s.CursorY = true, x+cursorCol-skip, y
}

// sideError describes what could not be read of a side. side is "left"
// or "right", or "" when a single side is shown on its own.
func sideError(side string, err error) string {
	var nl scan.NotListedError
	switch {
	case side == "" && errors.As(err, &nl):
		return "failed listing this directory (" + nl.Err.Error() + ")"
	case side == "":
		return "failed reading this entry (" + err.Error() + ")"
	}
	if errors.As(err, &nl) {
		return "failed listing the " + side + " side's directory (" + nl.Err.Error() + ")"
	}
	return "failed reading the " + side + " side (" + err.Error() + ")"
}
