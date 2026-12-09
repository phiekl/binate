// SPDX-FileCopyrightText: 2026 Philip Eklöf
//
// SPDX-License-Identifier: MIT

package view

import (
	"slices"
	"strings"

	"pxy.se/go/binate/internal/colors"
	"pxy.se/go/binate/internal/display"
	"pxy.se/go/binate/internal/term"
)

// HelpLine is a row of Help: a key, perhaps an alternative to it, and what
// they do. A row without keys is a section's title, or without text a
// horizontal line across the box.
type HelpLine struct {
	Keys []string
	Text string
	// Path, if set, is shown instead of Text: escaped, and shortened in
	// the middle to fit.
	Path []display.Glyph
	// Name, if set, makes the row a menu's choice, which can be selected
	// without keys. The name is drawn in bold, and Text follows it dimmed,
	// or in the plain style while the row is selected, lined up after the
	// longest name in Lines.
	Name string
	// Submenu marks a menu's choice that opens a submenu, with › after its
	// name.
	Submenu bool
	// Hot, if not 0, is the position in Text, or in Name for a menu's
	// choice, plus one, of a letter that is a key for the row, highlighted
	// as the quit prompt's x.
	Hot int
	// Dim dims the text, as for a choice that is unavailable, or a row
	// without keys, which is then a note rather than a title.
	Dim bool
}

// width returns the width of the row's text.
func (l HelpLine) width() int {
	if l.Path != nil {
		return display.Width(l.Path)
	}
	return len([]rune(l.Text))
}

// key returns a row of Help for keys, the vim-like one first.
func key(text string, keys ...string) HelpLine { return HelpLine{Keys: keys, Text: text} }

// TreeHelp lists the tree view's keys.
var TreeHelp = []HelpLine{
	{Text: "Keyboard shortcuts"},
	{},
	key("move down", "j", "Down"),
	key("move up", "k", "Up"),
	key("move down a screen", "Ctrl+f", "PgDn"),
	key("move up a screen", "Ctrl+b", "PgUp"),
	key("move to the first row", "gg", "Home"),
	key("move to the last row", "G", "End"),
	key("expand a directory, or show a filter result in the tree", "l", "Right"),
	key("expand the directory's whole tree", "L", "Shift+Right"),
	key("collapse, or move to the parent", "h", "Left"),
	key("collapse the directory's whole tree", "H", "Shift+Left"),
	key("expand all", "+", "="),
	key("collapse all", "-"),
	key("show or hide identical entries, in a filter too", "*"),
	key("next difference", "n", "Shift+Down"),
	key("previous difference", "N", "Shift+Up"),
	key("open the entry's menu, to compare, open, extract and more", "Enter"),
	key("filter by name (switch mode with Tab)", "F"),
	key("search the names", "/"),
	key("switch between regex and literal text in the bar", "Ctrl+r"),
	key("recall earlier queries in the bar", "Up", "Down"),
	key("next match while searching", "n"),
	key("previous match while searching", "N"),
	key(treeEsc, "Esc"),
	key("choose what to compare", "c"),
	key("rescan", "r"),
	key("exit binate", "Ctrl+c"),
	{},
	{Text: "Comparison marks"},
	{},
	key("no difference found", "="),
	key("data differs: contents, size, target or device", "|"),
	key("attributes differ: mode or owner", "~"),
	key("modification time differs", "#"),
	key("more than one of |, ~ and #", "*"),
	key("not verified", "?"),
	key("on the left side only", "-"),
	key("on the right side only", "+"),
	key("different entry types", "!"),
}

// treeEsc is what Esc does in the tree, and treeEscBack in one opened
// from another view, as a commit's trees.
const (
	treeEsc     = "close an action's result, end the search, or clear the filter"
	treeEscBack = "close an action's result, end the search, clear the filter, or go back"
)

// statusHelp lists the letters of a git status, shown with the tree's
// keys where a side has statuses.
var statusHelp = []HelpLine{
	{},
	{Text: "Git status, as git status --short"},
	{},
	key("added, the first letter if staged and the second if not", "A"),
	key("modified", "M"),
	key("deleted", "D"),
	key("type changed", "T"),
	key("untracked", "??"),
	key("unmerged, as both modified", "UU"),
}

// TreeHelpFor returns the tree view's keys, with Esc going back once
// nothing else is left to close if back is set, and the letters of a git
// status if statuses is. When single is set, the tree shows one side on
// its own, and the keys for comparing and the list of marks are left out.
func TreeHelpFor(back, statuses, single bool) []HelpLine {
	lines := append([]HelpLine{}, TreeHelp...)
	if single {
		lines = singleHelp(lines, singleTree)
	}
	if back {
		for i, l := range lines {
			if l.Text == treeEsc {
				lines[i].Text = treeEscBack
			}
		}
	}
	if statuses {
		lines = append(lines, statusHelp...)
	}
	return lines
}

// TextHelp lists the keys of the view of a text, as a commit's message.
var TextHelp = []HelpLine{
	{Text: "Keyboard shortcuts"},
	{},
	key("scroll down", "j", "Down"),
	key("scroll up", "k", "Up"),
	key("scroll down a screen", "Ctrl+f", "PgDn"),
	key("scroll up a screen", "Ctrl+b", "PgUp"),
	key("go to the start", "gg", "Home"),
	key("go to the end", "G", "End"),
	key("go back", "Esc"),
	key("exit binate", "Ctrl+c"),
}

// DiffHelp returns the diff view's keys, with Esc closing an action's
// result or going back to the tree.
// When single is set, the file is shown on its own, and the keys for
// comparing and the list of marks are left out.
func DiffHelp(single bool) []HelpLine {
	lines := append([]HelpLine{}, diffHelp...)
	if single {
		lines = singleHelp(lines, singleDiff)
	}
	for i, l := range lines {
		if l.Text == "exit binate" {
			return append(lines[:i:i], append([]HelpLine{key(diffEsc, "Esc")}, lines[i:]...)...)
		}
	}
	return lines
}

// diffHelp lists the diff view's keys but Esc.
var diffHelp = []HelpLine{
	{Text: "Keyboard shortcuts"},
	{},
	key("scroll down", "j", "Down"),
	key("scroll up", "k", "Up"),
	key("scroll down a screen", "Ctrl+f", "PgDn"),
	key("scroll up a screen", "Ctrl+b", "PgUp"),
	key("go to the start", "gg", "Home"),
	key("go to the end", "G", "End"),
	key("scroll left, without wrap", "Left"),
	key("scroll right, without wrap", "Right"),
	key("next change", "n", "Shift+Down"),
	key("previous change", "N", "Shift+Up"),
	key("wrap long lines", "w"),
	key("full file or changes with context", "f"),
	key("open the entry's menu, to edit, open, extract and more", "Enter"),
	key("exit binate", "Ctrl+c"),
	{},
	{Text: "Comparison marks"},
	{},
	key("changed line", "|"),
	key("line on the left side only", "-"),
	key("line on the right side only", "+"),
}

// singleTree and singleDiff list the rows of TreeHelp and diffHelp that
// change when a single side is shown on its own. Each maps a row's text to
// the text shown instead, or to "" when the row is left out. The keys must
// match the rows exactly, which TestSingleHelp checks.
var (
	singleTree = map[string]string{
		"show or hide identical entries, in a filter too": "",
		"next difference":        "",
		"previous difference":    "",
		"choose what to compare": "",
		"open the entry's menu, to compare, open, extract and more": "open the entry's menu, to view, open, extract and more",
		"filter by name (switch mode with Tab)":                     "filter by name",
	}
	singleDiff = map[string]string{
		"next change":                       "",
		"previous change":                   "",
		"full file or changes with context": "",
		"open the entry's menu, to edit, open, extract and more": "open the file's menu, to edit, open, extract and more",
	}
)

// diffEsc is what Esc does in the diff view.
const diffEsc = "close an action's result, or return to the tree"

// singleHelp returns lines with the changes in texts applied, for a side
// shown on its own. It also drops the list of comparison marks, which
// comes after the last row of keys.
func singleHelp(lines []HelpLine, texts map[string]string) []HelpLine {
	var out []HelpLine
	for _, l := range lines {
		if l.Text == "Comparison marks" {
			// Drop the blank row before the heading too.
			return out[:len(out)-1]
		}
		text, ok := texts[l.Text]
		switch {
		case !ok:
		case text == "":
			continue
		default:
			l.Text = text
		}
		out = append(out, l)
	}
	return out
}

// helpRule separates Help's columns, as in the tree's file stats.
const helpRule = " │ "

// line reports whether the row is a horizontal line.
func (l HelpLine) line() bool {
	return len(l.Keys) == 0 && l.Text == "" && l.Path == nil && l.Name == ""
}

// selectable reports whether the row can be selected: whether it lists keys
// or is a menu's choice.
func (l HelpLine) selectable() bool { return len(l.Keys) > 0 || l.Name != "" }

// Help is the Help overlay's state.
type Help struct {
	Lines  []HelpLine
	Offset int
	// Selected is the index of the selected row in Lines, a row with keys,
	// or NoSelection when no row is selected, as in a menu without a
	// default row. Selecting only changes how the row is drawn.
	Selected int
	// PendingG is set after g, which goes to the start if repeated.
	PendingG bool
	// Plain sets the keys apart by spaces rather than rules, and the
	// selection covers only the text, not the keys.
	Plain bool
}

// box returns the overlay's geometry on a screen: its corner, its size,
// and the number of lines shown. As in the loading box, the text is set
// three columns in from the border.
func (h *Help) box(s *term.Screen) (x, y, w, bh, inner int) {
	w = 2
	text, names := h.textColumn(), h.nameColumn()
	for _, l := range h.Lines {
		switch {
		case l.Path != nil && !l.selectable():
			// A title naming a path, as the menu's, doesn't widen the box,
			// and is shortened in the middle to fit what the rows need.
		case l.Name != "":
			w = max(w, names+l.width()+6)
		case len(l.Keys) > 0:
			w = max(w, text+l.width()+6)
		default:
			w = max(w, l.width()+6)
		}
	}
	w = max(min(w, s.W-2), 10)
	bh = min(len(h.Lines)+2, s.H-2)
	inner = max(bh-2, 1)
	x, y = (s.W-w)/2, (s.H-bh)/2
	return
}

// NewHelp returns Help showing lines, with its first row with keys
// selected.
func NewHelp(lines []HelpLine) *Help {
	h := &Help{Lines: lines}
	h.Selected = h.snap(0, 1)
	return h
}

// keyColumns returns the widths of the two key columns.
func (h *Help) keyColumns() (first, second int) {
	for _, l := range h.Lines {
		if len(l.Keys) > 0 {
			first = max(first, len([]rune(l.Keys[0])))
		}
		if len(l.Keys) > 1 {
			second = max(second, len([]rune(l.Keys[1])))
		}
	}
	return
}

// textColumn returns where the text of a row with keys starts, from the
// start of the row.
func (h *Help) textColumn() int {
	first, second := h.keyColumns()
	if h.Plain {
		if second > 0 {
			second++
		}
		return first + second + 2
	}
	if second > 0 {
		second += len([]rune(helpRule))
	}
	return first + second + len([]rune(helpRule))
}

// nameColumn returns where the text of a menu's choice starts, from the
// start of the row. It follows the longest name, and the column of the
// mark of a choice that opens a submenu if there is one.
func (h *Help) nameColumn() int {
	names, marks := 0, false
	for _, l := range h.Lines {
		if l.Name != "" {
			names = max(names, len([]rune(l.Name)))
			marks = marks || l.Submenu
		}
	}
	if marks {
		// A space and the mark.
		names += 2
	}
	return names + 2
}

// snap returns the selectable row nearest to i, looking in the direction
// dir (1 or -1) first.
func (h *Help) snap(i, dir int) int {
	i = max(0, min(i, len(h.Lines)-1))
	for _, d := range []int{dir, -dir} {
		for j := i; j >= 0 && j < len(h.Lines); j += d {
			if h.Lines[j].selectable() {
				return j
			}
		}
	}
	return 0
}

// NoSelection is Help's Selected when no row is selected.
const NoSelection = -1

// Move moves the selection by delta rows, skipping headings and blank
// rows, and scrolls to keep it shown. When no row is selected, moving down
// selects the first row and moving up selects the last.
func (h *Help) Move(s *term.Screen, delta int) {
	if h.Selected == NoSelection {
		h.MoveTo(s, delta > 0)
		return
	}
	dir := 1
	if delta < 0 {
		dir = -1
	}
	// The selectable row at or past the target, or the nearest before it
	// at the end of the text.
	h.Selected = h.snap(h.Selected+delta, dir)
	h.follow(s)
}

// MoveTo selects the first row (top true) or the last.
func (h *Help) MoveTo(s *term.Screen, top bool) {
	if top {
		h.Selected = h.snap(0, 1)
		h.Offset = 0
	} else {
		h.Selected = h.snap(len(h.Lines)-1, -1)
		h.Offset = len(h.Lines)
	}
	h.follow(s)
}

// follow scrolls to keep the selected row shown on s, and the title of
// its section when it is the section's first row; without a screen yet,
// Draw does. When no row is selected, it keeps the first row that can be
// shown in the same way, without selecting it, for a short box to show a
// choice rather than only the title above it.
func (h *Help) follow(s *term.Screen) {
	if s == nil {
		return
	}
	sel := h.Selected
	if sel == NoSelection {
		if sel = slices.IndexFunc(h.Lines, HelpLine.selectable); sel < 0 {
			return
		}
	}
	_, _, _, _, inner := h.box(s)
	h.Offset = max(0, min(h.Offset, len(h.Lines)-inner))
	if sel < h.Offset {
		h.Offset = sel
	}
	top := sel
	for top > 0 && !h.Lines[top-1].selectable() {
		top--
	}
	if top < h.Offset && sel-top < inner {
		h.Offset = top
	}
	if sel >= h.Offset+inner {
		h.Offset = sel - inner + 1
	}
}

// Draw draws the overlay over what s holds: a box like the loading box,
// with arrows on its border while there is more text above or below.
func (h *Help) Draw(s *term.Screen, st colors.Styles) {
	x, y, w, bh, inner := h.box(s)
	Panel(s, st.Accent, x, y, w, bh)
	if h.Selected != NoSelection {
		h.Selected = h.snap(h.Selected, 1)
	}
	h.follow(s)
	// The keys in bold in their columns and the text, separated by rules,
	// or by spaces if Plain; titles in bold between horizontal lines, which
	// join the rules. The selected row is a bar across the box, or across
	// the text if Plain.
	first, second := h.keyColumns()
	text := h.textColumn()
	left, right := x+3, x+w-3
	label := func(col, row int, s2 string, style term.Style) {
		if left+col < right {
			s.Label(left+col, row, right-left-col, s2, style)
		}
	}
	// Where the rules' │ fall, for the horizontal lines to join them.
	var joins []int
	if !h.Plain {
		joins = append(joins, left+first+1)
		if second > 0 {
			joins = append(joins, left+text-2)
		}
	}
	for i := 0; i < inner && h.Offset+i < len(h.Lines); i++ {
		l, row := h.Lines[h.Offset+i], y+1+i
		if l.line() {
			h.drawLine(s, st.Accent, x, w, row, h.Offset+i, joins)
			continue
		}
		style, keyStyle := st.Accent, st.Accent
		if h.Offset+i == h.Selected {
			style = st.HelpSelect
			if h.Plain {
				// From a column before the text to the border. A menu's
				// choice has no keys before its name.
				from := left + text - 1
				if l.Name != "" {
					from = left - 1
				}
				from = min(from, x+w-1)
				s.Fill(from, row, x+w-1-from, style)
			} else {
				keyStyle = style
				s.Fill(x+1, row, w-2, style)
			}
		}
		bold, rule := keyStyle.With(term.Bold), st.Border.On(keyStyle)
		if l.Name != "" {
			h.drawChoice(s, st, l, left, right, row, style, h.Offset+i == h.Selected)
			continue
		}
		if !l.selectable() {
			if l.Path != nil {
				// A title naming a path, as the menu's of an entry.
				if pw := right - left; pw > 0 {
					s.Text(left, row, pw, ShortenMiddle(l.Path, pw), bold, rowEscape(st.Escape, bold))
				}
				continue
			}
			if l.Dim {
				// A note, as why a side isn't offered.
				label(0, row, l.Text, style.With(term.Dim))
			} else {
				label(0, row, l.Text, bold)
			}
			continue
		}
		label(0, row, l.Keys[0], bold)
		if h.Plain {
			if len(l.Keys) > 1 {
				label(first+1, row, l.Keys[1], bold)
			}
		} else {
			label(first, row, helpRule, rule)
		}
		if second > 0 && !h.Plain {
			if len(l.Keys) > 1 {
				label(first+len([]rune(helpRule)), row, l.Keys[1], bold)
			}
			label(text-len([]rune(helpRule)), row, helpRule, rule)
		}
		if l.Path != nil {
			if pw := right - left - text; pw > 0 {
				s.Text(left+text, row, pw, ShortenMiddle(l.Path, pw), style, rowEscape(st.Escape, style))
			}
			continue
		}
		textStyle := style
		if l.Dim {
			textStyle = style.With(term.Dim)
		}
		label(text, row, l.Text, textStyle)
		if l.Hot > 0 {
			if r := []rune(l.Text); l.Hot <= len(r) && text+l.Hot-1 < right-left {
				s.Set(left+text+l.Hot-1, row, r[l.Hot-1], 1, style.On(st.QuitKey))
			}
		}
	}
	// The rules of rows next to the border join it too.
	for _, col := range joins {
		if col >= x+w-1 {
			continue
		}
		if h.Offset < len(h.Lines) && h.Lines[h.Offset].selectable() {
			s.Label(col, y, 1, "┬", st.Accent)
		}
		if last := min(h.Offset+inner, len(h.Lines)) - 1; last >= 0 && h.Lines[last].selectable() {
			s.Label(col, y+bh-1, 1, "┴", st.Accent)
		}
	}
	if h.Offset > 0 {
		s.Label(x+w-4, y, 1, "▲", st.Accent.With(term.Bold))
	}
	if h.Offset+inner < len(h.Lines) {
		s.Label(x+w-4, y+bh-1, 1, "▼", st.Accent.With(term.Bold))
	}
}

// drawChoice draws the menu's choice l at row, between the columns left
// and right, in style. The name is bold with its key highlighted, a choice
// that opens a submenu has › after its name, and the text follows dimmed,
// for the names to stand out. On the selected row the text is drawn in
// the plain style instead, to stay easy to read.
func (h *Help) drawChoice(s *term.Screen, st colors.Styles, l HelpLine, left, right, row int, style term.Style, selected bool) {
	textStyle := style
	if !selected {
		textStyle = style.With(term.Dim)
	}
	label := func(col int, text string, style term.Style) {
		if left+col < right {
			s.Label(left+col, row, right-left-col, text, style)
		}
	}
	bold := style.With(term.Bold)
	label(0, l.Name, bold)
	if name := []rune(l.Name); l.Hot > 0 && l.Hot <= len(name) && l.Hot-1 < right-left {
		s.Set(left+l.Hot-1, row, name[l.Hot-1], 1, bold.On(st.QuitKey))
	}
	text := h.nameColumn()
	if l.Submenu {
		// The mark is two spaces before the text.
		label(text-3, "›", bold)
	}
	label(text, l.Text, textStyle)
}

// drawLine draws the horizontal line at index i of Lines, at row, joining
// the box's sides and the rules at columns cols of the rows next to it.
func (h *Help) drawLine(s *term.Screen, st term.Style, x, w, row, i int, cols []int) {
	s.Label(x, row, w, "├"+strings.Repeat("─", max(w-2, 0))+"┤", st)
	above := i > 0 && h.Lines[i-1].selectable()
	below := i+1 < len(h.Lines) && h.Lines[i+1].selectable()
	join := map[[2]bool]string{{true, false}: "┴", {false, true}: "┬", {true, true}: "┼"}[[2]bool{above, below}]
	for _, col := range cols {
		if join != "" && col < x+w-1 {
			s.Label(col, row, 1, join, st)
		}
	}
}
