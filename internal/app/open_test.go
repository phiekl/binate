// SPDX-FileCopyrightText: 2026 Philip Eklöf
//
// SPDX-License-Identifier: MIT

package app

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"golang.org/x/sys/unix"

	"pxy.se/go/binate/internal/colors"
	"pxy.se/go/binate/internal/formats/archive"
	"pxy.se/go/binate/internal/scan"
	"pxy.se/go/binate/internal/source"
	"pxy.se/go/binate/internal/stat"
	"pxy.se/go/binate/internal/term"
	"pxy.se/go/binate/internal/view"
)

// openTree returns the tree comparing left and right, scanned, shown in
// a.
func openTree(t *testing.T, a *App, left, right source.Root) *TreeScreen {
	t.Helper()
	ts := NewTreeScreen(a, TreeConfig{Styles: colors.Default(), Left: left, Right: right})
	a.Main = ts
	ts.scan.Wait()
	return ts
}

// selectPath selects the entry at path in ts, failing if there is none.
func selectPath(t *testing.T, ts *TreeScreen, path string) {
	t.Helper()
	ts.scan.Lock()
	defer ts.scan.Unlock()
	n := ts.scan.Root.Find(path)
	if n == nil {
		t.Fatalf("no %s in the tree", path)
	}
	ts.model.Select(n)
}

// mainTree returns the tree a shows, scanned, failing if it shows none.
func mainTree(t *testing.T, a *App) *TreeScreen {
	t.Helper()
	ts, ok := a.Main.(*TreeScreen)
	if !ok {
		t.Fatalf("shows %T, not a tree", a.Main)
	}
	ts.scan.Wait()
	return ts
}

// rootPaths returns the paths of ts's sides.
func rootPaths(ts *TreeScreen) [2]string {
	return [2]string{ts.roots[0].Path(""), ts.roots[1].Path("")}
}

// TestOpenDirectories checks that o opens the selected directories, both
// once chosen in the popup, or either, the other side kept, at once if
// only one side has one, and that Esc goes back to the tree opened from.
func TestOpenDirectories(t *testing.T) {
	left := writeTestFiles(t, map[string]string{"a/x": "1", "a/b/y": "1", "rel-1/z": "1"})
	right := writeTestFiles(t, map[string]string{"a/x": "2", "a/b/y": "1", "rel-2/z": "1"})
	a := testApp(80, 24)
	ts := openTree(t, a, source.Disk(left), source.Disk(right))
	ts.Key(term.Rune('*'))

	selectPath(t, ts, "a")
	ts.Key(term.Key{Code: term.KeyEnter})
	ts.Key(term.Rune('o'))
	if ts.entry.opener == nil || ts.entry.opener.Lines[0].Text != view.OpenTitle || ts.entry.opener.Side() != view.BothSides {
		t.Fatalf("o on two directories: popup %+v", ts.entry.opener)
	}
	ts.Key(term.Rune('o'))
	opened := mainTree(t, a)
	if got, want := rootPaths(opened), [2]string{filepath.Join(left, "a"), filepath.Join(right, "a")}; got != want || ts.entry.opener != nil {
		t.Errorf("both opened: sides %q, want %q, popup %v", got, want, ts.entry.opener)
	}
	if opened.within != [2]string{"a", "a"} {
		t.Errorf("both opened: within %q", opened.within)
	}
	if opened.scan.Root.Find("b/y") == nil || opened.scan.Root.Find("a") != nil {
		t.Error("both opened: not comparing the directories")
	}
	opened.Key(term.Key{Code: term.KeyEsc})
	if a.Main != Screen(ts) {
		t.Fatalf("Esc went to %T", a.Main)
	}

	for _, tc := range []struct {
		key  term.Key
		want [2]string
	}{
		{term.Rune('h'), [2]string{filepath.Join(left, "a"), right}},
		{term.Key{Code: term.KeyRight}, [2]string{left, filepath.Join(right, "a")}},
		{term.Key{Code: term.KeyEnter}, [2]string{filepath.Join(left, "a"), filepath.Join(right, "a")}},
	} {
		ts.Key(term.Key{Code: term.KeyEnter})
		ts.Key(term.Rune('o'))
		ts.Key(tc.key)
		if got := rootPaths(mainTree(t, a)); got != tc.want {
			t.Errorf("%v in the popup: sides %q, want %q", tc.key, got, tc.want)
		}
		a.Main = ts
	}
	ts.Key(term.Key{Code: term.KeyEnter})
	ts.Key(term.Rune('o'))
	ts.Key(term.Key{Code: term.KeyEsc})
	if ts.entry.opener != nil || a.Main != Screen(ts) {
		t.Errorf("Esc in the popup: popup %v, main %T", ts.entry.opener, a.Main)
	}

	// Directories of different names, each on one side, are opened one
	// after the other, without the popup.
	selectPath(t, ts, "rel-1")
	ts.Key(term.Key{Code: term.KeyEnter})
	ts.Key(term.Rune('o'))
	first := mainTree(t, a)
	if got, want := rootPaths(first), [2]string{filepath.Join(left, "rel-1"), right}; got != want || ts.entry.opener != nil {
		t.Fatalf("one side opened: sides %q, want %q, popup %v", got, want, ts.entry.opener)
	}
	first.Key(term.Rune('*'))
	selectPath(t, first, "rel-2")
	first.Key(term.Key{Code: term.KeyEnter})
	first.Key(term.Rune('o'))
	second := mainTree(t, a)
	if got, want := rootPaths(second), [2]string{filepath.Join(left, "rel-1"), filepath.Join(right, "rel-2")}; got != want {
		t.Errorf("the other opened: sides %q, want %q", got, want)
	}
	if n := second.scan.Root.Find("z"); n == nil || n.Mark() != '=' {
		t.Errorf("the other opened: z is %v", n)
	}
	if second.within != [2]string{"rel-1", "rel-2"} {
		t.Errorf("the other opened: within %q", second.within)
	}
	second.Key(term.Key{Code: term.KeyEsc})
	first.Key(term.Key{Code: term.KeyEsc})
	if a.Main != Screen(ts) {
		t.Errorf("Esc twice went to %T", a.Main)
	}
}

// TestOpenedEdits checks that a file edited in a comparison opened is
// compared again in the trees it was opened from too, through each.
func TestOpenedEdits(t *testing.T) {
	left := writeTestFiles(t, map[string]string{"a/b/y": "1"})
	right := writeTestFiles(t, map[string]string{"a/b/y": "2"})
	a := testApp(80, 24)
	ts := openTree(t, a, source.Disk(left), source.Disk(right))
	ts.Key(term.Rune('*'))
	selectPath(t, ts, "a")
	ts.Key(term.Key{Code: term.KeyEnter})
	ts.Key(term.Rune('o'))
	ts.Key(term.Rune('o'))
	first := mainTree(t, a)
	first.Key(term.Rune('*'))
	selectPath(t, first, "b")
	first.Key(term.Key{Code: term.KeyEnter})
	first.Key(term.Rune('o'))
	first.Key(term.Rune('o'))
	second := mainTree(t, a)
	if n := ts.scan.Root.Find("a/b/y"); n == nil || n.Mark() == '=' {
		t.Fatalf("before the edit: a/b/y is %v", n)
	}

	if err := os.WriteFile(filepath.Join(right, "a/b/y"), []byte("1"), 0o644); err != nil {
		t.Fatal(err)
	}
	second.entryEdited(1, "y")
	rechecked := func(trees ...*TreeScreen) {
		for _, tree := range trees {
			for tree.recheckDone != nil {
				<-tree.recheckDone
				tree.Tick()
			}
		}
	}
	mark := func(tree *TreeScreen, path string) rune {
		if n := tree.scan.Root.Find(path); n != nil {
			return n.Mark()
		}
		return 0
	}
	rechecked(second, first, ts)
	for _, tc := range []struct {
		name string
		tree *TreeScreen
		path string
	}{
		{"opened second", second, "y"},
		{"opened first", first, "b/y"},
		{"given", ts, "a/b/y"},
	} {
		if m := mark(tc.tree, tc.path); m != '=' {
			t.Errorf("%s: %s marked %q, want '='", tc.name, tc.path, m)
		}
	}

	// Opened on the left alone, a file edited there is where that side
	// was opened, and only there, not on the right too.
	a.Main = ts
	selectPath(t, ts, "a")
	ts.Key(term.Key{Code: term.KeyEnter})
	ts.Key(term.Rune('o'))
	ts.Key(term.Rune('h'))
	leftOnly := mainTree(t, a)
	if err := os.WriteFile(filepath.Join(left, "a/b/y"), []byte("3"), 0o644); err != nil {
		t.Fatal(err)
	}
	leftOnly.entryEdited(0, "b/y")
	if len(ts.rechecks) != 0 {
		t.Errorf("edited on the left alone: %q rechecked too", ts.rechecks)
	}
	rechecked(leftOnly, ts)
	if m := mark(ts, "a/b/y"); m == '=' || m == 0 {
		t.Errorf("edited on the left alone: a/b/y marked %q", m)
	}
}

// TestOpenComparesNothing checks that a comparison opened from a tree
// comparing nothing, as given or with every attribute turned off, compares
// nothing too, not the default attributes, nor those its sides record that
// the tree's didn't.
func TestOpenComparesNothing(t *testing.T) {
	left := writeTestFiles(t, map[string]string{"a/x": "1"})
	right := writeTestFiles(t, map[string]string{"a/x": "2"})
	for _, tc := range []struct {
		name    string
		compare scan.Attrs
	}{
		{"given", scan.None},
		{"turned off", 0},
	} {
		a := testApp(80, 24)
		ts := NewTreeScreen(a, TreeConfig{
			Styles: colors.Default(), Left: source.Disk(left), Right: source.Disk(right),
			Options: scan.Options{Compare: tc.compare},
		})
		a.Main = ts
		ts.scan.Wait()
		if tc.compare == 0 {
			ts.setCompare(view.CompareAll(ts.opts.Compare, ts.unrecorded), false)
			ts.scan.Wait()
		}
		if ts.opts.Compare != scan.None {
			t.Fatalf("%s: the tree compares %v", tc.name, ts.opts.Compare)
		}
		ts.Key(term.Rune('*'))
		selectPath(t, ts, "a")
		ts.Key(term.Key{Code: term.KeyEnter})
		ts.Key(term.Rune('o'))
		ts.Key(term.Rune('o'))
		if got := mainTree(t, a).opts.Compare; got != scan.None {
			t.Errorf("%s: the comparison opened compares %v", tc.name, got)
		}
	}

	// Sides not in the file system record no owners, unlike the archives
	// opened in them.
	a := testApp(80, 24)
	ts := openTree(t, a, otherRoot{source.Disk(writeTestFiles(t, map[string]string{"arc": "1"}))},
		otherRoot{source.Disk(writeTestFiles(t, map[string]string{"arc": "2"}))})
	if ts.asked&ts.unrecorded&scan.Owner == 0 {
		t.Fatalf("owners asked %v, unrecorded %v", ts.asked, ts.unrecorded)
	}
	ts.setCompare(view.CompareAll(ts.opts.Compare, ts.unrecorded), false)
	ts.scan.Wait()
	inside := writeTestFiles(t, map[string]string{"x": "1"})
	a.OpenArchive = func(int, source.File, string, *archive.Progress, <-chan struct{}) (source.Root, error) {
		return source.Disk(inside), nil
	}
	ts.Key(term.Rune('*'))
	selectPath(t, ts, "arc")
	ts.Key(term.Key{Code: term.KeyEnter})
	ts.Key(term.Rune('o'))
	ts.Key(term.Rune('o'))
	r, ok := a.Main.(*ReadScreen)
	if !ok {
		t.Fatalf("o on files shows %T", a.Main)
	}
	<-r.done
	r.Tick()
	if got := mainTree(t, a).opts.Compare; got != scan.None {
		t.Errorf("archives opened: the comparison opened compares %v", got)
	}
}

// TestOpenKeepsAsked checks that a tree comparing nothing, as what it was
// asked to compare isn't recorded, keeps it for archives opened, which
// record it, after the row of what is asked is selected in the Compare
// popup, which changes nothing.
func TestOpenKeepsAsked(t *testing.T) {
	a := testApp(80, 24)
	ts := NewTreeScreen(a, TreeConfig{
		Styles:  colors.Default(),
		Left:    otherRoot{source.Disk(writeTestFiles(t, map[string]string{"arc": "1"}))},
		Right:   otherRoot{source.Disk(writeTestFiles(t, map[string]string{"arc": "2"}))},
		Options: scan.Options{Compare: scan.Owner},
	})
	a.Main = ts
	ts.scan.Wait()
	if ts.opts.Compare != scan.None {
		t.Fatalf("the tree compares %v", ts.opts.Compare)
	}
	ts.Key(term.Rune('c'))
	ts.Key(term.Rune('o'))
	ts.Key(term.Key{Code: term.KeyEsc})
	ts.scan.Wait()
	inside := writeTestFiles(t, map[string]string{"x": "1"})
	a.OpenArchive = func(int, source.File, string, *archive.Progress, <-chan struct{}) (source.Root, error) {
		return source.Disk(inside), nil
	}
	ts.Key(term.Rune('*'))
	selectPath(t, ts, "arc")
	ts.Key(term.Key{Code: term.KeyEnter})
	ts.Key(term.Rune('o'))
	ts.Key(term.Rune('o'))
	r, ok := a.Main.(*ReadScreen)
	if !ok {
		t.Fatalf("o on files shows %T", a.Main)
	}
	<-r.done
	r.Tick()
	if got := mainTree(t, a).opts.Compare; got != scan.Owner {
		t.Errorf("the comparison opened compares %v, want owner", got)
	}
}

// TestEditedSameFile checks that a file edited on one side is compared
// again where the other side has it too, as a directory of one side is
// the other side, named as it is or through a symlink, in a comparison
// opened and in the tree it was opened from.
func TestEditedSameFile(t *testing.T) {
	for _, link := range []bool{false, true} {
		base := writeTestFiles(t, map[string]string{"f": "1", "a/f": "1", "a/a/f": "1"})
		right := filepath.Join(base, "a")
		if link {
			right = filepath.Join(t.TempDir(), "link")
			if err := os.Symlink(filepath.Join(base, "a"), right); err != nil {
				t.Fatal(err)
			}
		}
		a := testApp(80, 24)
		ts := openTree(t, a, source.Disk(base), source.Disk(right))
		ts.Key(term.Rune('*'))
		for _, p := range []string{"f", "a/f"} {
			if n := ts.scan.Root.Find(p); n == nil || n.Mark() != '=' {
				t.Fatalf("symlink %t, before the edit: %s is %v", link, p, n)
			}
		}
		selectPath(t, ts, "a")
		ts.Key(term.Key{Code: term.KeyEnter})
		ts.Key(term.Rune('o'))
		ts.Key(term.Rune('h'))
		opened := mainTree(t, a)
		if err := os.WriteFile(filepath.Join(base, "a/f"), []byte("2"), 0o644); err != nil {
			t.Fatal(err)
		}
		// The right side's f, which is the left side's a/f in the tree.
		opened.entryEdited(1, "f")
		for _, tree := range []*TreeScreen{opened, ts} {
			for tree.recheckDone != nil {
				<-tree.recheckDone
				tree.Tick()
			}
		}
		for _, p := range []string{"f", "a/f"} {
			if n := ts.scan.Root.Find(p); n == nil || n.Mark() == '=' {
				t.Errorf("symlink %t, after the edit: %s is still identical", link, p)
			}
		}
	}
}

// TestOpenRefusals checks that Open in the menu says why a file can't be
// read as an archive here.
func TestOpenRefusals(t *testing.T) {
	left := writeTestFiles(t, map[string]string{"f": "1"})
	right := writeTestFiles(t, map[string]string{"f": "1"})
	a := testApp(80, 24)
	ts := openTree(t, a, source.Disk(left), source.Disk(right))
	ts.Key(term.Rune('*'))
	selectPath(t, ts, "f")
	ts.Key(term.Key{Code: term.KeyEnter})
	ts.Key(term.Rune('o'))
	ts.Key(term.Rune('l'))
	if a.errTitle != "Unable to open the right side" || !slices.Equal(a.errTexts, []string{"Archives can't be opened here."}) || a.Main != Screen(ts) {
		t.Errorf("o on a file, without archives: popup %q %q, main %T", a.errTitle, a.errTexts, a.Main)
	}
}

// warnedDisk is a side on disk that says reading it left something out,
// as an archive's root may.
type warnedDisk struct{ source.Disk }

func (warnedDisk) Warnings() []string { return []string{"left out"} }

// TestOpenArchives checks that o reads a file as an archive, while the
// read screen shows how far, and opens its root, with a popup of what
// reading it left out, at once when opened again, the popup shown again,
// unless its file changed, and that an archive that fails, or is canceled,
// goes back to the tree, and is read again next time.
func TestOpenArchives(t *testing.T) {
	left := writeTestFiles(t, map[string]string{"x": "1"})
	right := writeTestFiles(t, map[string]string{"arc": "archive"})
	inside := writeTestFiles(t, map[string]string{"x": "1"})
	a := testApp(80, 24)
	ts := openTree(t, a, source.Disk(left), source.Disk(right))
	ts.Key(term.Rune('*'))

	var reads int
	var fail error
	a.OpenArchive = func(i int, f source.File, name string, p *archive.Progress, stop <-chan struct{}) (source.Root, error) {
		if i != 1 || name != filepath.Join(right, "arc") {
			t.Errorf("read side %d, %q", i, name)
		}
		reads++
		if fail != nil {
			<-stop
			return nil, fail
		}
		p.Begin(name)
		return warnedDisk{source.Disk(inside)}, nil
	}
	open := func() {
		t.Helper()
		selectPath(t, ts, "arc")
		ts.Key(term.Key{Code: term.KeyEnter})
		ts.Key(term.Rune('o'))
	}
	read := func() *ReadScreen {
		t.Helper()
		open()
		r, ok := a.Main.(*ReadScreen)
		if !ok {
			t.Fatalf("o on a file shows %T", a.Main)
		}
		return r
	}

	r := read()
	<-r.done
	r.Tick()
	opened := mainTree(t, a)
	if got, want := rootPaths(opened), [2]string{left, inside}; got != want {
		t.Errorf("sides %q, want %q", got, want)
	}
	if n := opened.scan.Root.Find("x"); n == nil || n.Mark() != '=' {
		t.Errorf("x is %v", n)
	}
	if a.errTitle != "Warning about the right side" || !slices.Equal(a.errTexts, []string{"Left out."}) {
		t.Errorf("warnings: popup %q %q", a.errTitle, a.errTexts)
	}
	a.key(term.Rune('x'))
	opened.Key(term.Key{Code: term.KeyEsc})
	if a.Main != Screen(ts) {
		t.Errorf("Esc: main %T", a.Main)
	}

	// Opened again, unchanged, it isn't read again.
	open()
	if got := rootPaths(mainTree(t, a)); got != [2]string{left, inside} || reads != 1 {
		t.Errorf("opened again: sides %q, %d reads", got, reads)
	}
	if a.errTitle != "Warning about the right side" {
		t.Errorf("opened again: popup %q", a.errTitle)
	}
	a.key(term.Rune('x'))
	a.Main = ts

	// Changed, it is read again. Canceled, it stops reading and goes back.
	if err := os.WriteFile(filepath.Join(right, "arc"), []byte("archive, changed"), 0o644); err != nil {
		t.Fatal(err)
	}
	fail = errors.New("canceled")
	r = read()
	// The bar's total follows the file, growing meanwhile.
	if err := os.Truncate(filepath.Join(right, "arc"), 100); err != nil {
		t.Fatal(err)
	}
	if got := r.cfg.Status().Total; got != 100 {
		t.Errorf("grown to 100 bytes: total %d", got)
	}
	a.key(term.Key{Code: term.KeyEsc})
	<-r.done
	r.Tick()
	if a.Main != Screen(ts) || a.errTitle != "" || a.quit {
		t.Errorf("canceled: main %T, popup %q, quit %t", a.Main, a.errTitle, a.quit)
	}

	// Failing, it says why until a key, then goes back.
	fail = errors.New("broken")
	r = read()
	// Stopped only for the test to go on.
	r.cfg.Cancel()
	<-r.done
	r.Tick()
	if a.errTitle != "Unable to read the right side" || a.Main != Screen(r) {
		t.Fatalf("failed: popup %q, main %T", a.errTitle, a.Main)
	}
	a.key(term.Rune('x'))
	r.Tick()
	if a.Main != Screen(ts) || a.quit {
		t.Errorf("failed, after a key: main %T, quit %t", a.Main, a.quit)
	}

	// Neither kept, it is read again.
	fail = nil
	r = read()
	<-r.done
	r.Tick()
	mainTree(t, a)
	if reads != 4 {
		t.Errorf("%d reads, want 4", reads)
	}
}

// TestOpenedGitModes checks that an archive opened opposite a side
// compared as git compares it has the modes git records, in a copy, while
// the archive kept keeps its own, to open opposite other sides.
func TestOpenedGitModes(t *testing.T) {
	blob, err := archive.NewBlob(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	root := archive.New("a.tar", "tar", blob, nil)
	t.Cleanup(func() { _ = root.Close() })
	e := &archive.Entry{Stat: stat.Stat{Mode: unix.S_IFREG | 0o600}}
	if err := root.Store(e, strings.NewReader("")); err != nil {
		t.Fatal(err)
	}
	root.Put("f", e)
	if err := root.Finish(); err != nil {
		t.Fatal(err)
	}
	mode := func(r source.Root) uint32 {
		t.Helper()
		e, err := r.Entry("f", false)
		if err != nil {
			t.Fatal(err)
		}
		return e.Mode &^ unix.S_IFMT
	}
	dir := t.TempDir()
	got := withModes([2]source.Root{root, source.GitModes{Disk: source.Disk(dir)}}, [2]bool{true, false})
	if mode(got[0]) != 0o644 || mode(root) != 0o600 {
		t.Errorf("opposite git: mode %o, kept %o", mode(got[0]), mode(root))
	}
	got = withModes([2]source.Root{root, source.Disk(dir)}, [2]bool{true, false})
	if got[0] != source.Root(root) {
		t.Error("opposite a directory: not the archive kept")
	}
}

// TestOpenedArchiveKeys checks that an archive kept is found again in the
// read of the archive holding it, through a directory of it too, but not
// in that archive read again, its file's name, size and time unchanged.
func TestOpenedArchiveKeys(t *testing.T) {
	blob, err := archive.NewBlob(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = blob.Close() })
	read := func(contents string) *archive.Root {
		t.Helper()
		root := archive.New("outer.tar", "tar", blob, nil)
		e := &archive.Entry{Stat: stat.Stat{Mode: unix.S_IFREG | 0o644, Size: int64(len(contents))}}
		if err := root.Store(e, strings.NewReader(contents)); err != nil {
			t.Fatal(err)
		}
		root.Put("d/inner.zip", e)
		if err := root.Finish(); err != nil {
			t.Fatal(err)
		}
		return root
	}
	lookup := func(a *App, root source.Root, rel string) (archiveKey, source.Root) {
		t.Helper()
		f, err := root.Open(rel, false)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = f.Close() }()
		return a.openedArchive(root, rel, root.Path(rel), f)
	}
	a := testApp(80, 24)
	first := read("one")
	inner := source.Disk(t.TempDir())
	key, kept := lookup(a, first, "d/inner.zip")
	if kept != nil {
		t.Fatalf("found %v before it was kept", kept)
	}
	a.keepArchive(key, inner)
	if _, kept := lookup(a, first, "d/inner.zip"); kept != source.Root(inner) {
		t.Errorf("in the same read: found %v", kept)
	}
	sub, err := first.Sub("d")
	if err != nil {
		t.Fatal(err)
	}
	if _, kept := lookup(a, sub, "inner.zip"); kept != source.Root(inner) {
		t.Errorf("in a directory of the same read: found %v", kept)
	}
	if _, kept := lookup(a, read("two"), "d/inner.zip"); kept != nil {
		t.Errorf("in the archive read again: found %v", kept)
	}

	// On disk, a file copied in place with its time kept, as by cp -p.
	dir := t.TempDir()
	disk := source.Disk(dir)
	file := filepath.Join(dir, "a.tar")
	if err := os.WriteFile(file, []byte("one"), 0o644); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(file)
	if err != nil {
		t.Fatal(err)
	}
	key, _ = lookup(a, disk, "a.tar")
	a.keepArchive(key, inner)
	if _, kept := lookup(a, disk, "a.tar"); kept != source.Root(inner) {
		t.Errorf("on disk, unchanged: found %v", kept)
	}
	if err := os.WriteFile(file, []byte("two"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(file, info.ModTime(), info.ModTime()); err != nil {
		t.Fatal(err)
	}
	if _, kept := lookup(a, disk, "a.tar"); kept != nil {
		t.Errorf("on disk, copied over with its size and time kept: found %v", kept)
	}
}

// closedDisk is a side on disk that records whether each file it opened
// was closed.
type closedDisk struct {
	source.Disk
	files *[]*closedFile
}

type closedFile struct {
	source.File
	closed bool
}

func (f *closedFile) Close() error {
	f.closed = true
	return f.File.Close()
}

func (d closedDisk) Open(rel string, follow bool) (source.File, error) {
	f, err := d.Disk.Open(rel, follow)
	if err != nil {
		return nil, err
	}
	cf := &closedFile{File: f}
	*d.files = append(*d.files, cf)
	return cf, nil
}

// TestOpenArchivesClosed checks that the files of both sides opened as
// archives are closed once read, that of the right too when reading the
// left fails before it.
func TestOpenArchivesClosed(t *testing.T) {
	var files []*closedFile
	left := closedDisk{source.Disk(writeTestFiles(t, map[string]string{"arc": "left"})), &files}
	right := closedDisk{source.Disk(writeTestFiles(t, map[string]string{"arc": "right"})), &files}
	a := testApp(80, 24)
	ts := openTree(t, a, left, right)
	a.OpenArchive = func(i int, f source.File, name string, p *archive.Progress, stop <-chan struct{}) (source.Root, error) {
		return nil, errors.New("broken")
	}
	selectPath(t, ts, "arc")
	ts.Key(term.Key{Code: term.KeyEnter})
	ts.Key(term.Rune('o'))
	ts.Key(term.Rune('o'))
	r, ok := a.Main.(*ReadScreen)
	if !ok {
		t.Fatalf("o on files shows %T", a.Main)
	}
	<-r.done
	if len(files) != 2 {
		t.Fatalf("%d files opened, want 2", len(files))
	}
	for i, f := range files {
		if !f.closed {
			t.Errorf("file %d not closed", i)
		}
	}
}
