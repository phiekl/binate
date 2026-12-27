// SPDX-FileCopyrightText: 2026 Philip Eklöf
//
// SPDX-License-Identifier: MIT

package main

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"pxy.se/go/binate/internal/ptytest"
)

// debOf returns a Debian package of a control member with the files control,
// and of the uncompressed data member data, a tar archive.
func debOf(t *testing.T, control map[string]string, data []byte) []byte {
	t.Helper()
	b := []byte("!<arch>\n")
	for _, m := range []struct {
		name string
		data []byte
	}{
		{"debian-binary", []byte("2.0\n")},
		{"control.tar.gz", gzipped(t, tarOf(t, writeFiles(t, control), nil))},
		{"data.tar", data},
	} {
		b = fmt.Appendf(b, "%-16s%-12d%-6d%-6d%-8o%-10d`\n", m.name, 0, 0, 0, 0o100644, len(m.data))
		b = append(b, m.data...)
		if len(m.data)%2 != 0 {
			b = append(b, '\n')
		}
	}
	return b
}

// debControl is the control file of the packages in the tests.
const debControl = "Package: x\nVersion: 1\nArchitecture: all\n"

// TestDebPackages checks Debian packages compared with the tree they were
// made of, with each other, as imaginate tells them, in a tar archive, read
// from a pipe, and made by dpkg-deb in each compression.
func TestDebPackages(t *testing.T) {
	control := map[string]string{"control": debControl}
	files := map[string]string{"usr/same": "x\n", "usr/changed": "one\n"}
	data := writeFiles(t, files)
	other := writeFiles(t, map[string]string{"usr/same": "x\n", "usr/changed": "two\n", "usr/new": "n\n"})
	// The tree that dpkg-deb -b packs, and dpkg-deb -R extracts.
	source := writeFiles(t, map[string]string{"usr/same": "x\n", "usr/changed": "one\n", "DEBIAN/control": debControl})
	tmp := t.TempDir()
	own := writeFile(t, filepath.Join(tmp, "own.deb"), debOf(t, control, tarOf(t, data, nil)))
	changedData := debOf(t, map[string]string{"control": strings.Replace(debControl, "1", "2", 1)}, tarOf(t, other, nil))
	changed := writeFile(t, filepath.Join(tmp, "changed.deb"), changedData)
	debs := t.TempDir()
	writeFile(t, filepath.Join(debs, "changed.deb"), changedData)
	outer := writeFile(t, filepath.Join(tmp, "debs.tar"), tarOf(t, debs, nil))
	const differs = "[1 identical] [1 left] [2 contents]"
	for _, tc := range []struct {
		name string
		cmd  *exec.Cmd
		want string
	}{
		{"same as its tree", binate(t, "deb:"+own, source), "[3 identical]"},
		{"with each other", binate(t, "deb:"+changed, "deb:"+own), differs},
		{"told by imaginate", imaginate(t, changed, own), differs},
		{"control files alone", binate(t, "deb:"+changed+":DEBIAN", "deb:"+own+":DEBIAN"), "[1 contents]"},
		{"in a tar archive", binate(t, "tar:"+outer+":changed.deb", "deb:"+own), differs},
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

	t.Run("pipe", func(t *testing.T) {
		r, w, err := os.Pipe()
		if err != nil {
			t.Fatal(err)
		}
		go func() {
			_, _ = w.Write(changedData)
			_ = w.Close()
		}()
		pt := ptytest.Open(t, 100, 30)
		cmd := binate(t, source, "deb:/dev/fd/3")
		cmd.ExtraFiles = []*os.File{r}
		pt.Start(cmd)
		_ = r.Close()
		offset := pt.Wait(0, enterScreen)
		pt.WaitScreen(100, 30, offset, "[1 identical] [1 right] [2 contents]")
		quit(t, pt, offset, "x")
		if code := pt.Exit(); code != 0 {
			t.Errorf("exit status %d", code)
		}
	})

	// dpkg-deb compresses the members, and the restricted child has to
	// decompress them. It records root as the owner of the control member.
	for _, compression := range []string{"gzip", "xz", "zstd"} {
		t.Run("made by dpkg-deb with "+compression, func(t *testing.T) {
			if _, err := exec.LookPath("dpkg-deb"); err != nil {
				t.Skip("dpkg-deb not found")
			}
			made := filepath.Join(t.TempDir(), "made.deb")
			if out, err := exec.Command("dpkg-deb", "-Z"+compression, "-b", source, made).CombinedOutput(); err != nil {
				if strings.Contains(string(out), "unknown compression type") {
					t.Skipf("dpkg-deb: %s", out)
				}
				t.Fatalf("dpkg-deb: %v\n%s", err, out)
			}
			pt, offset := startInTerminal(t, "-c", "-owner", "deb:"+made, source)
			pt.WaitScreen(100, 30, offset, "[3 identical]")
			quit(t, pt, offset, "x")
			if code := pt.Exit(); code != 0 {
				t.Errorf("exit status %d", code)
			}
		})
	}
}

// TestDebWarnings checks that a popup shows what dpkg is likely to fail on.
func TestDebWarnings(t *testing.T) {
	dir := writeFiles(t, map[string]string{"etc/f": "x\n"})
	pkg := writeFile(t, filepath.Join(t.TempDir(), "x.deb"), debOf(t, map[string]string{"control": debControl, "conffiles": "/etc\n"}, tarOf(t, dir, nil)))
	pt, offset := startInTerminal(t, "deb:"+pkg, dir)
	scr := pt.WaitScreen(100, 30, offset, "Warning about the left side")
	if !strings.Contains(scr, `Dpkg is likely to fail on "etc", as it is a conffile`) {
		t.Errorf("the popup of the warning:\n%s", scr)
	}
	pt.Write("x")
	pt.WaitScreen(100, 30, offset, "[1 identical]")
	quit(t, pt, offset, "x")
	if code := pt.Exit(); code != 0 {
		t.Errorf("exit status %d", code)
	}
}

// TestDebWarningsScroll checks that the popup of warnings scrolls to those
// that don't fit the terminal, the right side's last.
func TestDebWarningsScroll(t *testing.T) {
	files := map[string]string{}
	for i := range 7 {
		files[fmt.Sprintf("%d.dpkg-new", i)] = ""
	}
	dir := writeFiles(t, files)
	pkg := writeFile(t, filepath.Join(t.TempDir(), "x.deb"), debOf(t, map[string]string{"control": debControl}, tarOf(t, dir, nil)))
	pt := ptytest.Open(t, 80, 24)
	pt.Start(binate(t, "deb:"+pkg, "deb:"+pkg))
	offset := pt.Wait(0, enterScreen)
	scr := pt.WaitScreen(80, 24, offset, "Warnings about both sides")
	const last = "On the right, 2 more warnings about the package are not shown."
	if !strings.Contains(scr, `On the left, dpkg may install "0.dpkg-new" differently`) || !strings.Contains(scr, "▼") || strings.Contains(scr, last) {
		t.Errorf("the start of the warnings:\n%s", scr)
	}
	pt.Write("G")
	scr = pt.WaitScreen(80, 24, offset, last)
	if !strings.Contains(scr, "Warnings about both sides") || !strings.Contains(scr, "▲") || strings.Contains(scr, "▼") {
		t.Errorf("the end of the warnings:\n%s", scr)
	}
	pt.Write("x")
	pt.WaitScreen(80, 24, offset, "[8 identical]")
	quit(t, pt, offset, "x")
	if code := pt.Exit(); code != 0 {
		t.Errorf("exit status %d", code)
	}
}

// TestDebErrors checks the errors of deb: arguments and packages.
func TestDebErrors(t *testing.T) {
	dir := t.TempDir()
	bare := writeFile(t, filepath.Join(dir, "bare.deb"), debOf(t, map[string]string{"md5sums": ""}, tarOf(t, t.TempDir(), nil)))
	garbage := writeFile(t, filepath.Join(dir, "garbage.deb"), bytes.Repeat([]byte("not a deb "), 200))
	empty := writeFile(t, filepath.Join(dir, "empty.deb"), nil)
	for _, tc := range []struct {
		args []string
		want string
		// popup is whether it fails reading, on the screen.
		popup bool
	}{
		{[]string{"deb:" + dir, dir}, dir + ": a directory: give it without the deb: prefix", false},
		{[]string{"deb:", dir}, "no archive after deb:, as deb:old.deb", false},
		{[]string{"deb:" + garbage, dir}, garbage + ": not a Debian binary package", true},
		{[]string{"deb:" + empty, dir}, empty + ": empty, not a Debian package", true},
		{[]string{"deb:" + bare, dir}, bare + ": the package has no control file", true},
	} {
		code, out := failing(t, binateWithin(t, 10*time.Second, tc.args...), tc.popup)
		if code != 2 || !strings.Contains(out, tc.want) {
			t.Errorf("%q: exit status %d, output %q, want %q", tc.args, code, out, tc.want)
		}
	}
}
