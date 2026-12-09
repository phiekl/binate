// SPDX-FileCopyrightText: 2026 Philip Eklöf
//
// SPDX-License-Identifier: MIT

package view

import (
	"os"
	"strings"
	"testing"

	"pxy.se/go/binate/internal/colors"
	"pxy.se/go/binate/internal/diff"
	"pxy.se/go/binate/internal/scan"
	"pxy.se/go/binate/internal/source"
	"pxy.se/go/binate/internal/term"
	"pxy.se/go/binate/internal/tree"
)

// TestSingleLayout checks that SingleLayout gives the single box the whole
// width, and gives the right box and the mark column no width.
func TestSingleLayout(t *testing.T) {
	p := SingleLayout(80)
	if p.LeftBox != 0 || p.LeftBoxW != 80 || p.LeftX != 1 || p.LeftW != 78 || p.RightBoxW != 0 || p.RightW != 0 || !p.Single {
		t.Errorf("%+v", p)
	}
	if w := p.TextW(); w != 78 {
		t.Errorf("TextW %d, want 78", w)
	}
	if w := Layout(81).TextW(); w != 37 {
		t.Errorf("two panes' TextW %d, want 37", w)
	}
}

// TestSingleTree checks that a tree shown on its own is drawn in a single
// box, without marks and with plain names, and that the status bar counts
// its entries by type.
func TestSingleTree(t *testing.T) {
	left := writeTree(t, map[string]string{
		"src/main.go": "package main\n",
		"README":      "hello",
		"link":        "->target",
	})
	s := scan.Start(source.Disk(left), source.Nothing(os.DevNull), scan.Options{}, nil)
	s.Wait()
	m := tree.New(s.Root)
	m.ExpandAll()
	st := colors.Default()
	v := &TreeView{Styles: st, Left: "/l", Right: os.DevNull, Single: true}
	scr := term.NewScreen(60, 8)
	v.Draw(scr, m, TreeStatus{})
	lines := strings.Split(scr.String(), "\n")
	want := []string{
		"┌ /l " + strings.Repeat("─", 54) + "┐",
		"│  dir │ ▾ src/" + strings.Repeat(" ", 44) + "│",
		"│ file │     main.go" + strings.Repeat(" ", 39) + "│",
		"│ file │   README" + strings.Repeat(" ", 42) + "│",
		"│ link │   link -> target" + strings.Repeat(" ", 34) + "│",
	}
	for i, w := range want {
		if lines[i] != w {
			t.Errorf("line %d %q, want %q", i, lines[i], w)
		}
	}
	// The name is plain, not in the colour used for entries on only one
	// side.
	if c := scr.Cell(13, 2); c.R != 'm' || c.Style != st.Plain {
		t.Errorf("name cell %q in %+v, want %+v", c.R, c.Style, st.Plain)
	}
	if got := lastLine(scr); !strings.Contains(got, "[2 files, 18 bytes] [1 directory] [1 symlink]") {
		t.Errorf("status bar %q", got)
	}

	// The filter's label names no mode, and an empty tree is shown as
	// empty.
	m.Filtered, m.Query = true, "x"
	v.Draw(scr, m, TreeStatus{})
	if got := lastLine(scr); !strings.Contains(got, "[filter: x]") {
		t.Errorf("filtered status bar %q", got)
	}
	empty := scan.Start(source.Disk(t.TempDir()), source.Nothing(os.DevNull), scan.Options{}, nil)
	empty.Wait()
	v.Draw(scr, tree.New(empty.Root), TreeStatus{})
	if got := lastLine(scr); !strings.Contains(got, "[empty]") {
		t.Errorf("empty status bar %q", got)
	}
	if got := scr.String(); !strings.Contains(got, "│empty") {
		t.Errorf("empty tree:\n%s", got)
	}
}

// TestSingleUnknownSize checks that the status bar of a side shown on its
// own leaves out the files' total size when a size isn't known, as in a
// git revision, rather than counting the unknown size as zero.
func TestSingleUnknownSize(t *testing.T) {
	file := func(size int64) *scan.Node {
		return &scan.Node{L: scan.Side{Kind: scan.File, Size: size}, State: scan.LeftOnly}
	}
	text := func(items []barItem) string {
		var b strings.Builder
		for _, it := range items {
			b.WriteString("[" + it.text + "]")
		}
		return b.String()
	}
	st := colors.Default()
	if got := text(kindItems(&scan.Node{Children: []*scan.Node{file(3), file(4)}}, st)); got != "[2 files, 7 bytes]" {
		t.Errorf("known sizes %q", got)
	}
	if got := text(kindItems(&scan.Node{Children: []*scan.Node{file(3), file(-1)}}, st)); got != "[2 files]" {
		t.Errorf("an unknown size %q", got)
	}
}

// TestSingleDiff checks that a file shown on its own is drawn in a single
// box, untinted and without marks, and that the status bar counts its
// lines.
func TestSingleDiff(t *testing.T) {
	st := colors.Default()
	v := &DiffView{Styles: st, Left: "/l/f", Right: os.DevNull, Single: true}
	v.SetTexts(diff.Split([]byte("one\ntwo\n")), diff.Text{})
	scr := term.NewScreen(40, 8)
	v.Draw(scr)
	lines := strings.Split(scr.String(), "\n")
	for i, w := range []string{
		"┌ (viewing) /l/f ──────────────────────┐",
		"│1 one                                 │",
		"│2 two                                 │",
	} {
		if lines[i] != w {
			t.Errorf("line %d %q, want %q", i, lines[i], w)
		}
	}
	if c := scr.Cell(3, 1); c.R != 'o' || c.Style != st.Plain {
		t.Errorf("text cell %q in %+v, want %+v", c.R, c.Style, st.Plain)
	}
	if got := lastLine(scr); !strings.Contains(got, "[2 lines] [100%]") {
		t.Errorf("status bar %q", got)
	}
}

// TestSingleHelp checks that Help for a side shown on its own leaves out
// the keys for comparing and the list of marks.
func TestSingleHelp(t *testing.T) {
	texts := func(lines []HelpLine) string {
		var b strings.Builder
		for _, l := range lines {
			b.WriteString(l.Text + "\n")
		}
		return b.String()
	}
	// Every text to replace must still match a Help row. If a row were
	// reworded, spectate would quietly show its text about comparing again.
	for _, c := range []struct {
		lines []HelpLine
		texts map[string]string
	}{{TreeHelp, singleTree}, {diffHelp, singleDiff}} {
		for text := range c.texts {
			if !strings.Contains(texts(c.lines), "\n"+text+"\n") {
				t.Errorf("no help row %q", text)
			}
		}
	}
	tree, diff := texts(TreeHelpFor(false, false, true)), texts(DiffHelp(true))
	for _, want := range []string{"open the entry's menu, to view, open, extract and more", "filter by name\n"} {
		if !strings.Contains(tree, want) {
			t.Errorf("tree's help without %q:\n%s", want, tree)
		}
	}
	for _, unwanted := range []string{"next difference", "identical entries", "choose what to compare", "Comparison marks", "Tab"} {
		if strings.Contains(tree, unwanted) {
			t.Errorf("tree's help with %q:\n%s", unwanted, tree)
		}
	}
	if !strings.Contains(diff, "open the file's menu, to edit, open, extract and more") || !strings.Contains(diff, "return to the tree") {
		t.Errorf("file view's help:\n%s", diff)
	}
	for _, unwanted := range []string{"next change", "full file", "Comparison marks"} {
		if strings.Contains(diff, unwanted) {
			t.Errorf("file view's help with %q:\n%s", unwanted, diff)
		}
	}
	// The note names v, the key of the menu's View.
	if got := moreChanges(80, true); got != "··· more lines, Enter v shows all ···" {
		t.Errorf("moreChanges %q", got)
	}
	if got := moreChanges(30, true); got != "··· Enter v shows all ···" {
		t.Errorf("moreChanges in a narrow pane %q", got)
	}
}
