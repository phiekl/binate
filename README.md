<!--
SPDX-FileCopyrightText: 2026 Philip Eklöf

SPDX-License-Identifier: MIT
-->

# binate

binate compares directory trees side by side in the terminal, highlighting
differences in file contents and metadata, and showing text changes line by
line.

Each side can be one of the following:

- a directory on disk
- a git revision, index or work tree
- a tar or zip archive
- a Debian package (.deb)
- a Linux initrd/initramfs cpio archive
- a unified kernel image (UKI)
- a GPT/MBR partitioned disk image
- an ISO 9660 image
- a FAT file system
- an EROFS image

A subdirectory or a nested archive can be opened as a comparison of its own.
For instance, open a disk image, then its EFI System Partition, then a UKI and
finally its initrd.

Files displayed in the tree can be extracted and opened in an external text
editor.

## Features

### Parallel tree comparison

Both trees are scanned in parallel, and entries are paired by name. A mark
between the two sides shows whether an entry differs in contents, mode, owner,
mtime or type, or exists on only one side. The various types of differences to
count are configurable.

Aside from the metadata, each entry is compared according to its type:

- Regular files are compared by their contents, or only by size and mtime in
  an optional quick scan mode.
- Symlinks are compared by their targets and are never followed.
- Block and character devices are compared by their major and minor numbers.
- FIFOs and sockets are compared by their type.

Panels under each side show the selected entry's details with differences
highlighted. A preview shows the first differences between two files.

<img src="doc/screenshots/tree.gif"
     alt="binate jumps between differences in two directory trees and shows
          the sshd_config preview, a file mode change, and an added file"
     width="800">

### File diffing

`Enter` opens a menu on the selected entry, where `d` opens two text files side
by side, with word-level highlights inside changed lines.

<img src="doc/screenshots/diff.png"
     alt="Side-by-side diff of sshd_config with changed words and added or
          removed lines highlighted"
     width="800">

### Navigation and search

Jump between differences, hide identical entries, or filter and search entry
names using regular expressions or literal text. Filtering covers the whole
tree.

<img src="doc/screenshots/filter.gif"
     alt="binate filters both directory trees by name and shows that
          Stockholm changed from a file to a symbolic link"
     width="800">

### Native git object reader

Use `-g`, or run binate as `agitate`, to compare git revisions or subtrees.
Repositories are read directly without running `git` or modifying the work
tree.

Either side can be a git revision or the index, and one of them a work tree:

- A revision, such as `HEAD~3`, `main` or `v1.0`. The left side defaults to
  `HEAD`.
- `.` for the work tree, which is the right side's default. It holds tracked
  files and the untracked files that git's ignore rules allow, each with its
  status in the `git status --short` format.
- `:` for the index, which holds what is staged. `agitate --cached` compares
  `HEAD` with the index, as `git diff --cached` does, and `agitate :` compares
  the index with the work tree, as `git diff` does.

The panels show the commit that last changed each entry. Press `Enter` to reach
the main menu, and within the **Git** submenu there are options to display the
related commit's message or changed files, or to compare the trees before and
after it. Repeating this follows a file back through its history one change at
a time, and `Esc` goes back a step.

<img src="doc/screenshots/git.gif"
     alt="binate compares Linux revisions, then shows a file's last commit
          message, change counts, before-and-after trees, and line diff"
     width="800">

### Archives, initrds and images

Compare different archives or images with each other, or with another directory
or git revision.

On the `binate` command line, a prefix is used to specify the format:

- `cpio:initrd` reads an initrd as Linux unpacks it at boot, with the same
  compression Linux supports. `cpio:initrd@1` shows only its second archive.
- `deb:package.deb` reads a Debian package in the layout of `dpkg-deb -R`, with
  its control files in `DEBIAN`.
- `disk:disk.img` shows the partitions of a GPT or MBR disk image.
- `erofs:system.img` reads an EROFS image as Linux mounts it, compressed or not.
- `fat:esp.img` reads a FAT12, FAT16 or FAT32 image, such as a copy of an EFI
  system partition.
- `iso:install.iso` reads a CD or DVD image with its Rock Ridge or Joliet names.
- `tar:archive` reads a tar archive, uncompressed or compressed with gzip,
  bzip2, xz, lzma, zstd or lz4.
- `uki:image.efi` reads a unified kernel image by its stub and sections, with
  its initrds left packed.
- `zip:archive` reads a zip archive.

Formats are auto-detected by running binate as `imaginate`. To open an archive
(or a directory) on its own without comparison, run binate as `spectate`.

Append `:path` to compare a directory or nested archive inside an archive, as in
`tar:app-1.0.tar.gz:app-1.0`. The same thing can be done interactively via the
**Open** main menu option within binate.

<img src="doc/screenshots/archives.gif"
     alt="binate opens the EFI System Partition in two GPT disk images,
          opens each unified kernel image and its initrd, and shows the
          change to initrd-release"
     width="800">

### Extraction and editing

The **Extract** option in the main menu extracts entries from within an archive
(but also from git revisions and plain directories). Each session writes into a
new private directory in `$TMPDIR`, and binate prints its path on exit if
anything was extracted.

Give `--extract-dir` or set `BINATE_EXTRACT_DIR` to extract into an existing
directory instead, where extracted files will be extracted into unique session
subdirectories.

The **Edit** option in the main menu opens a file with the program specified in
`$VISUAL` or `$EDITOR`. Files in archives and on git sides open as read-only
copies.

### Read-only, escaped output and Landlock sandbox

- binate never changes files itself, except to extract entries into its session
  directory.
- Files are read by a separate process that is isolated using Landlock, which
  restricts file system access, program execution and networking (depending on
  kernel version support).
- A seccomp filter keeps that process from typing into the terminal as if from
  the keyboard, which Landlock doesn't cover.
- Control characters, bidi overrides and invisible characters in names and
  contents are shown escaped and never sent to the terminal.

### Colours

Text and difference markers use the terminal's ANSI colours by default. Change
their colours through `BINATE_COLORS`, or turn them off with `NO_COLOR`.

## Examples

Compare two directory trees:

```
$ binate ~/src/old ~/src/new
```

Check a backup against the originals quickly, by size and modification time
instead of contents:

```
$ binate -q /mnt/backup ~/photos
```

Show everything in a directory as added, by comparing it with nothing:

```
$ binate /dev/null ~/project
```

Compare git revisions with `-g`, or by running binate as `agitate`. The left
side defaults to `HEAD` and the right side to the work tree. A `git:` side
compares a revision with any directory, without `-g`.

```
$ binate -g                              # HEAD with the work tree
$ binate -g main feature                 # two branches
$ agitate main                           # main with the work tree
$ agitate -C ~/src/project v1.0 HEAD     # v1.0 with HEAD in another repo
$ agitate ~/src/fork@main                # a fork's main with the work tree
$ agitate ~/src/a@ ~/src/b@              # the HEAD of two other repositories
$ binate git:~/src/project@v1.0 /mnt/project
```

Compare a release archive with its source tree or compare a remote host's
`/etc` with a local copy:

```
$ binate tar:app-1.0.tar.gz ~/src/app
$ binate zip:app-1.0.zip ~/src/app
$ binate tar:<(ssh host tar -C /etc -c .) /etc
```

Compare the initrds of two kernels, using either `binate` or `imaginate` (for
automatic format detection):

```
$ binate cpio:/boot/initrd.img-6.1 cpio:/boot/initrd.img-6.6
$ imaginate /boot/initrd.img-6.1 /boot/initrd.img-6.6
```

Compare the stubs, command lines and other sections of two unified kernel
images:

```
$ binate uki:/boot/efi/EFI/Linux/old.efi uki:/boot/efi/EFI/Linux/new.efi
$ imaginate /boot/efi/EFI/Linux/old.efi /boot/efi/EFI/Linux/new.efi
```

Compare two versions of a Debian package, or only their control files:

```
$ binate deb:app_1.0_amd64.deb deb:app_1.1_amd64.deb
$ binate deb:app_1.0_amd64.deb:DEBIAN deb:app_1.1_amd64.deb:DEBIAN
```

Compare two EROFS images:

```
$ binate erofs:system-1.0.erofs erofs:system-1.1.erofs
```

Compare the EROFS root file systems in partition `p2` of two disk images:

```
$ binate disk:disk-1.0.img:p2 disk:disk-1.1.img:p2
```

Compare a tarball and a zip archive with automatic format detection:

```
$ imaginate app-1.0.tar.gz app-1.1.zip
```

Compare two releases by selecting the versioned directory in each tarball:

```
$ imaginate app-1.0.tar.gz:app-1.0 app-1.1.tar.gz:app-1.1
```

Show an initrd on its own, without comparing it to anything:

```
$ spectate /boot/initrd.img
```

Press `?` to list the current screen's key bindings, or run `binate --help` to
list command-line options. [binate(1)](doc/binate.1.md) summarises both, and the
[manual](doc/manual.md) describes everything in detail.

## Requirements

binate requires a terminal and Linux running on x86-64 or arm64, with `/proc`
mounted. Sandbox protection depends on the currently running kernel. Without
Landlock support, binate runs unprotected. `-v` reports the Landlock ABI in
effect, and the [manual](doc/manual.md#landlock) lists the restrictions each
ABI provides.

## Building and testing

```
make            # build/binate and its agitate, imaginate and spectate links
make test       # unit and end-to-end tests
make vet        # go vet
make man        # the man pages in build/man/, requires go-md2man
make fuzz       # all fuzz targets, FUZZTIME=10s by default
staticcheck ./...
```

The build targets x86-64-v3 CPUs (roughly 2013 and later) by default.
`make GOAMD64=v1` can be used for older CPUs. Install `agitate`, `imaginate` and
`spectate` as symlinks to `binate`, as in the build directory.

`make man` builds binate(1) from [doc/binate.1.md](doc/binate.1.md) and
binate-manual(7) from [doc/manual.md](doc/manual.md). It links the
corresponding `agitate`, `imaginate` and `spectate` man pages to them. Install
[go-md2man](https://github.com/cpuguy83/go-md2man) with a package manager or
run `go install github.com/cpuguy83/go-md2man/v2@v2.0.7`. Read the results with
`man -l build/man/binate.1` and `man -l build/man/binate-manual.7`. A page's
footer date defaults to the last commit date of its Markdown source. Set
`MAN_DATE=YYYY-MM-DD` when building without git metadata.

binate has no TUI library, and builds on these packages:

- `golang.org/x/term` and `golang.org/x/sys` carry the terminal layer.
- `go-landlock` provides the sandbox.
- `pxy.se/go/compress` decompresses bzip2, xz, lzma, zstd and lz4. Go's standard
  library handles deflate and gzip.
- `pxy.se/go/initrd` reads initrds, including archives compressed with lzo.
- `pxy.se/go/uki` reads UKIs.
- `pxy.se/go/deb` reads Debian packages without running dpkg.
- `pxy.se/go/erofs` reads EROFS images.
- `pxy.se/go/fatfs` reads FAT file systems.
- `pxy.se/go/iso9660` reads ISO 9660 images.
- `pxy.se/go/diskpart` reads partition tables.
- `pxy.se/go/git` reads git repositories without running git.
- The line diff is Go's `internal/diff`, changed to return line operations
  (BSD-3-Clause, see [LICENSES](LICENSES)).

See [doc/CONTRIBUTING.md](doc/CONTRIBUTING.md) for conventions and
[doc/testing.md](doc/testing.md) for what the tests cover.

## Acknowledgements

Inspired by [duodiff](https://github.com/akunzai/duodiff), a similar tool that
allows merging and synchronization of files and directories, while binate
focuses on sandboxed read-only comparison.
