// SPDX-FileCopyrightText: 2026 Philip Eklöf
//
// SPDX-License-Identifier: MIT

package app

import (
	"errors"
	"time"

	"pxy.se/go/binate/internal/colors"
	"pxy.se/go/binate/internal/term"
	"pxy.se/go/binate/internal/view"
)

// ReadConfig configures the read screen.
type ReadConfig struct {
	Styles colors.Styles
	Home   string
	// Left and Right title the boxes.
	Left, Right string
	// Read reads the sides, in the background, and Status says how far it
	// has got, from the loop's goroutine as Read runs.
	Read   func() error
	Status func() view.ReadStatus
	// Next is the screen shown once Read is done without an error.
	Next func() Screen
	// Warnings, if set, returns what reading each side, the left first,
	// left out, once Read is done, shown in a popup over Next's screen.
	Warnings func() [2][]string
	// Back, if set, returns to the screen reading was started from, in
	// place of ending the loop, once the error popup is closed, or once
	// Read is done after Esc called Cancel, which makes it stop early.
	Back, Cancel func()
	// Single is set when Left is read to be shown on its own, without
	// Right.
	Single bool
}

// ReadError is why reading side Side, 0 for the left and 1 for the right,
// from Path, failed, as Read returns it.
type ReadError struct {
	Side int
	Path string
	Err  error
	// Warnings, if any, are what reading the archives on the way to Path
	// left out, shown after the error, as that may be why.
	Warnings []string
}

func (e *ReadError) Error() string { return e.Path + ": " + e.Err.Error() }

func (e *ReadError) Unwrap() error { return e.Err }

// ReadScreen shows a loading box while the sides are read before they
// can be scanned, as archives are, then the screen Next makes. If reading
// fails, it shows the error in the error popup over the box, and ends the
// loop once a key closes it, with the error for Err, or goes back if
// configured to.
type ReadScreen struct {
	app   *App
	cfg   ReadConfig
	start time.Time
	done  chan struct{}
	err   error
	// shown is whether the error has been shown, and canceled whether
	// Esc canceled reading.
	shown, canceled bool
}

// NewReadScreen starts reading and returns the screen showing it.
func NewReadScreen(a *App, cfg ReadConfig) *ReadScreen {
	r := &ReadScreen{app: a, cfg: cfg, start: time.Now(), done: make(chan struct{})}
	go func() {
		r.err = cfg.Read()
		close(r.done)
		a.Wake()
	}()
	return r
}

// Err returns why reading failed, once the loop has ended, or nil.
func (r *ReadScreen) Err() error {
	select {
	case <-r.done:
		return r.err
	default:
		return nil
	}
}

// Tick shows the next screen once reading is done, or if it failed, the
// error until a key closes it, then ends the loop or goes back, and else
// redraws as often as the tree while it scans. Canceled, it goes back
// once reading has stopped.
func (r *ReadScreen) Tick() time.Duration {
	select {
	case <-r.done:
	default:
		return scanRefresh
	}
	switch {
	case r.canceled:
		r.cfg.Back()
		return 0
	case r.err == nil:
		r.app.Main = r.cfg.Next()
		if r.cfg.Warnings != nil {
			if title, texts := warningTexts(r.cfg.Warnings(), r.cfg.Single); title != "" {
				r.app.ShowError(title, texts...)
			}
		}
		return 0
	case !r.shown && !r.app.tooSmall():
		r.shown = true
		title, err := "Unable to read", r.err
		var re *ReadError
		if errors.As(r.err, &re) {
			if !r.cfg.Single {
				title = [2]string{"Unable to read the left side", "Unable to read the right side"}[re.Side]
			}
			err = re.Err
		}
		texts := errorTexts(err)
		if re != nil {
			texts = append(texts, re.Warnings...)
		}
		r.app.ShowError(title, texts...)
	case r.cfg.Back != nil && r.shown && r.app.errTitle == "":
		// Closed, by any key, or Ctrl+c, which then quits too.
		r.cfg.Back()
		return 0
	case r.cfg.Back != nil:
		// Until the popup is closed, once there is room to show it.
	case r.app.errTitle == "" || r.app.tooSmall():
		// Closed, by any key, or Ctrl+c, which then quits too, or with no
		// room to show it, as the error is written once the loop ends.
		// Not waiting for another key, for the loop to end.
		r.app.Quit()
		return 0
	}
	// Until a key.
	return -1
}

// warningTexts returns the title and texts of the popup of warnings, of
// each side, the left first, or "" if there are none. When single is set,
// only the left side is shown, and its warnings are listed without naming
// a side.
func warningTexts(w [2][]string, single bool) (string, []string) {
	switch {
	case single && len(w[0]) > 0:
		return [2]string{"Warning", "Warnings"}[min(len(w[0]), 2)-1], w[0]
	case len(w[0]) > 0 && len(w[1]) > 0:
		var texts []string
		for i, side := range [2]string{"On the left, ", "On the right, "} {
			for _, text := range w[i] {
				texts = append(texts, side+text)
			}
		}
		return "Warnings about both sides", texts
	case len(w[0]) > 0:
		return [2]string{"Warning", "Warnings"}[min(len(w[0]), 2)-1] + " about the left side", w[0]
	case len(w[1]) > 0:
		return [2]string{"Warning", "Warnings"}[min(len(w[1]), 2)-1] + " about the right side", w[1]
	}
	return "", nil
}

func (r *ReadScreen) Draw(s *term.Screen) {
	st := r.cfg.Status()
	st.Elapsed = time.Since(r.start)
	st.Failed = r.Err() != nil
	st.Single = r.cfg.Single
	view.DrawRead(s, r.cfg.Styles, r.cfg.Home, r.cfg.Left, r.cfg.Right, st)
}

// Key handles Esc, which cancels reading if it can go back. The app's
// keys, as Ctrl+c, still work.
func (r *ReadScreen) Key(k term.Key) bool {
	if k.Code != term.KeyEsc || r.cfg.Back == nil || r.canceled || r.Err() != nil {
		return false
	}
	r.canceled = true
	if r.cfg.Cancel != nil {
		r.cfg.Cancel()
	}
	return true
}
