// SPDX-FileCopyrightText: 2026 Philip Eklöf
//
// SPDX-License-Identifier: MIT

package view

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"pxy.se/go/binate/internal/colors"
	"pxy.se/go/binate/internal/display"
	"pxy.se/go/binate/internal/term"
)

// extractWidth is the widest the Extract box is drawn.
const extractWidth = 76

// ExtractStep is what the Extract box shows.
type ExtractStep int

const (
	// ExtractName asks where to extract a side.
	ExtractName ExtractStep = iota
	// ExtractOverwrite asks whether to replace what the name holds.
	ExtractOverwrite
	// ExtractRunning shows how far extracting has got.
	ExtractRunning
	// ExtractDone says what was extracted.
	ExtractDone
	// EditCopyRunning shows how far copying a file for the editor has got.
	EditCopyRunning
)

// ExtractSide is what extracting a side wrote: its name in the extract
// directory, the entries and bytes, how many entries it left out, and how
// many could not be read.
type ExtractSide struct {
	Side    string
	Name    string
	Entries int
	Bytes   int64
	Skipped int
	Failed  int
}

// maxFailures is the most errors of entries that could not be read the
// box lists once done.
const maxFailures = 5

// ExtractBox shows the stages of extraction or the progress of copying a
// file for the editor. Each row is a value after its label, as in the panels.
// Paths are wrapped to fit, except for the file being written.
type ExtractBox struct {
	Step  ExtractStep
	Title string
	// From is the entry's path, and Name, being edited, where to, in the
	// extract directory.
	From string
	Name *FilterBar
	// Done and Total are the bytes written, of those to write, Current
	// the path of the file being written, and Failed how many entries
	// could not be read.
	Done, Total int64
	Current     string
	Failed      int64
	// Wrote is what each side's extraction wrote, in Took, Failures why
	// entries could not be read, and Into the directory they are in.
	Wrote    []ExtractSide
	Failures []string
	Took     time.Duration
	Into     string
	// Home is shown as ~ in the paths.
	Home string
}

// extractLabelW is the width of the labels' column, before " │ ".
const extractLabelW = 6

// boxRow is a row of the Extract box: a value after its label, if any.
type boxRow struct {
	label string
	text  []display.Glyph
	style term.Style
	// field is the name being edited, and progress the bar.
	field, progress bool
}

// hintKey is a key of the box's last row and what it does.
type hintKey struct{ key, does string }

// Draw draws the box centred on s.
func (b *ExtractBox) Draw(s *term.Screen, st colors.Styles) {
	w := min(extractWidth, max(s.W-4, 0))
	textW := max(w-6, 1)
	valueW := max(textW-extractLabelW-3, 1)
	accent := st.Accent
	dim := st.Border.On(accent)
	warn := st.QuitKey.On(accent)
	var rows []boxRow
	// lines returns text wrapped, on at most most rows, if most is above
	// 0, the rest shortened in the middle onto the last.
	lines := func(text string, most int) [][]display.Glyph {
		ls := breakLines(display.Name(text), valueW)
		if most > 0 && len(ls) > most {
			rest := slices.Concat(ls[most-1:]...)
			ls = append(ls[:most-1:most-1], ShortenMiddle(rest, valueW))
		}
		return ls
	}
	// add adds ls after label, the label on the first row.
	add := func(label string, ls [][]display.Glyph, style term.Style) {
		for i, l := range ls {
			if i > 0 {
				label = ""
			}
			rows = append(rows, boxRow{label: label, text: l, style: style})
		}
	}
	// value adds text after label, wrapped.
	value := func(label, text string, style term.Style) {
		add(label, lines(text, 0), style)
	}
	// The rows the box holds, which the path extracted from is shortened
	// to fit with the name and the warning, never hidden.
	room := max(s.H-6, 1)
	var hints []hintKey
	title := b.Title
	switch b.Step {
	case ExtractName:
		add("from", lines(HomePath(b.From, b.Home), max(room-1, 1)), accent)
		rows = append(rows, boxRow{label: "to", field: true})
		hints = []hintKey{{"Enter", "extracts"}, {"Esc", "cancels"}}
	case ExtractOverwrite:
		warning := lines("This exists, and is replaced with all it holds.", 0)
		to := lines(EditText(b.Name.Query), max(room-len(warning)-1, 1))
		add("from", lines(HomePath(b.From, b.Home), max(room-len(warning)-len(to), 1)), accent)
		add("to", to, accent.With(term.Bold))
		add("", warning, warn)
		hints = []hintKey{{"y", "replaces it"}, {"n", "goes back to the name"}}
	case ExtractRunning, EditCopyRunning:
		if b.Step == ExtractRunning {
			value("into", HomePath(b.Into, b.Home), accent)
		}
		rows = append(rows, boxRow{label: "", progress: true})
		amount := byteSize(b.Done) + " of " + byteSize(b.Total)
		rows = append(rows, boxRow{label: "", text: display.Plain(amount), style: accent})
		rows = append(rows, boxRow{label: "file", text: ShortenMiddle(display.Name(b.Current), valueW), style: dim})
		if b.Failed > 0 {
			value("failed", fmt.Sprintf("%d %s could not be read", b.Failed, plural(int(b.Failed), "entry", "entries")), warn)
		}
		if b.Step == EditCopyRunning {
			hints = []hintKey{{"Esc", "cancels"}}
		} else {
			hints = []hintKey{{"Esc", "stops, removing what it wrote"}}
		}
	case ExtractDone:
		var entries, skipped, failed int
		var bytes int64
		for _, side := range b.Wrote {
			value(side.Side, side.Name, accent.With(term.Bold))
			value("", amountOf(side.Entries, side.Bytes), accent)
			if side.Skipped > 0 {
				value("", fmt.Sprintf("%d %s left out", side.Skipped, plural(side.Skipped, "entry of another type", "entries of other types")), warn)
			}
			if side.Failed > 0 {
				value("", fmt.Sprintf("%d could not be read", side.Failed), warn)
			}
			entries, bytes, skipped, failed = entries+side.Entries, bytes+side.Bytes, skipped+side.Skipped, failed+side.Failed
		}
		if failed == 0 {
			title = "✓ " + title
		} else {
			title += fmt.Sprintf(", except %d %s that could not be read", failed, plural(failed, "entry", "entries"))
		}
		value("into", HomePath(b.Into, b.Home), accent)
		if len(b.Wrote) > 1 {
			value("total", amountOf(entries, bytes), accent)
		}
		value("took", fmt.Sprintf("%.1fs", b.Took.Seconds()), accent)
		for i, f := range b.Failures[:min(len(b.Failures), maxFailures)] {
			label := ""
			if i == 0 {
				label = "failed"
			}
			value(label, f, warn)
		}
		if n := failed - min(len(b.Failures), maxFailures); n > 0 {
			value("", fmt.Sprintf("and %d more", n), warn)
		}
		hints = []hintKey{{"any key", "closes"}}
	}
	h := min(len(rows)+6, s.H)
	x, y := (s.W-w)/2, max((s.H-h)/2, 0)
	esc := rowEscape(st.Escape, accent)
	Panel(s, accent, x, y, w, h)
	if h < 6 {
		return
	}
	s.Text(x+3, y+1, textW, display.Name(title), accent.With(term.Bold), esc)
	s.Label(x, y+2, w, "├"+strings.Repeat("─", max(w-2, 0))+"┤", accent)
	top, last := y+3, y+h-3
	valueX := x + 3 + extractLabelW + 3
	for i, r := range rows {
		ry := top + i
		if ry >= last {
			break
		}
		// The label right-aligned before its divider, as in the panels.
		s.Label(x+3+extractLabelW-len(r.label), ry, len(r.label), r.label, dim)
		s.Label(x+3+extractLabelW+1, ry, 1, "│", dim)
		if r.progress {
			f := 0.0
			if b.Total > 0 {
				f = float64(b.Done) / float64(b.Total)
			}
			drawProgress(s, valueX, ry, valueW, f, accent, dim)
			continue
		}
		if r.field {
			// As Help's selected row: without colour, not reversed as
			// the box is.
			field := st.HelpSelect
			s.Fill(valueX-1, ry, valueW+1, field)
			drawInput(s, valueX, ry, max(valueW-1, 1), b.Name.Query, b.Name.Cursor, field, rowEscape(st.Escape, field))
			continue
		}
		s.Text(valueX, ry, valueW, r.text, r.style, esc)
	}
	// The keys, bold, and what they do.
	hx := x + 3
	for i, k := range hints {
		if i > 0 {
			hx += s.Label(hx, y+h-2, max(x+w-3-hx, 0), "  ", dim)
		}
		hx += s.Label(hx, y+h-2, max(x+w-3-hx, 0), k.key, warn)
		hx += s.Label(hx, y+h-2, max(x+w-3-hx, 0), " "+k.does, dim)
	}
}

// amountOf says how many entries and bytes, as "5 entries, 1.2 MiB".
func amountOf(entries int, bytes int64) string {
	return fmt.Sprintf("%d %s, %s", entries, plural(entries, "entry", "entries"), byteSize(bytes))
}

// plural returns one if n is 1, and else many.
func plural(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}
