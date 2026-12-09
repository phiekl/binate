// SPDX-FileCopyrightText: 2026 Philip Eklöf
//
// SPDX-License-Identifier: MIT

// Command gen makes the screenshots in doc/screenshots. It runs
// binate in a pseudo-terminal, types keys into it, and records the screens.
//
//	go run . -binate ../../../build/binate -linux ~/src/linux -out ..
//
// The trees compared are made in a temporary directory, from parts of
// /usr/share and made-up files, then packed into tar archives with root
// ownership. The git screenshot compares v7.1 and v7.2 of a clone of Linux.
package main

import (
	"errors"
	"flag"
	"fmt"
	"image/png"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const cols, rows = 114, 35

// scene is one screenshot or loop, named with its output extension.
type scene struct {
	name  string
	dir   string
	home  string
	rows  int
	args  []string
	setup string
	steps []step
}

// step types keys, waits for the expected text, and holds the resulting frame.
type step struct {
	keys   string
	hold   time.Duration
	expect []string
}

func main() {
	binate := flag.String("binate", "", "the binate binary to run")
	linux := flag.String("linux", "", "a clone of Linux with tags v7.1 and v7.2")
	out := flag.String("out", ".", "the directory to write the screenshots to")
	flag.Parse()
	if err := generate(*binate, *linux, *out); err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}

func generate(binate, linux, out string) error {
	if binate == "" || linux == "" {
		return errors.New("-binate and -linux are required")
	}
	binate, err := filepath.Abs(binate)
	if err != nil {
		return err
	}
	linux, err = filepath.Abs(linux)
	if err != nil {
		return err
	}
	log := newLogger(os.Stderr)
	rd, err := newRenderer()
	if err != nil {
		return err
	}

	fx, err := os.MkdirTemp("", "binate-screenshots-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(fx)
	log.printf("making the trees in %s", fx)
	if err := makeRootfs(fx, log.with("trees: ")); err != nil {
		return err
	}
	n, err := countEntries(filepath.Join(fx, "rootfs.1"))
	if err != nil {
		return err
	}
	log.printf("made the trees, of %d entries each", n)
	for _, name := range []string{"rootfs.1", "rootfs.2"} {
		if err := packRootfs(fx, name); err != nil {
			return err
		}
	}
	log.printf("making the GPT disk images")
	if err := makeBootDisk(fx, "boot-1", "1"); err != nil {
		return err
	}
	if err := makeBootDisk(fx, "boot-2", "2"); err != nil {
		return err
	}

	rootfs := func(name, setup string, steps ...step) scene {
		return scene{name: name, dir: fx, home: fx,
			args: []string{"tar:rootfs.1.tar", "tar:rootfs.2.tar"}, setup: setup, steps: steps}
	}
	// sshd_config is the 9th entry of the tree, which shows only the
	// differences.
	toSshdConfig := strings.Repeat("j", 8)
	const owner = "root:root (0:0)"

	const stockholm = "^Stockholm$"
	stockholmResult := []string{"filter (all): ^Stockho", "Gothenburg", owner}
	filter := []step{
		{hold: 3200 * time.Millisecond, expect: stockholmResult},
		{keys: "\x1b", hold: 950 * time.Millisecond},
		{keys: "F", hold: 650 * time.Millisecond},
	}
	for _, k := range stockholm {
		filter = append(filter, step{keys: string(k), hold: 110 * time.Millisecond})
	}
	filter = append(filter, step{keys: "\r", hold: 800 * time.Millisecond, expect: stockholmResult})

	scenes := []scene{
		rootfs("tree.gif", toSshdConfig,
			step{hold: 3500 * time.Millisecond, expect: []string{"etc/ssh/sshd_config", "PermitRootLogin", owner}},
			step{keys: "N", hold: 1600 * time.Millisecond, expect: []string{"etc/ssh/ssh_host_ed25519.key", owner}},
			step{keys: "N", hold: 1600 * time.Millisecond, expect: []string{"etc/ssh/moduli", owner}},
		),
		rootfs("diff.png", toSshdConfig+"\rd",
			step{expect: []string{"(viewing) rootfs.1.tar:etc/ssh/sshd_config", "PasswordAuthentication", owner}},
		),
		rootfs("filter.gif", "F"+stockholm+"\r", filter...),
		{
			name: "git.gif", dir: linux, home: filepath.Dir(linux),
			args: []string{"-g", "v7.1", "v7.2"},
			// Search for the file, then scroll it near the top of the list.
			setup: "/^aes-spe-glue\r\x1b" + strings.Repeat("j", 10) + strings.Repeat("k", 11) + "j",
			steps: []step{
				{hold: 3 * time.Second, expect: []string{"v7.1:arch/powerpc/crypto/aes-spe-glue.c", "committed"}},
				{keys: "\rg", hold: 1500 * time.Millisecond, expect: []string{"Show commit message"}},
				{keys: "m", hold: 1400 * time.Millisecond, expect: []string{"Select side's commit to show"}},
				{keys: "l", hold: 4 * time.Second, expect: []string{"Author:", "Replace min_t()"}},
				// Esc returns to the side picker, then to the Git submenu.
				{keys: "\x1b\x1b", hold: 800 * time.Millisecond, expect: []string{"List changed files"}},
				{keys: "sl", hold: 3300 * time.Millisecond, expect: []string{"1 file changed, 5 insertions(+), 4 deletions(-)"}},
				{keys: "\x1b\x1b", hold: 800 * time.Millisecond, expect: []string{"Compare trees before and after commit"}},
				{keys: "dl", hold: 3300 * time.Millisecond, expect: []string{"b2b24a9", "aes-spe-glue.c", "items total", "#include <linux/minmax.h>"}},
				{keys: "\rdw", hold: 4300 * time.Millisecond, expect: []string{"min_t(unsigned int", "min(nbytes, MAX_BYTES)"}},
			},
		},
		{
			name: "archives.gif", dir: fx, home: fx,
			// A shorter terminal leaves out previews of the binary images.
			rows:  24,
			args:  []string{"disk:boot-1.img", "disk:boot-2.img"},
			setup: "*",
			steps: []step{
				{hold: 2700 * time.Millisecond, expect: []string{"p1  EFI System", "p2  Linux root (x86-64)"}},
				{keys: "\ro", hold: 900 * time.Millisecond, expect: []string{"Select sides to open"}},
				{keys: "ojj", hold: 2500 * time.Millisecond, expect: []string{"boot-1.img:p1", "EFI/Linux/demo.efi"}},
				{keys: "\ro", hold: 900 * time.Millisecond, expect: []string{"Select sides to open"}},
				{keys: "o*jj", hold: 2700 * time.Millisecond, expect: []string{"stub", "demo.efi:02.initrd"}},
				{keys: "\ro", hold: 900 * time.Millisecond, expect: []string{"Select sides to open"}},
				{keys: "oj", hold: 3 * time.Second, expect: []string{"etc/initrd-release", "0:0"}},
				{keys: "\rd", hold: 3500 * time.Millisecond, expect: []string{"VERSION_ID=1", "VERSION_ID=2"}},
			},
		},
	}
	for i, sc := range scenes {
		slog := log.with(sc.name + ": ")
		slog.printf("taking screenshot %d of %d", i+1, len(scenes))
		if err := shoot(rd, binate, sc, filepath.Join(out, sc.name), slog); err != nil {
			return fmt.Errorf("%s: %w", sc.name, err)
		}
	}
	log.printf("done")
	return nil
}

func shoot(rd *renderer, binate string, sc scene, path string, log *logger) error {
	env := []string{"PATH=" + os.Getenv("PATH"), "HOME=" + sc.home, "TERM=xterm-256color", "COLORTERM=truecolor"}
	if tz, ok := os.LookupEnv("TZ"); ok {
		env = append(env, "TZ="+tz)
	}
	log.printf("running binate %s in %s", strings.Join(sc.args, " "), sc.dir)
	opts := options{dir: sc.dir, env: env, log: log}
	argv := append([]string{binate}, sc.args...)
	height := rows
	if sc.rows > 0 {
		height = sc.rows
	}
	s, err := start(cols, height, opts, argv...)
	if err != nil {
		return err
	}
	defer s.close()
	t := time.Now()
	if err := s.waitFor(time.Minute, "items total"); err != nil {
		return err
	}
	log.printf("scanned in %.1fs", time.Since(t).Seconds())
	s.settle(time.Second)
	if err := s.typeKeys(sc.setup); err != nil {
		return err
	}
	var frames []frame
	for i, step := range sc.steps {
		if err := s.typeKeys(step.keys); err != nil {
			return fmt.Errorf("frame %d: %w", i+1, err)
		}
		if err := s.waitFor(30*time.Second, step.expect...); err != nil {
			return fmt.Errorf("frame %d: %w", i+1, err)
		}
		s.settle(200 * time.Millisecond)
		s.mu.Lock()
		img := rd.render(s.vt)
		s.mu.Unlock()
		frames = append(frames, frame{img: img, hold: step.hold})
	}

	f, err := os.Create(path)
	if err != nil {
		return err
	}
	if filepath.Ext(path) == ".png" {
		err = png.Encode(f, frames[0].img)
	} else {
		err = encodeLoop(f, frames)
	}
	if err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if fi, err := os.Stat(path); err == nil {
		log.printf("wrote %s (%d KiB)", path, fi.Size()/1024)
	}
	return nil
}

// countEntries returns the number of entries below dir.
func countEntries(dir string) (int, error) {
	n := 0
	err := filepath.WalkDir(dir, func(_ string, _ fs.DirEntry, err error) error {
		n++
		return err
	})
	return n - 1, err
}
