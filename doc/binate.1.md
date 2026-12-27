<!--
SPDX-FileCopyrightText: 2026 Philip Eklöf

SPDX-License-Identifier: MIT
-->

# binate(1)

Inspect directory differences in a read-only terminal view.

```
binate [options] left right
binate -g [-C directory] [options] [left [right]]
agitate [-C directory] [options] [left [right]]
imaginate [options] left right
spectate [options] path
```

**binate** shows two directory trees side by side and marks their differences.
Use **-g** or the **agitate** symlink to compare git revisions or a revision
with the work tree. The **imaginate** symlink detects archive formats
automatically, and the **spectate** symlink shows a single input on its own
instead of comparing two. Extraction writes to a new directory for each
session. Press **Enter** to see the actions available for the selected entry,
including **Edit** for editable files and **Edit (read-only)** for copies of
files in archives and on Git sides. Scanning, comparing and drawing run in a
child process. Where available, Landlock restricts where the child can open
files for writing and prevents it from running programs, within the kernel's
limits.

Without **-g**, either input can be a directory, **/dev/null** for an empty
tree, or one of the following.

- **git:**_repository_**@**_revision_ selects a tree in a git repository, as in
  **git:~/src/app@main**.
- **tar:**_file_ selects a tar archive, uncompressed or compressed with gzip,
  bzip2, xz, lzma, zstd or lz4.
- **zip:**_file_ selects a zip archive.
- **cpio:**_file_ selects an initrd, as Linux unpacks it at boot.
  Append **@**_selection_ to show only the selected archives, numbered from 0.
  For example, **@1** selects the second archive, **@0,2** selects the first
  and third, and **@2-** selects the third and all later archives.
- **deb:**_file_ selects a Debian package, in the layout that **dpkg-deb -R**
  extracts, with its control files in **DEBIAN**.
- **uki:**_file_ selects a unified kernel image, by its stub and sections, with
  its initrds left packed, which **Open** in the menu opens.
- **erofs:**_file_ selects an EROFS image, as Linux mounts it.
- **disk:**_file_ lists the partitions of a disk image with a GPT or MBR.
  Choose **Open** in a partition's menu to open the archive, EROFS image, FAT
  file system or ISO 9660 image it contains.
- **fat:**_file_ selects a FAT12, FAT16 or FAT32 image, such as a copy of an
  ESP (EFI system partition).
- **iso:**_file_ selects an ISO 9660 image with Rock Ridge or Joliet names
  where available.

Each archive format accepts a file or a pipe, as in **tar:<(ssh host tar -C /etc
-c .)**. A colon and a path after an archive compare a directory or an archive
in it instead, as in **tar:app-1.0.tar:app-1.0**. Use **imaginate old.tar.gz
new.zip** to compare archives and images without prefixes. It detects cpio,
deb, disk, erofs, fat, iso, tar, uki and zip inputs.
**imaginate** rejects **-g**, **--cached** and **-C**. Use **diff**(1) to
compare individual files.

**spectate** shows a single input on its own, in one box without marks, as in
**spectate rootfs.erofs**. It accepts the same inputs as **imaginate**. It
rejects **/dev/null**, a file that is not an archive, and the options for
comparing and for git mode, which are **-g**, **--cached**, **-C**, **-c**,
**-q** and **-U**.

See [**binate-manual**(7)](manual.md) for the full reference.

## Options

- **-c**, **--compare** *list*: What to compare, comma-separated, from **left**,
  **right** (entries on one side only), **type**, **content**, **target** (of
  symlinks), **device**, **mode**, **owner** and **mtime**. All but **mtime** by
  default. Items prefixed with **+** or **-** add to or take from the default,
  as **--compare -owner,+mtime**; **none** compares nothing. Leaving out
  **left**, **right** or **type** hides such entries.
- **-U**, **--unified** *n*: Lines of context around changes in the diff view
  (default 3), as **diff -U** does.
- **-x**, **--exclude** *pattern*: Skip entries whose name matches the
  shell-style *pattern*. Repeatable.
- **-q**, **--quick**: Compare files by size and modification time instead of
  contents. Not with **-g** or a **git:** side.
- **-g**, **--git**: Compare *left* and *right* as revisions of the git
  repository of the current directory, or of **-C**, such as **main**,
  **HEAD~2** or **v1.0:src**. Use **.** opposite a full-tree revision to compare
  it with the work tree at the repository's top, including untracked files
  allowed by Git's ignore rules. Use **:** for the index, what is staged. With
  **-g** or **agitate**, a missing *right* defaults to **.**, and a missing
  *left* defaults to **HEAD**. A side in another repository is its directory,
  **@** and a revision, **.** or **:**, as **~/src/app@main**, and **HEAD**
  without one.
- **--cached**: With **-g**, compare *left*, or **HEAD**, with the index of its
  repository, as **git diff --cached** does.
- **-C**, **--directory** *directory*: With **-g**, find the repository from
  *directory*, as **git -C** does.
- **-X**, **--extract-dir** *directory*: Extract with **Extract** in the menu
  into a subdirectory of *directory*, named using the sides and the start time,
  instead of a new directory **binate-**_yymmdd_**.**_HHMMSS_**-**_XXXXXX_ in
  **TMPDIR**. The path of a session directory holding extractions is printed on
  exit. Pass an empty value to disable extraction.
- **-h**, **--help**: Show the options and exit.
- **-v**, **--verbose**: Write debug messages to stderr, including the Landlock
  ABI in effect. Repeat for more.
- **-V**, **--version**: Show the version and exit.

## Marks

The column between the sides marks each pair:

- **=**: No difference.
- **|**: Size, contents, symlink target or device number differ.
- **~**: Mode or owner differ.
- **#**: Modification time differs.
- **\***: Several of these differ.
- **?**: Not verified: a side could not be read, or **-q** could not tell.
- **-**, **+**: On the left, or the right, side only.
- **!**: Different types.

In a git work tree, each entry's type follows its status, as **git status
--short** gives it. The first letter is what is staged and the second what is
not, each **A** for added, **M** modified, **D** deleted or **T** type changed.
**??** is untracked, and **UU** and others are unmerged.

## Keys

**?** lists the keys of the current screen.

### Tree view

- **j**: Move down.
- **k**: Move up.
- **l**: Expand the selected directory. On a filter result, leave the filter
  and show the entry in the tree.
- **h**: Collapse a directory, or go to the parent.
- **L**: Expand a directory and everything below it.
- **H**: Collapse a directory and everything below it.
- **+**: Expand every directory.
- **-**: Collapse every directory.
- **n**: Go to the next difference.
- **N**: Go to the previous difference.
- **\***: Show or hide identical entries; while a filter is applied, switch it
  between all and diffs-only mode.
- **Enter**: Open the menu of actions available for the selected entry. Use
  **d** for Diff, **e** for Edit, **o** to open a directory or archive as a
  comparison of its own, and **x** to extract the entry. **g** opens the Git
  submenu for commit actions when available, including with **git:** inputs.
  **a** opens the Actions submenu for checksums. In **spectate**, **v** opens
  View. A directory or an archive selects Open by default. The menu can open
  with no row selected. **Esc** goes back from a submenu or closes the menu.
- **F**: Filter by name.
- **/**: Search names.
- **c**: Choose what to compare.
- **r**: Scan again.
- **Esc**: Close an action's result, end a search, clear a filter, or leave a
  commit's trees or a comparison opened.

### Diff view

- **j**: Scroll down.
- **k**: Scroll up.
- **n**: Go to the next change.
- **N**: Go to the previous change.
- **f**: Show the full files, or only the changes.
- **w**: Wrap long lines, or not.
- **Enter**: Open the menu of the files shown, as in the tree but without Diff.
- **Esc**: Close an action's result, or go back to the tree.

### Everywhere

- **Ctrl+c**: Quit, once confirmed.
- **Ctrl+z**: Suspend.

## Environment

- **BINATE_COLORS**: Colours as *key*=*SGR* pairs separated by colons, in the
  style of **LS_COLORS**, such as **changed=33:select=48;5;238**.
- **NO_COLOR**: If set and not empty, turns colour off.
- **COLORTERM**, **TERM**: Whether to use truecolour backgrounds.
- **VISUAL**, **EDITOR**: The editor that **Edit** in the menu runs.
- **BINATE_EXTRACT_DIR**: Directory to extract into instead of a new
  directory in **TMPDIR**. An empty value disables extraction.
  **--extract-dir** overrides this variable, including when passed an empty
  value.
- **BINATE_DICT_LIMIT**: The largest dictionary, or window, a stream compressed
  with xz, lzma or zstd may declare, as **256M**, or **0** for no limit. The
  default is **128M**.
- **TMPDIR** sets the directory for temporary archive data, read-only editor
  copies, and the default session directory for extractions. It defaults to
  **/tmp**.

## Exit status

**0** after a normal quit, **2** on errors. The status does not say whether the
inputs differ.

See also [**binate-manual**(7)](manual.md), **diff**(1), **sdiff**(1) and
**git-rev-parse**(1).
