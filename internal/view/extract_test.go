// SPDX-FileCopyrightText: 2026 Philip Eklöf
//
// SPDX-License-Identifier: MIT

package view

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"pxy.se/go/binate/internal/colors"
	"pxy.se/go/binate/internal/term"
)

// find returns where text starts on scr, or fails.
func find(t *testing.T, scr *term.Screen, text string) (x, y int) {
	t.Helper()
	for y, line := range strings.Split(scr.String(), "\n") {
		if i := strings.Index(line, text); i >= 0 {
			return len([]rune(line[:i])), y
		}
	}
	t.Fatalf("no %q in:\n%s", text, scr.String())
	return 0, 0
}

// TestExtractBox checks the Extract box: each value after its dim label
// and divider, as in the panels, the name in a field of its own colour,
// a long path wrapped, not cut, the keys of the last row in the Compare
// popup's key colour, and the summary once done.
func TestExtractBox(t *testing.T) {
	st := colors.Default()
	long := "/boot/" + strings.Repeat("d", 80) + "/linux.efi:01.initrd"
	name := []rune("left/01.initrd")
	b := &ExtractBox{Step: ExtractName, Title: "Extract the left side", From: long, Name: &FilterBar{Query: name, Cursor: len(name)}}
	scr := term.NewScreen(90, 24)
	b.Draw(scr, st)
	got := scr.String()
	for _, want := range []string{"Extract the left side", "from │ /boot/ddd", "│ ddd", "linux.efi:01.initrd", "to │ left/01.initrd", "Enter extracts  Esc cancels"} {
		if !strings.Contains(got, want) {
			t.Errorf("no %q in:\n%s", want, got)
		}
	}
	dim, field, key := st.Border.On(st.Accent), st.HelpSelect, st.QuitKey.On(st.Accent)
	x, y := find(t, scr, "from │")
	for _, c := range []struct {
		dx, dy int
		r      rune
		style  term.Style
	}{
		{0, 0, 'f', dim}, {5, 0, '│', dim},
		// The field, from a column before the name to the box's edge.
		{6, 2, ' ', field}, {7, 2, 'l', field}, {7 + len(name) + 2, 2, ' ', field},
	} {
		if cell := scr.Cell(x+c.dx, y+c.dy); cell.R != c.r || cell.Style != c.style {
			t.Errorf("cell %d,%d: %+v, want %c in %+v", c.dx, c.dy, cell, c.r, c.style)
		}
	}
	if !scr.CursorOn || scr.CursorX != x+7+len(name) || scr.CursorY != y+2 {
		t.Errorf("cursor at %d,%d", scr.CursorX-x, scr.CursorY-y)
	}
	kx, ky := find(t, scr, "Enter extracts")
	if cell := scr.Cell(kx, ky); cell.Style != key {
		t.Errorf("key %+v, want %+v", cell, key)
	}

	b = &ExtractBox{Step: ExtractRunning, Title: "Extracting", Into: "/x/a@b/261126.143012.123", Done: 45 << 20, Total: 90 << 20, Current: "01.initrd"}
	scr = term.NewScreen(90, 24)
	b.Draw(scr, st)
	got = scr.String()
	for _, want := range []string{"into │ /x/a@b/261126.143012.123", "50%", "45 MiB of 90 MiB", "file │ 01.initrd", "Esc stops, removing what it wrote"} {
		if !strings.Contains(got, want) {
			t.Errorf("running: no %q in:\n%s", want, got)
		}
	}

	b = &ExtractBox{Step: ExtractDone, Title: "Extracted", Into: "/x/a@b/261126.143012.123", Took: 1234 * time.Millisecond,
		Wrote: []ExtractSide{{Side: "left", Name: "left/app", Entries: 5, Bytes: 1 << 20}, {Side: "right", Name: "right/app", Entries: 1, Bytes: 12 << 10, Skipped: 1}}}
	scr = term.NewScreen(90, 24)
	b.Draw(scr, st)
	got = scr.String()
	for _, want := range []string{"✓ Extracted", "left │ left/app", "│ 5 entries, 1.0 MiB", "right │ right/app", "│ 1 entry, 12 KiB", "│ 1 entry of another type left out", "total │ 6 entries, 1.0 MiB", "took │ 1.2s", "any key closes"} {
		if !strings.Contains(got, want) {
			t.Errorf("done: no %q in:\n%s", want, got)
		}
	}
}

// TestExtractBoxFailures checks that entries that could not be read are
// counted while extracting runs, and once done, in the title and for each
// side, the first few listed with why, and the rest counted.
func TestExtractBoxFailures(t *testing.T) {
	st := colors.Default()
	b := &ExtractBox{Step: ExtractRunning, Title: "Extracting", Into: "/x", Total: 10, Failed: 2}
	scr := term.NewScreen(90, 30)
	b.Draw(scr, st)
	if got := scr.String(); !strings.Contains(got, "failed │ 2 entries could not be read") {
		t.Errorf("running: no failures in:\n%s", got)
	}
	var failures []string
	for i := range 7 {
		failures = append(failures, fmt.Sprintf("/usr/lib/f%d: permission denied", i))
	}
	b = &ExtractBox{Step: ExtractDone, Title: "Extracted", Into: "/x",
		Wrote: []ExtractSide{{Side: "left", Name: "left/lib", Entries: 3, Failed: 7}}, Failures: failures}
	scr = term.NewScreen(90, 30)
	b.Draw(scr, st)
	got := scr.String()
	for _, want := range []string{"Extracted, except 7 entries that could not be read", "│ 7 could not be read", "failed │ /usr/lib/f0: permission denied", "│ /usr/lib/f4: permission denied", "│ and 2 more"} {
		if !strings.Contains(got, want) {
			t.Errorf("done: no %q in:\n%s", want, got)
		}
	}
	if strings.Contains(got, "✓") || strings.Contains(got, "f5:") {
		t.Errorf("done: a mark of success, or more than five failures listed:\n%s", got)
	}
}

// TestExtractBoxNoColor checks that without colour, the name's field is
// set apart from the box, reversed, by not being reversed.
func TestExtractBoxNoColor(t *testing.T) {
	st := colors.NoColor()
	name := []rune("left/f")
	b := &ExtractBox{Step: ExtractName, Title: "Extract the left side", From: "/a/f", Name: &FilterBar{Query: name, Cursor: len(name)}}
	scr := term.NewScreen(90, 24)
	b.Draw(scr, st)
	x, y := find(t, scr, "left/f")
	if cell := scr.Cell(x, y); cell.Style.Attr&term.Reverse != 0 {
		t.Errorf("field reversed as the box: %+v", cell)
	}
	if cell := scr.Cell(x-4, y); cell.Style.Attr&term.Reverse == 0 {
		t.Errorf("box not reversed: %+v", cell)
	}
}

// TestEditRunes checks that bytes of invalid UTF-8 in text to edit are
// kept through editing, shown escaped, while characters are themselves.
func TestEditRunes(t *testing.T) {
	for _, s := range []string{"", "left/app", "left/bad\xff", "\xc3\x28é\x80\xed\xb2\x80"} {
		if got := EditText(EditRunes(s)); got != s {
			t.Errorf("EditText(EditRunes(%q)) = %q", s, got)
		}
	}
	if rs := EditRunes("a\xffé"); len(rs) != 3 || rs[0] != 'a' || rs[2] != 'é' {
		t.Errorf("EditRunes = %q", rs)
	}
	s := term.NewScreen(20, 1)
	drawInput(s, 0, 0, 20, EditRunes("bad\xff"), 0, term.Style{}, term.Style{})
	if got := s.String(); !strings.Contains(got, `bad\xff`) {
		t.Errorf("shown %q, want bad\\xff", got)
	}
}

// TestExtractBoxShort checks that on a short screen, a long path extracted
// from is shortened in the middle, its ends shown, for the name to edit,
// and once taken, the name and the warning, to stay shown.
func TestExtractBoxShort(t *testing.T) {
	long := "/src/" + strings.Repeat("d", 400) + "/end.tar"
	name := []rune("left/" + strings.Repeat("n", 100) + "/app")
	for _, step := range []ExtractStep{ExtractName, ExtractOverwrite} {
		b := &ExtractBox{Step: step, Title: "Extract the left side", From: long, Name: &FilterBar{Query: name, Cursor: len(name)}}
		scr := term.NewScreen(80, 12)
		b.Draw(scr, colors.Default())
		got := scr.String()
		// The field scrolled to the cursor, at the end.
		wants := []string{"from │ /src/ddd", "…", "end.tar", "to │ nnn", "nnn/app", "Enter extracts"}
		if step == ExtractOverwrite {
			wants = []string{"from │ /src/ddd", "…", "end.tar", "to │ left/nnn", "nnn/app", "This exists, and is replaced with all it holds.", "y replaces it"}
		}
		for _, want := range wants {
			if !strings.Contains(got, want) {
				t.Errorf("step %d: no %q in:\n%s", step, want, got)
			}
		}
	}
}
