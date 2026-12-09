// SPDX-FileCopyrightText: 2026 Philip Eklöf
//
// SPDX-License-Identifier: MIT

package app

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"pxy.se/go/binate/internal/colors"
	"pxy.se/go/binate/internal/extract"
	"pxy.se/go/binate/internal/source"
	"pxy.se/go/binate/internal/term"
	"pxy.se/go/binate/internal/view"
)

// gatedRoot is a directory whose files' reads, past their first, wait
// until gate is closed.
type gatedRoot struct {
	source.Disk
	gate chan struct{}
}

func (g gatedRoot) Open(rel string, follow bool) (source.File, error) {
	f, err := g.Disk.Open(rel, follow)
	if err != nil {
		return nil, err
	}
	return &gatedFile{File: f, gate: g.gate}, nil
}

type gatedFile struct {
	source.File
	gate  chan struct{}
	reads int
}

func (g *gatedFile) Read(b []byte) (int, error) {
	if g.reads++; g.reads > 1 {
		<-g.gate
	}
	return g.File.Read(b[:min(len(b), 64<<10)])
}

// TestExtractProgress checks that the Extract box asks where to extract,
// shows how far extracting has got while it runs, holding the keys
// meanwhile, and that Esc stops it, removing what it wrote, and that once
// done, it says what it wrote until a key closes it.
func TestExtractProgress(t *testing.T) {
	left := writeTestFiles(t, map[string]string{"big": strings.Repeat("x", 1<<20)})
	right := writeTestFiles(t, map[string]string{})
	dst := t.TempDir()
	f, err := os.Open(dst)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	a := testApp(100, 40)
	a.Extract = extract.NewDir(f, dst, 0o022)
	gate := make(chan struct{})
	ts := NewTreeScreen(a, TreeConfig{Styles: colors.Default(), Left: gatedRoot{source.Disk(left), gate}, Right: source.Disk(right)})
	a.Main = ts
	ts.scan.Wait()
	ts.scan.Lock()
	ts.model.Select(ts.scan.Root.Find("big"))
	ts.scan.Unlock()
	scr := term.NewScreen(100, 40)
	draw := func() string {
		ts.Draw(scr)
		return scr.String()
	}
	start := func() {
		t.Helper()
		ts.Key(term.Key{Code: term.KeyEnter})
		ts.Key(term.Rune('x'))
		if got := draw(); !strings.Contains(got, "Extract the left side") || !strings.Contains(got, "left/big") {
			t.Fatalf("no box asking for the name:\n%s", got)
		}
		ts.Key(term.Key{Code: term.KeyEnter})
	}
	// waitFor ticks until the box shows want, or fails.
	waitFor := func(want string) {
		t.Helper()
		deadline := time.Now().Add(5 * time.Second)
		for !strings.Contains(draw(), want) {
			if time.Now().After(deadline) {
				t.Fatalf("no %q in:\n%s", want, draw())
			}
			ts.Tick()
			time.Sleep(time.Millisecond)
		}
	}
	start()
	waitFor("32 KiB of 1.0 MiB")
	if got := draw(); !strings.Contains(got, "  3%") || !strings.Contains(got, "big") {
		t.Errorf("progress not shown:\n%s", got)
	}
	// Keys but Esc are held meanwhile.
	ts.Key(term.Rune('j'))
	ts.Key(term.Key{Code: term.KeyEnter})
	if ts.entry.menu != nil || ts.entry.extracting == nil {
		t.Error("a key reached the tree while extracting")
	}
	ts.Key(term.Key{Code: term.KeyEsc})
	close(gate)
	for ts.entry.extracting != nil {
		ts.Tick()
		time.Sleep(time.Millisecond)
	}
	if got, want := ts.message, "extracting stopped, and what it wrote removed"; got != want {
		t.Errorf("status %q, want %q", got, want)
	}
	if _, err := os.Lstat(filepath.Join(dst, "left")); !os.IsNotExist(err) {
		t.Errorf("left kept: %v", err)
	}

	// Again, to the end.
	start()
	waitFor("Extracted")
	if got := draw(); !strings.Contains(got, "left │ left/big") || !strings.Contains(got, "1 entry, 1.0 MiB") || !strings.Contains(got, dst) {
		t.Errorf("what was written not said:\n%s", got)
	}
	ts.Key(term.Rune('q'))
	if ts.entry.extracting != nil {
		t.Error("a key left the box open")
	}
}

// TestExtractBothStopped checks that Esc, while extracting the right
// side after the left, removes what both wrote.
func TestExtractBothStopped(t *testing.T) {
	left := writeTestFiles(t, map[string]string{"big": strings.Repeat("x", 1<<20)})
	// Of another size, which the scan compares without reading them.
	right := writeTestFiles(t, map[string]string{"big": strings.Repeat("y", 1<<20+1)})
	dst := t.TempDir()
	f, err := os.Open(dst)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	a := testApp(100, 40)
	a.Extract = extract.NewDir(f, dst, 0o022)
	gate := make(chan struct{})
	ts := NewTreeScreen(a, TreeConfig{Styles: colors.Default(), Left: source.Disk(left), Right: gatedRoot{source.Disk(right), gate}})
	a.Main = ts
	ts.scan.Wait()
	ts.scan.Lock()
	ts.model.Select(ts.scan.Root.Find("big"))
	ts.scan.Unlock()
	ts.Key(term.Key{Code: term.KeyEnter})
	ts.Key(term.Rune('x'))
	ts.Key(term.Rune('x'))
	ts.Key(term.Key{Code: term.KeyEnter})
	ts.Key(term.Key{Code: term.KeyEnter})
	// Once the left is written, and the right's first read.
	deadline := time.Now().Add(5 * time.Second)
	for done, _ := ts.entry.extracting.progress.Bytes(); done <= 1<<20; done, _ = ts.entry.extracting.progress.Bytes() {
		if time.Now().After(deadline) {
			t.Fatal("the right side not started")
		}
		time.Sleep(time.Millisecond)
	}
	ts.Key(term.Key{Code: term.KeyEsc})
	close(gate)
	for ts.entry.extracting != nil {
		ts.Tick()
		time.Sleep(time.Millisecond)
	}
	// With the directories left and right, made on their way.
	if entries, err := os.ReadDir(dst); err != nil || len(entries) != 0 {
		t.Errorf("kept: %v, %v", entries, err)
	}
}

// TestExtractOverlappingNames checks that the right side's name is
// refused where the left side is extracted to, or in it.
func TestExtractOverlappingNames(t *testing.T) {
	left := writeTestFiles(t, map[string]string{"f": "left"})
	right := writeTestFiles(t, map[string]string{"f": "right!"})
	dst := t.TempDir()
	f, err := os.Open(dst)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	a := testApp(100, 40)
	a.Extract = extract.NewDir(f, dst, 0o022)
	ts := openTree(t, a, source.Disk(left), source.Disk(right))
	selectPath(t, ts, "f")
	ts.Key(term.Key{Code: term.KeyEnter})
	ts.Key(term.Rune('x'))
	ts.Key(term.Rune('x'))
	ts.Key(term.Key{Code: term.KeyEnter})
	name := func(text string) {
		t.Helper()
		ts.Key(term.Ctrl('u'))
		for _, r := range text {
			ts.Key(term.Rune(r))
		}
		ts.Key(term.Key{Code: term.KeyEnter})
	}
	for _, text := range []string{"left/f", "left/./f/", "left/f/g", "left"} {
		name(text)
		if a.errTitle != unableToExtract || ts.entry.extracting.box.Step != view.ExtractName {
			t.Fatalf("%s: popup %q, step %v", text, a.errTitle, ts.entry.extracting.box.Step)
		}
		a.key(term.Rune('x'))
	}
	if want := "The left side is extracted to left/f, which left would overlap."; len(a.errTexts) != 1 || a.errTexts[0] != want {
		t.Errorf("popup %q, want %q", a.errTexts, want)
	}
	name("right/f")
	deadline := time.Now().Add(5 * time.Second)
	for ts.entry.extracting.box.Step != view.ExtractDone {
		if time.Now().After(deadline) {
			t.Fatal("not done")
		}
		ts.Tick()
		time.Sleep(time.Millisecond)
	}
	for p, want := range map[string]string{"left/f": "left", "right/f": "right!"} {
		if b, err := os.ReadFile(filepath.Join(dst, p)); err != nil || string(b) != want {
			t.Errorf("%s: %q, %v", p, b, err)
		}
	}
}

// twiceDisk is a side on disk that, once twice is set, lists each name
// of a directory twice, which extracting the second time fails at.
type twiceDisk struct {
	source.Disk
	twice *atomic.Bool
}

func (d twiceDisk) ReadDir(rel string) ([]string, error) {
	names, err := d.Disk.ReadDir(rel)
	if d.twice.Load() {
		names = append(names, names...)
	}
	return names, err
}

// TestExtractWriteFails checks that failing to write the right side,
// after the left, says what was removed of it, and that the left is
// kept.
func TestExtractWriteFails(t *testing.T) {
	left := writeTestFiles(t, map[string]string{"app/f": "left"})
	right := writeTestFiles(t, map[string]string{"app/f": "right!"})
	dst := t.TempDir()
	f, err := os.Open(dst)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	a := testApp(100, 40)
	a.Extract = extract.NewDir(f, dst, 0o022)
	var twice atomic.Bool
	ts := openTree(t, a, source.Disk(left), twiceDisk{source.Disk(right), &twice})
	twice.Store(true)
	selectPath(t, ts, "app")
	ts.Key(term.Key{Code: term.KeyEnter})
	ts.Key(term.Rune('x'))
	ts.Key(term.Rune('x'))
	ts.Key(term.Key{Code: term.KeyEnter})
	ts.Key(term.Key{Code: term.KeyEnter})
	deadline := time.Now().Add(5 * time.Second)
	for ts.entry.extracting != nil {
		if time.Now().After(deadline) {
			t.Fatal("not done")
		}
		ts.Tick()
		time.Sleep(time.Millisecond)
	}
	want := []string{
		"What was written of the right side is removed.",
		"The left side, extracted to left/app before, is kept.",
	}
	if a.errTitle != unableToExtract || len(a.errTexts) != 3 || !slices.Equal(a.errTexts[1:], want) {
		t.Errorf("popup %q %q", a.errTitle, a.errTexts)
	}
	if b, err := os.ReadFile(filepath.Join(dst, "left/app/f")); err != nil || string(b) != "left" {
		t.Errorf("left/app/f: %q, %v", b, err)
	}
	if _, err := os.Lstat(filepath.Join(dst, "right/app")); !os.IsNotExist(err) {
		t.Errorf("right/app is there: %v", err)
	}
}

// TestExtractStoppedOnExit checks that an extraction running as the loop
// ends is stopped, and what it wrote removed, before it returns.
func TestExtractStoppedOnExit(t *testing.T) {
	left := writeTestFiles(t, map[string]string{"big": strings.Repeat("x", 1<<20)})
	dst := t.TempDir()
	f, err := os.Open(dst)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	a := testApp(100, 40)
	a.Extract = extract.NewDir(f, dst, 0o022)
	gate := make(chan struct{})
	ts := openTree(t, a, gatedRoot{source.Disk(left), gate}, source.Disk(t.TempDir()))
	selectPath(t, ts, "big")
	ts.Key(term.Key{Code: term.KeyEnter})
	ts.Key(term.Rune('x'))
	ts.Key(term.Key{Code: term.KeyEnter})
	deadline := time.Now().Add(5 * time.Second)
	for done, _ := ts.entry.extracting.progress.Bytes(); done == 0; done, _ = ts.entry.extracting.progress.Bytes() {
		if time.Now().After(deadline) {
			t.Fatal("not started")
		}
		time.Sleep(time.Millisecond)
	}
	// The gate opened once stopping has canceled it, for the file not
	// to be written whole first.
	x := ts.entry.extracting
	cancel := x.cancel
	x.cancel = func() {
		cancel()
		close(gate)
	}
	a.stopRunning()
	select {
	case <-x.done:
	default:
		t.Fatal("returned before the extraction ended")
	}
	if _, err := os.Lstat(filepath.Join(dst, "left", "big")); !os.IsNotExist(err) {
		t.Errorf("left/big kept: %v", err)
	}
}

// TestExtractLongNames checks that the Extract box wraps a long path and
// name rather than cutting them.
func TestExtractLongNames(t *testing.T) {
	long := strings.Repeat("d", 60) + "/" + strings.Repeat("e", 70) + "END"
	left := writeTestFiles(t, map[string]string{long: "x"})
	dst := t.TempDir()
	f, err := os.Open(dst)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	a := testApp(100, 40)
	a.Extract = extract.NewDir(f, dst, 0o022)
	ts := NewTreeScreen(a, TreeConfig{Styles: colors.Default(), Left: source.Disk(left), Right: source.Disk(t.TempDir())})
	a.Main = ts
	ts.scan.Wait()
	ts.scan.Lock()
	ts.model.ExpandAll()
	ts.model.Select(ts.scan.Root.Find(long))
	ts.scan.Unlock()
	ts.Key(term.Key{Code: term.KeyEnter})
	ts.Key(term.Rune('x'))
	scr := term.NewScreen(100, 40)
	ts.Draw(scr)
	if got := scr.String(); !strings.Contains(got, "eeeEND") {
		t.Errorf("the path's end not shown:\n%s", got)
	}
	ts.Key(term.Key{Code: term.KeyEnter})
	deadline := time.Now().Add(5 * time.Second)
	for ts.entry.extracting.box.Step != view.ExtractDone {
		if time.Now().After(deadline) {
			t.Fatal("not done")
		}
		ts.Tick()
		time.Sleep(time.Millisecond)
	}
	ts.Draw(scr)
	if got := scr.String(); !strings.Contains(got, "eeeEND") {
		t.Errorf("the name's end not shown:\n%s", got)
	}
}

// TestExtractNotFromItself checks that an entry in the session's extract
// directory, as when the directory is in a side compared, isn't extracted,
// leaving its side out, or saying why if it is the only one.
func TestExtractNotFromItself(t *testing.T) {
	left := writeTestFiles(t, map[string]string{"ex/left/app/f": "x"})
	right := writeTestFiles(t, map[string]string{"ex/f": "z"})
	dst := filepath.Join(left, "ex")
	f, err := os.Open(dst)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	a := testApp(100, 40)
	a.Extract = extract.NewDir(f, dst, 0o022)
	ts := NewTreeScreen(a, TreeConfig{Styles: colors.Default(), Left: source.Disk(left), Right: source.Disk(right)})
	a.Main = ts
	ts.scan.Wait()
	scr := term.NewScreen(100, 40)
	selectPath := func(p string) {
		t.Helper()
		ts.scan.Lock()
		defer ts.scan.Unlock()
		n := ts.scan.Root.Find(p)
		if n == nil {
			t.Fatalf("no %s", p)
		}
		ts.model.Select(n)
	}

	// Of both sides, only the right is asked for.
	selectPath("ex")
	ts.Key(term.Key{Code: term.KeyEnter})
	ts.Key(term.Rune('x'))
	ts.Draw(scr)
	if got := scr.String(); !strings.Contains(got, "Extract the right side") {
		t.Fatalf("not asked for the right side alone:\n%s", got)
	}
	ts.Key(term.Key{Code: term.KeyEsc})

	// Nothing is extracted from the extract directory, and the menu
	// leaves Extract out there.
	for _, p := range []string{"ex/left", "ex/left/app/f"} {
		selectPath(p)
		ts.Key(term.Key{Code: term.KeyEnter})
		if ts.entry.menu != nil && strings.ContainsRune(menuKeys(ts.entry.menu.top), 'x') {
			t.Errorf("%s: Extract shown, rows %q", p, menuKeys(ts.entry.menu.top))
		}
		ts.entry.menu = nil
	}
}

// TestExtractInvalidName checks that the name offered for an entry whose
// name isn't valid UTF-8 extracts it under that name, not one with its
// bytes replaced.
func TestExtractInvalidName(t *testing.T) {
	left := writeTestFiles(t, map[string]string{"bad\xff": "x"})
	right := writeTestFiles(t, map[string]string{})
	dst := t.TempDir()
	f, err := os.Open(dst)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	a := testApp(100, 40)
	a.Extract = extract.NewDir(f, dst, 0o022)
	ts := NewTreeScreen(a, TreeConfig{Styles: colors.Default(), Left: source.Disk(left), Right: source.Disk(right)})
	a.Main = ts
	ts.scan.Wait()
	ts.scan.Lock()
	ts.model.Select(ts.scan.Root.Find("bad\xff"))
	ts.scan.Unlock()
	ts.Key(term.Key{Code: term.KeyEnter})
	ts.Key(term.Rune('x'))
	ts.Key(term.Key{Code: term.KeyEnter})
	deadline := time.Now().Add(5 * time.Second)
	for ts.entry.extracting != nil && ts.entry.extracting.box.Step != view.ExtractDone {
		if time.Now().After(deadline) {
			t.Fatal("not done")
		}
		ts.Tick()
		time.Sleep(time.Millisecond)
	}
	if b, err := os.ReadFile(filepath.Join(dst, "left", "bad\xff")); err != nil || string(b) != "x" {
		t.Errorf("left/bad\\xff: %q, %v", b, err)
	}
}
