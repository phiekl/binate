// SPDX-FileCopyrightText: 2026 Philip Eklöf
//
// SPDX-License-Identifier: MIT

package main

import (
	"bytes"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"pxy.se/go/initrd/cpio"

	"pxy.se/go/binate/internal/ptytest"
)

// cpioOf returns a newc archive of the tree at dir, as
// find . | cpio -o -H newc makes it in dir, with a "." entry, its modes,
// owners and mtimes.
func cpioOf(t *testing.T, dir string) []byte {
	t.Helper()
	var buf bytes.Buffer
	w := cpio.NewWriter(&buf)
	ino := uint32(0)
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(dir, p)
		if err != nil {
			return err
		}
		ino++
		st := info.Sys().(*syscall.Stat_t)
		e := cpio.Entry{Name: filepath.ToSlash(rel), Mode: st.Mode, UID: st.Uid, GID: st.Gid, Nlink: 1, Mtime: info.ModTime().Unix(), Inode: ino}
		var data []byte
		switch {
		case d.Type().IsRegular():
			if data, err = os.ReadFile(p); err != nil {
				return err
			}
		case d.Type() == fs.ModeSymlink:
			target, err := os.Readlink(p)
			if err != nil {
				return err
			}
			data = []byte(target)
		}
		e.Size = int64(len(data))
		if err := w.WriteHeader(&e); err != nil {
			return err
		}
		_, err = w.Write(data)
		return err
	})
	if err == nil {
		err = w.Close()
	}
	if err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// TestCpioArchives checks initrds compared with the tree they were made
// of, with a directory and with a tar archive, and read from a pipe: of an
// uncompressed archive followed by a compressed one, as dracut makes them,
// of which the later replaces what the earlier has at its names.
func TestCpioArchives(t *testing.T) {
	dir := writeFiles(t, map[string]string{"same": "x\n", "changed": "one\n", "sub/f": "f\n"})
	other := writeFiles(t, map[string]string{"same": "x\n", "changed": "two\n", "sub/f": "f\n", "new": "n\n"})
	early := writeFiles(t, map[string]string{"changed": "early\n", "kernel/x86/microcode/GenuineIntel.bin": "ucode\n"})
	tmp := t.TempDir()
	own := writeFile(t, filepath.Join(tmp, "dir.img"), cpioOf(t, dir))
	changed := writeFile(t, filepath.Join(tmp, "other.img"), cpioOf(t, other))
	initrd := writeFile(t, filepath.Join(tmp, "initrd.img"), append(cpioOf(t, early), gzipped(t, cpioOf(t, other))...))
	tarred := writeFile(t, filepath.Join(tmp, "dir.tar"), tarOf(t, dir, nil))
	for _, tc := range []struct {
		name        string
		left, right string
		want        string
	}{
		{"same as its tree", "cpio:" + own, dir, "[3 identical]"},
		{"with a directory", "cpio:" + changed, dir, "[2 identical] [1 left] [1 contents]"},
		{"with a tar archive", "cpio:" + changed, "tar:" + tarred, "[2 identical] [1 left] [1 contents]"},
		{"of two archives", "cpio:" + initrd, dir, "[2 identical] [2 left] [1 contents]"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			pt, offset := startInTerminal(t, tc.left, tc.right)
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
		data := append(cpioOf(t, early), gzipped(t, cpioOf(t, other))...)
		go func() {
			_, _ = w.Write(data)
			_ = w.Close()
		}()
		pt := ptytest.Open(t, 100, 30)
		cmd := binate(t, dir, "cpio:/dev/fd/3")
		cmd.ExtraFiles = []*os.File{r}
		pt.Start(cmd)
		_ = r.Close()
		offset := pt.Wait(0, enterScreen)
		pt.WaitScreen(100, 30, offset, "[2 identical] [2 right] [1 contents]")
		quit(t, pt, offset, "x")
		if code := pt.Exit(); code != 0 {
			t.Errorf("exit status %d", code)
		}
	})
}

// TestCpioSelect checks the archives of an initrd selected after an @, of
// one given with cpio:, as imaginate takes it, with a directory in it
// after a colon, and of one in a tar archive.
func TestCpioSelect(t *testing.T) {
	early := writeFiles(t, map[string]string{"changed": "early\n", "kernel/x86/microcode/GenuineIntel.bin": "ucode\n"})
	main := writeFiles(t, map[string]string{"same": "x\n", "changed": "two\n", "sub/f": "f\n"})
	dir := writeFiles(t, map[string]string{"same": "x\n", "changed": "one\n", "sub/f": "f\n"})
	tmp := t.TempDir()
	data := append(cpioOf(t, early), gzipped(t, cpioOf(t, main))...)
	initrd := writeFile(t, filepath.Join(tmp, "initrd.img"), data)
	outer := writeFiles(t, map[string]string{"boot/initrd.img": string(data)})
	tarred := writeFile(t, filepath.Join(tmp, "boot.tar"), tarOf(t, outer, nil))
	for _, tc := range []struct {
		name string
		cmd  *exec.Cmd
		want string
	}{
		{"the second", binate(t, "cpio:"+initrd+"@1", dir), "[2 identical] [1 contents]"},
		{"the first", binate(t, "cpio:"+initrd+"@0", dir), "[1 left] [2 right] [1 contents]"},
		{"as imaginate", imaginate(t, initrd+"@1-:sub", filepath.Join(dir, "sub")), "[1 identical]"},
		{"in a tar archive", binate(t, "tar:"+tarred+":boot/initrd.img@1", dir), "[2 identical] [1 contents]"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			pt := ptytest.Open(t, 100, 30)
			pt.Start(tc.cmd)
			offset := pt.Wait(0, enterScreen)
			pt.WaitScreen(100, 30, offset, tc.want)
			quit(t, pt, offset, "x")
			if code := pt.Exit(); code != 0 {
				t.Errorf("exit status %d", code)
			}
		})
	}
}

// TestCpioODC checks that an initrd is shown as far as Linux unpacks it,
// up to an archive of the odc format, with a popup warning of it over the
// tree, which a key closes.
func TestCpioODC(t *testing.T) {
	early := writeFiles(t, map[string]string{"changed": "early\n", "kernel/x86/microcode/GenuineIntel.bin": "ucode\n"})
	var odc bytes.Buffer
	for _, name := range []string{"a", "TRAILER!!!"} {
		fmt.Fprintf(&odc, "070707%06o%06o%06o%06o%06o%06o%06o%011o%06o%011o%s\x00", 0, 1, 0o100644, 0, 0, 1, 0, 0, len(name)+1, 0, name)
	}
	data := slices.Concat(cpioOf(t, early), odc.Bytes(), gzipped(t, cpioOf(t, writeFiles(t, map[string]string{"late": "l\n"}))))
	initrd := writeFile(t, filepath.Join(t.TempDir(), "initrd.img"), data)
	pt, offset := startInTerminal(t, early, "cpio:"+initrd)
	pt.WaitScreen(100, 30, offset, "Warning about the right side")
	pt.WaitScreen(100, 30, offset, "odc format")
	pt.Write("j")
	pt.WaitScreen(100, 30, offset, "[2 identical]")
	quit(t, pt, offset, "x")
	if code := pt.Exit(); code != 0 {
		t.Errorf("exit status %d", code)
	}
}

// TestCpioODCWithin checks that the warning of an initrd an archive is
// opened in after a colon is shown too, named, with the inner archive's,
// and with the error of a path the initrd's archives after the odc one
// hold.
func TestCpioODCWithin(t *testing.T) {
	inner := writeFiles(t, map[string]string{"f": "x\n"})
	var odc bytes.Buffer
	for _, name := range []string{"a", "TRAILER!!!"} {
		fmt.Fprintf(&odc, "070707%06o%06o%06o%06o%06o%06o%06o%011o%06o%011o%s\x00", 0, 1, 0o100644, 0, 0, 1, 0, 0, len(name)+1, 0, name)
	}
	early := writeFiles(t, map[string]string{"x.tar": string(tarOf(t, inner, nil))})
	data := slices.Concat(cpioOf(t, early), odc.Bytes(), cpioOf(t, writeFiles(t, map[string]string{"late": "l\n"})))
	initrd := writeFile(t, filepath.Join(t.TempDir(), "initrd.img"), data)

	pt, offset := startInTerminal(t, inner, "cpio:"+initrd+":x.tar")
	pt.WaitScreen(100, 30, offset, "Warning about the right side")
	pt.WaitScreen(100, 30, offset, "initrd.img: Linux stops")
	pt.Write("j")
	pt.WaitScreen(100, 30, offset, "[1 identical]")
	quit(t, pt, offset, "x")
	if code := pt.Exit(); code != 0 {
		t.Errorf("exit status %d", code)
	}

	code, out := failing(t, binateWithin(t, 10*time.Second, "cpio:"+initrd+":late", inner), true)
	if want := "warning: " + initrd + ": Linux stops unpacking at cpio archive 1"; code != 2 || !strings.Contains(out, "no such file or directory") || !strings.Contains(out, want) {
		t.Errorf("exit status %d, output %q, want %q", code, out, want)
	}
}

// TestCpioErrors checks the errors of cpio: arguments and initrds.
func TestCpioErrors(t *testing.T) {
	dir := t.TempDir()
	garbage := writeFile(t, filepath.Join(dir, "garbage.img"), bytes.Repeat([]byte("not cpio "), 200))
	empty := writeFile(t, filepath.Join(dir, "empty.img"), nil)
	good := writeFile(t, filepath.Join(dir, "good.img"), cpioOf(t, writeFiles(t, map[string]string{"f": "x\n"})))
	for _, tc := range []struct {
		args []string
		want string
		// popup is whether it fails reading, on the screen.
		popup bool
	}{
		{[]string{"cpio:" + dir, dir}, dir + ": a directory: give it without the cpio: prefix", false},
		{[]string{"cpio:/dev/zero", dir}, "/dev/zero: not a file or a pipe, which cpio: reads", false},
		{[]string{"cpio:", dir}, "no archive after cpio:, as cpio:old.cpio", false},
		{[]string{"cpio:" + garbage, dir}, garbage + ": unknown magic", true},
		{[]string{"cpio:" + empty, dir}, empty + ": empty, not a cpio archive", true},
		{[]string{"cpio:" + good + "@1", dir}, good + ": no archive 1, as the initrd has 1 (0 to 0)", true},
		{[]string{"cpio:" + good + "@x", dir}, `invalid archive "x"`, false},
		{[]string{"tar:" + good + "@1", dir}, "a tar archive holds no archives for @1 to select", false},
	} {
		code, out := failing(t, binateWithin(t, 10*time.Second, tc.args...), tc.popup)
		if code != 2 || !strings.Contains(out, tc.want) {
			t.Errorf("%q: exit status %d, output %q, want %q", tc.args, code, out, tc.want)
		}
	}
}
