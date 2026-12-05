// SPDX-FileCopyrightText: 2026 Philip Eklöf
//
// SPDX-License-Identifier: MIT

// Package cpio reads a Linux initrd, of cpio archives, compressed or not,
// as a side of the comparison: the tree Linux unpacks of it, as
// pxy.se/go/initrd/unpack unpacks it. Its compressed parts are
// decompressed to the blob, and its files' contents copied there after
// them, which the root reads from then. Changes to the initrd after it is
// read are not seen.
package cpio

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"strings"
	"time"

	"golang.org/x/sys/unix"
	"pxy.se/go/initrd"
	"pxy.se/go/initrd/cpio"
	"pxy.se/go/initrd/unpack"

	"pxy.se/go/binate/internal/formats/archive"
)

// Read reads the initrd in r, as a root shown as name: of a file where it
// is, and anything else, as a pipe, copied to blob first (see
// archive.Root.ReaderAt). Compressed parts are decompressed to blob, and
// the contents of its files written there after, all after what blob
// holds of the archives read into it before, and Close closes it. If p
// is set, Read reports to it how far it has got. At an archive of the odc
// format, Read stops, as Linux does, and warns of it (see
// archive.Root.Warn).
func Read(r io.Reader, blob *os.File, name string, p *archive.Progress) (*archive.Root, error) {
	return readSet(r, blob, name, p, nil)
}

// Select returns a Reader for a selection of archives in an initrd.
// Selections number archives from 0, as in "1", "0,2", "2-" or "-3"
// (see initrd.ParseArchiveSet). The reader processes archives in order and
// builds the tree from selected entries. Selected hard links can get data
// from excluded entries. Missing parent directories are created without a
// recorded mode, owner or times (see stat.Stat.Implied).
func Select(set string) (archive.Reader, error) {
	s, err := initrd.ParseArchiveSet(set)
	if err != nil {
		return nil, err
	}
	return func(r io.Reader, blob *os.File, name string, p *archive.Progress) (*archive.Root, error) {
		return readSet(r, blob, name, p, s)
	}, nil
}

// readSet reads the initrd in r as Read does, of the archives set selects, or
// all if nil.
func readSet(r io.Reader, blob *os.File, name string, p *archive.Progress, set *initrd.ArchiveSet) (*archive.Root, error) {
	if p == nil {
		p = new(archive.Progress)
	}
	root := archive.New(name, "cpio", blob, nil)
	ra, size, err := root.ReaderAt(r, p)
	if err != nil {
		return nil, err
	}
	if size == 0 {
		// As from a command that failed before writing anything.
		return nil, errors.New("empty, not a cpio archive")
	}
	// Linux stops at an odc archive, never reading it or what follows.
	opts := initrd.Options{StopAtODC: true, MaxWindow: archive.MaxWindow()}
	i, err := initrd.ReadWith(context.Background(), ra, size, func() (initrd.Temp, error) { return root.Scratch(), nil }, opts)
	if err != nil {
		return nil, archive.DictLimitErr(err)
	}
	archives := i.Archives()
	if i.StoppedAtODC {
		// Those after it aren't counted, and are only not shown.
		root.Warn(fmt.Sprintf("Linux stops unpacking at cpio archive %d, as it is of the odc format. It and the archives after it are not shown", len(archives)))
	} else if err := set.Check(len(archives)); err != nil {
		return nil, err
	}
	tree := unpack.NewTree()
	w := &warner{root: root, archive: -1}
	u := unpack.New(tree, unpack.Options{Warn: w.warn, AsRoot: true, CreateParents: set != nil})
	for n, a := range archives {
		var selected func(*cpio.Entry) bool
		if !set.Contains(n) {
			selected = func(*cpio.Entry) bool { return false }
		}
		// The odc archive is one too, named in its warning.
		if len(archives) > 1 || i.StoppedAtODC {
			w.archive = n
		}
		if err := u.Unpack(context.Background(), a, selected); err != nil {
			return nil, fmt.Errorf("cpio archive %d: %w", n, err)
		}
	}
	// What Finish warns of is of no one archive.
	w.archive = -1
	if err := u.Finish(); err != nil {
		return nil, err
	}
	w.finish()
	if err := put(root, tree, u, p); err != nil {
		return nil, err
	}
	if err := root.Finish(); err != nil {
		return nil, err
	}
	return root, nil
}

// put puts the entries of tree, unpacked by u, in root, storing the
// contents of its files.
func put(root *archive.Root, tree *unpack.Tree, u *unpack.Unpacker, p *archive.Progress) error {
	if u.HasRoot() {
		// Else it records nothing, as Linux's rootfs keeps its own.
		root.Put("", newEntry(tree.Root()))
	}
	// Of a node of several names, the entry of its first.
	first := map[*unpack.Node]*archive.Entry{}
	created := map[string]bool{}
	for _, dir := range u.Parents() {
		created[dir] = true
	}
	return tree.Walk(func(name string, n *unpack.Node) error {
		// What's stored is copied from the blob, which isn't stopped.
		// Store checks between chunks, and this between entries.
		if err := root.Stopped(); err != nil {
			return err
		}
		p.Begin(root.Path(name))
		e := newEntry(n)
		// Of no entry, as of an archive not selected.
		e.Stat.Implied = created[name]
		if t, ok := first[n]; ok {
			archive.Link(e, t)
		} else if !n.Mode.IsDir() {
			// Linux links device nodes, fifos and sockets too.
			first[n] = e
			if n.Mode.IsRegular() && n.Data != nil {
				if err := root.Store(e, n.Data.Reader()); err != nil {
					return fmt.Errorf("entry %q: %w", n.Data.Entry.Name, err)
				}
			}
		}
		root.Put(name, e)
		return nil
	})
}

// maxWarnings is how many of unpack's warnings are shown, as the popup
// of them has as many lines as the screen.
const maxWarnings = 5

// warner gives unpack's warnings to root, the first maxWarnings of them,
// and counts them all in n. Of those while unpacking an archive, it names
// the archive's number, if not -1.
type warner struct {
	root    *archive.Root
	n       int
	archive int
}

// warn is unpack.Options.Warn, of slog's message and key-value pairs.
func (w *warner) warn(msg string, args ...any) {
	if w.n++; w.n > maxWarnings {
		return
	}
	var attrs []string
	for i := 0; i+1 < len(args); i += 2 {
		v := fmt.Sprint(args[i+1])
		if _, ok := args[i+1].(unpack.Name); ok {
			v = fmt.Sprintf("%q", v)
		}
		attrs = append(attrs, fmt.Sprintf("%v %s", args[i], v))
	}
	if w.archive >= 0 {
		attrs = append(attrs, fmt.Sprintf("archive %d", w.archive))
	}
	if len(attrs) > 0 {
		msg += " (" + strings.Join(attrs, ", ") + ")"
	}
	w.root.Warn(msg)
}

// finish warns of how many warnings weren't shown.
func (w *warner) finish() {
	if w.n > maxWarnings {
		w.root.Warn(fmt.Sprintf("%d more warnings of unpacking are not shown", w.n-maxWarnings))
	}
}

// types are the file types of modes, as of st_mode.
var types = map[fs.FileMode]uint32{
	0:                                 unix.S_IFREG,
	fs.ModeDir:                        unix.S_IFDIR,
	fs.ModeSymlink:                    unix.S_IFLNK,
	fs.ModeDevice:                     unix.S_IFBLK,
	fs.ModeDevice | fs.ModeCharDevice: unix.S_IFCHR,
	fs.ModeNamedPipe:                  unix.S_IFIFO,
	fs.ModeSocket:                     unix.S_IFSOCK,
}

// newEntry returns the entry of n, of mtimes to the second, as cpio records
// them.
func newEntry(n *unpack.Node) *archive.Entry {
	e := &archive.Entry{}
	e.Stat.Mode = types[n.Mode.Type()] | unpack.UnixMode(n.Mode)
	e.Stat.Uid, e.Stat.Gid = uint32(n.UID), uint32(n.GID)
	e.Stat.Mtime, e.Stat.MtimePrecision = n.Mtime, time.Second
	e.Stat.Size, e.Stat.Target = n.Size(), n.Target
	if n.Mode&fs.ModeDevice != 0 {
		e.Stat.Rdev = unix.Mkdev(unpack.DevNumbers(n.Rdev))
	}
	return e
}

// zeroLimit is how many zeros detecting a compressed initrd skips at the
// start of what's decompressed, as of padding.
const zeroLimit = 1 << 16

// Detect reports whether r is an initrd, by its start: after zeros, as
// Linux skips them, a cpio header, of a format of cpio's, or a stream of
// a compression of initrds' that starts so once decompressed. Of a
// stream over the dictionary limit (see archive.SetDictLimit), which
// can't be decompressed to tell, it fails with a DictLimitError.
func Detect(r io.Reader) (bool, error) {
	br := bufio.NewReader(r)
	if err := skipZeros(br, -1); err != nil {
		return false, nil
	}
	start, _ := br.Peek(maxHeader)
	if isHeader(start) {
		return true, nil
	}
	compression, _, err := initrd.Identify(bytes.NewReader(start), int64(len(start)), 0)
	if err != nil || compression == "" || compression == "cpio" {
		return false, nil
	}
	z, err := initrd.NewReaderWith(br, compression, initrd.Options{MaxWindow: archive.MaxWindow()})
	if err == nil {
		defer func() { _ = z.Close() }()
		zr := bufio.NewReader(z)
		if err = skipZeros(zr, zeroLimit); err == nil {
			// Of less than maxHeader, an odc header may still be whole.
			if start, err = zr.Peek(maxHeader); isHeader(start) {
				return true, nil
			}
		}
	}
	if le, ok := errors.AsType[*archive.DictLimitError](archive.DictLimitErr(err)); ok {
		return false, le
	}
	return false, nil
}

// skipZeros discards the zeros r starts with, of no more than limit unless
// it's negative, failing if anything else doesn't follow.
func skipZeros(r *bufio.Reader, limit int) error {
	for n := 0; limit < 0 || n <= limit; n++ {
		c, err := r.ReadByte()
		if err != nil {
			return err
		}
		if c != 0 {
			return r.UnreadByte()
		}
	}
	return errors.New("too many zeros")
}

// maxHeader is the size of the largest cpio header, of newc and crc.
const maxHeader = 110

// isHeader reports whether b starts with a cpio header: of newc or crc,
// 13 fields of 8 hex digits after the magic, and of odc, 10 fields of
// octal digits, of 76 bytes, rather than just the magic, which a tar
// archive's file name may start with.
func isHeader(b []byte) bool {
	digits := func(b []byte, ok func(byte) bool) bool {
		for _, c := range b {
			if !ok(c) {
				return false
			}
		}
		return true
	}
	hex := func(c byte) bool { return c >= '0' && c <= '9' || c >= 'a' && c <= 'f' || c >= 'A' && c <= 'F' }
	octal := func(c byte) bool { return c >= '0' && c <= '7' }
	switch {
	case len(b) >= 110 && (bytes.HasPrefix(b, []byte("070701")) || bytes.HasPrefix(b, []byte("070702"))):
		return digits(b[6:110], hex)
	case len(b) >= 76 && bytes.HasPrefix(b, []byte("070707")):
		return digits(b[6:76], octal)
	}
	return false
}
