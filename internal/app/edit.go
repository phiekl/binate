// SPDX-FileCopyrightText: 2026 Philip Eklöf
//
// SPDX-License-Identifier: MIT

package app

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"sync/atomic"

	"pxy.se/go/binate/internal/colors"
	"pxy.se/go/binate/internal/scan"
	"pxy.se/go/binate/internal/source"
	"pxy.se/go/binate/internal/supervise"
	"pxy.se/go/binate/internal/term"
	"pxy.se/go/binate/internal/view"
)

// EditSide is a side as e sees it.
type EditSide struct {
	// Path is shown in the popup.
	Path string
	// Rel is relative to copyFrom for a read-only copy, and to
	// the parent's disk target for an edit in place.
	Rel string
	// Why is why the side can't be edited, or empty if it can.
	Why string
	// copyFrom supplies the file for a read-only copy. It is nil for an
	// edit in place.
	copyFrom source.Root
}

// whyNotEditable says why a side of kind k can't be opened in the editor.
func whyNotEditable(k scan.Kind) string {
	switch k {
	case scan.Missing:
		return "missing"
	case scan.File:
		return ""
	case scan.Dir:
		return "a directory"
	case scan.Symlink:
		return "a symlink"
	}
	return notRegular
}

// Titles of the error popup: when no side can be edited, when editing
// failed, and when an entry of the tree doesn't open in the diff view.
const (
	unableToEdit = "Unable to edit"
	editFailed   = "Failed to edit"
	unableToOpen = "Unable to open"
)

// notRegular is why a side can't be edited, when nothing more specific is.
const notRegular = "not a regular file"

// noEditCopy is why a side needs a copy but has no staging file.
const noEditCopy = "unavailable for read-only editing"

// noEditCopyMessage is the error popup's text when no side can be opened
// for want of the staging file.
const noEditCopyMessage = "The temporary file for read-only editing is unavailable."

// onDisk reports whether root is in the file system.
func onDisk(root source.Root) bool {
	_, ok := root.(source.DiskRoot)
	return ok
}

// isArchive reports whether root is an archive, which records what a file
// system does but holds no files on disk.
func isArchive(root source.Root) bool {
	_, ok := root.(source.Archive)
	return ok
}

// inRevision reports whether root is a revision of a version control
// system, as git's, or its index, which records neither owners nor
// times.
func inRevision(root source.Root) bool {
	return !onDisk(root) && !isArchive(root)
}

// EditDone is called after an attempt to edit a side in place, with 0 for
// the left side. An error editing has been shown in the error popup by then.
type EditDone func(side int)

// editor is an edit in progress: the popup, then the request.
type editor struct {
	app   *App
	sides [2]EditSide
	popup *view.EditPopup
	done  EditDone
}

// Edit starts editing one of sides. With either editable, it returns the
// popup's editor, the popup listing only those that are, so that none
// seems edited that isn't, and why the other isn't. With none, or no editor set, it returns why,
// for the error popup: sides that can't be edited for different reasons
// as a list. When single is set, only the left side is shown, and it is
// edited straight away without the popup.
func (a *App) Edit(sides [2]EditSide, home string, single bool, done EditDone) (*editor, []string) {
	if single {
		return nil, a.editOne(sides, done)
	}
	if !a.HasEditor {
		return nil, []string{"Environment variable VISUAL or EDITOR must be set."}
	}
	if sides[0].Why == "" || sides[1].Why == "" {
		return &editor{app: a, sides: sides, done: done,
			popup: view.NewEditPopup(home, sides[0].Path, sides[1].Path,
				[2]string{sides[0].Why, sides[1].Why}, [2]bool{sides[0].copyFrom != nil, sides[1].copyFrom != nil})}, nil
	}
	why := "Neither side is a regular file"
	l, r := sides[0].Why, sides[1].Why
	switch {
	case l == noEditCopy && r == noEditCopy:
		return nil, []string{noEditCopyMessage}
	case l == noEditCopy || r == noEditCopy:
		return nil, []string{"Neither side can be edited:", "The left side is " + l + ".", "The right side is " + r + "."}
	}
	if l == r || l == notRegular || r == notRegular {
		return nil, []string{why + "."}
	}
	return nil, []string{why + ":", "The left side is " + l + ".", "The right side is " + r + "."}
}

// editOne edits the left of sides, which is shown on its own. If the file
// can't be edited, it returns the reason for the error popup instead.
func (a *App) editOne(sides [2]EditSide, done EditDone) []string {
	switch why := sides[0].Why; {
	case why == noEditCopy:
		return []string{noEditCopyMessage}
	case why != "":
		return []string{"This is " + why + "."}
	case !a.HasEditor:
		return []string{"Environment variable VISUAL or EDITOR must be set."}
	}
	(&editor{app: a, sides: sides, done: done}).run(0)
	return nil
}

// noSide is what sidePickerKey returns when a key chooses no side.
const noSide = -1

// sidePickerKey handles the key k while the side picker p is open on
// the screen s, and returns the side chosen, 0 for the left, 1 for the
// right or view.BothSides, or noSide, and whether the popup is still
// open. Enter and Space choose the selected side, h or Left the left
// side and l or Right the right one, each only when the popup lists it,
// and the keys that move through Help move the selection. own is the
// key that opens the popup, or 0 for none. It chooses both sides when
// the popup lists a row for both, and closes the popup otherwise. Esc
// closes the popup, and other keys are ignored.
func sidePickerKey(p *view.SidePopup, s *term.Screen, k term.Key, own rune) (side int, open bool) {
	switch {
	case k == term.Key{Code: term.KeyEnter} || k == term.Rune(' '):
		return p.Side(), false
	case listKey(p.Help, s, k):
	case own != 0 && k == term.Rune(own):
		if p.Offers(view.BothSides) {
			return view.BothSides, false
		}
		return noSide, false
	case (k == term.Rune('h') || k == term.Key{Code: term.KeyLeft}) && p.Offers(0):
		return 0, false
	case (k == term.Rune('l') || k == term.Key{Code: term.KeyRight}) && p.Offers(1):
		return 1, false
	case k.Code == term.KeyEsc:
		return noSide, false
	}
	return noSide, true
}

// Key handles a key while the popup is open, as sidePickerKey does, and
// reports whether it's still open. A side chosen is edited, and e, which
// opens the popup, closes it.
func (e *editor) Key(k term.Key) bool {
	i, open := sidePickerKey(e.popup, e.app.screen, k, 'e')
	if i != noSide {
		e.run(i)
	}
	return open
}

// Draw draws the popup.
func (e *editor) Draw(s *term.Screen, st colors.Styles) {
	e.popup.Draw(s, st)
}

// run has the parent edit side i, with the terminal released. It calls
// done afterwards for edits in place.
func (e *editor) run(i int) {
	es := e.sides[i]
	if es.copyFrom != nil {
		e.app.startEditCopy(es)
		return
	}
	side := supervise.Left
	if i == 1 {
		side = supervise.Right
	}
	err := e.app.Release(func() error {
		return e.app.client.Edit(side, es.Rel)
	})
	if err != nil {
		e.app.ShowError(editFailed, errorTexts(err)...)
	}
	if e.done != nil {
		e.done(i)
	}
}

// editCopy stages one file while the app shows its progress.
type editCopy struct {
	// side supplies the file being copied.
	side EditSide
	// ctx is canceled by cancel when the user cancels the copy or Run
	// ends.
	ctx    context.Context
	cancel context.CancelFunc
	// done is closed once the copy has stopped, and err is the copy's
	// error, which is read only after that.
	done chan struct{}
	err  error
	// copied and total are the bytes copied so far and the file's size,
	// for the progress box.
	copied, total atomic.Int64
}

// startEditCopy starts copying the file of side into the staging file
// in the background. The loop shows its progress, and editCopyTick starts
// the editor once the copy is done.
func (a *App) startEditCopy(side EditSide) {
	ctx, cancel := context.WithCancel(context.Background())
	c := &editCopy{side: side, ctx: ctx, cancel: cancel, done: make(chan struct{})}
	a.copying = c
	tmp := a.EditCopy
	go func() {
		c.err = c.stage(tmp)
		if c.err == nil {
			c.err = ctx.Err()
		}
		if c.err != nil {
			_ = tmp.Truncate(0)
		}
		close(c.done)
		a.Wake()
	}()
}

// stage fills the staging file from offset zero for the next editor launch.
func (c *editCopy) stage(tmp *os.File) error {
	if err := c.ctx.Err(); err != nil {
		return err
	}
	f, err := c.side.copyFrom.Open(c.side.Rel, false)
	if err != nil {
		return err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return err
	}
	c.total.Store(info.Size())
	if err := tmp.Truncate(0); err != nil {
		return fmt.Errorf("clearing the temporary edit file (%w)", err)
	}
	if _, err := tmp.Seek(0, io.SeekStart); err != nil {
		return fmt.Errorf("rewinding the temporary edit file (%w)", err)
	}
	if _, err := io.CopyN(tmp, editCopyReader{c.ctx, f, &c.copied}, info.Size()); err != nil {
		// CopyN reports io.EOF when the file ends before its size.
		if errors.Is(err, io.EOF) {
			return errors.New("the file shrank during copying")
		}
		return fmt.Errorf("copying the file (%w)", err)
	}
	if err := c.ctx.Err(); err != nil {
		return err
	}
	// Git readers check the object size and checksum at EOF, after the
	// bytes counted by CopyN. Check EOF before offering the copy.
	var extra [1]byte
	if _, err := io.ReadFull(f, extra[:]); err != io.EOF {
		if err != nil {
			return fmt.Errorf("copying the file (%w)", err)
		}
		return errors.New("the file grew during copying")
	}
	return nil
}

// editCopyReader checks for cancellation between chunks and counts the bytes
// read, as extraction does.
type editCopyReader struct {
	ctx    context.Context
	src    io.Reader
	copied *atomic.Int64
}

func (r editCopyReader) Read(b []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	n, err := r.src.Read(b)
	if canceled := r.ctx.Err(); canceled != nil {
		return 0, canceled
	}
	r.copied.Add(int64(n))
	return n, err
}

// editCopyTick hands a complete copy to the editor on the app's goroutine.
// While the copy is running it asks the loop to keep refreshing the box.
func (a *App) editCopyTick() bool {
	c := a.copying
	if c == nil {
		return false
	}
	select {
	case <-c.done:
	default:
		return true
	}
	a.copying = nil
	defer c.cancel()
	if c.err == nil {
		defer a.EditCopy.Truncate(0)
	}
	if c.ctx.Err() == nil {
		err := c.err
		if err == nil {
			err = a.Release(func() error { return a.client.EditCopy(path.Base(c.side.Rel)) })
		}
		if err != nil {
			a.ShowError(editFailed, errorTexts(err)...)
		}
	}
	return false
}

// draw shows the copy's progress in a box like the Extract box.
func (c *editCopy) draw(s *term.Screen, st colors.Styles) {
	box := view.ExtractBox{
		Step: view.EditCopyRunning, Title: "Copying for editor", Current: c.side.Path,
		Done: c.copied.Load(), Total: c.total.Load(),
	}
	box.Draw(s, st)
}
