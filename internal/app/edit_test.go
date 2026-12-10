// SPDX-FileCopyrightText: 2026 Philip Eklöf
//
// SPDX-License-Identifier: MIT

package app

import (
	"errors"
	"io"
	"os"
	"strings"
	"sync"
	"testing"
	"testing/iotest"
	"time"

	"pxy.se/go/binate/internal/source"
	"pxy.se/go/binate/internal/term"
)

type gatedArchive struct{ gatedRoot }

func (gatedArchive) Archive() string { return "tar" }

// editCopyRoot opens file for any path, to feed the copy a reader of the
// test's choosing.
type editCopyRoot struct {
	source.Root
	file source.File
}

func (r editCopyRoot) Open(string, bool) (source.File, error) { return r.file, nil }

// editCopyFile is a file whose contents are read from r, while its size
// is still that of the file.
type editCopyFile struct {
	source.File
	r io.Reader
}

func (f editCopyFile) Read(b []byte) (int, error) { return f.r.Read(b) }

// TestEditCopyChecksEOF checks that a copy is offered only when the file
// ends where its size says. A Git object whose checksum fails after its
// contents have been read, a file that grew and one that shrank while
// being copied are each refused, and the staging file is cleared.
func TestEditCopyChecksEOF(t *testing.T) {
	const name = "f"
	disk := source.Disk(writeTestFiles(t, map[string]string{name: "contents"}))
	checksum := errors.New("bad checksum")
	for _, tc := range []struct {
		name   string
		reader func(f source.File) io.Reader
		want   string
	}{
		{"checksum", func(f source.File) io.Reader { return io.MultiReader(f, iotest.ErrReader(checksum)) }, checksum.Error()},
		{"grew", func(f source.File) io.Reader { return io.MultiReader(f, strings.NewReader("more")) }, "the file grew during copying"},
		{"shrank", func(f source.File) io.Reader { return io.LimitReader(f, 3) }, "the file shrank during copying"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, err := disk.Open(name, false)
			if err != nil {
				t.Fatal(err)
			}
			defer f.Close()
			a := testApp(100, 30)
			a.EditCopy, err = os.CreateTemp(t.TempDir(), "copy-")
			if err != nil {
				t.Fatal(err)
			}
			defer a.EditCopy.Close()
			root := editCopyRoot{disk, editCopyFile{f, tc.reader(f)}}
			a.startEditCopy(EditSide{Rel: name, copyFrom: root})
			copying := a.copying
			<-copying.done
			if copying.err == nil || !strings.Contains(copying.err.Error(), tc.want) {
				t.Fatalf("copy error = %v, want %q", copying.err, tc.want)
			}
			if tc.name == "checksum" && !errors.Is(copying.err, checksum) {
				t.Errorf("copy error = %v, does not wrap %v", copying.err, checksum)
			}
			if info, err := a.EditCopy.Stat(); err != nil || info.Size() != 0 {
				t.Errorf("the failed copy was not cleared: %v, %v", info, err)
			}
			a.editCopyTick()
			if a.errTitle != editFailed {
				t.Errorf("error popup = %q, want %q", a.errTitle, editFailed)
			}
		})
	}
}

// TestEditCopyCancellation holds the copy partway through so progress and
// cancellation can be checked without depending on file size or disk speed.
func TestEditCopyCancellation(t *testing.T) {
	const name = "image.img"
	dir := writeTestFiles(t, map[string]string{name: strings.Repeat("x", 1<<20)})
	for _, tc := range []struct {
		name      string
		key       term.Key
		quit      bool
		completed bool
	}{
		{name: "Esc", key: term.Key{Code: term.KeyEsc}},
		{name: "Ctrl+c", key: term.Ctrl('c'), quit: true},
		{name: "Esc before launch", key: term.Key{Code: term.KeyEsc}, completed: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := testApp(100, 30)
			main := &keyScreen{}
			a.Main, a.HasEditor = main, true
			tmp, err := os.CreateTemp(t.TempDir(), "copy-")
			if err != nil {
				t.Fatal(err)
			}
			a.EditCopy = tmp
			gate := make(chan struct{})
			release := sync.OnceFunc(func() { close(gate) })
			t.Cleanup(func() {
				release()
				a.stopRunning()
				_ = tmp.Close()
			})
			root := gatedArchive{gatedRoot{source.Disk(dir), gate}}
			if _, why := a.Edit([2]EditSide{{Path: "outer.tar:" + name, Rel: name, copyFrom: root}}, "", true, nil); len(why) != 0 {
				t.Fatal(why)
			}
			copying := a.copying
			if copying == nil {
				t.Fatal("the copy was not started")
			}
			deadline := time.Now().Add(5 * time.Second)
			for copying.copied.Load() == 0 {
				if time.Now().After(deadline) {
					t.Fatal("the copy did not start")
				}
				time.Sleep(time.Millisecond)
			}
			copying.draw(a.screen, a.Styles)
			for _, want := range []string{"Copying for editor", "  3%", "32 KiB of 1.0 MiB", name, "Esc cancels"} {
				if got := a.screen.String(); !strings.Contains(got, want) {
					t.Errorf("the progress box lacks %q:\n%s", want, got)
				}
			}
			waitDone := func() {
				t.Helper()
				select {
				case <-copying.done:
				case <-time.After(5 * time.Second):
					t.Fatal("the copy did not stop")
				}
			}
			if tc.completed {
				release()
				waitDone()
				if copying.err != nil {
					t.Fatal(copying.err)
				}
			}
			a.key(term.Rune('j'))
			a.key(tc.key)
			if len(main.keys) != 0 || copying.ctx.Err() == nil || a.confirming != tc.quit {
				t.Errorf("keys reached the screen: %v, cancel: %v, quit prompt: %v", main.keys, copying.ctx.Err(), a.confirming)
			}
			release()
			waitDone()
			if a.editCopyTick() || a.copying != nil || a.errTitle != "" {
				t.Errorf("copy still shown or error after canceling: %v, %q", a.copying != nil, a.errTitle)
			}
			if info, err := tmp.Stat(); err != nil || info.Size() != 0 {
				t.Errorf("the staging file was not cleared: %v, %v", info, err)
			}
		})
	}
}
