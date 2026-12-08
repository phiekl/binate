// SPDX-FileCopyrightText: 2026 Philip Eklöf
//
// SPDX-License-Identifier: MIT

package view

import (
	"strings"
	"testing"

	"pxy.se/go/binate/internal/colors"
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

// TestActionPopup checks the Actions popup's rows: the names in bold
// with their keys highlighted, a name without its key followed by the key,
// the texts lined up after the names, dimmed except on the selected row,
// and an unavailable row dimmed whole.
func TestActionPopup(t *testing.T) {
	p := NewActionPopup([]ActionRow{
		{Key: '2', Name: "SHA-256", What: "checksum"},
		{Key: 'x', Name: "Longer name", What: "other", Why: "can't"},
		{Key: 'f', Name: "Fine", What: "available"},
	})
	if p.Row() != 0 || !p.SelectKey('x') || p.Row() != 1 || p.SelectKey('q') {
		t.Errorf("selection: row %d", p.Row())
	}
	if p.Lines[2].Dim || !p.Lines[3].Dim || p.Lines[4].Dim {
		t.Error("only the unavailable row is dimmed")
	}
	p.Selected = p.lines[0]
	st := colors.Default()
	scr := term.NewScreen(60, 12)
	p.Draw(scr, st)
	out := scr.String()
	for _, want := range []string{"Actions", "SHA-256          checksum", "Longer name (x)  other", "Esc closes"} {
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
		{"Longer", st.Accent.With(term.Dim | term.Bold)},
		{"x)", st.Accent.With(term.Dim | term.Bold).On(st.QuitKey)},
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
		{"Longer", st.Accent.With(term.Dim | term.Bold)},
	} {
		if got := cellOf(t, scr, c.text).Style; got != c.want {
			t.Errorf("%q drawn without colour %+v, want %+v", c.text, got, c.want)
		}
	}
}
