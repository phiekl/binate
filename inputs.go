// SPDX-FileCopyrightText: 2026 Philip Eklöf
//
// SPDX-License-Identifier: MIT

package main

import (
	"cmp"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"

	"golang.org/x/sys/unix"

	"pxy.se/go/binate/internal/files"
	"pxy.se/go/binate/internal/formats/archive"
	"pxy.se/go/binate/internal/formats/cpio"
	"pxy.se/go/binate/internal/formats/deb"
	"pxy.se/go/binate/internal/formats/disk"
	"pxy.se/go/binate/internal/formats/erofs"
	"pxy.se/go/binate/internal/formats/fat"
	"pxy.se/go/binate/internal/formats/iso"
	"pxy.se/go/binate/internal/formats/tar"
	"pxy.se/go/binate/internal/formats/uki"
	"pxy.se/go/binate/internal/formats/zip"
)

// inputKind is what a command-line argument names.
type inputKind int

const (
	inputDir      inputKind = iota // a directory, compared as a tree
	inputNull                      // /dev/null, nothing: an empty tree
	inputGit                       // a git revision, resolved by the child
	inputWorkTree                  // the repository's work tree, resolved by the child
	inputIndex                     // the repository's index, resolved by the child
	inputArchive                   // an archive, a file or pipe, read by the child
)

// input is one side as given on the command line.
type input struct {
	// path is a path on disk, of an archive's file for an archive, or of a
	// side of git, what to compare in the repository: a revision, "." or
	// ":".
	path string
	kind inputKind
	// format is an archive's format, its backend, as "tar", or "" until
	// the child tells it, of one given without it, as imaginate takes one.
	format string
	// repo is the directory a side of git in another repository than the
	// current one is found from, and at where the argument's @ before
	// what to compare is, else -1. Of an archive, at is where the @ or
	// colon after its file is, else -1, set what follows an @, which of
	// its archives to read (see archive.Format.Select), and inner what
	// follows a colon, what to compare in it (see child.within).
	repo  string
	at    int
	set   string
	inner string
}

// isGit reports whether the side is of git: a revision, a work tree or an
// index.
func (i input) isGit() bool {
	return i.kind == inputGit || i.kind == inputWorkTree || i.kind == inputIndex
}

// inputs holds the resolved arguments.
type inputs struct {
	left, right input
}

// gitBackend is the backend of git sides, given as "git:" without --git.
const gitBackend = "git"

// archiveFormats are the formats of archives read, by the backends that
// name them, given as "tar:" without --git.
var archiveFormats = map[string]archive.Format{
	"cpio":  {Read: cpio.Read, Detect: cpio.Detect, Select: cpio.Select},
	"deb":   {Read: deb.Read, Detect: deb.Detect},
	"disk":  {Read: disk.Read, Detect: disk.Detect, Extension: "img"},
	"erofs": {Read: erofs.Read, Detect: erofs.Detect},
	"fat":   {Read: fat.Read, Detect: fat.Detect, Extension: "img"},
	"iso":   {Read: iso.Read, Detect: iso.Detect},
	"tar":   {Read: tar.Read, Detect: tar.Detect},
	"uki":   {Read: uki.Read, Detect: uki.Detect, Extension: "efi"},
	"zip":   {Read: zip.Read, Detect: zip.Detect},
}

// archiveBackends returns the backends of archives, sorted.
func archiveBackends() []string {
	return slices.Sorted(maps.Keys(archiveFormats))
}

// backendList returns the backends, of git and archives, as "git, tar
// or zip".
func backendList() string {
	return orList(append([]string{gitBackend}, archiveBackends()...))
}

// orList returns names, at least one, as "a, b or c".
func orList(names []string) string {
	if len(names) == 1 {
		return names[0]
	}
	return strings.Join(names[:len(names)-1], ", ") + " or " + names[len(names)-1]
}

// detectFormat returns the format of the archive that each reader start
// returns reads from its start, the first in archiveBackends's order that
// tells it (see archive.Format.Detect), for an archive given as imaginate
// takes one, without its format, reading no more than archive.DetectLimit
// of it. An error reading the archive itself, as formats only tell whether
// it is theirs, is given rather than its start told as no format's, and
// then that of a format that couldn't tell, as of a stream over the
// dictionary limit.
func detectFormat(start func() io.Reader) (string, error) {
	var readErr error
	open := func() io.Reader {
		return &errReader{r: &limitReader{r: start(), left: archive.DetectLimit}, err: &readErr}
	}
	if n, _ := io.ReadFull(open(), make([]byte, 1)); n == 0 {
		if readErr != nil {
			return "", readErr
		}
		return "", errEmptyArchive
	}
	names := archiveBackends()
	var detectErr error
	for _, name := range names {
		ok, err := archiveFormats[name].Detect(open())
		if ok {
			return name, nil
		}
		if detectErr == nil {
			detectErr = err
		}
	}
	if readErr != nil {
		return "", readErr
	}
	if detectErr != nil {
		return "", detectErr
	}
	return "", &notArchiveError{formats: names}
}

// errEmptyArchive is the error of an archive that is empty.
var errEmptyArchive = errors.New("empty, not an archive")

// notArchiveError is the error of an archive no format tells by its
// start, of formats.
type notArchiveError struct {
	formats []string
}

// Error says how to give the format.
func (e *notArchiveError) Error() string {
	prefixes := make([]string, len(e.formats))
	for i, name := range e.formats {
		prefixes[i] = name + ":"
	}
	return fmt.Sprintf("%s: give its format, as %s before it, to read it as one", e.short(), orList(prefixes))
}

// short says what the archive isn't, as of one opened in the tree, whose
// format can't be given.
func (e *notArchiveError) short() string {
	return fmt.Sprintf("not a %s archive by its start", orList(e.formats))
}

// limitReader reads r, failing with errDetectLimit past left more bytes.
type limitReader struct {
	r    io.Reader
	left int
}

func (l *limitReader) Read(b []byte) (int, error) {
	if l.left == 0 {
		return 0, errDetectLimit
	}
	n, err := l.r.Read(b[:min(len(b), l.left)])
	l.left -= n
	return n, err
}

// errReader reads r, keeping in err the first error but its end reading it
// gives.
type errReader struct {
	r   io.Reader
	err *error
}

func (e *errReader) Read(b []byte) (int, error) {
	n, err := e.r.Read(b)
	if err != nil && err != io.EOF && *e.err == nil {
		*e.err = err
	}
	return n, err
}

// replay reads src, keeping what it has read, for each reader from its
// start to read again, and then on from src.
type replay struct {
	src io.Reader
	buf []byte
	// err is what reading src failed with, once it has, given again.
	err error
}

// errDetectLimit is given past archive.DetectLimit.
var errDetectLimit = fmt.Errorf("more than %d MiB read to tell the format", archive.DetectLimit>>20)

// start returns a reader of what src holds from its start.
func (p *replay) start() io.Reader {
	return &replayReader{p: p}
}

type replayReader struct {
	p   *replay
	off int
}

func (r *replayReader) Read(b []byte) (int, error) {
	p := r.p
	if r.off == len(p.buf) {
		if p.err != nil {
			return 0, p.err
		}
		more := make([]byte, max(len(b), 4096))
		n, err := p.src.Read(more)
		p.buf = append(p.buf, more[:n]...)
		p.err = err
		if n == 0 {
			return 0, err
		}
	}
	n := copy(b, p.buf[r.off:])
	r.off += n
	return n, nil
}

// isArchive reports whether the side is an archive, read by the child.
func (i input) isArchive() bool {
	return i.kind == inputArchive
}

// backendOf returns the backend an argument names a side of, before a
// colon, as a URL's scheme: a letter, then letters, digits, "+", "-" and
// ".". Without one, the argument is a path.
func backendOf(arg string) (string, bool) {
	name, _, ok := strings.Cut(arg, ":")
	if !ok || name == "" {
		return "", false
	}
	for i, r := range name {
		letter := r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z'
		if !letter && (i == 0 || !(r >= '0' && r <= '9' || r == '+' || r == '-' || r == '.')) {
			return "", false
		}
	}
	return name, true
}

// inOtherRepo reports whether arg, given with --git, names a side in
// another repository, by a path, as no revision starts: "/", "~", or "."
// but for "." alone, the work tree.
func inOtherRepo(arg string) bool {
	return arg != "." && (strings.HasPrefix(arg, "/") || strings.HasPrefix(arg, "~") || strings.HasPrefix(arg, "."))
}

// repoStart returns where the directory of a side in another repository
// starts in arg: after the backend's name and colon without --git.
func repoStart(arg string, git bool) int {
	if git {
		return 0
	}
	name, _ := backendOf(arg)
	return len(name) + 1
}

// expandHome expands a leading "~" or "~/" in p to $HOME, as the shell
// leaves it after "git:".
func expandHome(p string) string {
	if home := os.Getenv("HOME"); home != "" && (p == "~" || strings.HasPrefix(p, "~/")) {
		return home + p[1:]
	}
	return p
}

// splitRepo returns where the @ after the directory of a side in another
// repository is in arg, the directory starting at start: the last @ with a
// directory before it, as found from base if relative and base is set.
func splitRepo(arg string, start int, base string) (int, error) {
	for at := strings.LastIndexByte(arg, '@'); at >= start; at = strings.LastIndexByte(arg[:at], '@') {
		dir := expandHome(arg[start:at])
		if dir == "" {
			continue
		}
		if !filepath.IsAbs(dir) && base != "" {
			dir = base + string(filepath.Separator) + dir
		}
		if info, err := os.Stat(dir); err == nil && info.IsDir() {
			return at, nil
		}
	}
	return -1, fmt.Errorf("%s: no directory before an @ to find a repository from, as in ~/src/app@main", arg)
}

// gitSide returns the side of git arg names, in the repository of the
// directory up to at, if at isn't -1, else in the current one.
func gitSide(arg string, at int, git bool) input {
	side := input{path: arg, at: at}
	if at >= 0 {
		side.repo = expandHome(arg[repoStart(arg, git):at])
		side.path = cmp.Or(arg[at+1:], "HEAD")
	}
	switch side.path {
	case ".":
		side.kind = inputWorkTree
	case ":":
		side.kind = inputIndex
	default:
		side.kind = inputGit
	}
	return side
}

// parseInputs returns the sides left and right name. With git, they are
// sides of git, of the current repository or, by their paths, others,
// found from base if relative. Without, they are paths, or sides of a
// backend: git, or an archive's (see archiveFormats). With archives, a
// path can name an archive too, of a format its start tells.
func parseInputs(left, right string, git, archives bool, base string) (inputs, error) {
	var sides [2]input
	var onDisk [2]bool
	for i, arg := range []string{left, right} {
		switch name, ok := backendOf(arg); {
		case git && !inOtherRepo(arg):
			sides[i] = gitSide(arg, -1, git)
			continue
		case !git && !ok:
			onDisk[i] = true
			continue
		case !git && archives && name != gitBackend && archiveFormats[name].Read == nil && splitArchive(arg, 0, false) >= 0:
			// A path, of an archive and what to compare in it.
			onDisk[i] = true
			continue
		case !git && archiveFormats[name].Read != nil:
			side, err := statArchive(arg, name)
			if err != nil {
				return inputs{}, err
			}
			sides[i] = side
			continue
		case !git && name != gitBackend:
			return inputs{}, fmt.Errorf("%s: unknown backend %q, not %s: give a path with a colon as ./%s, or a revision with --git", arg, name, backendList(), arg)
		}
		at, err := splitRepo(arg, repoStart(arg, git), base)
		if err != nil {
			return inputs{}, err
		}
		sides[i] = gitSide(arg, at, git)
	}
	switch {
	case onDisk[0] && onDisk[1]:
		return resolveInputs(left, right, archives)
	case sides[0].kind == inputWorkTree && sides[1].kind == inputWorkTree:
		return inputs{}, errors.New("unable to compare two work trees: only one side can show statuses")
	}
	for i, arg := range []string{left, right} {
		if onDisk[i] {
			side, err := statInput(arg, archives)
			if err != nil {
				return inputs{}, err
			}
			sides[i] = side
		}
	}
	return inputs{left: sides[0], right: sides[1]}, nil
}

// parseSingle parses the single input that spectate shows, accepting the
// same inputs as imaginate. The input becomes the left side, and the null
// device the right side. It rejects the null device itself as the input,
// as there would be nothing to show.
func parseSingle(arg string) (inputs, error) {
	if info, err := os.Stat(arg); err == nil && isNull(info) {
		return inputs{}, fmt.Errorf("%s: nothing to show: give a directory or an archive", arg)
	}
	return parseInputs(arg, os.DevNull, false, true, "")
}

// withCached returns in as --cached makes it: left a revision, compared
// with the index of its repository, which right, given as ":", is made.
// It takes left's repository as found, by the parent, and never looks for
// it again, so that the child's is the parent's.
func (in inputs) withCached() (inputs, error) {
	if in.left.kind != inputGit {
		arg := in.left.path
		if in.left.at >= 0 {
			arg = in.left.repo + "@" + arg
		}
		return inputs{}, fmt.Errorf("--cached compares a revision with the index: %s is not one", arg)
	}
	in.right.repo = in.left.repo
	return in, nil
}

// setSide sets side i, 0 for left, 1 for right.
func (in *inputs) setSide(i int, side input) {
	if i == 0 {
		in.left = side
	} else {
		in.right = side
	}
}

func (in inputs) sides() [2]input {
	return [2]input{in.left, in.right}
}

// hasGit reports whether a side is of git.
func (in inputs) hasGit() bool {
	return in.left.isGit() || in.right.isGit()
}

// hasDisk reports whether a side is on disk.
func (in inputs) hasDisk() bool {
	return !in.left.isGit() || !in.right.isGit()
}

func (in inputs) hasWorkTree() bool {
	return in.left.kind == inputWorkTree || in.right.kind == inputWorkTree
}

func (in inputs) hasIndex() bool {
	return in.left.kind == inputIndex || in.right.kind == inputIndex
}

func resolveInputs(left, right string, archives bool) (inputs, error) {
	l, err := statInput(left, archives)
	if err != nil {
		return inputs{}, err
	}
	r, err := statInput(right, archives)
	if err != nil {
		return inputs{}, err
	}
	if l.kind == inputNull && r.kind == inputNull {
		return inputs{}, errors.New("unable to compare /dev/null with itself: give a directory")
	}
	return inputs{left: l, right: r}, nil
}

// statInput returns the side path names, following symlinks: a directory,
// or /dev/null, the null device by any name, as a symlink to it, which is
// checked without opening it. With archives, a file or a pipe is an
// archive, of a format the child tells by its start. Anything else is
// refused, a file too without archives. With archives, a path that names
// nothing may be an archive's, followed by an @ and which of its archives
// to read, or a colon and what to compare in it (see splitArchive).
func statInput(path string, archives bool) (input, error) {
	info, err := os.Stat(path)
	switch at := -1; {
	case err != nil && archives:
		if at = splitArchive(path, 0, false); at >= 0 {
			side := input{path: path[:at], kind: inputArchive, at: at}
			if side.set, side.inner, err = splitAfter(path[at:]); err != nil {
				return input{}, fmt.Errorf("%s: %w", path, err)
			}
			return side, nil
		}
		fallthrough
	case err != nil:
		return input{}, fmt.Errorf("%s: %w", path, files.UnwrapPath(err))
	case info.IsDir():
		return input{path: path, kind: inputDir, at: -1}, nil
	case isNull(info):
		return input{path: path, kind: inputNull, at: -1}, nil
	case archives && (info.Mode().IsRegular() || info.Mode()&fs.ModeNamedPipe != 0):
		return input{path: path, kind: inputArchive, at: -1}, nil
	case archives:
		return input{}, fmt.Errorf("%s: not a directory, an archive or /dev/null for an empty one", path)
	case info.Mode().IsRegular():
		return input{}, fmt.Errorf("%s: a file, and binate compares directories: compare two files with diff", path)
	}
	return input{}, fmt.Errorf("%s: not a directory, which binate compares, or /dev/null for an empty one", path)
}

// archivePath returns the path of the archive arg, of backend, as tar:,
// names, with a leading "~" expanded, as the shell leaves it after "tar:".
func archivePath(arg, backend string) string {
	return expandHome(arg[len(backend)+1:])
}

// statArchive returns the side of backend, an archive's, arg names: a file,
// or a pipe, as from a process substitution, following symlinks, maybe
// followed by an @ and which of its archives to read, of a format that
// selects them, or a colon and what to compare in it (see splitArchive).
// A directory, a device or a socket is refused.
func statArchive(arg, backend string) (input, error) {
	path := archivePath(arg, backend)
	if path == "" {
		return input{}, fmt.Errorf("%s: no archive after %s:, as %s:old.%s", arg, backend, backend, cmp.Or(archiveFormats[backend].Extension, backend))
	}
	info, err := os.Stat(path)
	switch {
	case err != nil:
		if at := splitArchive(arg, len(backend)+1, true); at >= 0 {
			side := input{path: archivePath(arg[:at], backend), kind: inputArchive, format: backend, at: at}
			if side.set, side.inner, err = splitAfter(arg[at:]); err == nil && side.set != "" {
				err = checkSet(backend, side.set)
			}
			if err != nil {
				return input{}, fmt.Errorf("%s: %w", arg, err)
			}
			return side, nil
		}
		return input{}, fmt.Errorf("%s: %w", path, files.UnwrapPath(err))
	case info.Mode().IsRegular() || info.Mode()&fs.ModeNamedPipe != 0:
		return input{path: path, kind: inputArchive, format: backend, at: -1}, nil
	case info.IsDir():
		return input{}, fmt.Errorf("%s: a directory: give it without the %s: prefix", path, backend)
	}
	return input{}, fmt.Errorf("%s: not a file or a pipe, which %s: reads an archive from", path, backend)
}

// splitArchive returns where the @ or colon after an archive's file is in
// arg, the file starting at start, with a leading "~" expanded if expand:
// the last with a file or a pipe before it, else -1. What follows is what
// splitAfter splits, as the tree's titles show it. An argument that names
// a file whole is never split, which allows a colon or an @ in an
// archive's name.
func splitArchive(arg string, start int, expand bool) int {
	for at := strings.LastIndexAny(arg, ":@"); at > start; at = strings.LastIndexAny(arg[:at], ":@") {
		path := arg[start:at]
		if expand {
			path = expandHome(path)
		}
		if info, err := os.Stat(path); err == nil && (info.Mode().IsRegular() || info.Mode()&fs.ModeNamedPipe != 0) {
			return at
		}
	}
	return -1
}

// splitAfter returns what follows an archive's file, from the @ or colon
// after it, as "@1:usr/lib": which of its archives to read, after an @
// and up to a colon, and what to compare in it, after the colon. An @
// must be followed by archives.
func splitAfter(s string) (set, inner string, err error) {
	if s[0] == ':' {
		return "", s[1:], nil
	}
	set, inner, _ = strings.Cut(s[1:], ":")
	if set == "" {
		return "", "", errors.New("no archives after the @ to select, as @1")
	}
	return set, inner, nil
}

// checkSet returns why set, given after an @, can't select archives of
// format, if it can't.
func checkSet(format, set string) error {
	f := archiveFormats[format]
	if f.Select == nil {
		var selecting []string
		for _, name := range archiveBackends() {
			if archiveFormats[name].Select != nil {
				selecting = append(selecting, name)
			}
		}
		return fmt.Errorf("a %s archive holds no archives for @%s to select, as %s: does", format, set, orList(selecting))
	}
	_, err := f.Select(set)
	return err
}

// isNull reports whether info is of the null device, character device 1:3
// on Linux.
func isNull(info fs.FileInfo) bool {
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok || info.Mode()&fs.ModeCharDevice == 0 || info.Mode()&fs.ModeDevice == 0 {
		return false
	}
	rdev := uint64(st.Rdev) // uint32 on mips64
	return unix.Major(rdev) == 1 && unix.Minor(rdev) == 3
}

// inputCodes are the letters encode gives each kind of input.
const inputCodes = "dngwia"

// encode returns the kinds of both sides, and where each side of git in
// another repository has the @ after its directory, or -1, for the child,
// which takes the inputs as the parent resolved them rather than look
// again: what it would find could differ, as a directory replaced since.
func (in inputs) encode() string {
	return fmt.Sprintf("%c%c,%d,%d", inputCodes[in.left.kind], inputCodes[in.right.kind], in.left.at, in.right.at)
}

// decodeInputs returns the inputs for the arguments left and right, as
// encode gave them in code, with git and archives as given.
func decodeInputs(left, right, code string, git, archives bool) (inputs, error) {
	kinds, ats, _ := strings.Cut(code, ",")
	atL, atR, _ := strings.Cut(ats, ",")
	if len(kinds) != 2 {
		return inputs{}, fmt.Errorf("invalid input kinds %q", code)
	}
	args := [2]string{left, right}
	var sides [2]input
	for i, text := range []string{atL, atR} {
		k := strings.IndexByte(inputCodes, kinds[i])
		at, err := strconv.Atoi(text)
		if k < 0 || err != nil || at < -1 || at >= len(args[i]) {
			return inputs{}, fmt.Errorf("invalid input kinds %q", code)
		}
		kind := inputKind(k)
		if kind != inputArchive && at >= 0 && (args[i][at] != '@' || at < repoStart(args[i], git)) {
			return inputs{}, fmt.Errorf("invalid input kinds %q", code)
		}
		switch {
		case kind == inputGit || kind == inputWorkTree || kind == inputIndex:
			sides[i] = gitSide(args[i], at, git)
			name, _ := backendOf(args[i])
			if sides[i].kind != kind || !git && (at < 0 || name != gitBackend) {
				return inputs{}, fmt.Errorf("invalid input kinds %q", code)
			}
			continue
		case kind == inputArchive:
			side, ok := decodeArchive(args[i], at, git, archives)
			if !ok {
				return inputs{}, fmt.Errorf("invalid input kinds %q", code)
			}
			sides[i] = side
			continue
		case at >= 0:
			return inputs{}, fmt.Errorf("invalid input kinds %q", code)
		}
		sides[i] = input{path: args[i], kind: kind, at: -1}
	}
	return inputs{left: sides[0], right: sides[1]}, nil
}

// decodeArchive returns the side of an archive arg names, with the @ or
// colon after its file at at, or -1, as parseInputs found it, and whether
// it can be one: given with the backend of an archive, as its format, or
// with archives, without, and never with git. Without, one that starts as
// a backend's name is one parseInputs found a file before a colon of, and
// may still name a file whole.
func decodeArchive(arg string, at int, git, archives bool) (input, bool) {
	name, ok := backendOf(arg)
	typed := ok && archiveFormats[name].Read != nil
	if git || !typed && (!archives || ok && name == gitBackend) {
		return input{}, false
	}
	side := input{path: arg, kind: inputArchive, at: at}
	start := 0
	if typed {
		side.format, start = name, len(name)+1
	}
	if at >= 0 {
		if at <= start || arg[at] != ':' && arg[at] != '@' {
			return input{}, false
		}
		side.path = arg[:at]
		var err error
		if side.set, side.inner, err = splitAfter(arg[at:]); err != nil {
			return input{}, false
		}
	}
	if typed {
		side.path = expandHome(side.path[start:])
	}
	return side, true
}
