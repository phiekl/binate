// SPDX-FileCopyrightText: 2026 Philip Eklöf
//
// SPDX-License-Identifier: MIT

package app

import (
	"os"
	"slices"
	"testing"

	"pxy.se/go/binate/internal/colors"
	"pxy.se/go/binate/internal/diff"
	"pxy.se/go/binate/internal/files"
	"pxy.se/go/binate/internal/scan"
	"pxy.se/go/binate/internal/source"
	"pxy.se/go/binate/internal/term"
)

// TestSingleTreeKeys checks that a tree shown on its own ignores the keys
// for comparing. These open the Compare popup, show identical entries,
// jump between differences and switch the filter's mode.
func TestSingleTreeKeys(t *testing.T) {
	left := writeTestFiles(t, map[string]string{"a": "a", "b": "b"})
	a := testApp(100, 40)
	ts := NewTreeScreen(a, TreeConfig{Styles: colors.Default(), Left: source.Disk(left), Right: source.Nothing(os.DevNull), Single: true})
	a.Main = ts
	ts.scan.Wait()
	ts.Draw(term.NewScreen(100, 40))
	for _, k := range []term.Key{term.Rune('c'), term.Rune('*'), term.Rune('n'), term.Rune('N'), {Code: term.KeyDown, Shift: true}} {
		if ts.Key(k) {
			t.Errorf("%+v means something", k)
		}
	}
	if ts.compare != nil || ts.model.ShowSame || ts.message != "" {
		t.Errorf("compare %v, ShowSame %v, message %q", ts.compare, ts.model.ShowSame, ts.message)
	}
	ts.Key(term.Rune('F'))
	ts.Key(term.Key{Code: term.KeyTab})
	if ts.filter == nil || ts.filter.DiffsOnly {
		t.Errorf("Tab switched the filter's mode: %+v", ts.filter)
	}
}

// TestSingleRefusals checks that when a side is shown on its own, the
// messages about what can't be done talk about the entry, not about the
// left side.
func TestSingleRefusals(t *testing.T) {
	one := func(k scan.Kind) *scan.Node { return &scan.Node{L: scan.Side{Kind: k}} }
	if got, want := whyNotOpened(one(scan.Symlink), true), []string{"Only regular files can be opened (this is a symlink)."}; !slices.Equal(got, want) {
		t.Errorf("whyNotOpened %q, want %q", got, want)
	}
	if got := whyNotOpened(one(scan.File), true); got != nil {
		t.Errorf("whyNotOpened of a file %q", got)
	}
	if got, want := whyNotOpenable(one(scan.FIFO), true), []string{"Only directories and archives can be opened (this is a FIFO)."}; !slices.Equal(got, want) {
		t.Errorf("whyNotOpenable %q, want %q", got, want)
	}
	for _, tt := range []struct {
		err  error
		want string
	}{
		{&sideError{single: true, err: diff.ErrBinary}, "Only UTF-8 encoded text files can be opened."},
		{&sideError{single: true, err: diff.ErrTooLarge}, "Only files up to 10 MiB can be opened."},
		{&sideError{single: true, err: files.ErrNotRegular}, "The file is no longer a regular file."},
	} {
		if got := errorText(tt.err); got != tt.want {
			t.Errorf("errorText(%v) = %q, want %q", tt.err, got, tt.want)
		}
	}
	a := &App{HasEditor: true}
	for _, tt := range []struct {
		why  string
		want []string
	}{
		{"a directory", []string{"This is a directory."}},
		{inArchive, []string{"Files in archives can't be edited."}},
		{notOnDisk, []string{"Files in git revisions can't be edited."}},
		{inIndex, []string{"Files in the git index can't be edited."}},
	} {
		e, got := a.Edit([2]EditSide{{Why: tt.why}, {Why: "missing"}}, "", true, nil)
		if e != nil || !slices.Equal(got, tt.want) {
			t.Errorf("%q: %v, %q, want %q", tt.why, e, got, tt.want)
		}
	}
	if _, got := (&App{}).Edit([2]EditSide{{}, {Why: "missing"}}, "", true, nil); len(got) != 1 || got[0] != "Environment variable VISUAL or EDITOR must be set." {
		t.Errorf("without an editor: %q", got)
	}
	title, texts := warningTexts([2][]string{{"one"}}, true)
	if title != "Warning" || !slices.Equal(texts, []string{"one"}) {
		t.Errorf("warnings %q, %q", title, texts)
	}
}
