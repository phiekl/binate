// SPDX-FileCopyrightText: 2026 Philip Eklöf
//
// SPDX-License-Identifier: MIT

package app

import (
	"archive/tar"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"pxy.se/go/binate/internal/colors"
	"pxy.se/go/binate/internal/display"
	"pxy.se/go/binate/internal/extract"
	"pxy.se/go/binate/internal/formats/archive"
	tarformat "pxy.se/go/binate/internal/formats/tar"
	"pxy.se/go/binate/internal/source"
	"pxy.se/go/binate/internal/term"
	"pxy.se/go/binate/internal/view"
)

// menuKeys returns the keys of the rows of p, in order.
func menuKeys(p *view.ActionPopup) string {
	var keys []rune
	for _, r := range p.Rows {
		keys = append(keys, r.Key)
	}
	return string(keys)
}

// selectedKey returns the key of the row selected in p, or 0 if none is.
func selectedKey(p *view.ActionPopup) rune {
	if p.Row() == view.NoSelection {
		return 0
	}
	return p.Rows[p.Row()].Key
}

// openMenuOn selects path in ts and presses Enter, failing unless the menu
// opens at once.
func openMenuOn(t *testing.T, ts *TreeScreen, path string) *view.ActionPopup {
	t.Helper()
	selectPath(t, ts, path)
	ts.Key(term.Key{Code: term.KeyEnter})
	if ts.entry.menu == nil {
		t.Fatalf("Enter on %s opened no menu", path)
	}
	return ts.entry.menu.top
}

// testExtractDir sets a's directory for extractions to a new temporary
// one, for the menu to show Extract.
func testExtractDir(t *testing.T, a *App) {
	t.Helper()
	dst := t.TempDir()
	f, err := os.Open(dst)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close() })
	a.Extract = extract.NewDir(f, dst, 0o022)
}

// TestMenuRows checks that the menu shows only the rows that apply to the
// entry, in the menu's order, and the row selected when it opens. That is Diff
// on a pair of files, Open on a directory, Edit when only that applies,
// and none on a pair of symlinks.
func TestMenuRows(t *testing.T) {
	left := writeTestFiles(t, map[string]string{"f": "1", "dir/x": "1", "mixed": "1"})
	right := writeTestFiles(t, map[string]string{"f": "2", "dir/x": "2"})
	for _, root := range []string{left, right} {
		if err := os.Symlink("target", filepath.Join(root, "link")); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink("target", filepath.Join(right, "mixed")); err != nil {
		t.Fatal(err)
	}
	a := testApp(100, 40)
	a.HasEditor = true
	testExtractDir(t, a)
	ts := openTree(t, a, source.Disk(left), source.Disk(right))
	ts.Key(term.Rune('*'))
	for _, tc := range []struct {
		path, rows string
		want       rune
	}{{"f", "deoxa", 'd'}, {"dir", "ox", 'o'}, {"mixed", "eoxa", 'e'}, {"link", "x", 0}} {
		p := openMenuOn(t, ts, tc.path)
		if got := menuKeys(p); got != tc.rows {
			t.Errorf("%s: rows %q, want %q", tc.path, got, tc.rows)
		}
		if got := selectedKey(p); got != tc.want {
			t.Errorf("%s: row %q selected, want %q", tc.path, got, tc.want)
		}
		if got := display.String(p.Lines[0].Path); got != tc.path {
			t.Errorf("%s: menu titled %q", tc.path, got)
		}
		ts.Key(term.Key{Code: term.KeyEsc})
		if ts.entry.menu != nil {
			t.Fatalf("%s: Esc left the menu open", tc.path)
		}
	}
	// The menu is titled with the entry's path from the top.
	ts.scan.Lock()
	ts.model.Reveal(ts.scan.Root.Find("dir/x"))
	ts.scan.Unlock()
	if got := display.String(openMenuOn(t, ts, "dir/x").Lines[0].Path); got != "dir/x" {
		t.Errorf("the menu on dir/x titled %q", got)
	}
	ts.Key(term.Key{Code: term.KeyEsc})

	// Without an editor, Edit is left out, and the menu on a file opposite
	// a symlink has no row selected. Enter then does nothing, until j
	// selects the first row.
	a.HasEditor = false
	p := openMenuOn(t, ts, "mixed")
	if got := menuKeys(p); got != "oxa" || p.Row() != view.NoSelection {
		t.Fatalf("without an editor: rows %q, row %d selected", got, p.Row())
	}
	ts.Key(term.Key{Code: term.KeyEnter})
	if ts.entry.menu == nil || ts.entry.menu.sub != nil || a.errTitle != "" {
		t.Fatalf("Enter with no row selected: menu %v, popup %q", ts.entry.menu, a.errTitle)
	}
	ts.Key(term.Rune('j'))
	if got := selectedKey(p); got != 'o' {
		t.Errorf("j selected %q, want o", got)
	}
	ts.Key(term.Key{Code: term.KeyEsc})
	// The other keys that move through a list select the first or the last
	// row too when no row is selected.
	for _, tc := range []struct {
		name string
		key  term.Key
		want rune
	}{
		{"PgDn", term.Key{Code: term.KeyPgDn}, 'o'},
		{"PgUp", term.Key{Code: term.KeyPgUp}, 'a'},
		{"Home", term.Key{Code: term.KeyHome}, 'o'},
		{"End", term.Key{Code: term.KeyEnd}, 'a'},
		{"G", term.Rune('G'), 'a'},
	} {
		p = openMenuOn(t, ts, "mixed")
		ts.Key(tc.key)
		if got := selectedKey(p); got != tc.want {
			t.Errorf("%s selected %q, want %q", tc.name, got, tc.want)
		}
		ts.Key(term.Key{Code: term.KeyEsc})
	}
	// k selects the last row. Outside git mode, the menu has no Git row,
	// and gg goes to the first row.
	p = openMenuOn(t, ts, "mixed")
	ts.Key(term.Rune('k'))
	if got := selectedKey(p); got != 'a' {
		t.Errorf("k selected %q, want a", got)
	}
	ts.Key(term.Rune('g'))
	ts.Key(term.Rune('g'))
	if got := selectedKey(p); ts.entry.menu == nil || got != 'o' {
		t.Errorf("gg selected %q, want o", got)
	}
	// A row's key still works, and a key without a row does nothing.
	ts.Key(term.Rune('d'))
	if ts.entry.menu == nil || ts.entry.menu.sub != nil || a.errTitle != "" {
		t.Errorf("d without a Diff row: menu %v, popup %q", ts.entry.menu, a.errTitle)
	}
	ts.Key(term.Rune('a'))
	if ts.entry.menu == nil || ts.entry.menu.sub == nil || ts.entry.menu.subKey != 'a' {
		t.Errorf("a did not open the Actions submenu: %v", ts.entry.menu)
	}
	ts.Key(term.Key{Code: term.KeyEsc})
	ts.Key(term.Key{Code: term.KeyEsc})

	// Diff opens the diff view, as Enter did before.
	openMenuOn(t, ts, "f")
	ts.Key(term.Key{Code: term.KeyEnter})
	if _, ok := a.Main.(*DiffScreen); !ok || ts.entry.menu != nil {
		t.Errorf("Enter on Diff shows %T, menu %v", a.Main, ts.entry.menu)
	}
}

// TestMenuEmpty checks that when no row applies to the entry, no menu
// opens and the status bar says so.
func TestMenuEmpty(t *testing.T) {
	left, right := t.TempDir(), t.TempDir()
	for _, root := range []string{left, right} {
		if err := os.Symlink("target", filepath.Join(root, "link")); err != nil {
			t.Fatal(err)
		}
	}
	// Without an editor and with extracting off, nothing can be done with
	// a pair of symlinks.
	a := testApp(80, 24)
	ts := openTree(t, a, source.Disk(left), source.Disk(right))
	ts.Key(term.Rune('*'))
	selectPath(t, ts, "link")
	a.key(term.Key{Code: term.KeyEnter})
	if ts.entry.menu != nil || a.errTitle != "" || a.Main != Screen(ts) || ts.message != "nothing can be done with this entry" {
		t.Errorf("menu %v, popup %q, main %T, status %q", ts.entry.menu, a.errTitle, a.Main, ts.message)
	}
}

// TestMenuSubmenus checks that the Actions and Git submenus list their
// rows sorted by key, that Esc goes back from them to the menu with its
// selection kept, and that going back from a commit shown opens the Git
// submenu again.
func TestMenuSubmenus(t *testing.T) {
	left := writeTestFiles(t, map[string]string{"f": "1"})
	right := writeTestFiles(t, map[string]string{"f": "2"})
	a := testApp(100, 40)
	ts := openTree(t, a, fakeChanges{source.Disk(left)}, fakeChanges{source.Disk(right)})
	p := openMenuOn(t, ts, "f")
	if got := menuKeys(p); got != "doga" {
		t.Errorf("rows in git mode %q, want doga", got)
	}
	// Git and Actions open submenus, which marks them.
	for i, r := range p.Rows {
		if r.Submenu != (i >= 2) {
			t.Errorf("row %+v marked %v", r, r.Submenu)
		}
	}
	for _, tc := range []struct {
		key         rune
		title, rows string
	}{{'a', view.ActionsTitle, "235"}, {'g', gitTitle, "dms"}} {
		ts.Key(term.Rune(tc.key))
		sub := ts.entry.menu.sub
		if sub == nil || display.String(sub.Lines[0].Path) != tc.title || menuKeys(sub) != tc.rows {
			t.Fatalf("%c: submenu %+v, want %s listing %s", tc.key, sub, tc.title, tc.rows)
		}
		ts.Key(term.Key{Code: term.KeyEsc})
		if ts.entry.menu == nil || ts.entry.menu.sub != nil || selectedKey(ts.entry.menu.top) != tc.key {
			t.Fatalf("Esc in the %s submenu: menu %v", tc.title, ts.entry.menu)
		}
	}
	ts.Key(term.Key{Code: term.KeyEsc})

	// The commits are found in the background, which the status bar says
	// until they are.
	for deadline := time.Now().Add(5 * time.Second); ; {
		ts.Key(term.Key{Code: term.KeyEnter})
		ts.Key(term.Rune('g'))
		ts.Key(term.Rune('m'))
		if _, ok := a.Main.(*TextScreen); ok {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("no commit shown: %q", ts.message)
		}
		time.Sleep(time.Millisecond)
	}
	if ts.entry.menu != nil {
		t.Error("the menu stayed open over the commit")
	}
	a.Main.Key(term.Key{Code: term.KeyEsc})
	if a.Main != Screen(ts) || ts.entry.menu == nil || ts.entry.menu.sub == nil || ts.entry.menu.subKey != 'g' {
		t.Errorf("back from the commit: %T, menu %v", a.Main, ts.entry.menu)
	}
}

// slowChanges is a root with a history whose lookups of the last change
// wait until release is closed.
type slowChanges struct {
	fakeChanges
	release chan struct{}
}

func (c slowChanges) LastChange(ctx context.Context, rel string) (source.Change, error) {
	select {
	case <-c.release:
	case <-ctx.Done():
		return source.Change{}, ctx.Err()
	}
	return c.fakeChanges.LastChange(ctx, rel)
}

// noChanges is a root with a history in which no entry has a commit.
type noChanges struct {
	fakeChanges
}

func (noChanges) LastChange(context.Context, string) (source.Change, error) {
	return source.Change{}, errors.New("no commit")
}

// TestMenuGit checks that in git mode, the menu shows Git while the commit
// that last changed the entry is looked up, and that choosing a commit
// action then says so. It also checks that Git is left out for an entry in
// no git commit, and once the lookup has found no commit.
func TestMenuGit(t *testing.T) {
	left := writeTestFiles(t, map[string]string{"f": "1"})
	right := writeTestFiles(t, map[string]string{"f": "2", "only": "2"})
	a := testApp(100, 40)
	release := make(chan struct{})
	defer close(release)
	// The left side alone has a history, and the entry "only" is on the
	// right side alone.
	ts := openTree(t, a, slowChanges{fakeChanges{source.Disk(left)}, release}, source.Disk(right))
	if got := menuKeys(openMenuOn(t, ts, "only")); got != "doa" {
		t.Errorf("rows of an entry in no git commit %q, want doa", got)
	}
	ts.Key(term.Key{Code: term.KeyEsc})
	if got := menuKeys(openMenuOn(t, ts, "f")); got != "doga" {
		t.Errorf("rows while the commit is looked up %q, want doga", got)
	}
	ts.Key(term.Rune('g'))
	ts.Key(term.Rune('m'))
	if want := "still finding the commit that last changed it"; ts.entry.menu != nil || ts.message != want {
		t.Errorf("m while the commit is looked up: menu %v, status %q", ts.entry.menu, ts.message)
	}

	ts = openTree(t, a, noChanges{fakeChanges{source.Disk(left)}}, source.Disk(right))
	selectPath(t, ts, "f")
	ts.scan.Lock()
	ckey := ts.changeKey(ts.scan.Root.Find("f"))
	ts.scan.Unlock()
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(time.Millisecond) {
		if _, done := ts.changes.read(ckey); done {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the lookup did not end")
		}
	}
	if got := menuKeys(openMenuOn(t, ts, "f")); got != "doa" {
		t.Errorf("rows once no commit was found %q, want doa", got)
	}
}

// TestMenuSingle checks that when a side is shown on its own, the row of
// the diff view is named View, with the key v, which opens it, while d
// does nothing.
func TestMenuSingle(t *testing.T) {
	left := writeTestFiles(t, map[string]string{"f": "1"})
	a := testApp(100, 40)
	ts := NewTreeScreen(a, TreeConfig{Styles: colors.Default(), Left: source.Disk(left), Right: source.Nothing(os.DevNull), Single: true})
	a.Main = ts
	ts.scan.Wait()
	p := openMenuOn(t, ts, "f")
	if r := p.Rows[p.Row()]; r.Key != 'v' || r.Name != "View" || p.Lines[p.Selected].Name != "View" {
		t.Errorf("selected row %+v, want View", r)
	}
	ts.Key(term.Rune('d'))
	if ts.entry.menu == nil || a.Main != Screen(ts) {
		t.Fatalf("d in the menu: menu %v, %T", ts.entry.menu, a.Main)
	}
	ts.Key(term.Rune('v'))
	if _, ok := a.Main.(*DiffScreen); !ok || ts.entry.menu != nil {
		t.Errorf("v in the menu shows %T, menu %v", a.Main, ts.entry.menu)
	}
}

// TestMenuEntryChanged checks that a row chosen in a menu whose entry was
// hidden by a recheck, as files made identical are, acts on no other
// entry, neither Diff on the file selected instead nor a checksum from
// the Actions submenu on the directory selected instead. It also checks
// that a row that no longer applies to the entry does nothing. In each
// case the menu closes and the status bar says why.
func TestMenuEntryChanged(t *testing.T) {
	// changed opens a tree comparing files, writes content to path on the
	// right once the menu is open on path, and compares the entry again,
	// as after an edit, before pressing keys.
	changed := func(files map[string]string, path, content string, keys ...rune) (*App, *TreeScreen) {
		t.Helper()
		left := writeTestFiles(t, files)
		right := t.TempDir()
		for name := range files {
			if err := os.MkdirAll(filepath.Dir(filepath.Join(right, name)), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(right, name), []byte("2"), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		a := testApp(100, 40)
		ts := openTree(t, a, source.Disk(left), source.Disk(right))
		ts.scan.Lock()
		ts.model.Reveal(ts.scan.Root.Find(path))
		ts.scan.Unlock()
		openMenuOn(t, ts, path)
		for _, k := range keys[:len(keys)-1] {
			ts.Key(term.Rune(k))
		}
		dst := filepath.Join(right, path)
		if content == "" {
			// A file replaced by a symlink.
			if err := os.Remove(dst); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink("target", dst); err != nil {
				t.Fatal(err)
			}
		} else if err := os.WriteFile(dst, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
		ts.scan.Recheck(path)
		ts.Key(term.Rune(keys[len(keys)-1]))
		return a, ts
	}
	check := func(what string, a *App, ts *TreeScreen, message string) {
		t.Helper()
		if ts.entry.menu != nil || a.Main != Screen(ts) || a.errTitle != "" || ts.message != message {
			t.Errorf("%s: menu %v, %T, popup %q, status %q, want %q", what, ts.entry.menu, a.Main, a.errTitle, ts.message, message)
		}
	}

	// Once a is identical, it is hidden, and b is selected instead.
	a, ts := changed(map[string]string{"a": "1", "b": "1"}, "a", "1", 'd')
	check("Diff on a hidden file", a, ts, "the entry is no longer shown")

	// Once dir/x is identical, dir is selected instead, on which no action
	// can run, whether its Actions submenu opens or one of its rows runs.
	a, ts = changed(map[string]string{"dir/x": "1", "dir/y": "1"}, "dir/x", "1", 'a')
	check("Actions on a hidden file", a, ts, "the entry is no longer shown")
	a, ts = changed(map[string]string{"dir/x": "1", "dir/y": "1"}, "dir/x", "1", 'a', '2')
	check("SHA-256 on a hidden file", a, ts, "the entry is no longer shown")

	// A file now opposite a symlink can't be compared in the diff view.
	a, ts = changed(map[string]string{"f": "1"}, "f", "", 'd')
	check("Diff on a file now opposite a symlink", a, ts, "that can no longer be done with this entry")
}

// TestMenuEditEntryChanged checks that Edit chosen in the menu offers to
// edit the entry the menu was opened on, even when a recheck hides it
// after the scan's lock is released and before the editor starts, and b
// is selected instead.
func TestMenuEditEntryChanged(t *testing.T) {
	left := writeTestFiles(t, map[string]string{"a": "1", "b": "1"})
	right := writeTestFiles(t, map[string]string{"a": "2", "b": "2"})
	a := testApp(100, 40)
	a.HasEditor = true
	ts := openTree(t, a, source.Disk(left), source.Disk(right))
	openMenuOn(t, ts, "a")
	ts.entry.beforeEdit = func() {
		if err := os.WriteFile(filepath.Join(right, "a"), []byte("1"), 0o644); err != nil {
			t.Fatal(err)
		}
		ts.scan.Recheck("a")
		ts.scan.Lock()
		defer ts.scan.Unlock()
		if n := ts.model.SelectedNode(); n == nil || n.Path() != "b" {
			t.Fatalf("the recheck left %v selected, want b", n)
		}
	}
	ts.Key(term.Rune('e'))
	if ts.entry.edit == nil || ts.entry.edit.sides[0].Rel != "a" || ts.entry.edit.sides[1].Rel != "a" {
		t.Fatalf("Edit offers %+v, want a", ts.entry.edit)
	}
}

// TestSidePopupEntryChanged checks that the popups choosing which sides to
// open or to extract act on no other entry once a recheck hid theirs, as
// files made identical are, and the parent directory is selected instead.
// They close, and the status bar says why.
func TestSidePopupEntryChanged(t *testing.T) {
	for _, tc := range []struct {
		name, path, changed string
		keys                []rune
		open                func(*TreeScreen) bool
	}{
		{"Open", "dir/sub", "dir/sub/f", []rune{'o', 'o'}, func(ts *TreeScreen) bool { return ts.entry.opener != nil }},
		{"Extract", "dir/x", "dir/x", []rune{'x', 'x'}, func(ts *TreeScreen) bool { return ts.entry.extractor != nil }},
	} {
		left := writeTestFiles(t, map[string]string{"dir/sub/f": "1", "dir/x": "1", "dir/y": "1"})
		right := writeTestFiles(t, map[string]string{"dir/sub/f": "2", "dir/x": "2", "dir/y": "2"})
		a := testApp(100, 40)
		testExtractDir(t, a)
		ts := openTree(t, a, source.Disk(left), source.Disk(right))
		ts.scan.Lock()
		ts.model.Reveal(ts.scan.Root.Find(tc.path))
		ts.scan.Unlock()
		openMenuOn(t, ts, tc.path)
		ts.Key(term.Rune(tc.keys[0]))
		if !tc.open(ts) {
			t.Fatalf("%s: no popup choosing the sides", tc.name)
		}
		// Made identical, the entry is hidden, and dir is selected.
		if err := os.WriteFile(filepath.Join(right, tc.changed), []byte("1"), 0o644); err != nil {
			t.Fatal(err)
		}
		ts.scan.Recheck(tc.changed)
		ts.Key(term.Rune(tc.keys[1]))
		if tc.open(ts) || ts.entry.extracting != nil || a.Main != Screen(ts) || ts.message != entryGone {
			t.Errorf("%s: popup %v, extracting %v, %T, status %q", tc.name, tc.open(ts), ts.entry.extracting, a.Main, ts.message)
		}
	}
}

// tarDetector reports whether f is a tar archive. It looks at the first
// bytes of f, as the child does for every format (see ArchiveDetector).
func tarDetector(f io.Reader, _ <-chan struct{}) (bool, error) {
	ok, _ := tarformat.Detect(f)
	return ok, nil
}

// waitMenu calls Tick on ts until the menu opens, which it does once the
// entry's files have been read. It fails if the menu doesn't open.
func waitMenu(t *testing.T, ts *TreeScreen) *view.ActionPopup {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); ts.entry.menu == nil; {
		if time.Now().After(deadline) || ts.entry.detecting == nil && ts.entry.menu == nil {
			t.Fatal("the menu did not open")
		}
		ts.Tick()
		time.Sleep(time.Millisecond)
	}
	return ts.entry.menu.top
}

// TestMenuArchive checks that the menu on a file that starts as an archive
// does selects Open. On a file that is no archive, it checks that the menu
// selects Diff and leaves Open out. On a file whose start the detector
// can't tell, as of a stream over the dictionary limit, it checks that the
// menu shows Open, for opening it to say why it fails, and selects Diff.
func TestMenuArchive(t *testing.T) {
	// Named without .tar, as the name tells nothing.
	left := writeTestFiles(t, map[string]string{"arc": testTar(t), "f": "1", "limited": "L1"})
	right := writeTestFiles(t, map[string]string{"f": "2", "limited": "L2"})
	a := testApp(100, 40)
	a.IsArchive = func(f source.File, stop <-chan struct{}) (bool, error) {
		data, err := io.ReadAll(f)
		if err != nil {
			return false, err
		}
		if bytes.HasPrefix(data, []byte("L")) {
			return false, errors.New("the dictionary is over the limit")
		}
		return tarDetector(bytes.NewReader(data), stop)
	}
	ts := openTree(t, a, source.Disk(left), source.Disk(right))
	for _, tc := range []struct {
		path, rows string
		want       rune
	}{{"arc", "doa", 'o'}, {"f", "da", 'd'}, {"limited", "doa", 'd'}} {
		selectPath(t, ts, tc.path)
		ts.Key(term.Key{Code: term.KeyEnter})
		p := waitMenu(t, ts)
		if got := selectedKey(p); got != tc.want {
			t.Errorf("%s: row %q selected, want %q", tc.path, got, tc.want)
		}
		if got := menuKeys(p); got != tc.rows {
			t.Errorf("%s: rows %q, want %q", tc.path, got, tc.rows)
		}
		ts.Key(term.Key{Code: term.KeyEsc})
	}
}

// testTar returns a tar archive holding a file.
func testTar(t *testing.T) string {
	t.Helper()
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	if err := tw.WriteHeader(&tar.Header{Name: "x", Mode: 0o644, Size: 1, Typeflag: tar.TypeReg}); err != nil {
		t.Fatal(err)
	}
	if _, err := tw.Write([]byte("x")); err != nil {
		t.Fatal(err)
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.String()
}

// TestMenuOpenArchiveSide checks that Open, chosen in the menu on an
// archive opposite a file that is no archive, selects the archive's side
// in the popup choosing which sides to open, as opening the other would
// fail. With an archive on both sides, it checks that both are selected.
func TestMenuOpenArchiveSide(t *testing.T) {
	arc := testTar(t)
	left := writeTestFiles(t, map[string]string{"a": arc, "b": "text", "c": arc})
	right := writeTestFiles(t, map[string]string{"a": "text", "b": arc, "c": arc + "x"})
	a := testApp(100, 40)
	a.IsArchive = func(f source.File, stop <-chan struct{}) (bool, error) {
		return tarDetector(f, stop)
	}
	ts := openTree(t, a, source.Disk(left), source.Disk(right))
	for _, tc := range []struct {
		path string
		want int
	}{{"a", 0}, {"b", 1}, {"c", view.BothSides}} {
		selectPath(t, ts, tc.path)
		ts.Key(term.Key{Code: term.KeyEnter})
		if got := selectedKey(waitMenu(t, ts)); got != 'o' {
			t.Fatalf("%s: row %q selected, want o", tc.path, got)
		}
		ts.Key(term.Key{Code: term.KeyEnter})
		if ts.entry.opener == nil {
			t.Fatalf("%s: no popup choosing the sides", tc.path)
		}
		if got := ts.entry.opener.Side(); got != tc.want {
			t.Errorf("%s: side %d selected, want %d", tc.path, got, tc.want)
		}
		ts.Key(term.Key{Code: term.KeyEsc})
	}
}

// TestMenuDirOppositeFile checks that the menu on a directory opposite a
// file reads the file and selects Open. Open then selects the directory
// alone in the popup asking which sides to open when the file is no
// archive, or when its start can't be told, as opening it would fail, and
// both sides when it is an archive.
func TestMenuDirOppositeFile(t *testing.T) {
	left := writeTestFiles(t, map[string]string{"plain/x": "1", "arc/x": "1", "big/x": "1"})
	right := writeTestFiles(t, map[string]string{"plain": "text", "arc": testTar(t), "big": "big"})
	a := testApp(100, 40)
	read := 0
	a.IsArchive = func(f source.File, stop <-chan struct{}) (bool, error) {
		read++
		if info, err := f.Stat(); err == nil && info.Name() == "big" {
			return false, errors.New("the dictionary is over the limit")
		}
		return tarDetector(f, stop)
	}
	ts := openTree(t, a, source.Disk(left), source.Disk(right))
	for _, tc := range []struct {
		path string
		want int
	}{{"plain", 0}, {"arc", view.BothSides}, {"big", 0}} {
		read = 0
		selectPath(t, ts, tc.path)
		ts.Key(term.Key{Code: term.KeyEnter})
		if got := selectedKey(waitMenu(t, ts)); got != 'o' || read != 1 {
			t.Fatalf("%s: row %q selected, %d files read", tc.path, got, read)
		}
		ts.Key(term.Key{Code: term.KeyEnter})
		if ts.entry.opener == nil {
			t.Fatalf("%s: no popup choosing the sides", tc.path)
		}
		if got := ts.entry.opener.Side(); got != tc.want {
			t.Errorf("%s: side %d selected, want %d", tc.path, got, tc.want)
		}
		ts.Key(term.Key{Code: term.KeyEsc})
	}
}

// TestMenuOpenKindChanged checks that the menu forgets what it found
// about a side's file once a recheck finds that the side's type has
// changed, both while the menu is open and while the files are still read,
// and keeps what it found about the other side. When the plain file
// opposite a directory becomes a directory, Open selects both sides rather
// than the left directory alone. When the archive opposite a plain file
// becomes a directory, Open selects that directory alone, as the plain
// file still fails to open.
func TestMenuOpenKindChanged(t *testing.T) {
	arc := testTar(t)
	for _, tc := range []struct {
		name        string
		left, right map[string]string
		want        int
	}{
		{"file opposite a directory", map[string]string{"mixed/x": "1"}, map[string]string{"mixed": "text"}, view.BothSides},
		{"archive opposite a file", map[string]string{"mixed": "text"}, map[string]string{"mixed": arc}, 1},
	} {
		for _, whileReading := range []bool{false, true} {
			name := fmt.Sprintf("%s, while reading %v", tc.name, whileReading)
			left, right := writeTestFiles(t, tc.left), writeTestFiles(t, tc.right)
			a := testApp(100, 40)
			// The detector has the first file open once started is closed,
			// and reads it once release is.
			started, release := make(chan struct{}), make(chan struct{})
			var once sync.Once
			a.IsArchive = func(f source.File, stop <-chan struct{}) (bool, error) {
				once.Do(func() { close(started) })
				<-release
				return tarDetector(f, stop)
			}
			ts := openTree(t, a, source.Disk(left), source.Disk(right))
			toDir := func() {
				p := filepath.Join(right, "mixed")
				if err := os.Remove(p); err != nil {
					t.Fatal(err)
				}
				if err := os.MkdirAll(filepath.Join(p, "x"), 0o755); err != nil {
					t.Fatal(err)
				}
				ts.scan.Recheck("mixed")
			}
			selectPath(t, ts, "mixed")
			ts.Key(term.Key{Code: term.KeyEnter})
			<-started
			if whileReading {
				toDir()
			}
			close(release)
			if got := selectedKey(waitMenu(t, ts)); got != 'o' {
				t.Fatalf("%s: row %q selected, want o", name, got)
			}
			if !whileReading {
				toDir()
			}
			ts.Key(term.Key{Code: term.KeyEnter})
			if ts.entry.opener == nil {
				t.Fatalf("%s: no popup choosing the sides, status %q", name, ts.message)
			}
			if got := ts.entry.opener.Side(); got != tc.want {
				t.Errorf("%s: side %d selected, want %d", name, got, tc.want)
			}
		}
	}
}

// TestMenuKeysQueued checks that the keys pressed while the entry's files
// are read are handled once the menu opens, as Enter then d typed quickly
// opens the diff view.
func TestMenuKeysQueued(t *testing.T) {
	left := writeTestFiles(t, map[string]string{"f": "1"})
	right := writeTestFiles(t, map[string]string{"f": "2"})
	a := testApp(100, 40)
	release := make(chan struct{})
	a.IsArchive = func(source.File, <-chan struct{}) (bool, error) {
		<-release
		return false, nil
	}
	ts := openTree(t, a, source.Disk(left), source.Disk(right))
	selectPath(t, ts, "f")
	a.key(term.Key{Code: term.KeyEnter})
	a.key(term.Rune('d'))
	if ts.entry.detecting == nil || ts.entry.menu != nil || a.Main != Screen(ts) {
		t.Fatalf("before the files are read: detecting %v, menu %v, %T", ts.entry.detecting, ts.entry.menu, a.Main)
	}
	close(release)
	for deadline := time.Now().Add(5 * time.Second); a.Main == Screen(ts); {
		if time.Now().After(deadline) {
			t.Fatalf("d was not handled: detecting %v, menu %v", ts.entry.detecting, ts.entry.menu)
		}
		ts.Tick()
		time.Sleep(time.Millisecond)
	}
	if _, ok := a.Main.(*DiffScreen); !ok || ts.entry.menu != nil {
		t.Errorf("Enter then d shows %T, menu %v", a.Main, ts.entry.menu)
	}
}

// TestMenuQuitWhileDetecting checks that Ctrl+c while the entry's files
// are read shows the quit prompt and drops the menu and the keys queued
// before it. A queued x would otherwise reach the prompt and quit.
func TestMenuQuitWhileDetecting(t *testing.T) {
	left := writeTestFiles(t, map[string]string{"f": "1"})
	right := writeTestFiles(t, map[string]string{"f": "2"})
	a := testApp(100, 40)
	release := make(chan struct{})
	a.IsArchive = func(source.File, <-chan struct{}) (bool, error) {
		<-release
		return false, nil
	}
	ts := openTree(t, a, source.Disk(left), source.Disk(right))
	selectPath(t, ts, "f")
	a.key(term.Key{Code: term.KeyEnter})
	a.key(term.Rune('x'))
	a.key(term.Ctrl('c'))
	close(release)
	ts.Tick()
	if a.quit || !a.confirming || ts.entry.detecting != nil || ts.entry.menu != nil {
		t.Errorf("after Enter, x and Ctrl+c: quit %v, prompt %v, detecting %v, menu %v", a.quit, a.confirming, ts.entry.detecting, ts.entry.menu)
	}
}

// TestMenuDetectStopped checks that when reading the entry's files takes
// long, the status bar says so. It also checks that Esc stops the reading,
// and that neither the menu nor the keys queued meanwhile are handled.
func TestMenuDetectStopped(t *testing.T) {
	left := writeTestFiles(t, map[string]string{"f": "1"})
	right := writeTestFiles(t, map[string]string{"f": "2"})
	a := testApp(100, 40)
	stopped := make(chan struct{})
	var once sync.Once
	a.IsArchive = func(_ source.File, stop <-chan struct{}) (bool, error) {
		<-stop
		once.Do(func() { close(stopped) })
		return false, nil
	}
	ts := openTree(t, a, source.Disk(left), source.Disk(right))
	selectPath(t, ts, "f")
	ts.Key(term.Key{Code: term.KeyEnter})
	if ts.entry.detecting == nil || ts.entry.menu != nil {
		t.Fatalf("detecting %v, menu %v", ts.entry.detecting, ts.entry.menu)
	}
	for deadline := time.Now().Add(5 * time.Second); ts.message != detectNote; {
		if time.Now().After(deadline) {
			t.Fatalf("status %q, want %q", ts.message, detectNote)
		}
		ts.Tick()
		time.Sleep(time.Millisecond)
	}
	ts.Key(term.Rune('j'))
	if ts.entry.detecting == nil || len(ts.entry.detecting.queue) != 1 || ts.model.SelectedNode().Path() != "f" {
		t.Error("j was not queued while the files were read")
	}
	ts.Key(term.Key{Code: term.KeyEsc})
	select {
	case <-stopped:
	case <-time.After(5 * time.Second):
		t.Fatal("Esc did not stop detecting")
	}
	ts.Tick()
	if ts.entry.detecting != nil || ts.entry.menu != nil || ts.message != "" || ts.model.SelectedNode().Path() != "f" {
		t.Errorf("after Esc: detecting %v, menu %v, status %q", ts.entry.detecting, ts.entry.menu, ts.message)
	}
}

// openDiff opens the diff view on the entry at path of ts, from Diff in
// its menu, and returns it, failing unless it opens.
func openDiff(t *testing.T, ts *TreeScreen, path string) *DiffScreen {
	t.Helper()
	selectPath(t, ts, path)
	ts.Key(term.Key{Code: term.KeyEnter})
	waitMenu(t, ts)
	ts.Key(term.Rune('d'))
	d, ok := ts.app.Main.(*DiffScreen)
	if !ok {
		t.Fatalf("Diff in the menu on %s shows %T", path, ts.app.Main)
	}
	return d
}

// diffMenu presses Enter in d and returns the menu once it opens, which
// it does once the entry's files have been read. It fails if the menu
// doesn't open.
func diffMenu(t *testing.T, d *DiffScreen) *view.ActionPopup {
	t.Helper()
	d.Key(term.Key{Code: term.KeyEnter})
	for deadline := time.Now().Add(5 * time.Second); d.entry.menu == nil; {
		if time.Now().After(deadline) || d.entry.detecting == nil && d.entry.menu == nil {
			t.Fatalf("Enter in the diff view opened no menu: status %q", d.view.Notice)
		}
		d.Tick()
		time.Sleep(time.Millisecond)
	}
	return d.entry.menu.top
}

// TestDiffMenu checks that Enter in the diff view opens the menu of the
// entry whose files it shows, as in the tree but without Diff. It selects
// Open on an archive, and otherwise Edit, not Diff. d then does nothing,
// and Esc closes the menu, back to the diff view. When a side is shown on
// its own, View is left out too.
func TestDiffMenu(t *testing.T) {
	arc := testTar(t)
	left := writeTestFiles(t, map[string]string{"arc": arc, "f": "1"})
	right := writeTestFiles(t, map[string]string{"arc": arc + "x", "f": "2"})
	a := testApp(100, 40)
	a.HasEditor = true
	testExtractDir(t, a)
	a.IsArchive = func(f source.File, stop <-chan struct{}) (bool, error) {
		return tarDetector(f, stop)
	}
	ts := openTree(t, a, fakeChanges{source.Disk(left)}, fakeChanges{source.Disk(right)})
	for _, tc := range []struct {
		path, rows string
		want       rune
	}{{"arc", "eoxga", 'o'}, {"f", "exga", 'e'}} {
		d := openDiff(t, ts, tc.path)
		p := diffMenu(t, d)
		if got := menuKeys(p); got != tc.rows {
			t.Errorf("%s: rows %q, want %q", tc.path, got, tc.rows)
		}
		if got := selectedKey(p); got != tc.want {
			t.Errorf("%s: row %q selected, want %q", tc.path, got, tc.want)
		}
		d.Key(term.Rune('d'))
		if d.entry.menu == nil || a.Main != Screen(d) {
			t.Fatalf("%s: d in the menu: menu %v, %T", tc.path, d.entry.menu, a.Main)
		}
		d.Key(term.Key{Code: term.KeyEsc})
		if d.entry.menu != nil || a.Main != Screen(d) {
			t.Fatalf("%s: Esc in the menu: menu %v, %T", tc.path, d.entry.menu, a.Main)
		}
		d.Key(term.Key{Code: term.KeyEsc})
		if a.Main != Screen(ts) {
			t.Fatalf("%s: Esc in the diff view shows %T", tc.path, a.Main)
		}
	}

	ts = NewTreeScreen(a, TreeConfig{Styles: colors.Default(), Left: source.Disk(left), Right: source.Nothing(os.DevNull), Single: true})
	a.Main = ts
	ts.scan.Wait()
	selectPath(t, ts, "f")
	ts.Key(term.Key{Code: term.KeyEnter})
	waitMenu(t, ts)
	ts.Key(term.Rune('v'))
	d, ok := a.Main.(*DiffScreen)
	if !ok {
		t.Fatalf("v in the menu shows %T", a.Main)
	}
	if p := diffMenu(t, d); menuKeys(p) != "exa" || selectedKey(p) != 'e' {
		t.Errorf("menu of a file shown on its own: rows %q, %q selected", menuKeys(p), selectedKey(p))
	}
}

// TestDiffMenuOpen checks that Open, chosen in the menu of the diff view,
// opens the archive shown as a comparison of its own, which Esc leaves for
// the diff view, not the tree. Reading it, canceled, goes back to the diff
// view too.
func TestDiffMenuOpen(t *testing.T) {
	left := writeTestFiles(t, map[string]string{"arc": testTar(t)})
	right := t.TempDir()
	inside := writeTestFiles(t, map[string]string{"x": "1"})
	a := testApp(100, 40)
	a.IsArchive = func(f source.File, stop <-chan struct{}) (bool, error) {
		return tarDetector(f, stop)
	}
	var fail error
	a.OpenArchive = func(i int, f source.File, name string, p *archive.Progress, stop <-chan struct{}) (source.Root, error) {
		if fail != nil {
			<-stop
			return nil, fail
		}
		return source.Disk(inside), nil
	}
	ts := openTree(t, a, source.Disk(left), source.Disk(right))
	d := openDiff(t, ts, "arc")
	open := func() *ReadScreen {
		t.Helper()
		if got := selectedKey(diffMenu(t, d)); got != 'o' {
			t.Fatalf("row %q selected, want o", got)
		}
		d.Key(term.Key{Code: term.KeyEnter})
		r, ok := a.Main.(*ReadScreen)
		if !ok {
			t.Fatalf("Open in the diff view shows %T", a.Main)
		}
		return r
	}

	r := open()
	<-r.done
	r.Tick()
	opened := mainTree(t, a)
	if got := rootPaths(opened); got != [2]string{inside, right} {
		t.Errorf("sides %q", got)
	}
	opened.Key(term.Key{Code: term.KeyEsc})
	if a.Main != Screen(d) {
		t.Errorf("Esc in the comparison opened shows %T, not the diff view", a.Main)
	}

	// Changed, it is read again. Canceled, it goes back to the diff view.
	if err := os.WriteFile(filepath.Join(left, "arc"), []byte(testTar(t)+"x"), 0o644); err != nil {
		t.Fatal(err)
	}
	fail = errors.New("canceled")
	r = open()
	a.key(term.Key{Code: term.KeyEsc})
	<-r.done
	r.Tick()
	if a.Main != Screen(d) || a.errTitle != "" {
		t.Errorf("canceled: %T, popup %q", a.Main, a.errTitle)
	}
}

// TestDiffMenuGit checks that a commit action chosen in the Git submenu of
// the diff view's menu shows the commit, and that going back from it
// returns to the diff view with the Git submenu open again. Esc then goes
// back to the menu, and closes it.
func TestDiffMenuGit(t *testing.T) {
	left := writeTestFiles(t, map[string]string{"f": "1"})
	right := writeTestFiles(t, map[string]string{"f": "2"})
	a := testApp(100, 40)
	ts := openTree(t, a, fakeChanges{source.Disk(left)}, fakeChanges{source.Disk(right)})
	d := openDiff(t, ts, "f")
	// The commits are found in the background, which the status bar says
	// until they are.
	for deadline := time.Now().Add(5 * time.Second); ; {
		diffMenu(t, d)
		d.Key(term.Rune('g'))
		d.Key(term.Rune('m'))
		if _, ok := a.Main.(*TextScreen); ok {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("no commit shown: %q", d.view.Notice)
		}
		time.Sleep(time.Millisecond)
	}
	if d.entry.menu != nil {
		t.Error("the menu stayed open over the commit")
	}
	a.Main.Key(term.Key{Code: term.KeyEsc})
	if a.Main != Screen(d) || d.entry.menu == nil || d.entry.menu.sub == nil || d.entry.menu.subKey != 'g' {
		t.Fatalf("back from the commit: %T, menu %v", a.Main, d.entry.menu)
	}
	d.Key(term.Key{Code: term.KeyEsc})
	if d.entry.menu == nil || d.entry.menu.sub != nil {
		t.Errorf("Esc in the Git submenu: menu %v", d.entry.menu)
	}
	d.Key(term.Key{Code: term.KeyEsc})
	if d.entry.menu != nil || a.Main != Screen(d) {
		t.Errorf("Esc in the menu: menu %v, %T", d.entry.menu, a.Main)
	}
}

// TestDiffMenuChecksum checks that a checksum chosen in the diff view's
// menu is shown in place of the panels, below its title, and that Esc
// closes it before going back to the tree.
func TestDiffMenuChecksum(t *testing.T) {
	left := writeTestFiles(t, map[string]string{"f": "left\n"})
	right := writeTestFiles(t, map[string]string{"f": "right\n"})
	a := testApp(100, 40)
	ts := openTree(t, a, source.Disk(left), source.Disk(right))
	d := openDiff(t, ts, "f")
	scr := term.NewScreen(100, 40)
	draw := func() string {
		scr.Clear()
		d.Draw(scr)
		return scr.String()
	}
	if got := draw(); !strings.Contains(got, "│ path │") {
		t.Fatalf("no panels:\n%s", got)
	}
	diffMenu(t, d)
	d.Key(term.Rune('a'))
	d.Key(term.Rune('2'))
	for deadline := time.Now().Add(5 * time.Second); d.entry.action == nil || d.entry.actionRunning(); {
		if time.Now().After(deadline) {
			t.Fatal("the checksum did not finish")
		}
		d.Tick()
		time.Sleep(time.Millisecond)
	}
	l, r := sha256.Sum256([]byte("left\n")), sha256.Sum256([]byte("right\n"))
	got := draw()
	for _, want := range []string{" SHA-256 ", hex.EncodeToString(l[:])[:16], hex.EncodeToString(r[:])[:16]} {
		if !strings.Contains(got, want) {
			t.Errorf("no %q in the diff view:\n%s", want, got)
		}
	}
	if strings.Contains(got, "│ path │") {
		t.Errorf("the panels are drawn with the checksum:\n%s", got)
	}
	d.Key(term.Key{Code: term.KeyEsc})
	if got := draw(); a.Main != Screen(d) || d.entry.action != nil || strings.Contains(got, " SHA-256 ") || !strings.Contains(got, "│ path │") {
		t.Errorf("Esc: %T, action %v:\n%s", a.Main, d.entry.action, got)
	}
	d.Key(term.Key{Code: term.KeyEsc})
	if a.Main != Screen(ts) {
		t.Errorf("Esc again shows %T, not the tree", a.Main)
	}
}

// TestDiffMenuExtract checks that Extract, chosen in the diff view's menu,
// asks which sides to extract and where, over the diff view, extracts
// them, and says what it wrote until a key closes the box.
func TestDiffMenuExtract(t *testing.T) {
	left := writeTestFiles(t, map[string]string{"f": "left\n"})
	right := writeTestFiles(t, map[string]string{"f": "right\n"})
	a := testApp(100, 40)
	testExtractDir(t, a)
	ts := openTree(t, a, source.Disk(left), source.Disk(right))
	d := openDiff(t, ts, "f")
	scr := term.NewScreen(100, 40)
	draw := func() string {
		scr.Clear()
		d.Draw(scr)
		return scr.String()
	}
	diffMenu(t, d)
	d.Key(term.Rune('x'))
	if d.entry.extractor == nil || !strings.Contains(draw(), "Select sides to extract") {
		t.Fatalf("no popup choosing the sides:\n%s", draw())
	}
	d.Key(term.Rune('x'))
	for _, side := range []string{"left", "right"} {
		if got := draw(); !strings.Contains(got, "Extract the "+side+" side") || !strings.Contains(got, side+"/f") {
			t.Fatalf("no box asking where to extract the %s side:\n%s", side, got)
		}
		d.Key(term.Key{Code: term.KeyEnter})
	}
	for deadline := time.Now().Add(5 * time.Second); !strings.Contains(draw(), "Extracted"); {
		if time.Now().After(deadline) {
			t.Fatalf("not extracted:\n%s", draw())
		}
		d.Tick()
		time.Sleep(time.Millisecond)
	}
	for _, side := range []string{"left", "right"} {
		if got, err := os.ReadFile(a.Extract.Path(side + "/f")); err != nil || string(got) != side+"\n" {
			t.Errorf("%s/f extracted as %q (%v)", side, got, err)
		}
	}
	d.Key(term.Rune('q'))
	if d.entry.extracting != nil || a.Main != Screen(d) {
		t.Errorf("a key left the box open, or left the diff view: %T", a.Main)
	}
}

// TestDiffMenuQuitWhileDetecting checks that Ctrl+c in the diff view,
// while the entry's files are read for its menu, shows the quit prompt
// and drops the menu and the keys queued before it, as in the tree.
func TestDiffMenuQuitWhileDetecting(t *testing.T) {
	left := writeTestFiles(t, map[string]string{"f": "1"})
	right := writeTestFiles(t, map[string]string{"f": "2"})
	a := testApp(100, 40)
	ts := openTree(t, a, source.Disk(left), source.Disk(right))
	d := openDiff(t, ts, "f")
	release := make(chan struct{})
	a.IsArchive = func(source.File, <-chan struct{}) (bool, error) {
		<-release
		return false, nil
	}
	a.key(term.Key{Code: term.KeyEnter})
	a.key(term.Rune('x'))
	a.key(term.Ctrl('c'))
	close(release)
	d.Tick()
	if a.quit || !a.confirming || d.entry.detecting != nil || d.entry.menu != nil {
		t.Errorf("after Enter, x and Ctrl+c: quit %v, prompt %v, detecting %v, menu %v", a.quit, a.confirming, d.entry.detecting, d.entry.menu)
	}
}
