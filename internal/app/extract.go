// SPDX-FileCopyrightText: 2026 Philip Eklöf
//
// SPDX-License-Identifier: MIT

package app

import (
	"context"
	"errors"
	"fmt"
	"path"
	"strings"
	"time"

	"pxy.se/go/binate/internal/extract"
	"pxy.se/go/binate/internal/scan"
	"pxy.se/go/binate/internal/source"
	"pxy.se/go/binate/internal/term"
	"pxy.se/go/binate/internal/view"
)

// extractRow is the Actions popup's row of extracting, after the actions.
var extractRow = view.ActionRow{Key: 'x', Name: "Extract", What: "copy it into the extract directory"}

// unableToExtract is the title of the error popup of extracting.
const unableToExtract = "Unable to extract"

// extractable reports whether an entry of kind k is extracted: a
// directory, a regular file or a symlink.
func extractable(k scan.Kind) bool {
	return k == scan.Dir || k == scan.File || k == scan.Symlink
}

// whyNotExtract says why the selected entry n can't be extracted, or
// returns "" if it can.
func (t *TreeScreen) whyNotExtract(n *scan.Node) string {
	switch {
	case t.app == nil || t.app.Extract == nil:
		if t.app != nil && t.app.ExtractOff != "" {
			return t.app.ExtractOff
		}
		return "extracting is off"
	case n == nil:
		return "nothing is selected"
	case !extractable(n.L.Kind) && !extractable(n.R.Kind):
		return "only directories, files and symlinks are extracted"
	case t.extractSides(n) == [2]bool{}:
		return "nothing is extracted from the session's extract directory"
	}
	return ""
}

// extractSides reports which of n's sides can be extracted: those of a
// directory, file or symlink, but in the session's extract directory.
func (t *TreeScreen) extractSides(n *scan.Node) [2]bool {
	var can [2]bool
	for i, k := range [2]scan.Kind{n.L.Kind, n.R.Kind} {
		can[i] = extractable(k) && !t.app.Extract.Inside(t.roots[i], n.Path())
	}
	return can
}

// extraction is the Extract box: asking where to extract the selected
// entry's sides, one after the other, and whether to overwrite what is
// there, then extracting them, as the box shows, until a key closes it.
type extraction struct {
	box *view.ExtractBox
	rel string
	// sides are those to extract, 0 for the left, and names where to,
	// asked for in turn: cur is the side asked for.
	sides []int
	names [2]string
	cur   int
	roots [2]source.Root
	// cancel stops extracting, progress is how far it has got, and done
	// is closed once it ended, with err why it failed, if it did, and
	// wrote what it wrote.
	cancel   context.CancelFunc
	progress extract.Progress
	done     chan struct{}
	err      error
	wrote    []view.ExtractSide
	results  []extract.Result
	failures []string
	took     time.Duration
	// failing is the side whose extraction failed, if one did.
	failing int
}

// startExtract extracts the selected entry n's sides that can be, asking
// which if both can. The scan's lock must be held.
func (t *TreeScreen) startExtract(n *scan.Node) {
	if why := t.whyNotExtract(n); why != "" {
		t.message = why
		return
	}
	can := t.extractSides(n)
	if can[0] && can[1] {
		p := n.Path()
		t.extractor = view.NewExtractPopup(t.home, t.roots[0].Path(p), t.roots[1].Path(p))
		return
	}
	t.askExtract(n, can)
}

// extractorKey handles a key while the Extract popup is open, and reports
// whether it's still open, as openerKey does, with x for both sides. The
// scan's lock must be held.
func (t *TreeScreen) extractorKey(k term.Key) bool {
	p := t.extractor
	which := -1
	switch {
	case k == term.Key{Code: term.KeyEnter} || k == term.Rune(' '):
		which = p.Side()
	case listKey(p.Help, t.last, k):
	case k == term.Rune('x'):
		which = view.BothSides
	case k == term.Rune('h') || k == term.Key{Code: term.KeyLeft}:
		which = 0
	case k == term.Rune('l') || k == term.Key{Code: term.KeyRight}:
		which = 1
	case k.Code == term.KeyEsc:
		return false
	}
	if which < 0 {
		return true
	}
	if n := t.model.SelectedNode(); n != nil {
		t.askExtract(n, [2]bool{which != 1, which != 0})
	}
	return false
}

// askExtract asks where to extract the sides of n marked in which, the
// left first.
func (t *TreeScreen) askExtract(n *scan.Node, which [2]bool) {
	x := &extraction{rel: n.Path(), roots: t.roots}
	for i := range 2 {
		if which[i] {
			x.sides = append(x.sides, i)
		}
	}
	t.extracting = x
	t.askName()
}

// askName asks where to extract the side asked for. It offers the entry's
// name inside a directory named after the side, as left/name. When a
// single side is shown, it offers the entry's name on its own.
func (t *TreeScreen) askName() {
	x := t.extracting
	i := x.sides[x.cur]
	side := sideNames[i]
	name, title := view.EditRunes(side+"/"+path.Base(x.rel)), "Extract the "+side+" side"
	if t.single {
		name, title = view.EditRunes(path.Base(x.rel)), "Extract"
	}
	x.box = &view.ExtractBox{
		Step: view.ExtractName, Title: title,
		From: x.roots[i].Path(x.rel), Home: t.home,
		Name: &view.FilterBar{Query: name, Cursor: len(name)},
	}
}

// extractKey handles a key while the Extract box is open. The scan's
// lock need not be held.
func (t *TreeScreen) extractKey(k term.Key) {
	x := t.extracting
	b := x.box
	switch b.Step {
	case view.ExtractOverwrite:
		switch {
		case k == term.Rune('y') || k == term.Rune('Y'):
			t.nextExtract()
		case k == term.Rune('n') || k == term.Rune('N') || k.Code == term.KeyEsc:
			b.Step = view.ExtractName
		}
	case view.ExtractRunning:
		if k.Code == term.KeyEsc {
			x.cancel()
		}
	case view.ExtractDone:
		// Any key closes it.
		t.extracting = nil
	case view.ExtractName:
		switch {
		case k.Code == term.KeyEsc:
			t.extracting = nil
		case k.Code == term.KeyEnter:
			name, err := extract.Clean(view.EditText(b.Name.Query))
			if err != nil {
				t.app.ShowError(unableToExtract, errorTexts(err)...)
				return
			}
			// Else the side after would replace the one before, or be
			// written into it.
			for _, j := range x.sides[:x.cur] {
				if prev := x.names[j]; overlaps(name, prev) {
					t.app.ShowError(unableToExtract, fmt.Sprintf("The %s side is extracted to %s, which %s would overlap.", sideNames[j], prev, name))
					return
				}
			}
			x.names[x.sides[x.cur]] = name
			taken, err := t.app.Extract.Exists(name)
			switch {
			case err != nil:
				t.app.ShowError(unableToExtract, errorTexts(err)...)
			case taken:
				b.Step = view.ExtractOverwrite
			default:
				t.nextExtract()
			}
		case k.Code == term.KeyTab || k == term.Ctrl('r'):
			// The filter's modes mean nothing here.
		default:
			editKey(b.Name, k)
		}
	}
}

// sideNames are the names of the sides, the left first.
var sideNames = [2]string{"left", "right"}

// overlaps reports whether names a and b, cleaned, are the same, or
// either is in the other.
func overlaps(a, b string) bool {
	return a == b || strings.HasPrefix(a, b+"/") || strings.HasPrefix(b, a+"/")
}

// nextExtract asks where to extract the next side, or once all are named,
// extracts them in the background, as the box shows.
func (t *TreeScreen) nextExtract() {
	x := t.extracting
	if x.cur++; x.cur < len(x.sides) {
		t.askName()
		return
	}
	dir := t.app.Extract
	x.box = &view.ExtractBox{Step: view.ExtractRunning, Title: "Extracting", Into: dir.Path(""), Home: t.home}
	ctx, cancel := context.WithCancel(context.Background())
	x.cancel, x.done = cancel, make(chan struct{})
	t.app.stopExtract = func() {
		x.cancel()
		<-x.done
	}
	start := time.Now()
	go func() {
		defer func() {
			x.took = time.Since(start)
			cancel()
			close(x.done)
			t.app.Wake()
		}()
		// The total first, for the progress shown.
		for _, i := range x.sides {
			n, err := dir.Size(ctx, x.roots[i], x.rel)
			if err != nil {
				x.err = err
				return
			}
			x.progress.AddTotal(n)
		}
		for _, i := range x.sides {
			x.failing = i
			res, err := dir.Extract(ctx, x.roots[i], x.rel, x.names[i], &x.progress)
			if err != nil {
				if errors.Is(err, context.Canceled) {
					// What the sides before wrote too, and the
					// directories made on its way.
					for j, side := range x.wrote {
						_ = dir.Remove(side.Name, x.results[j])
					}
				}
				x.err = err
				return
			}
			x.results = append(x.results, res)
			side := sideNames[i]
			if t.single {
				side = "to"
			}
			x.wrote = append(x.wrote, view.ExtractSide{
				Side: side, Name: x.names[i],
				Entries: res.Entries, Bytes: res.Bytes, Skipped: len(res.Skipped), Failed: len(res.Failed),
			})
			for _, err := range res.Failed {
				x.failures = append(x.failures, err.Error())
			}
		}
	}()
}

// extractTick follows the extraction running, if any: its progress, and
// once it ended, what it wrote, or why it failed. It reports whether one
// still runs.
func (t *TreeScreen) extractTick() bool {
	x := t.extracting
	if x == nil || x.box.Step != view.ExtractRunning {
		return false
	}
	select {
	case <-x.done:
	default:
		x.box.Done, x.box.Total = x.progress.Bytes()
		x.box.Current = x.progress.Current()
		x.box.Failed = x.progress.Failed()
		return true
	}
	t.app.stopExtract = nil
	switch {
	case errors.Is(x.err, context.Canceled):
		t.extracting = nil
		t.message = "extracting stopped, and what it wrote removed"
	case x.err != nil:
		t.extracting = nil
		removed := fmt.Sprintf("What was written of the %s side is removed.", sideNames[x.failing])
		if t.single {
			removed = "What was written is removed."
		}
		texts := append(errorTexts(x.err), removed)
		for _, side := range x.wrote {
			// Of a side before, written whole.
			texts = append(texts, fmt.Sprintf("The %s side, extracted to %s before, is kept.", side.Side, side.Name))
		}
		t.app.ShowError(unableToExtract, texts...)
	default:
		x.box.Step, x.box.Title, x.box.Wrote, x.box.Took = view.ExtractDone, "Extracted", x.wrote, x.took
		x.box.Failures = x.failures
	}
	return false
}
