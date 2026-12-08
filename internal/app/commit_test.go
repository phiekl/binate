// SPDX-FileCopyrightText: 2026 Philip Eklöf
//
// SPDX-License-Identifier: MIT

package app

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"pxy.se/go/binate/internal/colors"
	"pxy.se/go/binate/internal/source"
	"pxy.se/go/binate/internal/term"
	"pxy.se/go/binate/internal/view"
)

// fakeChanges is a root with a history whose changes are shown as their
// IDs.
type fakeChanges struct {
	source.Disk
}

func (fakeChanges) HasHistory() bool { return true }
func (fakeChanges) LastChange(context.Context, string) (source.Change, error) {
	return source.Change{}, nil
}
func (fakeChanges) RepoPath(rel string) (string, bool) { return rel, true }
func (fakeChanges) ShowChange(id string) (string, error) {
	return "commit " + id + "\n", nil
}
func (fakeChanges) ChangeStat(_ context.Context, id string) (func(int) []string, error) {
	switch id {
	case "bad":
		return nil, errors.New("no stat")
	case "empty":
		return func(int) []string { return nil }, nil
	}
	return func(w int) []string { return []string{fmt.Sprintf(" stat of %s at %d", id, w)} }, nil
}
func (f fakeChanges) ChangeTrees(id string) (before, after source.Root, parents int, err error) {
	if id == "trees" {
		return f.Disk, f.Disk, 1, nil
	}
	return nil, nil, 0, errors.New("no trees")
}

func TestCommitSides(t *testing.T) {
	root := fakeChanges{"/r"}
	key := changeKey{sides: [2]sideKey{{root, "f"}, {}}}
	if _, wait := commitSides(key, [2]changeResult{}, false); wait == "" {
		t.Error("no note while the commits are found")
	}
	sides, wait := commitSides(key, [2]changeResult{{ch: source.Change{ID: "c1"}}}, true)
	if wait != "" || sides[0].root == nil || sides[0].ch.ID != "c1" || sides[0].rel != "f" || sides[1].why != notInCommit {
		t.Errorf("sides %+v, note %q", sides, wait)
	}
	sides, _ = commitSides(key, [2]changeResult{{err: errors.New("broken")}}, true)
	if sides[0].root != nil || !strings.Contains(sides[0].why, "broken") {
		t.Errorf("an error's side: %+v", sides[0])
	}
	if sides, _ := commitSides(changeKey{}, [2]changeResult{}, true); sides[0].why != notInCommit || sides[1].why != notInCommit {
		t.Errorf("no history: %+v", sides)
	}
}

func TestPickCommit(t *testing.T) {
	root := fakeChanges{"/r"}
	c := func(id string) commitSide { return commitSide{root: root, ch: source.Change{ID: id}} }
	none := func(why string) commitSide { return commitSide{why: why} }
	for _, tt := range []struct {
		name   string
		sides  [2]commitSide
		ran    string // the commit run at once
		popup  []int  // the sides the popup lists
		errors []string
	}{
		{"the same", [2]commitSide{c("a"), c("a")}, "a", nil, nil},
		{"different", [2]commitSide{c("a"), c("b")}, "", []int{0, 1}, nil},
		{"left", [2]commitSide{c("a"), none("missing")}, "", []int{0}, nil},
		{"right", [2]commitSide{none(notInCommit), c("b")}, "", []int{1}, nil},
		{"neither", [2]commitSide{none(notInCommit), none(notInCommit)}, "", nil, []string{"Neither side is in a git commit."}},
		{"neither, why not differs", [2]commitSide{none(notInCommit), none("x")}, "", nil,
			[]string{"Neither side has a commit:", "The left side is " + notInCommit + ".", "The right side is x."}},
	} {
		var ran string
		p, why := pickCommit(tt.sides, "title", func(cs commitSide) { ran = cs.ch.ID })
		var listed []int
		if p != nil {
			for i := range 2 {
				if p.popup.Offers(i) {
					listed = append(listed, i)
				}
			}
		}
		if ran != tt.ran || !slices.Equal(listed, tt.popup) || (p != nil) != (tt.popup != nil) || !slices.Equal(why, tt.errors) {
			t.Errorf("%s: ran %q, popup %v listing %v, errors %q", tt.name, ran, p != nil, listed, why)
		}
	}
}

func TestCommitPickerKeys(t *testing.T) {
	s := term.NewScreen(100, 30)
	root := fakeChanges{"/r"}
	sides := [2]commitSide{{root: root, ch: source.Change{ID: "a"}}, {root: root, ch: source.Change{ID: "b"}}}
	for _, tt := range []struct {
		keys []term.Key
		ran  string
	}{
		{[]term.Key{term.Rune('h')}, "a"},
		{[]term.Key{term.Key{Code: term.KeyRight}}, "b"},
		{[]term.Key{term.Rune('j'), term.Key{Code: term.KeyEnter}}, "b"},
		{[]term.Key{term.Rune(' ')}, "a"},
		{[]term.Key{term.Rune('x'), term.Rune('m'), term.Key{Code: term.KeyEsc}}, ""},
		{[]term.Key{term.Key{Code: term.KeyEsc}}, ""},
	} {
		var ran string
		closed := 0
		p, _ := pickCommit(sides, "title", func(cs commitSide) { ran = cs.ch.ID })
		p.closed = func() { closed++ }
		for i, k := range tt.keys {
			if open := p.Key(s, k); open != (i < len(tt.keys)-1) {
				t.Errorf("%v: open %v after %v", tt.keys, open, k)
			}
		}
		if ran != tt.ran {
			t.Errorf("%v: ran %q, want %q", tt.keys, ran, tt.ran)
		}
		// Esc, which closes the popup without a side chosen, calls
		// closed, and choosing a side doesn't.
		want := 0
		if tt.ran == "" {
			want = 1
		}
		if closed != want {
			t.Errorf("%v: closed called %d times, want %d", tt.keys, closed, want)
		}
		// The side chosen is selected, should the popup open again.
		if tt.ran != "" && sides[p.popup.Side()].ch.ID != tt.ran {
			t.Errorf("%v: side %d selected after choosing %q", tt.keys, p.popup.Side(), tt.ran)
		}
	}
}

func TestShowMessage(t *testing.T) {
	a := testApp(60, 20)
	back := false
	cv := commitView{app: a, styles: colors.Default(), back: func() { back = true }}
	root := fakeChanges{"/r"}
	cv.showMessage(commitSide{root: root, ch: source.Change{ID: "abc", Subject: "subject"}})
	ts, ok := a.Main.(*TextScreen)
	if !ok {
		t.Fatalf("Main is %T", a.Main)
	}
	if !slices.Equal(ts.view.Lines, []string{"", "commit abc"}) || ts.view.Notice != "" {
		t.Errorf("lines %q, notice %q", ts.view.Lines, ts.view.Notice)
	}
	if ts.Key(term.Rune('x')) {
		t.Error("x handled")
	}
	ts.Key(term.Rune('?'))
	if ts.help == nil {
		t.Fatal("no help")
	}
	// Esc closes Help first, then goes back.
	ts.Key(term.Key{Code: term.KeyEsc})
	if back || ts.help != nil {
		t.Error("Esc didn't close Help alone")
	}
	ts.Key(term.Key{Code: term.KeyEsc})
	if !back {
		t.Error("Esc didn't go back")
	}
	// A failure to show it is shown in the error popup.
	cv.showTrees(commitSide{root: root, ch: source.Change{ID: "abc"}})
	if a.errTitle != showFailed || a.Main != ts {
		t.Errorf("error %q, Main %T", a.errTitle, a.Main)
	}
}

func TestTextHelp(t *testing.T) {
	var keys []string
	for _, l := range view.TextHelp {
		keys = append(keys, l.Keys...)
	}
	for _, k := range []string{"j", "k", "Esc", "Ctrl+c", "gg", "G"} {
		if !slices.Contains(keys, k) {
			t.Errorf("help lacks %s", k)
		}
	}
}

func TestCommitRows(t *testing.T) {
	root := fakeChanges{"/r"}
	if !hasCommits(source.Disk("/d"), root) || hasCommits(source.Disk("/d"), nil) {
		t.Error("hasCommits wrong")
	}
	rows := commitRows(changeKey{sides: [2]sideKey{{root, "f"}, {}}}, false)
	if len(rows) != 3 || rows[0].Key != 'm' || rows[1].Key != 'd' || rows[2].Key != 's' || rows[0].Why != "" {
		t.Errorf("rows %+v", rows)
	}
	if rows := commitRows(changeKey{}, false); rows[0].Why == "" || rows[1].Why == "" || rows[2].Why == "" {
		t.Errorf("rows without a commit not dimmed: %+v", rows)
	}
	if rows := commitRows(changeKey{}, true); rows[0].Why != "Commit message needs an entry in a git commit" {
		t.Errorf("of a side shown alone, %q", rows[0].Why)
	}
}

func TestCommitBackToActions(t *testing.T) {
	a := testApp(60, 20)
	root := fakeChanges{"/r"}
	var main Screen = &TextScreen{}
	a.Main = main
	reopened := 0
	cv := commitView{
		app: a, styles: colors.Default(),
		back:   func() { a.Main = main },
		reopen: func() { reopened++ },
	}
	// Both sides last changed by the same commit: shown at once.
	var changes changeReader
	changes.app = a
	key := changeKey{sides: [2]sideKey{{root, "l"}, {root, "r"}}}
	for deadline := time.Now().Add(5 * time.Second); ; {
		p, wait := cv.start(commitActions[0], key, &changes)
		if wait == "" {
			if p != nil {
				t.Fatal("a popup for the same commit")
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the commits were not found")
		}
		time.Sleep(time.Millisecond)
	}
	ts, ok := a.Main.(*TextScreen)
	if !ok || ts == main {
		t.Fatalf("Main is %T", a.Main)
	}
	ts.Key(term.Key{Code: term.KeyEsc})
	if a.Main != main || reopened != 1 {
		t.Errorf("back to %T, Actions opened %d times", a.Main, reopened)
	}
}

func TestShowStat(t *testing.T) {
	a := testApp(60, 20)
	root := fakeChanges{"/r"}
	back := false
	cv := commitView{app: a, styles: colors.Default(), back: func() { back = true }}
	// wait returns the screen once the stat is read.
	wait := func(ts *TextScreen) {
		t.Helper()
		for deadline := time.Now().Add(5 * time.Second); ts.loaded != nil; ts.Tick() {
			if time.Now().After(deadline) {
				t.Fatal("the stat was not read")
			}
			time.Sleep(time.Millisecond)
		}
	}
	text := func(w int) string {
		scr := term.NewScreen(w, 20)
		a.Main.Draw(scr)
		return scr.String()
	}
	cv.showStat(commitSide{root: root, ch: source.Change{ID: "abc", Subject: "subject"}})
	ts := a.Main.(*TextScreen)
	if got := text(60); !strings.Contains(got, "counting") {
		t.Errorf("not counting:\n%s", got)
	}
	wait(ts)
	// The stat alone, under the commit's title and a blank line, scaled
	// to the text's width.
	for _, w := range []int{60, 40} {
		lines := strings.Split(text(w), "\n")
		if !strings.HasPrefix(lines[0], "┌ (commit) abc subject ") || lines[1] != "│"+strings.Repeat(" ", w-2)+"│" || !strings.HasPrefix(lines[2], fmt.Sprintf("│  stat of abc at %d ", w-4)) {
			t.Errorf("no stat at %d:\n%s", w, strings.Join(lines, "\n"))
		}
	}
	if strings.Contains(text(60), "commit abc\n") {
		t.Errorf("the message shown:\n%s", text(60))
	}
	ts.Key(term.Key{Code: term.KeyEsc})
	if !back {
		t.Error("Esc didn't go back")
	}
	// A commit without files says so.
	cv.showStat(commitSide{root: root, ch: source.Change{ID: "empty"}})
	wait(a.Main.(*TextScreen))
	if got := text(60); !strings.Contains(got, "│  no files changed") {
		t.Errorf("empty commit:\n%s", got)
	}
	// An error reading it is shown in the error popup.
	cv.showStat(commitSide{root: root, ch: source.Change{ID: "bad"}})
	wait(a.Main.(*TextScreen))
	if a.errTitle != showFailed || strings.Contains(text(60), "counting") {
		t.Errorf("error %q:\n%s", a.errTitle, text(60))
	}
}

// TestCommitHeader checks that a commit's screen says both sides are of
// the repository of the side whose commit it is, and that going back says
// what the screen's sides are again.
func TestCommitHeader(t *testing.T) {
	a := testApp(60, 20)
	root := fakeChanges{"/r"}
	var main Screen = &TextScreen{}
	a.Main = main
	git, dir := view.HeaderSide{Label: "(git)", Path: "/r"}, view.HeaderSide{Label: "(dir)", Path: "/d"}
	a.Header = view.Header{Sides: [2]view.HeaderSide{dir, git}, Home: "/h"}
	before := a.Header
	cv := commitView{app: a, styles: colors.Default(), back: func() { a.Main = main }}
	var changes changeReader
	changes.app = a
	key := changeKey{sides: [2]sideKey{{}, {root, "f"}}}
	var picker *commitPicker
	for deadline := time.Now().Add(5 * time.Second); ; {
		var wait string
		if picker, wait = cv.start(commitActions[0], key, &changes); wait == "" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the commit was not found")
		}
		time.Sleep(time.Millisecond)
	}
	// Only the right side has a commit, which the popup lists alone.
	if picker == nil || !picker.Key(a.screen, term.Rune('h')) {
		t.Fatal("no popup listing the right side")
	}
	picker.Key(a.screen, term.Rune('l'))
	ts, ok := a.Main.(*TextScreen)
	if !ok || ts == main {
		t.Fatalf("Main is %T", a.Main)
	}
	if want := (view.Header{Sides: [2]view.HeaderSide{git, git}, Home: "/h"}); a.Header != want {
		t.Errorf("commit's header %+v", a.Header)
	}
	ts.Key(term.Key{Code: term.KeyEsc})
	if a.Main != main || a.Header != before {
		t.Errorf("back to %T, header %+v", a.Main, a.Header)
	}
}

// TestCommitTreesHeader checks that a commit's trees have a header for
// two sides, even when they are opened from a side shown on its own. The
// trees always have two sides.
func TestCommitTreesHeader(t *testing.T) {
	a := testApp(60, 20)
	root := fakeChanges{source.Disk(t.TempDir())}
	var main Screen = &TextScreen{}
	a.Main = main
	git := view.HeaderSide{Label: "(git)", Path: "/r"}
	a.Header = view.Header{Sides: [2]view.HeaderSide{git, {Label: "(null)"}}, Home: "/h", Single: true}
	cv := commitView{app: a, styles: colors.Default(), back: func() { a.Main = main }}
	cv.showTrees(commitSide{root: root, ch: source.Change{ID: "trees"}})
	if _, ok := a.Main.(*TreeScreen); !ok {
		t.Fatalf("Main is %T", a.Main)
	}
	if want := (view.Header{Sides: [2]view.HeaderSide{git, git}, Home: "/h"}); a.Header != want {
		t.Errorf("trees' header %+v", a.Header)
	}
}
