// SPDX-FileCopyrightText: 2026 Philip Eklöf
//
// SPDX-License-Identifier: MIT

package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	gouki "pxy.se/go/uki"

	"pxy.se/go/binate/internal/ptytest"
	"pxy.se/go/binate/internal/ukitest"
)

// ukiOf returns a UKI of a kernel, the command line and an initrd, and the
// files of its stub and sections, initrds left packed, as binate shows
// them.
func ukiOf(t *testing.T, cmdline string) ([]byte, map[string]string) {
	t.Helper()
	data := ukitest.UKI(
		ukitest.Section{Name: "linux", Data: "kernel"},
		ukitest.Section{Name: "cmdline", Data: cmdline},
		ukitest.Section{Name: "initrd", Data: ukiInitrd},
	)
	im, err := gouki.Parse(bytes.NewReader(data), int64(len(data)), "")
	if err != nil {
		t.Fatal(err)
	}
	stub, err := im.Stub(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	return data, map[string]string{
		"stub": string(stub), "stub.sbat": "sbat,1\n", "00.linux": "kernel",
		"01.cmdline": strings.Join(strings.Fields(cmdline), "\n") + "\n",
		"02.initrd":  ukiInitrd,
	}
}

// ukiInitrd is the initrd of ukiOf, a file of its own as it is packed.
const ukiInitrd = "\x1f\x8b initrd"

// TestUKIArchives checks UKIs compared with the files of their stubs and
// sections, with each other, as imaginate tells them, and read from a pipe.
func TestUKIArchives(t *testing.T) {
	data, files := ukiOf(t, "quiet  root=/dev/sda")
	extracted := writeFiles(t, files)
	changedData, _ := ukiOf(t, "quiet root=/dev/sdb")
	tmp := t.TempDir()
	uki := writeFile(t, filepath.Join(tmp, "uki.efi"), data)
	changed := writeFile(t, filepath.Join(tmp, "changed.efi"), changedData)
	for _, tc := range []struct {
		name  string
		cmd   func() []string
		archs bool
		want  string
	}{
		{"same as its extraction", func() []string { return []string{"uki:" + uki, extracted} }, false, "[5 identical]"},
		{"of another command line", func() []string { return []string{"uki:" + uki, "uki:" + changed} }, false, "[4 identical] [1 contents]"},
		{"told by imaginate", func() []string { return []string{uki, extracted} }, true, "[5 identical]"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			pt := ptytest.Open(t, 100, 30)
			if tc.archs {
				pt.Start(imaginate(t, tc.cmd()...))
			} else {
				pt.Start(binate(t, tc.cmd()...))
			}
			offset := pt.Wait(0, enterScreen)
			pt.WaitScreen(100, 30, offset, tc.want)
			quit(t, pt, offset, "x")
			if code := pt.Exit(); code != 0 {
				t.Errorf("exit status %d", code)
			}
		})
	}

	t.Run("pipe", func(t *testing.T) {
		r, w, err := os.Pipe()
		if err != nil {
			t.Fatal(err)
		}
		go func() {
			_, _ = w.Write(data)
			_ = w.Close()
		}()
		pt := ptytest.Open(t, 100, 30)
		cmd := binate(t, extracted, "uki:/dev/fd/3")
		cmd.ExtraFiles = []*os.File{r}
		pt.Start(cmd)
		_ = r.Close()
		offset := pt.Wait(0, enterScreen)
		pt.WaitScreen(100, 30, offset, "[5 identical]")
		quit(t, pt, offset, "x")
		if code := pt.Exit(); code != 0 {
			t.Errorf("exit status %d", code)
		}
	})
}

// TestUKIErrors checks the errors of uki: arguments and images.
func TestUKIErrors(t *testing.T) {
	dir := t.TempDir()
	garbage := writeFile(t, filepath.Join(dir, "garbage.efi"), bytes.Repeat([]byte("not a UKI "), 200))
	empty := writeFile(t, filepath.Join(dir, "empty.efi"), nil)
	stub := writeFile(t, filepath.Join(dir, "stub.efi"), ukitest.UKI())
	for _, tc := range []struct {
		args []string
		want string
		// popup is whether it fails reading, on the screen.
		popup bool
	}{
		{[]string{"uki:", dir}, "no archive after uki:, as uki:old.efi", false},
		{[]string{"uki:" + garbage, dir}, garbage + ": the image is not a PE file", true},
		{[]string{"uki:" + empty, dir}, empty + ": empty, not a UKI", true},
		{[]string{"uki:" + stub, dir}, stub + ": the image has no .linux section", true},
	} {
		code, out := failing(t, binateWithin(t, 10*time.Second, tc.args...), tc.popup)
		if code != 2 || !strings.Contains(out, tc.want) {
			t.Errorf("%q: exit status %d, output %q, want %q", tc.args, code, out, tc.want)
		}
	}
}

// TestUKIOpenInitrd checks that an initrd in a UKI, opened in the tree,
// or given after the image and a colon, is read as an initrd and compared
// with the directory it was made of.
func TestUKIOpenInitrd(t *testing.T) {
	dir := writeFiles(t, map[string]string{"same": "x\n", "changed": "one\n"})
	other := writeFiles(t, map[string]string{"same": "x\n", "changed": "two\n"})
	data := ukitest.UKI(
		ukitest.Section{Name: "linux", Data: "kernel"},
		ukitest.Section{Name: "initrd", Data: string(gzipped(t, cpioOf(t, dir)))},
	)
	uki := writeFile(t, filepath.Join(t.TempDir(), "uki.efi"), data)
	pt := ptytest.Open(t, 100, 30)
	pt.Start(imaginate(t, uki, other))
	offset := pt.Wait(0, enterScreen)
	screen := func(want string) string { return pt.WaitScreen(100, 30, offset, want) }
	screen("[4 left] [2 right]")
	pt.Write("/initrd\r")
	chooseInMenu(t, pt, offset, "o")
	screen("[1 identical] [1 contents]")
	screen("uki.efi:01.initrd")
	// Back, then the search ended.
	pressEsc(pt)
	pressEsc(pt)
	screen("[4 left] [2 right]")
	quit(t, pt, offset, "x")
	if code := pt.Exit(); code != 0 {
		t.Errorf("exit status %d", code)
	}

	// The same, given after the image and a colon.
	pt = ptytest.Open(t, 100, 30)
	pt.Start(imaginate(t, uki+":01.initrd", other))
	offset = pt.Wait(0, enterScreen)
	screen("[1 identical] [1 contents]")
	quit(t, pt, offset, "x")
	if code := pt.Exit(); code != 0 {
		t.Errorf("exit status %d", code)
	}
}
