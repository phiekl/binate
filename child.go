// SPDX-FileCopyrightText: 2026 Philip Eklöf
//
// SPDX-License-Identifier: MIT

package main

import (
	"bytes"
	"cmp"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/signal"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"

	"golang.org/x/sys/unix"
	"pxy.se/go/git"

	"pxy.se/go/binate/internal/app"
	"pxy.se/go/binate/internal/cli"
	"pxy.se/go/binate/internal/colors"
	"pxy.se/go/binate/internal/extract"
	"pxy.se/go/binate/internal/files"
	"pxy.se/go/binate/internal/formats/archive"
	"pxy.se/go/binate/internal/gitroot"
	"pxy.se/go/binate/internal/landlock"
	"pxy.se/go/binate/internal/scan"
	"pxy.se/go/binate/internal/seccomp"
	"pxy.se/go/binate/internal/source"
	"pxy.se/go/binate/internal/stat"
	"pxy.se/go/binate/internal/supervise"
	"pxy.se/go/binate/internal/term"
	"pxy.se/go/binate/internal/view"
)

// childSpec is what the parent passes in childEnv: file descriptors and
// the kinds of the inputs (see inputs.encode).
type childSpec struct {
	sock int
	// extract is the directory of the session's extractions, or -1 if
	// none is allowed.
	extract int
	// edit is the open temporary edit file, or -1 if unavailable.
	edit  int
	kinds string
}

func parseChildSpec(s string) (childSpec, error) {
	// The kinds, last, hold commas of their own.
	sock, rest, ok1 := strings.Cut(s, ",")
	extract, rest, ok2 := strings.Cut(rest, ",")
	edit, kinds, ok3 := strings.Cut(rest, ",")
	n, err := strconv.Atoi(sock)
	e, err2 := strconv.Atoi(extract)
	f, err3 := strconv.Atoi(edit)
	if !ok1 || !ok2 || !ok3 || err != nil || err2 != nil || err3 != nil ||
		n < 3 || e != -1 && e < 3 || f != -1 && f < 3 {
		return childSpec{}, fmt.Errorf("invalid %s %q", childEnv, s)
	}
	return childSpec{sock: n, extract: e, edit: f, kinds: kinds}, nil
}

// child is the restricted process's setup, before the screen opens.
type child struct {
	log    *slog.Logger
	opts   options
	in     inputs
	client *supervise.Client
	// locs are the repositories of the sides of git, found before the
	// process is restricted, the same for sides found from the same
	// directory, and nil for a side on disk.
	locs   [2]*git.Location
	ignore git.GlobalConfig
	// archives are the open files of the sides that are archives, and
	// blobs the temporary files their files are copied to, as are those of
	// archives opened in the tree, opened before the process is
	// restricted, or blobErrs why not; sizes are the archives' sizes, or -1
	// for a pipe, and progress how far reading each has got. read are the
	// archives once read. heads are the starts of pipes read to tell their
	// formats, which reading them starts with.
	archives, blobs [2]*os.File
	blobErrs        [2]error
	// done is whether reading each archive has ended, once it has.
	done     [2]atomic.Bool
	heads    [2][]byte
	sizes    [2]int64
	progress [2]archive.Progress
	// innerProgress is how far reading the archives in each has got, of
	// a side given with what to compare in its archive (see within), and
	// innerSizes the sizes of those begun.
	innerProgress [2]archive.Progress
	innerSizes    [2]atomic.Int64
	// stops stop reading each side, closed when the other side fails, as
	// closing its file doesn't stop reading what was copied from it to the
	// temporary file, or the archives in it.
	stops [2]chan struct{}
	read  [2]*archive.Root
	// warnings are what reading each side's archives left out, each
	// named, where within opened an archive in another, or nil.
	warnings [2][]string
	// extract is the directory of the session's extractions, if allowed.
	extract *extract.Dir
	// editCopy holds the file to open read-only in the editor, if available.
	editCopy *os.File
}

func runChild(specText string) int {
	// The child runs no programs, but don't leave the marker around.
	_ = os.Unsetenv(childEnv)

	_, o, err := parseOptions(programName(), os.Args[1:])
	if err != nil {
		return fail("usage: %v", err)
	}
	log := cli.NewLogger(os.Stderr, o.verbose)
	spec, err := parseChildSpec(specText)
	if err != nil {
		return fail("%v", err)
	}
	limit, err := archive.ParseDictLimit(os.Getenv(archive.DictLimitEnv))
	if err != nil {
		return fail("%v", err)
	}
	archive.SetDictLimit(limit)
	sock, err := socketFile(spec.sock)
	if err != nil {
		return fail("%v", err)
	}
	in, err := decodeInputs(o.left, o.right, spec.kinds, o.git, o.archives)
	if err == nil && o.cached {
		in, err = in.withCached()
	}
	if err != nil {
		return fail("%v", err)
	}
	c := &child{log: log, opts: o, in: in, client: supervise.NewClient(sock)}
	// Without a directory, extracting is off, and the menu leaves Extract
	// out.
	if spec.extract >= 0 {
		if c.extract, err = extractDir(spec.extract); err != nil {
			return fail("%v", err)
		}
	}
	if spec.edit >= 0 {
		var st unix.Stat_t
		if err := unix.Fstat(spec.edit, &st); err != nil || st.Mode&unix.S_IFMT != unix.S_IFREG {
			return fail("not started by binate: no temporary edit file from the parent")
		}
		unix.CloseOnExec(spec.edit)
		c.editCopy = os.NewFile(uintptr(spec.edit), "edit copy")
		defer c.editCopy.Close()
	}

	// The terminal's signals reach the whole foreground process group,
	// this process too. Ctrl+c and Ctrl+\ are keys in raw mode; ignore
	// them while the terminal is not in raw mode, as while editing.
	signal.Notify(make(chan os.Signal, 1), syscall.SIGINT, syscall.SIGQUIT)

	return c.run()
}

// socketFile checks that fd is the socket from the parent.
func socketFile(fd int) (*os.File, error) {
	var st unix.Stat_t
	if err := unix.Fstat(fd, &st); err != nil || st.Mode&unix.S_IFMT != unix.S_IFSOCK {
		return nil, errors.New("not started by binate: no socket to the parent")
	}
	unix.CloseOnExec(fd)
	return os.NewFile(uintptr(fd), "parent"), nil
}

// extractDir checks that fd is the directory of the session's
// extractions, from the parent, and returns it.
func extractDir(fd int) (*extract.Dir, error) {
	var st unix.Stat_t
	if err := unix.Fstat(fd, &st); err != nil || st.Mode&unix.S_IFMT != unix.S_IFDIR {
		return nil, errors.New("not started by binate: no extract directory from the parent")
	}
	unix.CloseOnExec(fd)
	name := fmt.Sprintf("/proc/self/fd/%d", fd)
	path, err := os.Readlink(name)
	if err != nil {
		return nil, fmt.Errorf("the extract directory: %w", err)
	}
	// Read by setting it, and set back at once, before anything is
	// created.
	umask := unix.Umask(0)
	unix.Umask(umask)
	return extract.NewDir(os.NewFile(uintptr(fd), path), path, uint32(umask)), nil
}

// policy returns what the child may read (see doc/manual.md#landlock).
func (c *child) policy() landlock.Policy {
	p := c.diskPolicy()
	for i, side := range c.in.sides() {
		if loc := c.locs[i]; loc != nil {
			p.Dirs = append(p.Dirs, loc.ReadDirs()...)
			if side.kind == inputWorkTree {
				p.Dirs = append(p.Dirs, loc.WorkTree)
			}
		}
	}
	return p
}

// diskPolicy returns what the child may read of the sides on disk, and
// where it may write: the directory of the session's extractions.
func (c *child) diskPolicy() landlock.Policy {
	var p landlock.Policy
	if c.extract != nil {
		p.Writes = append(p.Writes, c.extract.Proc())
	}
	for _, side := range c.in.sides() {
		if side.kind == inputDir {
			p.Dirs = append(p.Dirs, side.path)
		}
	}
	return p
}

// restrict applies Landlock. Everything the child needs that is not
// beneath the policy's paths must be open by now, as the terminal.
func (c *child) restrict() error {
	rules, err := c.policy().Rules()
	if err != nil {
		return err
	}
	return landlock.Restrict(c.log, rules...)
}

// run takes the terminal, restricts the process and runs the screens.
// What can fail before the screens run, as resolving git revisions, is
// done before the terminal is taken, so that its error is plain to see.
func (c *child) run() (code int) {
	// The terminal, which Landlock leaves alone, can't be made to type
	// into the shell, before anything is read.
	if err := seccomp.Restrict(c.log); err != nil {
		return fail("restricting the process: %v", err)
	}
	t, err := term.Open(os.Stdin, os.Stdout)
	if err != nil {
		return fail("opening the terminal: %v", err)
	}
	a := app.New(c.log, t, c.client)
	a.OpenArchive = c.openArchive
	a.IsArchive = isArchive
	a.Extract = c.extract
	if c.in.hasDisk() || c.in.hasWorkTree() {
		a.Names = stat.LoadNames()
	}
	if c.in.hasWorkTree() {
		c.ignore, err = git.ReadGlobalConfig(os.LookupEnv)
		if err != nil {
			return fail("reading the git configuration of the user and the system: %v", err)
		}
	}
	if err := c.openArchives(); err != nil {
		return fail("%v", err)
	}
	if c.in.hasGit() {
		if err := c.discover(); err != nil {
			return fail("%v", err)
		}
	}
	if err := c.restrict(); err != nil {
		return fail("restricting the process: %v", err)
	}
	if err := c.detectFiles(); err != nil {
		return fail("%v", err)
	}
	// The sides of archives are nil until they are read.
	var roots [2]source.Root
	if c.in.hasGit() {
		if roots, err = c.gitRoots(); err != nil {
			return fail("%v", err)
		}
		a.Header = c.header()
	} else {
		for i, side := range c.in.sides() {
			roots[i] = c.otherRoot(i, side)
		}
	}

	if err := a.Enter(); err != nil {
		return fail("entering raw mode: %v", err)
	}
	// Leave the screen before a panic's message is written.
	defer func() {
		if r := recover(); r != nil {
			_ = a.Leave()
			panic(r)
		}
	}()
	a.HasEditor = len(editorCommand()) > 0
	a.EditCopy = c.editCopy
	styles := colors.Parse(colors.FromEnv(os.Getenv)).Styles
	a.Styles = styles
	home := os.Getenv("HOME")
	tree := func() app.Screen {
		if c.in.hasGit() {
			// With the formats of pipes, told as they were read.
			a.Header = c.header()
		}
		for i, root := range c.read {
			if root != nil {
				if c.in.hasGit() {
					// An archive opposite git has the modes git records, as
					// a directory has.
					root.SetGitModes()
				}
				roots[i] = root
			}
		}
		return app.NewTreeScreen(a, app.TreeConfig{
			Styles:  styles,
			Home:    home,
			Left:    roots[0],
			Right:   roots[1],
			Options: c.scanOptions(),
			Context: c.opts.context,
			Single:  c.opts.single,
		})
	}
	// Archives are read on the screen, which shows how far, restricted,
	// as what they hold could be anything.
	var reading *app.ReadScreen
	if c.archives == [2]*os.File{} {
		a.Main = tree()
	} else {
		var titles [2]string
		for i, side := range c.in.sides() {
			titles[i] = withSet(side.path, side.set)
			if inner := showInner(side.inner); inner != "" {
				titles[i] += ":" + inner
			}
			if roots[i] != nil {
				titles[i] = roots[i].Path("")
			}
		}
		reading = app.NewReadScreen(a, app.ReadConfig{
			Styles: styles, Home: home, Left: titles[0], Right: titles[1],
			Single: c.opts.single, Read: c.readArchives, Status: c.readStatus, Next: tree,
			Warnings: c.readWarnings,
		})
		a.Main = reading
	}
	code = a.Run()
	_ = a.Leave()
	// Reading fails, once its popup is closed, as what fails before the
	// screen does, plainly too, for the error to outlast the screen.
	if reading != nil {
		if err := reading.Err(); err != nil {
			code := fail("%v", err)
			if re := (*app.ReadError)(nil); errors.As(err, &re) {
				for _, w := range re.Warnings {
					cli.Warn(c.log, w)
				}
			}
			return code
		}
	}
	return code
}

// repoDir returns the directory the repository of side, of git, is found
// from: its own, relative to -C, or else -C or the current directory.
func (c *child) repoDir(side input) string {
	if side.repo == "" {
		return cmp.Or(c.opts.directory, ".")
	}
	if !filepath.IsAbs(side.repo) && c.opts.directory != "" {
		// Not cleaned, for .. to follow a symlink as Git does.
		return c.opts.directory + string(filepath.Separator) + side.repo
	}
	return side.repo
}

// discover finds the repositories of the sides of git. Before restricting
// the process, it resolves the symlinks of each one's starting directory,
// possibly reading links outside the repository, and finds its top by
// names. Repository files are then read under a first layer allowing only
// the tops and the sides on disk, before the next allows the git
// directories and, where compared, the work trees.
func (c *child) discover() error {
	// Each repository is found from the directory its sides start in.
	tops := map[string]string{}
	var starts []string
	for _, side := range c.in.sides() {
		if !side.isGit() {
			continue
		}
		s := c.repoDir(side)
		if _, ok := tops[s]; ok {
			continue
		}
		top, err := git.FindTop(s, os.Getenv)
		if err != nil {
			return err
		}
		tops[s] = top
		starts = append(starts, s)
	}
	p := c.diskPolicy()
	for _, s := range starts {
		p.Dirs = append(p.Dirs, tops[s])
	}
	rules, err := p.Rules()
	if err != nil {
		return err
	}
	if err := landlock.Restrict(c.log, rules...); err != nil {
		return fmt.Errorf("restricting the process: %w", err)
	}
	locs := map[string]*git.Location{}
	for _, s := range starts {
		if locs[s], err = git.Discover(tops[s], s); err != nil {
			return outsideTop(err)
		}
	}
	sides := c.in.sides()
	for i, side := range sides {
		if !side.isGit() {
			continue
		}
		loc := locs[c.repoDir(side)]
		c.locs[i] = loc
		if (side.kind == inputWorkTree || side.kind == inputIndex) && loc.WorkTree == "" {
			if side.repo != "" {
				return fmt.Errorf("%s: the repository has no work tree", side.repo)
			}
			return errors.New("the repository has no work tree")
		}
	}
	if l, r := c.locs[0], c.locs[1]; l != nil && r != nil && sides[0].kind == sides[1].kind && sameDir(l.GitDir, r.GitDir) {
		switch sides[0].kind {
		case inputWorkTree:
			return errors.New("a work tree must be compared with a revision or the index")
		case inputIndex:
			return errors.New("the index must be compared with a revision or the work tree")
		}
	}
	return nil
}

// sameDir reports whether the directories a and b are the same, as where
// a symlink to one is the other.
func sameDir(a, b string) bool {
	if a == b {
		return true
	}
	ai, aerr := os.Stat(a)
	bi, berr := os.Stat(b)
	return aerr == nil && berr == nil && os.SameFile(ai, bi)
}

// gitRoots resolves the sides of git, each in its repository, to trees,
// including a work tree or an index, and returns them with the sides on
// disk.
func (c *child) gitRoots() ([2]source.Root, error) {
	repos := map[*git.Location]*git.Repository{}
	var roots [2]source.Root
	sides := c.in.sides()
	// Opposite a work tree or an index, a revision is of a whole
	// repository.
	local := c.in.hasWorkTree() || c.in.hasIndex()
	for i, side := range sides {
		loc := c.locs[i]
		if loc == nil {
			continue
		}
		repo := repos[loc]
		if repo == nil {
			var err error
			if repo, err = git.Open(loc); err != nil {
				return [2]source.Root{}, outsideTop(err)
			}
			repos[loc] = repo
		}
		switch side.kind {
		case inputWorkTree:
			tree, err := repo.OpenWorkTree(c.ignore)
			if err != nil {
				return [2]source.Root{}, err
			}
			roots[i] = gitroot.NewWorkTree(tree, repo.Objects().Format())
			continue
		case inputIndex:
			index, err := repo.OpenIndex()
			if err != nil {
				return [2]source.Root{}, err
			}
			roots[i] = gitroot.NewIndex(index, repo.Objects().Format())
			continue
		}
		target, err := repo.Resolve(side.path)
		if err != nil && local && (side.path == "HEAD" || side.path == "@") {
			// Before the first commit, compare an empty tree, as git
			// status lists every file as new.
			if unborn, uerr := repo.Unborn(); uerr == nil && unborn {
				if roots[i], err = gitroot.NewTree(repo.Objects(), git.Target{Mode: git.ModeTree}, "(no commits)"); err != nil {
					return [2]source.Root{}, err
				}
				continue
			}
		}
		if err != nil {
			return [2]source.Root{}, gitPrefixHint(side, err)
		}
		switch {
		case !target.IsTree():
			return [2]source.Root{}, fmt.Errorf("unable to compare %s: the revision names a file, and binate compares trees: compare two files with git diff", side.path)
		case local && target.Path != "":
			other := "the work tree"
			if !c.in.hasWorkTree() {
				other = "the index"
			}
			return [2]source.Root{}, fmt.Errorf("unable to compare %s with %s: the revision must name a full tree", side.path, other)
		}
		if roots[i], err = gitroot.NewTree(repo.Objects(), target, side.path); err != nil {
			return [2]source.Root{}, err
		}
	}
	for i, side := range sides {
		switch {
		case roots[i] != nil:
		case side.kind == inputDir:
			// A directory opposite git has the modes git records.
			roots[i] = source.GitModes{Disk: source.Disk(side.path)}
		default:
			roots[i] = c.otherRoot(i, side)
		}
	}
	return roots, nil
}

// outsideTop returns err, of finding or opening a repository, saying why
// a path outside the repository's top is refused, where it is.
func outsideTop(err error) error {
	if !errors.Is(err, git.ErrOutside) {
		return err
	}
	return outsideTopError{err}
}

// outsideTopError is an error of the library's for a path outside the
// repository's top, said as binate's own rule.
type outsideTopError struct{ err error }

func (e outsideTopError) Error() string {
	const why = "binate reads nothing outside the repository's top"
	msg := e.err.Error()
	if rest, ok := strings.CutSuffix(msg, ": "+git.ErrOutside.Error()); ok {
		return rest + ": " + why
	}
	return msg + " (" + why + ")"
}

func (e outsideTopError) Unwrap() error { return e.err }

// gitPrefixHint returns err, of resolving the revision of side, with a
// hint where it looks like a side in another repository given with git:,
// as without -g. With -g, git: starts a revision's path, as on a branch
// git, and the side is given without it, starting with ./ if relative, as
// app@main would be a revision.
func gitPrefixHint(side input, err error) error {
	rest, ok := strings.CutPrefix(side.path, "git:")
	if side.repo != "" || !ok || !strings.Contains(rest, "@") {
		return err
	}
	if !inOtherRepo(rest) {
		rest = "./" + rest
	}
	return fmt.Errorf("%w (with -g, give another repository's side without git:, as %s)", err, rest)
}

// otherRoot returns the root of side i, not of git: a directory, nothing,
// or an archive, or nil for one not read yet.
func (c *child) otherRoot(i int, side input) source.Root {
	switch side.kind {
	case inputNull:
		return source.Nothing(side.path)
	case inputArchive:
		if c.read[i] == nil {
			return nil
		}
		return c.read[i]
	}
	return source.Disk(side.path)
}

// exitOnInterrupt makes Ctrl+c end the process, with the status of
// SIGINT, as the shell reports it, until the function it returns is
// called: while the child waits before the screen is there to take Ctrl+c
// as a key.
func exitOnInterrupt() (stop func()) {
	sig := make(chan os.Signal, 1)
	signal.Notify(sig, syscall.SIGINT)
	done := make(chan struct{})
	go func() {
		select {
		case <-sig:
			os.Exit(128 + int(syscall.SIGINT))
		case <-done:
		}
	}()
	return func() {
		signal.Stop(sig)
		close(done)
	}
}

// openArchives opens the files of the sides that are archives, and a
// temporary file in TMPDIR, or /tmp, for each side to copy its archives'
// files to, which the restricted process can't create. Each side has one,
// /dev/null too, as a commit's trees may put a revision in its place. A
// side not given as an archive fails only once one is opened in it,
// without one. A FIFO
// is opened without waiting for a writer, which may come only once the
// other is read, and reading it waits instead (see files.PipeReader).
func (c *child) openArchives() error {
	for i, side := range c.in.sides() {
		c.blobs[i], c.blobErrs[i] = archive.NewBlob(os.TempDir())
		if !side.isArchive() {
			continue
		}
		if err := c.blobErrs[i]; err != nil {
			return fmt.Errorf("%s: %w", side.path, err)
		}
		f, err := files.OpenStream(side.path)
		if err != nil {
			return fmt.Errorf("%s: %w", side.path, files.UnwrapPath(err))
		}
		c.archives[i] = f
		c.sizes[i] = -1
		if info, err := f.Stat(); err == nil && info.Mode().IsRegular() {
			c.sizes[i] = info.Size()
		}
	}
	return nil
}

// openArchive reads f, of side i, shown as name, as an archive opened in
// the tree, into the side's temporary file after what it holds, where its
// files stay for the session, or which it is truncated to again if
// reading fails or is stopped (see app.ArchiveOpener). Stopped, it fails
// even if the format's reader didn't, as a zip archive's keeps an entry
// it can't read as damaged. A file that can be read at any offset is read
// from there, as one of another archive, and else read as a pipe is, its
// start kept to tell its format.
func (c *child) openArchive(i int, f source.File, name string, p *archive.Progress, stop <-chan struct{}) (source.Root, error) {
	root, err := c.openSelected(i, f, name, "", p, stop)
	if err != nil {
		// Not a nil *archive.Root in a source.Root.
		return nil, err
	}
	return root, nil
}

// isArchive reports whether f, a regular file selected in the tree, is an
// archive of any format (see app.ArchiveDetector). Like openArchive, it
// looks at the first bytes of the file to find the format. It returns
// false without an error when f is empty or no format recognizes its first
// bytes. When it can't tell, as when f can't be read, a compressed stream
// needs a dictionary over the limit, or stop is closed before it is done,
// it returns false with the error.
func isArchive(f source.File, stop <-chan struct{}) (bool, error) {
	var start func() io.Reader
	if ra, size, ok := readerAt(f); ok {
		src := &stopSection{SectionReader: io.NewSectionReader(ra, 0, size), stop: stop, ra: ra}
		start = func() io.Reader { return io.NewSectionReader(src, 0, size) }
	} else {
		start = (&replay{src: &stopReader{r: f, stop: stop}}).start
	}
	_, err := detectFormat(start)
	if na := (*notArchiveError)(nil); err == nil || errors.As(err, &na) || errors.Is(err, errEmptyArchive) {
		return err == nil, nil
	}
	return false, err
}

// openSelected reads f as openArchive does, of the archives in it set
// selects, unless "" (see archive.Format.Select), shown as name and the
// set after an @.
func (c *child) openSelected(i int, f source.File, name, set string, p *archive.Progress, stop <-chan struct{}) (*archive.Root, error) {
	blob := c.blobs[i]
	if blob == nil {
		if err := c.blobErrs[i]; err != nil {
			return nil, err
		}
		return nil, errors.New("no temporary file for the side")
	}
	info, err := blob.Stat()
	if err != nil {
		return nil, err
	}
	base := info.Size()
	var r io.Reader
	var format string
	if ra, size, ok := readerAt(f); ok {
		src := stopReaderAt(ra, size, stop)
		format, err = detectFormat(func() io.Reader { return io.NewSectionReader(src, 0, size) })
		r = src
	} else {
		rp := &replay{src: &stopReader{r: f, stop: stop}}
		format, err = detectFormat(rp.start)
		r = &stopReader{r: io.MultiReader(bytes.NewReader(rp.buf), rp.src), stop: stop}
	}
	if na := (*notArchiveError)(nil); errors.As(err, &na) {
		err = errors.New(na.short())
	}
	if err != nil {
		return nil, err
	}
	read, err := reader(format, set)
	if err != nil {
		return nil, err
	}
	name = withSet(name, set)
	cli.Debug(c.log, cli.LevelDebug1, "reading an archive opened", "path", name, "format", format, "at", base)
	root, err := read(r, blob, name, p)
	select {
	case <-stop:
		err = errStopped
	default:
	}
	if err != nil {
		_ = blob.Truncate(base)
		return nil, err
	}
	rereadable(root, read, blob, name)
	return root, nil
}

// rereadable makes root, read with read into blob as name, one a rescan
// reads again where it is read in place and has changed (see
// archive.Root.Reload), into blob after what it holds then, which is
// truncated to that again if reading fails.
func rereadable(root *archive.Root, read archive.Reader, blob *os.File, name string) {
	root.Rereadable(func(src io.Reader) (*archive.Root, error) {
		info, err := blob.Stat()
		if err != nil {
			return nil, err
		}
		root, err := read(src, blob, name, nil)
		if err != nil {
			_ = blob.Truncate(info.Size())
			return nil, err
		}
		return root, nil
	})
}

// readerAt returns f to read at any offset, and its size, if it can be:
// a regular file, or a file of an archive.
func readerAt(f source.File) (io.ReaderAt, int64, bool) {
	switch f := f.(type) {
	case archive.SizedReaderAt:
		return f, f.Size(), true
	case *os.File:
		if info, err := f.Stat(); err == nil && info.Mode().IsRegular() {
			return f, info.Size(), true
		}
	}
	return nil, 0, false
}

// errStopped is the error of reading an archive opened in the tree once
// that is canceled, or that of a side once the other side fails.
var errStopped = errors.New("canceled")

// stopReader reads r until stop is closed. A format that copies it to read
// at any offset, as zip, reads the copy until then too (see
// archive.Stopper).
type stopReader struct {
	r    io.Reader
	stop <-chan struct{}
}

func (s *stopReader) Read(b []byte) (int, error) {
	if err := s.Stopped(); err != nil {
		return 0, err
	}
	return s.r.Read(b)
}

// Stopped returns errStopped once stop is closed, for archive.Stopper.
func (s *stopReader) Stopped() error {
	select {
	case <-s.stop:
		return errStopped
	default:
		return nil
	}
}

// stopSection reads its section, of ra from its start, until stop is
// closed, while entries of the archive read in place read ra itself (see
// archive.Unstopped), or file, if ra is it, which they read after it is
// closed (see archive.Filed).
type stopSection struct {
	*io.SectionReader
	stop <-chan struct{}
	ra   io.ReaderAt
	file *os.File
}

// Unstopped returns what the section is of, for archive.Unstopped.
func (s *stopSection) Unstopped() io.ReaderAt {
	return s.ra
}

// File returns the file the section is of, for archive.Filed.
func (s *stopSection) File() *os.File {
	return s.file
}

var (
	_ archive.Filed     = (*stopSection)(nil)
	_ archive.Unstopped = (*stopSection)(nil)
)

func (s *stopSection) Read(b []byte) (int, error) {
	if err := s.Stopped(); err != nil {
		return 0, err
	}
	return s.SectionReader.Read(b)
}

func (s *stopSection) ReadAt(b []byte, off int64) (int, error) {
	if err := s.Stopped(); err != nil {
		return 0, err
	}
	return s.SectionReader.ReadAt(b, off)
}

// Stopped returns errStopped once stop is closed, for archive.Stopper.
func (s *stopSection) Stopped() error {
	select {
	case <-s.stop:
		return errStopped
	default:
		return nil
	}
}

// stopReaderAt returns ra, an archive of size, to read until stop is
// closed: as a stopFile if it is a file on disk, and else, as a file of an
// archive, which doesn't change, as a stopSection.
func stopReaderAt(ra io.ReaderAt, size int64, stop <-chan struct{}) interface {
	io.ReaderAt
	archive.Stopper
} {
	s := &stopSection{SectionReader: io.NewSectionReader(ra, 0, size), stop: stop, ra: ra}
	if f, ok := ra.(*os.File); ok {
		s.file = f
		return stopFile{s}
	}
	return s
}

// stopFile is a file on disk, read as an archive. Read reads file itself,
// beyond the section too, for a format read from start to end, as tar, to
// have what is added to the file meanwhile.
type stopFile struct {
	*stopSection
}

func (s stopFile) Read(b []byte) (int, error) {
	if err := s.Stopped(); err != nil {
		return 0, err
	}
	return s.file.Read(b)
}

// detectFiles tells the formats of the archives given without them that
// are files, restricted, as telling one decompresses its start, and
// before the screen is taken, as reading a file's start never waits for a
// writer. It may still take long, and Ctrl+c ends the process meanwhile. A
// pipe's is told as it is read: a writer of both may write all of one
// before the other.
func (c *child) detectFiles() error {
	var stop func()
	defer func() {
		if stop != nil {
			stop()
		}
	}()
	for i, side := range c.in.sides() {
		if side.isArchive() && side.format == "" && c.sizes[i] >= 0 {
			if stop == nil {
				stop = exitOnInterrupt()
			}
			side, err := c.detect(i, side, c.archives[i])
			if err != nil {
				return fmt.Errorf("%s: %w", side.path, err)
			}
			c.in.setSide(i, side)
		}
	}
	return nil
}

// detect returns side i, an archive given without its format, read from
// src, with the format its start tells, keeping a pipe's start to read it
// from.
func (c *child) detect(i int, side input, src io.Reader) (input, error) {
	var err error
	if side.format, c.heads[i], err = detectArchive(c.archives[i], src, c.sizes[i]); err != nil {
		return side, err
	}
	cli.Debug(c.log, cli.LevelDebug1, "told the archive's format", "path", side.path, "format", side.format)
	return side, nil
}

// detectArchive returns the format of the archive f, of size, or -1 for a
// pipe, read from src, by its start (see detectFormat), and of a pipe,
// what was read of it, which reading it must start with. A file is read
// without moving its offset.
func detectArchive(f *os.File, src io.Reader, size int64) (string, []byte, error) {
	if size >= 0 {
		format, err := detectFormat(func() io.Reader { return io.NewSectionReader(f, 0, size) })
		return format, nil, err
	}
	p := &replay{src: src}
	format, err := detectFormat(p.start)
	return format, p.buf, err
}

// readArchives reads the archives opened, and closes them: both at once
// if one is a pipe, as one program may write all of either before the
// other, and else one after the other, as a disk reads one file at a time
// fastest. The first to fail stops the other, by closing its file and
// its channel of stops, and its error is given.
func (c *child) readArchives() error {
	sides := c.in.sides()
	c.stops = [2]chan struct{}{make(chan struct{}), make(chan struct{})}
	var (
		mu     sync.Mutex
		failed = -1
		errs   [2]error
	)
	read := func(i int) {
		side, err := c.readArchive(i, sides[i])
		mu.Lock()
		defer mu.Unlock()
		sides[i], errs[i] = side, err
		if err != nil && failed < 0 {
			failed = i
			// Unblocks reading a pipe, which then fails too.
			if other := c.archives[1-i]; other != nil {
				_ = other.Close()
			}
			close(c.stops[1-i])
		}
	}
	if c.sizes[0] < 0 && c.archives[0] != nil || c.sizes[1] < 0 && c.archives[1] != nil {
		var wg sync.WaitGroup
		for i, f := range c.archives {
			if f != nil {
				wg.Go(func() { read(i) })
			}
		}
		wg.Wait()
	} else {
		for i, f := range c.archives {
			if f != nil && failed < 0 {
				read(i)
			}
		}
	}
	for i, side := range sides {
		c.in.setSide(i, side)
	}
	if failed >= 0 {
		return errs[failed]
	}
	return nil
}

// readArchive reads archive i, of side, and closes it, returning the side
// with its format, told first if it was given without.
func (c *child) readArchive(i int, side input) (input, error) {
	f := c.archives[i]
	defer func() {
		_ = f.Close()
		c.done[i].Store(true)
	}()
	var src io.Reader
	// The size is that of now, as the file may have grown since it was
	// opened, while the other side was read.
	if ra, size, ok := readerAt(f); ok {
		src = stopReaderAt(ra, size, c.stops[i])
	} else {
		src = &stopReader{r: files.PipeReader(f), stop: c.stops[i]}
	}
	if side.format == "" {
		// A pipe's, told only as it is read.
		var err error
		if side, err = c.detect(i, side, src); err != nil {
			return side, &app.ReadError{Side: i, Path: side.path, Err: err}
		}
	}
	cli.Debug(c.log, cli.LevelDebug1, "reading the archive", "path", side.path, "temp", c.blobs[i].Name())
	r := src
	if c.heads[i] != nil {
		r = &stopReader{r: io.MultiReader(bytes.NewReader(c.heads[i]), src), stop: c.stops[i]}
	}
	read, err := reader(side.format, side.set)
	if err != nil {
		return side, &app.ReadError{Side: i, Path: side.path, Err: err}
	}
	root, err := read(r, c.blobs[i], withSet(side.path, side.set), &c.progress[i])
	if err != nil {
		return side, &app.ReadError{Side: i, Path: side.path, Err: err}
	}
	rereadable(root, read, c.blobs[i], withSet(side.path, side.set))
	if side.at >= 0 {
		if root, err = c.within(i, root, side.inner); err != nil {
			return side, err
		}
	}
	c.read[i] = root
	return side, nil
}

// within returns what inner names in root, of side i, as the tree's titles
// show it, opened as the o key opens it: a directory as a root of its own,
// and a file read as an archive (see openArchive), of the archives in it
// an @ after it selects. Within that, the rest after a colon is opened
// again. inner names an entry whole if root holds one by that name, and
// else up to the last @ or colon with an entry before it, which must be
// an archive. Where an archive is read in another, what reading each left
// out is kept, named, for the popup of warnings, or the error.
// A name ".." takes one colon or @ from is no entry's, as "a.tar:d/.."
// names the top of a.tar, not of root, and names nothing without an entry
// before a colon. An entry that can't be read is not passed over for another.
func (c *child) within(i int, root *archive.Root, inner string) (*archive.Root, error) {
	// The warnings of the archives read on the way, named, as only the
	// last is shown.
	var warnings []string
	name, nested := root.Path(""), false
	named := func() []string {
		w := slices.Clone(warnings)
		for _, text := range root.Warnings() {
			w = append(w, name+": "+text)
		}
		return w
	}
	for {
		rel, whole := cleanWhole(inner)
		set, rest, more := "", "", false
		if !whole || rel != "" && missing(root, rel) {
			for at := strings.LastIndexAny(inner, ":@"); at > 0; at = strings.LastIndexAny(inner[:at], ":@") {
				before, whole := cleanWhole(inner[:at])
				if !whole {
					continue
				}
				// One that can't be read fails as it is opened.
				if !missing(root, before) {
					var err error
					if set, rest, err = splitAfter(inner[at:]); err != nil {
						return nil, &app.ReadError{Side: i, Path: root.Path(before), Err: err, Warnings: named()}
					}
					rel, more = before, true
					break
				}
			}
			if !whole && !more {
				return nil, &app.ReadError{Side: i, Path: root.Path("") + ":" + inner, Err: unix.ENOENT, Warnings: named()}
			}
		}
		if e, err := root.Entry(rel, false); more && err == nil && e.Mode&unix.S_IFMT != unix.S_IFREG {
			return nil, &app.ReadError{Side: i, Path: root.Path(rel), Err: errors.New("not an archive"), Warnings: named()}
		}
		next, opened, err := c.openWithin(i, root, rel, set)
		if err != nil {
			return nil, &app.ReadError{Side: i, Path: root.Path(rel), Err: err, Warnings: named()}
		}
		if opened {
			warnings, name, nested = named(), next.Path(""), true
		}
		root = next
		if rest == "" {
			if nested {
				c.warnings[i] = named()
			}
			return root, nil
		}
		inner = rest
	}
}

// openWithin opens the entry at rel of root, of side i: a directory as a
// root of its own, and a file read as an archive, of the archives in it
// set selects, unless "", reporting whether it read one.
func (c *child) openWithin(i int, root *archive.Root, rel, set string) (*archive.Root, bool, error) {
	if rel == "" {
		return root, false, nil
	}
	e, err := root.Entry(rel, false)
	if err != nil {
		return nil, false, files.UnwrapPath(err)
	}
	switch e.Mode & unix.S_IFMT {
	case unix.S_IFDIR:
		sub, err := root.Sub(rel)
		if err != nil {
			return nil, false, files.UnwrapPath(err)
		}
		r, ok := sub.(*archive.Root)
		if !ok {
			return nil, false, errors.New("not an archive's")
		}
		return r, false, nil
	case unix.S_IFREG:
		f, err := root.Open(rel, false)
		if err != nil {
			return nil, false, files.UnwrapPath(err)
		}
		defer func() { _ = f.Close() }()
		c.innerSizes[i].Add(e.Size)
		next, err := c.openSelected(i, f, root.Path(rel), set, &c.innerProgress[i], c.stops[i])
		if err != nil {
			return nil, false, files.UnwrapPath(err)
		}
		return next, true, nil
	}
	return nil, false, errors.New("not a directory or an archive")
}

// reader returns the reader of archives of format, of those in one set
// selects, unless "" (see archive.Format.Select).
func reader(format, set string) (archive.Reader, error) {
	if set == "" {
		return archiveFormats[format].Read, nil
	}
	if err := checkSet(format, set); err != nil {
		return nil, err
	}
	return archiveFormats[format].Select(set)
}

// withSet returns the name of an archive, shown with the set of its
// archives read after an @, unless "".
func withSet(name, set string) string {
	if set == "" {
		return name
	}
	return name + "@" + set
}

// cleanWhole returns p cleaned (see cleanInner), and whether as one name,
// without a ".." taking a colon or @ of it, as it would one of a path in
// an archive, or a set of its archives, after it.
func cleanWhole(p string) (string, bool) {
	name := cleanInner(p)
	return name, separators(name) == separators(p)
}

// separators returns how many colons and @ s holds.
func separators(s string) int {
	return strings.Count(s, ":") + strings.Count(s, "@")
}

// missing reports whether root has no entry at rel.
func missing(root *archive.Root, rel string) bool {
	_, err := root.Entry(rel, false)
	return errors.Is(err, unix.ENOENT)
}

// cleanInner returns the path in an archive inner names, without a
// leading or trailing slash, "." or "..", "" for its top.
func cleanInner(inner string) string {
	return path.Clean("/" + inner)[1:]
}

// showInner returns inner, what to compare in an archive, as the tree's
// titles show it, each path in it cleaned and those of its top left out.
func showInner(inner string) string {
	var paths []string
	for p := range strings.SplitSeq(inner, ":") {
		if p = cleanInner(p); p != "" {
			paths = append(paths, p)
		}
	}
	return strings.Join(paths, ":")
}

// readWarnings returns what reading each archive left out, once
// readArchives is done.
func (c *child) readWarnings() [2][]string {
	var w [2][]string
	for i, root := range c.read {
		switch {
		case c.warnings[i] != nil:
			w[i] = c.warnings[i]
		case root != nil:
			w[i] = root.Warnings()
		}
	}
	return w
}

// readStatus returns how far readArchives has got, from any goroutine:
// both archives as one, with those read in them, of a size known unless
// one is a pipe.
func (c *child) readStatus() view.ReadStatus {
	var st view.ReadStatus
	known := true
	for i, f := range c.archives {
		if f == nil {
			continue
		}
		p := &c.progress[i]
		inner := &c.innerProgress[i]
		st.Entries += p.Entries() + inner.Entries()
		st.Read += p.Read() + inner.Read()
		st.Total += c.innerSizes[i].Load()
		if c.sizes[i] >= 0 {
			st.Total += p.Total(f, c.sizes[i])
		} else {
			known = false
		}
		// Of one still being read, not one read whole.
		current := cmp.Or(inner.Current(), p.Current())
		if current != "" && !c.done[i].Load() {
			st.Current = current
		}
	}
	if !known {
		st.Total = 0
	}
	return st
}

// header returns what each side is: a repository's work tree, or its git
// directory if bare, or a path on disk, and what is compared in it, as
// opened once the archive is read.
func (c *child) header() view.Header {
	h := view.Header{Home: os.Getenv("HOME"), Single: c.opts.single}
	for i, side := range c.in.sides() {
		s := &h.Sides[i]
		if loc := c.locs[i]; loc != nil {
			s.Label, s.Path = "(git)", cmp.Or(loc.WorkTree, loc.GitDir)
			continue
		}
		s.Path, s.Inner = side.path, showInner(side.inner)
		if root := c.read[i]; root != nil {
			// As the tree's titles show what was opened.
			s.Inner = strings.TrimPrefix(strings.TrimPrefix(root.Path(""), withSet(side.path, side.set)), ":")
		}
		if abs, err := filepath.Abs(side.path); err == nil {
			s.Path = abs
		}
		s.Path = withSet(s.Path, side.set)
		switch side.kind {
		case inputNull:
			s.Label = "(nothing)"
		case inputArchive:
			// Of a pipe given without its format, until it is read.
			s.Label = "(" + cmp.Or(side.format, "archive") + ")"
		default:
			s.Label = "(dir)"
		}
	}
	return h
}

// scanOptions returns the options of the scan the tree starts with, which
// comparisons opened from it keep. The session's extract directory is left
// out of it.
func (c *child) scanOptions() scan.Options {
	o := scan.Options{Compare: c.opts.compare, Quick: c.opts.quick, Excludes: c.opts.excludes}
	if c.extract != nil {
		o.Hide = c.extract.Hides
	}
	return o
}
