<!--
SPDX-FileCopyrightText: 2026 Philip Eklöf

SPDX-License-Identifier: MIT
-->

# Testing

```
make test                    # unit and end-to-end tests
make test TAGS=landlocktsync # the same, with go-landlock's TSYNC minimum
make vet                     # go vet
make fuzz                    # each fuzz target for FUZZTIME, default 10s
staticcheck ./...
```

Exercise both Landlock configurations with `make test` and
`make test TAGS=landlocktsync`. Both run every test again, never reusing a
cached result, as one would hide a test that passes only sometimes, or a
change Go can't see, as of the kernel. Tests that need Landlock skip on a kernel
without it, and those that make repositories with git skip without git. Use
`go test -v` to see skips. The tests unset inherited `GIT_` variables first, as
a Git hook running them sets `GIT_DIR` and `GIT_INDEX_FILE`, which would point
git at another repository than a test's own. The packages whose tests compare
the modes of files that they make set a umask of 022, as those would otherwise
depend on the caller's.

## Scan benchmarks

```
go test ./internal/scan -run '^$' -bench BenchmarkCompareContents -benchmem
BINATE_BENCH_LEFT=/path/to/left BINATE_BENCH_RIGHT=/path/to/right \
  go test ./internal/scan -run '^$' -bench BenchmarkScanTrees \
  -benchmem -benchtime=3x -count=3
```

The content benchmark covers empty, small and large files, equal or different in
the first block. It warms the comparer before measuring, so per-call allocations
exclude the initial buffer allocation.

The tree benchmark reads existing directories without changing them, comparing
contents with the default worker count. Relative paths are from `internal/scan`.
Repeated runs normally measure cached reads. Storage and cache state affect the
timings.

## Diff layout benchmark

```
go test ./internal/view -run '^$' -bench BenchmarkDiffContextLayout -benchmem
```

This measures rebuilding the layout of files with every row changed and context
covering the whole file, checking scaling as the row count grows.

## End-to-end tests

The tests of the main package start the test binary itself as binate
(`BINATE_TEST_AS_BINATE=1`), in a pseudo-terminal from `/dev/ptmx`, so the
parent, the child and Landlock run as they do for real. They need
pseudo-terminals and skip without them. Once the program exits, the terminal
passes on the rest of its output in the background, and `ptytest.Term.Exit`
waits for it.

- **Under Landlock:** a session with a root given through a symlink: rescanning
  after a file was replaced by rename, and opening the diff view on it from the
  menu, plus `-v` reporting Landlock and the seccomp filter as enabled, or the
  filter as unavailable on a kernel without seccomp filters.
- **Process split:** quitting, `kill -9` of the child, and SIGTERM and SIGHUP
  sent to the parent all leave the terminal in its saved settings and off the
  alternate screen, with the expected exit status and the cursor on a fresh line
  for the next shell prompt.
- **Terminal:** Ctrl+z stops the parent and the child and leaves the terminal in
  its saved settings, and continuing the group takes the screen back. A terminal
  resized too small shows only a message. Quitting, with Ctrl+c answered by a
  second Ctrl+c, x, or Enter or Space after keys that move between the buttons,
  clears the last frame even when alternate-screen switches are ignored. Cancel,
  Esc and other keys close the quit prompt without reaching the tree, and
  neither q nor Esc quits.
- **Tree view:** marks and counts, the panels' full paths and their links,
  showing identical entries, difference jumps and Help, read from the screen as
  a terminal would show it (`ptytest.Term.Screen`). In git mode, the Git
  submenu of the menu shows, compares and counts the commit that last changed
  an entry, Esc going back from each to the commit picker, then the Git
  submenu, then the menu, which leaves Edit out when no editor is set.
  Two directories compared
  without `-g` show files that a `.gitignore`, a repository's exclude file and
  the user's global one would hide in a work tree, as `git check-ignore`
  confirms when git is installed. A system configuration that can't be read
  fails a comparison with the work tree, with an error naming the user's and
  the system's configuration.
- **Diff view:** opened from the tree's menu, with the paths in the panels,
  binary input, and a file on one side only.
- **Inputs:** Child input encoding preserves explicit `cpio:`, `deb:`, `disk:`,
  `erofs:`, `fat:`, `iso:`, `tar:`, `uki:` and `zip:` sides, and a colon and a
  path after an archive, split at the last colon with a file before it, as one
  in the archive's name allows, with or without a prefix, and an `@` and the
  archives to select of an initrd before them. A side as `imaginate` takes it
  that starts as an unknown backend's name is taken only with a file before a
  colon, whole if a file has its whole name, and one of `git:` never. An `@`
  after a tar archive, or without archives after it, is refused. The default
  path mode refuses bare files, pipes, FIFOs and `/dev/zero` without waiting. A
  bare `/dev/null` path or symlink represents an empty tree opposite a directory
  or revision. It is refused on both sides. The combined archive size is known
  for regular files, including zero-length files, and follows a file whose size
  changes. A pipe makes the total unknown. An archive read in another for a
  colon path adds its size to the total and what is read of it to the amount
  read. Reading a side, from a file or a pipe, and an archive in it is stopped
  as the other side fails, also once all that is left to read is in the
  temporary file. A file that has grown since it was opened, or grows while it
  is read from start to end, is read to its end, also one opened in the tree.
  The path is shown cleaned while it is read, and in the header opposite git as
  the tree's titles show what was opened, an entry with a colon in its name too,
  and an archive's `@` and archives to select after its path. A `..` after a
  colon stays in the archive before it, and names nothing without one. One
  taking an `@` leaves the archives to select, which are then refused. An entry
  by the whole name, or by a name before a colon, that can't be read fails
  rather than one before another colon being opened. A directory or a symlink
  before a colon, a trailing one too, is said to be no archive.

  As `imaginate`, the child detects bare archive files. Directories, `/dev/null`
  and explicit prefixes work as in `binate`. Detection recognises plain and
  gzipped tar, both populated and empty zip archives, and plain and gzipped cpio
  archives, an initrd containing both, a Debian package, and an MBR disk image.
  With `mkfs.erofs` installed, the tests cover compressed and uncompressed EROFS
  images. With `mkfs.vfat` and `mcopy` installed, they cover FAT12 and FAT32
  images and verify that a disk image with a FAT partition is detected as a disk
  image. With `xorriso` installed, they detect both regular and hybrid ISO 9660
  images. They also verify that a disk image containing an ISO 9660 partition is
  detected as a disk image. An empty tar archive, an MBR without partitions,
  gzipped text, plain text and a zero-byte input are rejected with a hint to use
  a prefix. The format probe is capped at 16 MiB, and pipe reads replay the
  buffered prefix. A skippable zstd frame or zeros past the cap give the cap's
  error, as an initrd's padding could be longer. Read errors, including ones
  during gzip detection, are propagated. An xz stream of tar or of text over the
  dictionary limit fails detection with the limit's error. Within the limit the
  tar is detected and the text rejected. A damaged zstd block larger than its
  window is rejected with the hint, and not with the limit's error. The options
  `-g`, `--cached` and `-C` are refused with a hint to use `agitate`.
- **Descriptors:** directories named by inherited descriptors as `/dev/fd/3`
  and `/dev/fd/4`, which keep their numbers in the child beside the socket.
- **Colours:** warnings about `BINATE_COLORS` before the screen opens, escaped
  once, and no colour at all under `NO_COLOR`.
- **Editing:** a fake editor script, run by the parent from Edit in the menu, in
  the tree or the diff view, that changes a file, rewrites it by renaming a new
  file over it, and deletes it. The tree's marks and counts and the diff view's
  contents follow, and a file deleted from the diff view says so in its box. The
  popup shows both paths, opens the one selected with Down and Enter, ignores
  other keys and closes on Esc and e. With one editable side it lists that side
  alone, says why the other can't be edited and ignores the other side's key.
  The menu leaves Edit out for a directory and when no editor is set, in the
  diff view too. The diff view's menu leaves Diff out. In spectate, Edit
  (read-only) opens a copy of an archive member from the tree and a nested
  member from the file view, with extraction off. The test checks the copy's
  permissions, its contents after reusing the staging file, and cleanup
  after a save by rename. Files in a Git revision, the index and the work tree
  open read-only with the contents of the chosen side.
- **Arguments:** usage errors, a missing terminal, `--help`, `-V` and
  `--version`, `-c` and `--compare` accepting the same attribute lists, help
  fitting 80 columns without wrapping as any name, and VISUAL or EDITOR
  checked only where it is the one used. Sides in other repositories are told
  from revisions by their paths, split at the last `@` with a directory before
  it, as with `@` in the directory or the revision, from `-C` if relative, and
  `~` expanded after `git:`. Without `-g`, other names before a colon are
  unknown backends, and names that aren't backends' are paths. As imaginate,
  `-g`, `--cached` and `-C` are refused and left out of help. As spectate,
  binate accepts a single path in the same way as imaginate and compares it
  with the null device. The null device itself is rejected as the input, as
  there would be nothing to show. A second path and the options for comparing
  and for git mode are rejected, and help leaves those options out.
- **Other repositories:** another repository's revision opposite the work tree,
  also with `GIT_DIR` set, which is ignored, two other repositories run from a
  directory in none, relative to `-C`, and of different object formats, and
  `git:` sides without `-g`, each with the header saying what each side is and
  linking to it. A directory compared with a revision has the modes Git
  records. The edit picker offers the directory side in place and the revision
  side read-only. A work tree against a directory, both on disk, compares no
  times even when asked. Two work trees, the same index on both
  sides, also through a symlink, a directory in no repository, a revision naming
  a file and `-q` with a `git:` side are refused, and a `git:` side under `-g`
  fails with a hint to drop the prefix. A linked work tree and a clone with an
  alternate in another repository are refused, saying that binate reads
  nothing outside the repository's top. That rule replaces the library's words
  where they end such an error, and follows them otherwise.
- **Tar archives:** The restricted child reads plain archives and archives
  compressed with gzip, xz, lzma, zstd and lz4. The tests compare an archive
  with its source tree, another directory, another archive and a revision using
  git modes. They also read an archive from `/dev/fd/3`. The panels use recorded
  owner names and omit inode numbers. The edit picker offers both sides and
  marks the archive side read-only. Rescanning uses the loaded archive even
  if the file has since changed. Whole-second archive mtimes match the source
  tree with `+mtime` and `-q`.

  The loading box shows the current entry, entry count and bytes read while
  a pipe stalls, and Ctrl+c opens the quit prompt. It waits for a FIFO
  writer and reports the path for an archive still being read. Two FIFOs
  are read concurrently. The writer can send 2 MiB to the right before
  writing to the left, or finish the left before opening the right. A
  failure on one side stops a read waiting on the other.

  The tests reject directories, devices, missing files, an empty `tar:`
  argument, invalid tar data, lzop compression, gzipped text, zero-byte
  input and a missing `TMPDIR` directory. Under `-g`, `tar:` starts a
  revision expression. Read errors appear over the empty comparison
  panels and are printed when the popup closes.

  Pipe tests check that closing a stream opened by `files.OpenStream`
  interrupts a pending read. `files.PipeReader` waits for the first FIFO
  writer, reaches EOF after the writer closes and drains buffered data
  when the writer has already closed. A 2,000-iteration test checks that a
  byte written between the read and poll is returned before EOF.
- **Zip archives:** The tests compare a zip archive with its source tree,
  another directory and a tar archive, and read one from `/dev/fd/3`. A FAT
  archive with a DOS mtime one second off matches the source tree with
  `+mtime`. Its panel omits mode and owner. Tests reject directories,
  devices, an empty `zip:` argument, invalid zip data, zero-byte input and
  unknown prefixes. Read errors use the same popup as tar.
- **Cpio archives:** The tests compare an initrd with its source tree,
  another directory and a tar archive, and read one from `/dev/fd/3`. An
  initrd of an uncompressed archive followed by a gzipped one, as dracut
  writes it, compares as the tree of both. An initrd with an odc archive
  shows the archives before it, under a warning that a key closes. The
  warning is shown, named, also when a tar archive in that initrd is compared
  after a colon, and with the error of a path in the archives after the odc
  one. The archives selected after an `@` compare as their own tree, of either
  archive, given with `cpio:`, as `imaginate` takes it with a directory in it
  after a colon, and in a tar archive. Tests reject directories, devices, an
  empty `cpio:` argument, invalid data, zero-byte input, a number past the
  last archive, a selection that isn't one, and an `@` after a tar archive.
- **Debian packages:** The tests compare a package with the tree that
  `dpkg-deb -b` packs, with another version of the package, as `imaginate` tells
  them, and only the control files of both by `DEBIAN` after a colon. They read
  one in a tar archive after a colon and one from `/dev/fd/3`. With `dpkg-deb`
  installed, they compare packages that it makes with gzip, xz and zstd with
  their tree, where the restricted child decompresses them. A popup names a
  directory that is a conffile, which dpkg is likely to fail on. On a small
  terminal it scrolls to the last warning about the right side. Tests reject a
  directory, an empty `deb:` argument, garbage, zero-byte input and a package
  without a control file.
- **UKIs:** The tests compare a UKI with the files of its stub and sections,
  initrds left packed, and with a UKI of another command line, and read one from
  `/dev/fd/3`. `imaginate` tells a UKI by its start. Its gzipped initrd, opened
  with Open in the menu, or given after the image and a colon, compares with the
  directory it was made of. Tests reject an empty `uki:` argument, with an
  example of `.efi`, garbage, zero-byte input and a stub without a kernel.
- **EROFS images:** The tests compare an image with the tree it was made of,
  a compressed one with a directory and with the uncompressed one, as
  `imaginate` tells them, in a tar archive after a colon, and read from
  `/dev/fd/3`. They need `mkfs.erofs` and are skipped without it.
- **Disk images:** Tests compare MBR images with each other and with a
  directory. They also cover detection by `imaginate` and reading an image from
  `/dev/fd/3`. With `mkfs.erofs` installed, a test selects a partition with a
  colon suffix and compares its EROFS image with the source tree. Opening disk
  images from the tree's menu shows partition types and panel details. The
  partitions remain readable after the original image descriptors close.
  Reopening a tar archive in a partition reads it again after an in-place change
  to the disk image. Rescan tests cover a partition that moved with its contents
  intact, a new partition in a previously empty table, and a warning when a
  partition starts beyond the end of the image.
- **FAT file systems:** The tests compare an image with its source directory,
  including a long filename and two-second mtime precision. They also
  compare two FAT images with explicit prefixes and with `imaginate`, select
  a FAT partition using `disk:<file>:p1`, and read an image from `/dev/fd/3`.
  A rescan reads an image again once it has changed in place, one emptied
  and given files again too. These tests require `mkfs.vfat` and `mcopy`.
- **ISO 9660 images:** The tests compare images with Rock Ridge or Joliet
  names against their source directories. They compare two images using
  explicit prefixes and using `imaginate`, including a hybrid image with
  a partition table. They also open an ISO 9660 image in a disk partition
  using `disk:<file>:p1` and read an image from a pipe on `/dev/fd/3`.
  A rescan rereads an image that changed in place. These tests require
  `xorriso`.
- **Imaginate:** The tests compare a gzipped tar and a zip using paths with
  arbitrary extensions and using pipes. They also compare an archive
  against a directory or an explicit `tar:` side. A zip file or pipe
  opposite a revision is labelled zip. With Landlock available, `-vv`
  confirms that file detection runs after the sandbox is applied. A sparse
  16 GiB file of zstd skippable frames hits the 16 MiB detection limit.
  Two FIFOs are read concurrently even if the writer sends a 2 MiB tar
  archive before opening the second FIFO. Garbage, zero-byte files,
  `/dev/zero` and `-g` are rejected before the screen opens. Garbage from
  a pipe produces an error popup.
- **Spectate:** The tests show a directory, a gzipped tar given with and without
  `tar:`, and the same tar read from a pipe. Each is shown on its own in a
  single box without marks, and the status bar counts the files with their total
  size, the directories and the symlinks. The menu that Enter opens on a file
  names its row of the diff view View and selects it. View shows the file on its
  own with its lines counted, and the file view's Help lists Enter for the
  file's menu and leaves out the keys for
  comparing and the list of marks. In the tree, c and n do nothing, and Help
  doesn't list them. Extraction offers the entry's own name as the destination,
  and the session directory is named after the single side. A text file,
  `/dev/null`, a second path and `-q` are rejected before the screen opens.
  View's key is v.
- **Opening:** Open in the menu opens a gzipped tar archive inside a zip
  archive, read as a stream, and then a zip archive inside it, read where it is
  stored, each on the left alone opposite a directory, and Esc goes back from
  each. The menu on a file that is no archive leaves Open out. In git mode,
  archives in two revisions open on both sides through the popup, and a
  directory opens on one side, compared with the other side's whole tree. A zip
  archive stopped while a file is read, which the zip reader keeps as damaged,
  fails all the same, and its side's temporary file is truncated back to what it
  held. One stopped while its first file is read fails without going on to the
  second, and one read as a pipe, stopped once it is copied, fails before any
  entry is read from the copy. /dev/null has a temporary file for an archive
  opened in its place, as in a commit's trees, and a side without one fails to
  open one instead of opening nothing. A disk image in a zip archive, read
  whole, has its partitions read after reading is canceled, as of the other
  side, as its root is kept. The menu on an archive whose name doesn't tell what
  it is, plain or gzipped, has Open selected, and the menu on a text file has
  Diff selected. The child finds an archive by its first bytes, whether the file
  is read at any offset or as a stream. It takes a text file and an empty one
  for no archive, and gives the error of one that can't be read, one whose check
  is stopped and an xz stream over the dictionary limit.
- **Within archives:** a directory in a tar archive is compared with a
  directory in a gzipped tar archive inside a zip archive, given after colons,
  and the titles show them. As `imaginate`, without prefixes, that directory
  compares the same as its tree. A path naming nothing, or a file that is no
  archive, fails in the popup, and a missing archive before the screen opens.
- **Extracting:** Extract in the menu extracts both versions of a directory, one
  from a tar archive and one from disk, using the proposed names and preserving
  modes, times and a symlink. Extracting again prompts before replacing either
  destination. A path outside the session directory produces an error. In git
  mode, Extract copies a directory from a revision, and the comparison directory
  is named for the revisions. An empty `BINATE_EXTRACT_DIR`, or an empty
  `--extract-dir` that overrides the variable, turns extraction off. The menu
  then leaves Extract out, and neither writes to `TMPDIR`. An unused session
  leaves no output. The summary lists an unreadable file and its error.
- **Default extraction:** without `--extract-dir` or `BINATE_EXTRACT_DIR`, a
  session that extracts nothing leaves no session directory and prints no
  extraction path. An extracted file lands in a `binate-yymmdd.HHMMSS-XXXXXX`
  directory in `TMPDIR`. After restoring the terminal, binate prints the
  directory's path with any line feed escaped. If `TMPDIR` is a file, binate
  warns and starts with extraction off, and the menu leaves Extract out. With
  `TMPDIR` a subdirectory of the left input, two otherwise identical trees still
  compare identical under the default comparison settings. The session directory
  isn't shown, and extracting the subdirectory leaves the session directory out.
- **Extract directories:** side names use the last path component, encoding
  bytes with `=` and truncating between escapes. Tests cover cleaned archive
  selectors with literal colons, descriptor names such as `fd:N`, and
  `worktree`, `index` and `null`. Session directories use private permissions
  and millisecond timestamps. A collision advances the timestamp. Tests cover
  symlink refusal, removal of empty directories, and rejection of a regular file
  as the extract directory. Startup retries if another session removes the
  comparison directory after it has been opened. When a single side is shown,
  the comparison directory is named after that side followed by `@`. This
  keeps it apart from an input of the same name in the extract directory,
  and quitting leaves that input in place. A directory made in `TMPDIR` is
  named for the time with six random letters and digits, private, and
  different for two sessions started in the same second. It is removed on
  exit only when empty. When `TMPDIR` or the session directory itself was
  renamed during the session, the path of a kept session is the new one. A
  moved session directory that is empty, or one that was removed, is not
  reported. A regular file or a FIFO is rejected as `TMPDIR` at
  once, without waiting for a writer. With `TMPDIR` ending in `link/..`, the
  path given is where the kernel made the directory, past the symlink, not
  the lexically cleaned path. The path of a session in an extract directory
  is checked too.

## Package tests

- **display:** every C0 control, DEL, C1, invalid and truncated UTF-8, overlong
  forms, surrogates, zero-width and bidi characters, unusual spaces, combining
  marks, tabs at each column modulo 4, lone CR and a literal `\x1b`, plus
  quoting for the shell as bash's `${s@Q}` does, in printable ASCII alone, which
  bash reads back as the original string. Showing part of a line of contents,
  from a column or a wrapped part's start, gives the same glyphs as the whole
  line from there. Fuzzing checks that the output, shown or quoted, never
  contains a control, invalid UTF-8 or a character that is not printable, that
  the quoted form is ASCII, and that partial lines match whole ones.
- **term:** the key parser (arrows, Home/End, PgUp/PgDn, Alt+arrows in both
  encodings, Ctrl keys, UTF-8, sequences split across reads and the Esc
  timeout), and the flush (only changed cells, styles, wide characters, the
  cursor, and hyperlinks, ended before unlinked text and with their targets
  quoted for the shell so that a name can't end them). Fuzzing checks that the
  parser never panics and always uses up its input once the Esc timeout has
  passed.
- **scan:** temporary trees with every state, the order of entries, excludes,
  unreadable files and directories, both modes, files spanning several blocks,
  a FIFO on either side (the scan must not block),
  devices, parsing `--compare` lists, reclassifying a scanned tree with other
  attributes or quick mode without reading, quick mode leaving files of no
  recorded mtime unverified, ignoring entries on one side only or
  of different types with what is below them, and reporting contents never read,
  each attribute compared or not, on files, symlinks and directories, the marks
  for each kind of difference, directories marked by their own attributes alone,
  including after a re-check, cancelling, the path last read, re-checking an
  entry after it is edited, replaced by rename, deleted on one or both
  sides or left below a file that replaced its directory, as missing there,
  and statuses read
  for every entry of the side having them, left or right, with or without its
  entry, and again on a re-check, and entries recorded on neither side added,
  unmarked, except those excluded, and listed below a file that has some
  recorded below it. Entries recorded in a directory of the side with statuses
  that can be searched but not listed are looked up alone, on either side, and
  one missing is gone, as is one recorded but not tracked, though it is on
  disk. An error reading what a directory records leaves the directory with
  the error, once, and the entries read are shown with their statuses. An
  entry on disk that the side with statuses doesn't show, as an ignored file,
  stays missing there when re-checked, and one shown is read as it is. An error
  telling whether it is shown leaves the side unknown. Re-checked in a directory
  that can't be listed, an entry stays as the scan shows it, missing where it is
  recorded but not tracked and unknown otherwise, also below an untracked
  directory there. One gone from disk is missing when re-checked, as reading
  it by its name finds it gone, also where its directory is removed, or
  replaced by a file or a symlink.

  Timestamp tests cover exact comparison, archive precision of 100 nanoseconds,
  one microsecond, one second and two seconds, rounding in both directions and
  dates centuries apart. Two archive timestamps are compared exactly. Implicit
  archive directories have no attribute differences of their own.
- **source:** reading through `source.Disk`: paths joined to the root, listing,
  symlinks followed only when asked, missing entries, and opening files, and the
  action cache keeping results only of files on disk, whose versions it can
  check. Listing opens only a directory, not a FIFO, which isn't waited for,
  a device or a symlink put in its place, but for the root given through a
  symlink. A regular file is opened as it was checked, though a device took its
  path since. A disk side opposite git has the modes Git records, for each type,
  in what is compared and what the panels show. A directory of a disk side, as
  one opened, is on disk at its path and keeps the modes git records, also
  compared as git. A symlink in place of one is refused.
- **git:** Integration tests cover how `internal/gitroot` presents Git trees,
  the index and the work tree as comparison inputs, in repositories git makes
  for each test. The `pxy.se/go/git` library has its own tests for reading
  repositories and fuzzing its parsers. binate's tests check Git's modes, the
  absence of times and owners in recorded entries, sizes retrieved through stat
  calls, content IDs, and path and error labels such as `HEAD:dir/file` and
  `:file`. They compare two commits and a commit with its unchanged checkout,
  check that missing blobs produce file errors, and compare submodules by commit
  ID. They also check a path's last change, a commit's trees before and after
  the change, and the message and diff stat shown by
  **git show --stat --summary**.

  A symlink remains a symlink even if its blob is missing. Paths through
  symlinks are refused in Git trees, the index and the work tree, including when
  a recheck reads an entry below a directory on disk that took the place of a
  recorded symlink. Opening a directory as its own comparison preserves the
  displayed paths, repository paths, history, statuses and content IDs.
  Reloading and comparing that directory give the same results as in the full
  comparison. Opening a file as a directory fails.
- **git work tree:** Tests check status using the entry captured during the
  scan. A missing entry is treated as absent from disk, and the root has no
  status. **DD** is unmerged if both sides of a merge deleted the path.
  binate displays **deleted** if `git add -N` re-adds a path removed from
  the index and disk. An unchanged file shares its staged blob ID with the
  tree version, while a changed file has no content ID. Entries recorded in the
  index and **HEAD** retain Git's modes. Assume-unchanged and skip-worktree
  entries retain the indexed mode and open from their blobs. The quick
  comparison and panels use the blob size if it is available.

  A checked-out submodule is represented by its commit, and listing it fails as
  for a file. If its Git directory path points below a regular file, binate
  reports an error for the submodule at both the repository root and in a
  subdirectory. A regular file opens as an `*os.File` with its on-disk stat
  information. A directory, symlink or FIFO in its place is refused without
  blocking. A listing that fails partway keeps the entries already read and its
  error, even if the directory is removed right after. If a directory can be
  searched but can't be listed, the scan shows tracked entries with their Git
  statuses and keeps the listing error. Untracked entries are omitted, and a
  file whose deletion is staged is missing there, though it is on disk and
  ignored, also when read again after an edit. Such a file stays missing when
  read again in a directory that can be listed too, and in an untracked
  directory in one that can't be listed. An untracked file found on the other
  side is unknown there, also in an untracked directory, and when read again,
  with the work tree on either side. An untracked file whose directory is
  removed, or replaced by a file or a symlink, is missing when read again, as
  a new scan shows it, on either side. An untracked file that the scan leaves
  unknown in a directory that can't be listed is missing when read again once
  it is gone, also where that directory can be listed by then or is removed or
  replaced by a file. If the directory can't be
  searched either, its entries remain unknown. An unreadable index produces no
  recorded entries and reports errors for them, for listing and for status. A
  directory recorded only in **HEAD** reports an error if its tree object is
  missing. If the top tree of **HEAD** is missing, a tracked file deleted from
  disk is still shown, and the top reports the error. A reloaded work tree has
  the statuses git gives after files are changed, staged and ignored. Terminal
  tests open a diff for a file whose staged and on-disk contents differ.
- **formats/archive:** Shared tests cover storing file contents sequentially
  in the temporary file and preserving populated directories, or all
  directories when `KeepDirectories` is enabled. `Puts` determines
  whether an entry can be placed before its contents are stored. Directories
  are listed and their links counted. If a listing fails partway through,
  it returns the entries already read along with the error. A member beneath
  a symlink to a directory follows the link if the format permits it.
  Otherwise the member replaces the link with a directory.

  A hard link shares the target's contents and link count. Unreadable and
  directory targets produce an error, and a rejected hard link leaves the
  link count unchanged. When a target name is replaced, its remaining hard
  link counts only its own name. A symlink to a missing entry is left
  unresolved. Marked entries can appear at their own path or at a missing
  parent. They leave existing entries in place, give way to later entries
  and contribute no links.

  The mode returned by `Open` agrees with `Stat`, including in git mode.
  A regular archive file is read directly. A pipe is copied into the
  temporary file, its blocks of zeros left as holes that read as zeros, and
  the copy's space can be freed after reading. Progress
  counts distinct bytes, including for overlapping or out-of-order reads.
  A source read at any offset, as a file of another archive, is read
  directly too. A root read into a temporary file after another stores its
  files, copies its archive and decompresses parts after the other's, frees
  that space without touching them, and the file truncated back leaves them
  intact. Putting an entry in a deep directory doesn't walk the directories of
  its path where no symlink is followed. A
  directory of a root, as one opened, has the entries below it, with their
  paths in the archive.
  An entry that refers to a range of its archive can read from the backing
  file after the original descriptor closes, and it sees in-place changes.
  Roots that refer to the same file share a descriptor. It closes when the
  last root closes or releases it after a failed read. Tests also cover
  reading through a file section, from an enclosing archive, after
  cancellation of the original read, and from a pipe's copy.
  `Finish` keeps the pipe's copy and frees later scratch space. An entry
  read in place exposes the live backing file's status via `Sys`, including
  through nested archives. Stored entries have no backing file status. The
  tests also cover rejection of ranges outside the archive.
  Tests for entries made up of extents cover reads across their boundaries,
  from a file, a nested archive, a cancellation-aware source and a buffered
  pipe. They check that in-place reads reflect changes to the backing file
  and expose its file status. Zero extents produce zeros on their own or
  alongside data extents. Tests reject extents outside the archive or with a
  combined length different from the entry's size. An underlying read error
  is returned with the number of bytes read, even when the source filled the
  buffer. An entry referred to later finds its extents only when read, from
  each kind of source, stopped or closed too. The root reports whether more
  extents fit their budget, and none do once a file is referred to later.
  Those found later are kept for the files read last within the same budget,
  or for the last alone when it needs more, and found again once dropped. An
  error finding them, or extents beyond the archive, fails the read.
  Reloading a root backed by a changed file reads it again through its held
  descriptor, even if the root has no entries. An opened directory uses the
  reloaded archive tree, including in a comparison with git. Reloading skips
  unchanged roots, pipe inputs and roots without a reread function. Reread
  errors are returned. The total to read follows the file's size, up and down,
  stays once the file is closed, and is never less than what was read.
  Scratch space, as compressed parts are decompressed to, follows the copy
  and the scratch space before it, reads back what was written, and is freed
  with the copy, while files stored after it are kept. Writing to it ends once
  the source is stopped. Scratch space written
  while another is, or after a file is stored, fails rather than overwriting
  it, as does copying the archive after a file is stored.

  `BINATE_DICT_LIMIT` takes 0 or a size of at least 1M, in bytes or with
  K, M or G, and rejects smaller sizes, negative and fractional ones, other
  suffixes, spaces and sizes that overflow. Limits print in the largest unit
  that divides them.

  The frames of a zstd stream read one after another, with skippable and empty
  ones between them. A window over the limit fails with the limit's error, in
  the first frame or a later one, as does a single segment that is too large. A
  damaged block larger than its window, text after a frame and data cut short
  fail with the decompressor's error instead. A window over the limit reads
  without a limit. Short frames read before an error that follows them.
- **formats/cpio:** An initrd of an uncompressed early microcode archive and a
  main archive, uncompressed or compressed with gzip, zstd or lzo, reads as the
  tree of both, the later replacing a file of the earlier. Hard links count
  their names, a fifo's too, devices keep their numbers, and the root takes a
  `.` entry's mode. Linux's rules apply. A symlink in a parent, absolute too, is
  followed, and entries with missing parent directories are skipped. A trailer
  ends the matching of hard links. Without a `.` entry, the root has no recorded
  metadata. Owners, setuid bits and mtimes to the second are kept.

  An initrd from a file and from a pipe read the same, with progress reaching
  the input's size. Reading rejects zero-byte input, garbage, truncated archives
  and a RAM disk image. Reading stops at an archive of the odc format, as Linux
  does, keeping the archives before it, and warns of it, also of one in a
  compressed part, or followed by data that can't be read. An entry Linux skips
  is warned of, with its archive's number if there are several, an odc archive
  counted too, and past five such warnings only their count is. Reading stops
  storing files once the source is stopped, also within a file of several
  chunks. A file of zeros is an empty tree. Failing to decompress to the
  temporary file says so. Detection recognises newc, odc, archives after zeros
  and compressed ones, but not a tar archive of a file named as a cpio header's
  start, gzipped text, a magic alone or zeros. Fuzzing checks that inputs are
  detected and read or rejected without a panic, and walks each tree that reads.

  A zstd part whose window, the size of its single segment, is over the
  dictionary limit fails, saying how to raise it, and detecting it fails with
  the same error. Within the limit it reads. Detection also fails with that
  error for an xz part whose header, after zeros, runs into a later block
  declaring a dictionary over the limit, and within the limit tells it. A
  damaged zstd part with a block larger than its window is said to be damaged
  when read, and detection rejects it without the limit's error.

  Archive selection builds the tree from selected entries in archive order.
  Missing parent directories are created without recorded modes, owners or
  times. Selected hard links keep their data even when the entry supplying it
  is excluded. Archive numbers past the last archive, invalid syntax and an
  empty selection are rejected.
- **formats/deb:** A package reads as the files of its data member, with its
  control files in `DEBIAN`, uncompressed and compressed with gzip, xz and zstd.
  Every type of entry keeps its mode, setuid bit, owner, mtime, hard links,
  symlink target and device number, and names that aren't valid UTF-8 keep their
  bytes. Directories that the package leaves out record nothing. A `DEBIAN` in
  the data member gives way to the control files with a warning, which comes
  before any others, and one further down is shown.

  What dpkg is likely to fail on or may install differently is warned of, for a
  field of the control file, an entry of either member and a whole member. Past
  five warnings only their count is shown, which is a lower bound where go-deb
  leaves some out. A package from a file and from a pipe read the same, with
  progress reaching its size. Reading stops wherever the source is stopped, as
  while it is copied, decompressed or its files are stored. Failing to
  decompress to the temporary file says so.

  Reading rejects zero-byte input, garbage, another ar archive, a truncated
  package, a missing or damaged control file and one without a version, a hard
  link to a missing file, a path through a symlink of the package and a data
  member compressed with bzip2. A zstd block larger than its window is rejected
  as corrupt in either member. An xz dictionary or zstd window over the
  dictionary limit fails, saying how to raise it, and one within the limit
  reads. Without a limit, a zstd window larger than dpkg's reads in either
  member. Detection recognises a package by the header of
  its first member, but not one cut within it, another ar archive or a tar
  archive of a file named `debian-binary`. Fuzzing checks that inputs are
  detected and read or rejected without a panic, and walks each tree that reads.
- **formats/uki:** A UKI reads as the stub, its `.sbat`, and the numbered
  sections. Text sections are normalized, a command line one argument per
  line, and other sections are kept as they are, the `.initrd` and `.ucode`
  sections packed. The files record no mode, owner or times. The stub is the
  one `pxy.se/go/uki` gives. A command line a stub could change is kept as it
  is, and an addon reads without a kernel.

  A UKI from a file and from a pipe read the same, with progress reaching
  the size of a pipe, and of a file what is read of it. Reading rejects
  zero-byte input, text, a PE image of no kernel, a truncated section and a
  section name with a slash. Detection recognises a UKI, one whose symbol
  table, its strings or the debug section names of them lie past what is
  read, one whose symbol table lies past its end, and an addon, but not a
  stub, a cpio archive or nothing.
  Fuzzing checks that inputs are detected and read or rejected without a
  panic, and walks each tree that reads.
- **formats/erofs:** Images that `mkfs.erofs` makes of a tar archive, of
  every type of entry, uncompressed, in chunks, and compressed with lz4hc,
  lzma, deflate and zstd, with tail packing, fragments, deduplicated data and
  legacy indexes, read as the same tree. Modes, setuid bits, owners, hard
  links, symlink targets and device numbers are kept, and mtimes to the
  nanosecond. Names that aren't valid UTF-8 keep their bytes, for a
  directory, a file and a symlink, whose contents and target are read. A file
  on a missing extra device is listed but unreadable, and its contents are read
  when the input holds the device data at the address in the device table.

  An image from a file and from a pipe read the same, with progress reaching
  the size of a pipe. Reading stops once the source is stopped, and rejects
  zero-byte input, garbage, a short or truncated image and a super block
  whose checksum fails. Detection recognises an image by the magic number of
  its super block and its block size, but not zeros or a zip archive.
  Fuzzing checks that inputs are detected and read or rejected without a
  panic, and walks each tree that reads. The tests need `mkfs.erofs` and are
  skipped without it.
- **formats/disk:** Tests read MBR images from files, archives and pipes.
  Partitions appear as numbered files without mode metadata. Partitions read
  directly from a file reflect later changes to that file. Tests cover logical
  partitions numbered from 5, omission of the extended partition, and warnings
  for truncated or omitted partitions. They also cover named and numeric MBR
  types, boot flags, and GPT types, names, GUIDs, starts and attributes. GPT
  fixtures require `sfdisk`, and the 4096-byte sector fixture requires its
  `--sector-size` option. A corrupt primary GPT is detected and read from the
  backup with a warning. Reading rejects empty images and images without a
  table. The disk detector skips an MBR with no partitions and leaves hybrid
  ISO 9660 images to the ISO detector. A disk image with only the ISO 9660
  signature or a truncated descriptor sequence still counts as a disk image.
  With an explicit `disk:` prefix, the disk reader opens a hybrid image's
  partition table. A fuzz target reads arbitrary input.
- **formats/fat:** FAT12, FAT16 and FAT32 fixtures made with `mkfs.vfat` and
  mtools produce the same tree from files and pipes. Tests cover long names,
  lowercase short names, non-ASCII names, timestamps, short-name and
  attribute details, and default extraction modes. Fragmented files read
  across cluster runs, and in-place reads reflect changes to the image.
  Other tests cover broken chains, directories at multiple paths, truncated
  images, read errors after a directory's end marker, and entries with a
  long name but no short name. Files without a first cluster read as zeros,
  including a 4 GiB file whose zeros take up no temporary storage. Detection
  accepts a FAT32 boot sector and rejects a truncated boot sector, zeros and
  a disk image containing FAT. An image of 512 files sharing one chain of
  32,762 separate clusters keeps the extents of only some of them, under
  128 MiB where all would take 384 MiB, and allocates under 256 MiB reading
  it, as the extents of the rest aren't found until read. The rest read the
  same. A fuzz target reads arbitrary input and walks the file systems it
  can open. Fixture tests require `mkfs.vfat` and mtools.
- **formats/iso:** Rock Ridge fixtures made with `xorriso` produce the same
  tree from files and pipes, with modes, owners, symlinks and mtimes.
  Relocated directories appear at their original paths. Fixtures with Joliet
  or plain ISO 9660 names use default extraction modes and omit owner
  metadata. If two Joliet names display identically, the first entry is
  shown. Entries keep their file types when Rock Ridge is unannounced.
  Zisofs files are decompressed into the temporary file, and files read in
  place reflect changes to the image.

  Other tests cover a directory at two paths, a listing that stops at a
  damaged record, file data beyond the end of the image, an unreadable
  section record and empty, invalid or short input. A failed image open
  releases the descriptor acquired for in-place reads. Detection recognises
  regular and hybrid ISO 9660 images and rejects short headers, input of
  zeros and disk images containing an ISO 9660 partition. The hybrid probe
  tests cover primary and Joliet descriptors, supported block sizes,
  unknown descriptors and truncated sequences. A fuzz target reads
  arbitrary input. Fixture tests require `xorriso`.
- **formats/zip:** Info-ZIP fixtures cover Unix modes, owner ID field widths
  and extended timestamps. Timestamp tests cover local DOS time, NTFS
  precision, the PKWARE Unix field and choosing the most precise extra field
  regardless of order. A high-bit Unix timestamp is accepted with a DOS
  timestamp in 2038 and otherwise gives way to the DOS timestamp.

  Name tests cover UTF-8, Unix names, matching Unicode path fields and code
  page 437, including byte sequences that also form UTF-8. Tests cover
  translating backslashes for FAT entries with no slashes and treating a
  trailing backslash as a directory separator in that case. Names containing
  `..` have those components removed.

  Content tests cover stored data, deflate, bzip2, both zstd method numbers,
  xz and lzma. Lzma fixtures cover Python's end markers, symlink targets and
  Go's writer without end markers. Encrypted entries, deflate64, bad
  checksums (including a recorded checksum of zero) and malformed lzma
  headers remain visible as errors while other entries load.

  An entry compressed with xz, zstd or lzma whose dictionary or window is
  over the limit shows the error, saying how to raise it. An lzma entry's
  dictionary counts only up to the entry's size, so a small file reads under
  the same limit.

  Entry tests cover default modes and omitted metadata for Windows entries,
  replacing earlier entries while preserving directories, replacing symlinks
  with directories when a member is beneath them, and skipping empty link
  targets. Pipe input is copied before reading, and progress reaches the
  archive size even when `archive/zip` reads some bytes again.

  Detection covers populated and empty zip archives, empty zip64 archives
  and a single-part split marker. A bare `PK` or an archive preceded by a
  program fails detection. Reading rejects zero-byte, invalid and truncated
  input, and an empty zip64 archive reads as an empty tree. Fuzzing checks
  that inputs are read or rejected without a panic and exercises the entries
  in each archive that opens.
- **formats/tar:** Fixtures cover plain tar, gzip, bzip2, xz, lzma, zstd and
  both lz4 formats. They include unusual lzma headers and skippable zstd
  and lz4 frames, including a frame larger than the initial read. Tar
  headers whose file names resemble a compression signature are read as
  plain tar. Detection tests cover compressed and uncompressed headers,
  including a zstd block of noise after a skippable frame. Detection rejects
  empty archives, a disk image's zeros, a short run of zeros resembling
  lzma, gzipped text or empty input, lzop, a lone skippable frame, a damaged
  zstd block larger than its window, zip, plain text and zero-byte input.

  Stream tests cover concatenated gzip members, trailing gzip zero padding
  and trailing bytes that do not start another bzip2 stream. They reject
  other trailing gzip data and damaged or truncated bzip2 streams, even
  after a complete tar archive. Read errors are propagated at the start,
  after skippable frames, after a complete stream and after a padding byte.
  Tests also cover garbage, false compression signatures, unsupported lzop
  and old gzip formats, truncated skippable frames, truncated tar headers,
  zero-byte input and valid empty tar archives.

  Entry tests cover owner names, devices, mtime precision and global PAX
  owner and time fields, including local overrides and removal of global
  values. Implicit directories have no recorded metadata. Later entries
  replace earlier ones while preserving populated directories. Tests
  cover symlinks to directories, including chains and links to `.`, and
  the replacement of symlinks to absolute paths, files or missing entries
  when a member appears beneath them. Empty symlink targets are skipped.
  Entries of unknown types are read as files with their contents, volume
  labels and Solaris extended headers are skipped, and files continued from
  another volume are shown as errors.

  Hard links resolve against the entries already read, including through
  other links and through symlinks to directories. A link keeps the old
  entry when the target name is replaced. Tests cover links to symlinks,
  missing and forward targets, absolute paths, `..`, loops and link
  counts, including a link named as the root. Rejected entry names with
  `..` are shown at the path GNU tar reports or at a missing parent. They
  leave existing files in place and give way to later entries. Hard-link
  targets with `..` are resolved after stripping the earlier components.
  These names read the same with `GODEBUG=tarinsecurepath=0`.

  The temporary file is unnamed, and holes left for zero blocks read
  back as zeros. Progress counts input bytes before decompression, entries
  and the last path. Fuzzing uses the compressed fixtures and exercises
  each entry in archives that open.

  A tar archive compressed with xz, lzma or zstd whose dictionary or window
  is over the limit fails, saying how to raise it, and detecting it fails with
  the same error. It reads within a higher limit or with none. A tar archive
  split into 32 bzip2 streams reads in one decoder's buffer, allocating under
  32 MB in all.
- **tree:** hiding identical entries, expansion of all directories or just the
  selected subtree, collapsing the selected subtree or the one holding a file,
  the selection returning once shown again, paging, difference jumps (stops,
  directories whose own attributes differ, wrapping, expanding parents), ignored
  entries hidden from the rows, the filter, jumps, search and counts, the filter
  and diffs-only mode, searching forward and back with wrapping, into collapsed
  directories but not hidden identical entries, the selection after a rescan,
  counting, and entries with a git status shown though identical, with their
  directories and in diffs-only mode, and counted by status, those on neither
  side by status alone, and a one-sided file with entries below it as a file.
- **app:** expanding the initial tree after the scan finishes, leaving
  directories collapsed while loading and preserving later collapses. Right on
  a directory in the filter results and l on a file both leave the filter and
  show the entry in the tree. The menu that Enter opens lists only the rows
  that apply, in its order, and selects Diff on a pair of files, Open on a
  directory, on a directory opposite a file, which it reads, and on a
  file whose first bytes a detector finds to be a tar archive, Edit when only
  that applies, and no row on a file opposite a symlink without an editor. It
  leaves Open out on a file that is no archive, Actions on a directory, and Edit
  without an editor. Diff is offered on a pair of files and on a file opposite
  a missing side, but not on an entry missing on both sides, as one shown only
  for its git status. When no row applies, as on a pair of symlinks, no menu
  opens and the status bar says so. With no row selected, Enter does nothing
  until a key selects a row. j, PgDn and Home select the first row, as does gg
  when the menu has no Git row. k, PgUp, End and G select the last row. A row's
  key still runs it, and unbound keys do nothing. The Actions and
  Git submenus list their rows sorted by key, Esc goes back from them to the
  menu with its row kept, and going back from a commit shown opens the Git
  submenu again. Git is shown while the commit is looked up, where a commit
  action says so, and left out for an entry in no git commit and once the lookup
  finds none. Shown on its own, the menu names its Diff row View. While the
  files are read, the status bar says so if it takes a moment, and the keys
  pressed are queued. Enter then d opens the diff view once reading ends. Esc
  stops reading and drops the menu and the queued keys, and Ctrl+c does too as
  it opens the quit prompt, where a queued x would have quit. Checksums run from
  the Actions submenu. Edit tests
  cover the popup's selection and refreshing the tree's panels after Edit in the
  diff view's menu, which shows the file as edited too. A second edit there,
  made while the first edit's recheck waits to be noticed, has the entry
  compared again without going back to the tree. Enter opens the menu in the
  diff view and the file view. The diff view's menu omits Diff, and the file
  view's menu omits View. Both select Open on an archive and otherwise Edit. d
  does nothing at the top level of these menus, and Esc closes them.
  Open there goes back to the diff view from the comparison opened and from
  reading it canceled. Going back from a commit shown from the Git submenu opens
  that submenu again over the diff view. A checksum replaces the diff view's
  panels until Esc. Extract asks which sides and where over the diff view, and
  extracts them. Ctrl+c while its files are read drops the menu and the queued
  keys. Compare tests cover toggling attributes and contents at once,
  leaving quick mode for good, each row's letter selecting and toggling it but
  not with Alt, * turning all off while any is on, and on when none is, keys not
  reaching the tree, closing with Esc, and scanning again for contents never
  read. Error popups close on any key without passing it through, and Ctrl+c
  asks to quit. One that doesn't fit the screen scrolls instead with the keys
  that do so elsewhere, and the next one starts at its first line. Their texts
  start with a capital, but a file's name before a colon keeps its case.
  Expansion tests cover L and Shift+Right, and collapse through H and
  Shift+Left. Filter tests cover F opening the bar, Tab switching its mode,
  search bars ignoring Tab, and bash-style editing at the ends and in the middle
  of words. Search tests cover /, n and N, wrapping, matches in collapsed
  directories, skipping hidden identical entries, and Esc ending the search
  before the filter.
  In a tree shown on its own, c, *, n, N and Shift+Down do
  nothing, and neither does Tab in the filter bar. When something can't be
  opened, read or edited there, the message talks about the entry rather than
  the left side. An editable file is opened in the editor without the
  popup. Outside
  a search, n and N jump between differences, as Shift+Down and Shift+Up always
  do. Other key tests cover the quit prompt's buttons, Ctrl+c quitting at once
  on a terminal too small for it, gg and G, Help navigation and closing without
  passing the key through, and Esc clearing the filter. Both screens leave q,
  Space and Backspace unbound. A commit's screen shows the header of the side
  whose commit it is above both boxes, and going back restores the previous
  header. A commit's trees have a header for two sides, even when they are
  opened from a side shown on its own. The header shows a path compared in an
  archive after a colon, linking to the archive's file. The commit picker opens
  a shared commit directly and lists the available sides when a choice is
  needed. Its callback for going back runs once Esc closes it, and not after a
  side is chosen. The popups choosing a side share their keys. Enter, Space, h,
  l, Left and Right choose a side, but not one the popup leaves out. The
  selection moves with j and G, other keys are ignored, and Esc closes the
  popup. The Open and Extract popups' own keys o and x choose both sides, and e
  closes the Edit popup.
  In a menu, a row's key chooses the row at once, even g,
  which would otherwise wait for a second g. Without a row on g, gg selects
  the first row. Enter chooses the selected row, a key with Alt or without a
  row does nothing, and Esc is passed to the caller.
  The menu is titled with the entry's path, also of an entry in a directory, and
  marks Git and Actions as opening submenus. Shown on its own, View has the key
  v, which opens it while d does nothing.
  A row chosen once a recheck hid the entry, as Diff with another file selected
  instead or Actions with its directory, does nothing but close the menu and say
  so, as does a row that no longer applies. A file whose start the detector
  can't tell keeps Open, with Diff selected. Open on an archive opposite a file
  that is no archive selects the archive's side in the popup asking which sides
  to open, and both sides when both are archives. A directory opposite a file
  that is no archive, or whose start the detector can't tell, has the directory
  selected there, and a directory opposite an archive both sides. When a recheck
  turns that file into a directory, while the menu is open or while the file is
  still read, both sides are selected. When it turns an archive opposite a plain
  file into a directory, the directory alone is selected.
  The popups asking which sides to open or to extract close the same way once
  a recheck hid their entry and its directory is selected instead.
  Edit offers the entry the menu was opened on, even when a recheck hides it
  between choosing Edit and starting the editor.
  Attribute tests cover ignoring owners and times beside git and omitting
  modes or owners absent from an archive.

  The read screen shows loading progress, then opens the tree on success,
  with any warnings of reading in a popup over it, titled by their sides,
  which a key closes. On failure, it hides the loading box and shows a
  side-specific error.
  Any key that doesn't scroll the popup, including Ctrl+c, closes it and ends
  the loop with the error. If the terminal is already too small or shrinks below
  the minimum, the loop ends immediately.

  Opening tests cover Open in the menu on directories on both sides, the popup
  opening both with o or Enter, or either side with h or Right, closing with
  Esc, and Esc going back. Directories of different names open one after the
  other on each side. Open says why a file can't be read as an archive when the
  app has no reader for archives. An archive opened shows the read screen,
  then the tree, with a popup of what reading it left out, and opens at once
  when opened again, the popup shown again, unless its file changed. An archive
  opened opposite a side compared as git has git's modes in a copy, the one kept
  keeping its own. Canceled with Esc, or failing, once the popup is closed, it
  goes back to the tree without quitting, and is read again next time. The files
  of both sides opened are closed once read, that of the right too when reading
  the left fails. An archive kept is found again in the read of the archive
  holding it, through a directory of it too, and not once that archive is read
  again, its name, size and time unchanged. One on disk isn't found once copied
  over with its size and time kept. A tree comparing nothing, given so or with
  every attribute turned off, opens a comparison comparing nothing, also when
  the archives opened record owners its sides didn't. A file edited in a
  directory opened inside another is compared again in each tree it was opened
  from, where its side was opened, both sides or the left alone, and only there.
  A tree comparing nothing, as owners its sides don't record were asked for,
  keeps them for archives opened after their disabled row is selected in the
  Compare popup. A file edited on one side is compared again where the other
  side has it too, as base and base/a share it, with base/a named directly or
  through a symlink, in the comparison opened and the tree it was opened from.
- **diff:** side-by-side alignment, line ends (CR+LF throughout, mixed, lone CR,
  no final line feed), the size limit and binary input, and in-line changes,
  including the length cap and escapes inside changes. Fuzzing checks that every
  line is shown once, in order, and that the unchanged parts of two lines are
  the same.
- **view, Extract box:** tests cover labels, dividers, the name field and its
  cursor, wrapped paths, key styles and rendering without colour. Progress
  shows the current file and byte count. The summary shows per-side results,
  totals and elapsed time. The box counts read errors during extraction and in
  the summary, where it lists the first five and counts the rest. On an 80 by
  12 screen, the box shortens a long source path to make room for the name
  field or overwrite warning. Editing preserves invalid UTF-8 bytes and
  displays them as escapes.
- **view:** the tree as drawn into the cell buffer, escaped names and their
  highlight in and out of the selection, filter results and the filter and
  search bars' labels, colour and cursor, the status bar naming the applied
  filter and search, the centered loading box and its progress until scanning
  finishes, smoothly increasing counts without overshooting, the spinner turning
  while the count is unchanged, digit grouping, the path being read shortened in
  the middle, padding and the white-on-blue box, the compact layout, rescan
  resets and path shortening. The archive loading box shows the amount read
  in binary units and, for a known total, the size and a percentage bar
  filled in eighths of a cell.

  The panels' path row shows home as `~`, shortens long paths in the middle
  and links the full escaped path. A missing entry is dimmed and has no link.
  Difference marks and their colours apply to fields being compared. Owner
  marks use numeric IDs, and size marks
  apply to regular files. Mtimes display the fractional digits needed to
  show a difference. Tests cover the archive timestamp precision rules,
  exact comparisons between archives and the absence of mode, owner and
  mtime for implicit directories. The panels stay aligned across error rows.
  The panels escape format-specific details, list them after the entry's
  size and align them by label. The tests cover unequal values that display
  alike and a missing field, such as a boot flag, marked against a blank
  row. An entry with no format-specific details has no marks for those
  fields. A bare entry, such as a partition, omits mode, owner, links and
  times. An entry shows its birth time where its archive records one, as FAT
  does. The tree shows an entry's note, such as its partition type, dimmed
  and escaped after its name. Narrow rows shorten the note first.
  Help is drawn like the loading box, its keys in columns with the vim-like
  key first and rules between
  the columns, its sections with their titles between lines joining the rules,
  the selected row and moving it past titles and lines, and the keys it lists,
  with Ctrl+c in both and Esc in the diff view's only when opened from a tree,
  and the letters of a git status only with statuses, git statuses before the
  types on either side in git's colours, said in words in an empty cell on
  either side, once for an untracked directory, entries on neither side dimmed,
  a deleted file kept untracked only by a file in its place, a **DD** that is
  no conflict as deleted, and in the panel's git row, the Edit popup drawn like
  Help without rules, its selection over the path alone, with escaped and
  shortened paths, the Compare popup's rows, their boxes and highlighted
  letters, and attributes not recorded in git revisions or in the archive, the
  diff view's panels following the set, the red error popup
  with its text wrapped at spaces, at 80 columns where the screen is wide
  enough, escaped and with repeated spaces kept, also where a line is wrapped,
  with more than one text as a list, and with arrows where there are more lines
  than fit, and the quit prompt as dialog(1) draws it, in full and compact, with
  its focused button and the x of Exit. The diff view as drawn: collapsed and
  full context, overlapping and separate context ranges, clipping at file
  boundaries, very large context
  values, in-line and escape highlighting, wrapping, scrolling sideways, change
  jumps, also from a block scrolled to by hand, and keeping the position when
  the texts are reloaded. An action's result replaces the diff view's panels,
  and on a terminal too short for them the status bar says so, unless a notice
  is shown. A side shown on its own takes a single box across the
  width, without marks, and its names and lines are drawn plain. The tree's
  status bar counts entries by type and shows an empty tree as empty, and the
  file view's status bar counts the file's lines. The files' total size is
  left out when a size isn't known, as in a git revision. The filter's label
  names no mode. Help leaves out the keys for comparing and the list of
  marks, and every Help text that spectate replaces must still match a row.
  A preview with more changes than it shows ends in a note that Enter and d
  show all, shortened in narrower panes. A menu opens with no row selected,
  drawn without a selection, where moving down selects the first row and
  moving up the last, or with the row given selected. On a terminal of five or
  six rows, such a menu still shows its only row, unselected. The preview's
  note names v instead of d for a side shown on its own. A menu's rows draw
  their names in bold with the letter of their key highlighted, underlined
  without colour, a name lacking its key followed by it in parentheses, and
  their texts dimmed or plain. Rows that open a submenu have › after their
  names, and a rule above them only when other rows come before, which the
  selection moves across.
  A long title path is shortened in the middle to the width the rows need.
  The texts are plain only on the selected row, also without colour.
  A row to select that isn't there, as in a menu with no rows, selects none.
- **colors:** `BINATE_COLORS` with every key, 256-colour and truecolour values,
  unknown keys, values with other characters, empty values, and `NO_COLOR`.
- **landlock:** each test process applies a policy and tries one operation.
  The tests cover reading and listing a compared directory, including one
  reached through a symlink. A write rule on an open directory descriptor
  allows creating, writing, listing and removing entries, and renaming
  entries within the same parent directory. The tests check that reads
  require a read rule and writes require a write rule. They also cover
  restrictions on executing programs and signalling the parent. ABI
  reporting tests cover the errata downgrade, the build's minimum, ABI 10
  and 11, and the cap on newer kernels.
- **extract:** tests cover path cleaning and rejection of destinations outside
  the session directory or through a symlink. Directory extraction copies
  files, directories and symlinks, skips a FIFO, and preserves times and
  permissions subject to the umask, without setuid, setgid and sticky. Disk
  entries keep their actual permissions when the comparison reports Git
  modes. The tests cover replacing entries of different types and
  directories with restrictive modes, with no temporary entries left over.
  The session directory is skipped during recursion and rejected as a
  source, along with its contents, including when reached through a symlink.
  Unreadable files are skipped. A directory with a listing error is copied
  with the entries already listed and can replace a previous extraction.
  The listing error is reported. The size estimate includes listed files
  with readable metadata. A listing that fails before returning any names
  produces an empty directory with its mode preserved. A single unreadable
  file leaves its previous destination intact and creates no parent
  directories. A file read that fails partway leaves no file or byte count in
  the result. Cancellation or a write error preserves the previous
  destination and removes partial output and newly created parent directories.
  A duplicate name produces one error naming the failing entry. Timestamps
  in 1600 and 2300 are preserved on file systems that support them.
- **app extracting:** Extract in the menu opens the Extract box, which prompts
  for a destination, shows progress while a read waits, and shows a summary
  until a key closes it. Long paths and names wrap. Esc cancels extraction and
  removes its output. Cancelling during the right side also removes the left
  side's output and prunes newly created parent directories. The box rejects
  destinations that coincide or contain one another. A write failure on the
  right leaves the completed left side in place and shows its destination. On
  exit, the app waits for cancellation and cleanup. The app skips a source
  inside the session directory, and the menu leaves Extract out when there is
  no other side. Accepting the proposed name preserves invalid UTF-8
  bytes in a filename.
- **app editing:** copying an archive member for the editor, held partway
  through a gated archive, shows its progress box with the bytes copied and
  takes no other keys. Esc cancels the copy, and Ctrl+c cancels it and opens
  the quit prompt. Esc after the copy finishes, before the editor starts, also
  cancels it. In each case no editor runs, no error is shown and the staging
  file is cleared. A copy is refused with an error, and the staging file
  cleared, when a Git object's checksum fails after its contents are read and
  when the file grows or shrinks while it is copied. With no staging file, the
  error popup says so, and also says why the other side can't be edited when
  that side is no regular file.
- **seccomp:** the filter, in a re-executed test process that installs it,
  refusing TIOCSTI and TIOCLINUX, also with bits set above the request's 32 and
  on a thread started before it, while other requests still reach the kernel,
  and setting no_new_privs. The program is also run by a small BPF interpreter,
  for what a live process can't try, as syscalls of i386 or x32, x32's numbers
  without its bit among them, and the request's half on a big-endian machine.
- **supervise:** the request protocol, and the parent's checks: `..` and
  symlinks out of the root, absolute paths, directories and FIFOs, a missing
  file, an invalid side, a request without a path, and a side that is no
  directory, as `/dev/null`. The editor starts in
  the checked directory even after it is replaced by a symlink, and a relative
  editor program is located from binate's original working directory. The
  fallback for systems without `openat2` is tested directly too, and as what
  opens a path with `..` while files are renamed elsewhere.
- **args:** option and argument parsing, and help.
