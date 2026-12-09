// SPDX-FileCopyrightText: 2026 Philip Eklöf
//
// SPDX-License-Identifier: MIT

package view

import (
	"strings"
	"testing"

	"pxy.se/go/binate/internal/colors"
	"pxy.se/go/binate/internal/display"
	"pxy.se/go/binate/internal/term"
)

func TestValueLines(t *testing.T) {
	v := strings.Repeat("0123456789abcdef", 4) // 64, as SHA-256
	for _, c := range []struct {
		w, h int
		want string
	}{
		// Lines of the full width.
		{64, 9, v},
		{36, 9, "0123456789abcdef0123456789abcdef0123|456789abcdef0123456789abcdef"},
		{16, 9, "0123456789abcdef|0123456789abcdef|0123456789abcdef|0123456789abcdef"},
		// Too many lines: the last ends in ….
		{16, 2, "0123456789abcdef|0123456789abcde…"},
		{40, 1, "0123456789abcdef0123456789abcdef0123456…"},
	} {
		if got := strings.Join(valueLines(v, c.w, c.h), "|"); got != c.want {
			t.Errorf("%dx%d:\n%s\nwant\n%s", c.w, c.h, got, c.want)
		}
	}
}

// cellOf returns the cell of the first rune of text on scr, failing if
// scr doesn't show text.
func cellOf(t *testing.T, scr *term.Screen, text string) term.Cell {
	t.Helper()
	for y, line := range strings.Split(scr.String(), "\n") {
		if i := strings.Index(line, text); i >= 0 {
			return scr.Cell(len([]rune(line[:i])), y)
		}
	}
	t.Fatalf("no %q on the screen:\n%s", text, scr.String())
	return term.Cell{}
}

// TestActionPopup checks a menu's rows: the names in bold with their keys
// highlighted, a name without its key followed by the key, and the texts
// lined up after the names, dimmed except on the selected row.
func TestActionPopup(t *testing.T) {
	p := NewMenuPopup(display.Plain(ActionsTitle), SubmenuFooter, []ActionRow{
		{Key: '2', Name: "SHA-256", What: "checksum"},
		{Key: 'x', Name: "Longer name", What: "other"},
		{Key: 'f', Name: "Fine", What: "available"},
	}, 0)
	if p.Row() != 0 || !p.SelectKey('x') || p.Row() != 1 || p.SelectKey('q') {
		t.Errorf("selection: row %d", p.Row())
	}
	p.Selected = p.lines[0]
	st := colors.Default()
	scr := term.NewScreen(60, 12)
	p.Draw(scr, st)
	out := scr.String()
	for _, want := range []string{"Actions", "SHA-256          checksum", "Longer name (x)  other", "Esc goes back"} {
		if !strings.Contains(out, want) {
			t.Errorf("popup lacks %q:\n%s", want, out)
		}
	}
	selected := st.HelpSelect
	for _, c := range []struct {
		text string
		want term.Style
	}{
		{"SHA", selected.With(term.Bold)},
		{"2", selected.With(term.Bold).On(st.QuitKey)},
		{"checksum", selected},
		{"Longer", st.Accent.With(term.Bold)},
		{"x)", st.Accent.With(term.Bold).On(st.QuitKey)},
		{"other", st.Accent.With(term.Dim)},
		{"ine", st.Accent.With(term.Bold)},
		{"F", st.Accent.With(term.Bold).On(st.QuitKey)},
		{"available", st.Accent.With(term.Dim)},
	} {
		if got := cellOf(t, scr, c.text).Style; got != c.want {
			t.Errorf("%q drawn %+v, want %+v", c.text, got, c.want)
		}
	}
	// Without colour, the key is underlined, and the texts are dimmed as
	// with colour.
	st = colors.NoColor()
	p.Draw(scr, st)
	if got := cellOf(t, scr, "2").Style; got.Attr&term.Underline == 0 {
		t.Errorf("the key without colour drawn %+v", got)
	}
	for _, c := range []struct {
		text string
		want term.Style
	}{
		{"checksum", st.HelpSelect},
		{"ine", st.Accent.With(term.Bold)},
		{"available", st.Accent.With(term.Dim)},
		{"Longer", st.Accent.With(term.Bold)},
	} {
		if got := cellOf(t, scr, c.text).Style; got != c.want {
			t.Errorf("%q drawn without colour %+v, want %+v", c.text, got, c.want)
		}
	}
}

// TestMenuPopupLayout checks that the menu is titled with a path, shortened
// in the middle when it doesn't fit, that the rows opening a submenu have a
// mark after their names, and that a rule separates them from the rows
// above only when both kinds are listed.
func TestMenuPopupLayout(t *testing.T) {
	rows := []ActionRow{
		{Key: 'd', Name: "Diff", What: "compare"},
		{Key: 'x', Name: "Extract", What: "copy"},
		{Key: 'g', Name: "Git", What: "inspect", Submenu: true},
		{Key: 'a', Name: "Actions", What: "other", Submenu: true},
	}
	p := NewMenuPopup(display.Name("src/main.c"), "footer", rows, 0)
	scr := term.NewScreen(60, 14)
	p.Draw(scr, colors.Default())
	lines := strings.Split(scr.String(), "\n")
	var box []string
	for _, line := range lines {
		if i := strings.Index(line, "│"); i >= 0 {
			box = append(box, strings.TrimRight(line[i:], " "))
		} else if i := strings.Index(line, "├"); i >= 0 {
			box = append(box, strings.TrimRight(line[i:], " "))
		}
	}
	want := []string{
		"│  src/main.c          │",
		"├──────────────────────┤",
		"│  Diff       compare  │",
		"│  Extract    copy     │",
		"├──────────────────────┤",
		"│  Git     ›  inspect  │",
		"│  Actions ›  other    │",
		"├──────────────────────┤",
		"│  footer              │",
	}
	if strings.Join(box, "\n") != strings.Join(want, "\n") {
		t.Errorf("menu drawn\n%s\nwant\n%s", strings.Join(box, "\n"), strings.Join(want, "\n"))
	}
	if !p.SelectKey('a') || p.Row() != 3 || p.Lines[p.Selected].Name != "Actions" {
		t.Errorf("a selected row %d, line %d", p.Row(), p.Selected)
	}
	p.Move(scr, -1)
	if p.Row() != 2 {
		t.Errorf("up from Actions selected row %d, want 2", p.Row())
	}
	p.Move(scr, -1)
	if p.Row() != 1 {
		t.Errorf("up across the rule selected row %d, want 1", p.Row())
	}

	// Without rows of both kinds, there is no rule between them.
	for _, rows := range [][]ActionRow{rows[:2], rows[2:]} {
		if p := NewMenuPopup(display.Plain("Menu"), "footer", rows, 0); len(p.Lines) != 6 {
			t.Errorf("%d lines for %d rows", len(p.Lines), len(rows))
		}
	}

	// A long title doesn't widen the menu beyond what its rows need, and
	// is shortened in the middle instead.
	long := strings.Repeat("dir/", 30) + "file"
	p = NewMenuPopup(display.Name(long), "footer", rows, 0)
	scr = term.NewScreen(100, 14)
	p.Draw(scr, colors.Default())
	var title, row string
	for _, line := range strings.Split(scr.String(), "\n") {
		line = strings.TrimSpace(line)
		switch {
		case strings.HasPrefix(line, "│  dir/"):
			title = line
		case strings.HasPrefix(line, "│  Diff"):
			row = line
		}
	}
	if want := "│  dir/dir/…/dir/file  │"; title != want || len([]rune(title)) != len([]rune(row)) {
		t.Errorf("long title %q, want %q as wide as %q", title, want, row)
	}
}

// TestMenuPopupNoSelection checks that a menu can open with no row
// selected, drawn without a selected row, and that moving down then
// selects the first row and moving up the last. It also checks that a
// row to select that isn't there selects none.
func TestMenuPopupNoSelection(t *testing.T) {
	rows := []ActionRow{{Key: 'a', Name: "One", What: "first"}, {Key: 'b', Name: "Two", What: "second"}}
	p := NewMenuPopup(display.Plain("Menu"), "footer", rows, NoSelection)
	if p.Row() != NoSelection {
		t.Fatalf("row %d selected", p.Row())
	}
	st := colors.Default()
	scr := term.NewScreen(60, 12)
	p.Draw(scr, st)
	if p.Row() != NoSelection {
		t.Errorf("drawing selected row %d", p.Row())
	}
	for y := range scr.H {
		for x := range scr.W {
			if bg := scr.Cell(x, y).Style; bg == st.HelpSelect || bg == st.HelpSelect.With(term.Bold) {
				t.Fatalf("a row drawn selected at %d,%d:\n%s", x, y, scr.String())
			}
		}
	}
	if out := scr.String(); !strings.Contains(out, "Menu") || !strings.Contains(out, "footer") {
		t.Errorf("title or footer missing:\n%s", out)
	}
	p.Move(scr, 1)
	if p.Row() != 0 {
		t.Errorf("down selected row %d, want 0", p.Row())
	}
	p = NewMenuPopup(display.Plain("Menu"), "footer", rows, NoSelection)
	p.Move(scr, -1)
	if p.Row() != 1 {
		t.Errorf("up selected row %d, want 1", p.Row())
	}
	if p = NewMenuPopup(display.Plain("Menu"), "footer", rows, 1); p.Row() != 1 {
		t.Errorf("row %d selected, want 1", p.Row())
	}
	// On a terminal of five or six rows, too short for the title and the
	// rows, the box still shows the only row, as Extract on a symlink, and
	// leaves it unselected.
	extract := []ActionRow{{Key: 'x', Name: "Extract", What: "Copy data"}}
	for _, h := range []int{5, 6} {
		p := NewMenuPopup(display.Plain("link"), "footer", extract, NoSelection)
		scr := term.NewScreen(60, h)
		p.Draw(scr, st)
		if out := scr.String(); !strings.Contains(out, "Extract") || p.Row() != NoSelection {
			t.Errorf("%d rows: row %d selected, shown:\n%s", h, p.Row(), out)
		}
	}
	// A row to select that isn't there selects none, as of a menu with no
	// rows.
	for _, tc := range []struct {
		rows     []ActionRow
		selected int
	}{{nil, 0}, {rows, 2}, {rows, -2}} {
		if p := NewMenuPopup(display.Plain("Menu"), "footer", tc.rows, tc.selected); p.Row() != NoSelection {
			t.Errorf("%d rows, row %d to select: row %d selected", len(tc.rows), tc.selected, p.Row())
		}
	}
}
