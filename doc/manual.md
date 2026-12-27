<!--
SPDX-FileCopyrightText: 2026 Philip Eklöf

SPDX-License-Identifier: MIT
-->

# binate manual

Full reference for the binate file and directory difference viewer.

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
such as comparing files, editing a file or opening an archive.

It is Linux-only, needs /proc mounted to open files, and needs a terminal: if
stdin or stdout is not a terminal, it exits with an error before drawing
anything. The man page,
[**binate**(1)](binate.1.md), is a short summary of the options, marks and keys.

- [Inputs](#inputs)
- [Options](#options)
- [Git](#git)
- [Tar archives](#tar-archives)
- [Zip archives](#zip-archives)
- [Cpio archives and initrds](#cpio-archives-and-initrds)
- [Debian packages](#debian-packages)
- [Unified kernel images](#unified-kernel-images)
- [EROFS images](#erofs-images)
- [Disk images](#disk-images)
- [FAT file systems](#fat-file-systems)
- [ISO 9660 images](#iso-9660-images)
- [Imaginate](#imaginate)
- [Spectate](#spectate)
- [Comparing](#comparing)
- [Tree view](#tree-view)
- [Diff view](#diff-view)
- [Editing](#editing)
- [Keys](#keys)
- [Showing text safely](#showing-text-safely)
- [Environment](#environment)
- [Exit status](#exit-status)
- [Process structure](#process-structure)
- [Landlock](#landlock)
- [Seccomp](#seccomp)
- [Caveats](#caveats)

## Inputs

A directory path compares all files in that directory, even inside a Git
work tree. Symlinks given on the command line are followed. Git's ignore
rules apply only to a side read as a work tree, with **-g**, as **agitate** or
as **git:**_repository_**@.** (see [Work tree](#work-tree)). Use **diff**(1)
or **git diff** to compare individual files.

**/dev/null** represents an empty directory, so everything on the other side
appears as added or removed. Any path to the null device works, including a
symlink. Only one side can be the null device.

Use **cpio:**, **deb:**, **disk:**, **erofs:**, **fat:**, **iso:**, **tar:**,
**uki:** or **zip:** to identify a file, FIFO or process substitution such as
**<(**_command_**)** as an archive.
[Imaginate](#imaginate) also accepts these inputs without a prefix. Other
devices and sockets are refused without opening them.

An archive may be followed by a colon and a path in it, compared in place of the
whole archive, as **tar:app-1.0.tar:app-1.0**. The path names a directory or a
file read as an archive, which may be followed by another colon and a path in
that, as in **zip:fw.zip:boot.tar.gz:etc**. This compares what **Open** in the
menu opens (see [Opening](#opening)), written as the tree's titles show it. Put
the **@** and archive selection immediately after the initrd name and before any
path inside it (see [Selecting archives](#selecting-archives)). An existing path
takes precedence over a suffix. Otherwise, **binate** splits at the last colon
or **@** with an existing file or pipe before it (see [Caveats](#caveats)).
Inside an archive, an exact entry name takes precedence, even if the entry can't
be read. Otherwise, **binate** splits at the last colon or **@** with an
existing entry before it and opens that entry as an archive. A **..** after a
colon stays inside that archive. For example, **a.tar:app/..** names the top of
**a.tar**.
**imaginate** takes the same form without a prefix, as in **imaginate
app-1.0.tar:app-1.0 app-1.1.tar:app-1.1**. If the path names nothing, or a file
that is no archive, reading fails as for an archive that can't be read. Warnings
about the archives on the way, as of an initrd's odc archive, are shown too,
each after the name of its archive, and also with such an error, as the path may
be in what they left out.

An input may be named by a file descriptor **binate** inherits, as **/dev/fd/3**
given with **3<**_directory_, and is then the directory that descriptor is open
on. Descriptors keep their numbers in the child, and those **binate** passes it
besides take free ones.

Without **-g**, an argument starting with a backend's name and a colon, as
**git:~/src/app@main** or **tar:old.tar**, is a side read by that backend
instead of a path. The name is a letter followed by letters, digits, **+**,
**-** and **.**, as a URL's scheme is. The backends are **git**, **cpio**,
**deb**, **disk**, **erofs**, **fat**, **iso**, **tar**, **uki** and **zip**,
and any other name is an error.
**imaginate** treats **app-1.0.tar:app-1.0** as a path inside **app-1.0.tar**
when that archive exists and the full argument doesn't name an existing path.
For a literal path with a colon, use a leading **./**, as in **./notes:old**. A
revision of the current repository, as **HEAD:src**, takes **-g**. With
**git:**, the rest names a repository's directory and, after an **@**, a
revision, its work tree or its index (see [Other
repositories](#other-repositories)). With **cpio:**, **deb:**, **disk:**,
**erofs:**, **fat:**, **iso:**, **tar:**, **uki:** or **zip:**, it names a file
or pipe holding an archive of that format (see [Tar archives](#tar-archives),
[Zip archives](#zip-archives), [Cpio archives and
initrds](#cpio-archives-and-initrds), [Debian packages](#debian-packages),
[Unified kernel images](#unified-kernel-images), [EROFS images](#erofs-images),
[Disk images](#disk-images), [FAT file systems](#fat-file-systems) and [ISO 9660
images](#iso-9660-images)). Either side can use any of these prefixes, a
directory path or **/dev/null**.

## Options

Options may come before, between or after *left* and *right*. After **--**, the
next arguments are *left* and *right* even if they start with a dash.

- **-c**, **--compare** *list*: Compare what *list* names, comma-separated. The
  default is **left,right,type,content,target,device,mode,owner**. Prefixing
  every item in *list* with **+** or **-** adds it to the default or takes it
  away instead of replacing the default: **--compare +mtime** compares
  everything, and **--compare -owner,+mtime** all but the owner. A list without
  signs replaces the default whole, so **--compare mode** also leaves out the
  entries on one side only, and **--compare none** compares nothing, showing
  only entries of the same type on both sides, all identical. **c** changes it
  while **binate** runs (see [Compare](#compare)). This option also selects
  which differences the panels highlight. The diff view always compares file
  contents. See [Comparing](#comparing). The items are:

  - **left**, **right**: entries on the left, or the right, side only (**-**,
    **+**). Left out, they are hidden, with everything below them.
  - **type**: entries of different types on the two sides (**!**). Left out,
    they are hidden, with everything below them.
  - **content**: a regular file's size and contents, and the commit of a git
    submodule (see [Git](#git)).
  - **target**: a symlink's target.
  - **device**: a device's major and minor number.
  - **mode**: the permission bits, with setuid, setgid and sticky.
  - **owner**: the user and group, by number.
  - **mtime** is the modification time. Comparisons use nanosecond precision
    for two filesystem entries. When one side is an archive, the precision
    depends on how the timestamp was stored. See [Tar archives](#tar-archives)
    and [Zip archives](#zip-archives). Two archive timestamps are compared
    exactly.

- **-U**, **--unified** *n*: Show *n* lines of context around changes in the
  collapsed diff view (default 3), as **diff -U** and **git diff -U** do. Must
  not be negative.

- **-x**, **--exclude** *pattern*: Skip entries whose name matches *pattern*, in
  the syntax of Go's **path.Match**: **\***, **?**, **[**...**]**, and a
  backslash to quote. The pattern is matched against each entry's name, not its
  path. Repeatable.

- **-q**, **--quick**: In the tree view, compare files by size and modification
  time instead of by contents. Not with **-g** or a **git:** side, since
  revisions do not record modification times.

- **-g**, **--git**: Take *left* and *right* as revisions of the git repository
  of the current directory, or of **-C**, such as **main**, **HEAD~2** or
  **v1.0:src**, and compare their trees. Regular files are read only within the
  repository. Give **.** for the work tree on one side, or **:** for the index.
  A missing *right* defaults to **.**, and a missing *left* defaults to
  **HEAD**. A side in another repository is its directory, **@** and the
  revision, as **~/src/app@main** (see
  [Other repositories](#other-repositories)). See [Git](#git).

- **--cached**: With **-g**, compare *left*, or **HEAD** if missing, with the
  index of its repository, as **git diff --cached** does. The same as giving
  **:** as *right*, or **~/src/app@:** for **~/src/app@main**. *left* must be a
  revision, not the work tree or the index.

- **-C**, **--directory** *directory*: With **-g**, find the repository from
  *directory* instead of the current directory, as **git -C** does: revisions'
  paths starting with **./** or **../** and other repositories' relative
  directories are relative to it.

- **-X**, **--extract-dir** *directory*: Extract into a session subdirectory
  of an existing *directory*. This option overrides **BINATE_EXTRACT_DIR**.
  When neither is set, **binate** creates the session directory in
  **TMPDIR**. Pass an empty value to disable extraction. See
  [Extracting](#extracting).

- **-h**, **--help**: Show the options and exit.

- **-v**, **--verbose**: Write debug messages to stderr, including whether
  Landlock is active and at which ABI, and whether the terminal is taken to show
  truecolour (see [BINATE_COLORS](#environment)). Repeat for more (**-vv**,
  **-vvv**).

- **-V**, **--version**: Show the version and exit.

## Git

With **-g**, or when run as **agitate**, by a symlink of that name, *left* and
*right* name revisions or the work tree of the repository found from the
current directory or **-C**.
Before applying the sandbox, **binate** resolves symlinks along the starting
path. This may read links outside the repository. From the resolved path it
searches upward for the nearest directory containing a **.git** file or a
**.git** directory with the expected entries. The search stops at a directory
in **GIT_CEILING_DIRECTORIES** or at a file system boundary. Setting
**GIT_DISCOVERY_ACROSS_FILESYSTEM** to true lets it cross file system
boundaries.
**binate** recognizes a bare repository only at the starting directory.
During the search, it identifies Git directories by the names of their
entries, without reading file contents. A Git directory with the expected
entries but invalid metadata can stop the search. Git can skip it and look
further up. A Git directory used as the comparison root, as when running from
**repo/.git/refs**, has no work tree. A comparison involving the work tree or
index there fails with "the repository has no work tree".

**binate** rejects repositories whose Git directories or object stores resolve
outside the repository root before reading those external directories. Examples
include a linked work tree with metadata in the main repository, a checked-out
submodule with metadata in its superproject, an external Git directory created
with **git init --separate-git-dir**, and an external alternate created with
**git clone --reference**. Missing alternates are skipped, as in Git.
Within the Git directory, **binate** follows symlinks only
for the **objects** directory, alternates and **info/exclude**, and only when
they resolve within the repository root. The **pxy.se/go/git** README describes
repository discovery and which Git features the library supports.

**GIT_DIR** and **GIT_WORK_TREE** are ignored. A repository elsewhere is given
by its directory instead, as in **~/.dotfiles@main** (see
[Other repositories](#other-repositories)). A row at the top of the screen says
what each side is, above its box, unless the terminal is too short to spare it.
A side in a repository shows **(git)** and the repository's work tree, or its
git directory if it is bare, linked to in full as the panels' paths are, even
where both sides are in the same repository. A directory or **/dev/null**
opposite it shows **(dir)** or **(nothing)** and its path, and an archive its
format and its file, with the path compared in it after a colon. A commit's
message, stat or trees show the repository of the side it is of above both
boxes. A revision naming a commit or a tag compares its tree, and one naming a
path, as **HEAD:src**, the tree there. A revision naming a file, as
**HEAD:README**, is refused.

**binate** uses **pxy.se/go/git** to read loose objects, packs and alternates in
SHA-1 and SHA-256 repositories without running Git. When an object is missing
from loose storage and known packs, **binate** checks for packs added since it
opened the repository, such as those created by **git gc**. It supports
repository format versions 0 and 1 and rejects unknown extensions and reftable
refs. It confines reads requested by the repository's configuration to the
repository root and skips external commands named there, including filter
drivers. **binate** reads repositories owned by other users. Git uses
**safe.directory** to allow access to such repositories.

A revision is written as for **git rev-parse**:

- a ref name, as **main**, **v1.0**, **origin/main** or **refs/heads/main**,
  looked up as git does, loose or packed, following symrefs; **HEAD**, or **@**
  for it;
- an object name, or 4 or more of its first hex digits, naming one object alone;
- then any of **^** or **^**_n_, a commit's first or _n_-th parent, **~** or
  **~**_n_, its first parent _n_ times, **^{}**, what a tag points to, and
  **^{commit}**, **^{tree}**, **^{blob}**, **^{tag}** or **^{object}**;
- then maybe **:**_path_, the entry at _path_ in the tree, relative to the
  current directory, or that of **-C**, if it starts with **./** or **../**. As
  in git, a path ending in **/**, or a relative one ending in **.** or **..**,
  must name a tree.

Reflogs and upstreams (**@{**...**}**), ranges (**..**, **^!**, **^@**),
searches (**:/**_text_, **^{/**_text_**}**) and the index (**:**_path_) are not
supported.

A tree's entries have the modes git records: a file is **0644** or, if
executable, **0755**; a directory **0755**; a symlink **0777**. They have no
times or owners, which are never compared, whatever **--compare** asks:
[Compare](#compare) shows them as not recorded. The panels show only what is
recorded, and paths as git names them, as **main:src/a.c**, and the commit that
last changed an entry, as **git log -1 --** _path_ finds it: from the revision's
commit, a parent with the entry the same is followed, the first such of a merge,
until a commit has none. That commit is looked for in at most 100000 commits.
A commit graph speeds up longer walks by supplying the object names of
parents and trees. Without a graph, a long walk may take a second in a
large repository. Shallow repositories always walk without a graph.
Changed-path filters skip tree reads when a file is unchanged from the
first parent. To write a graph with filters, run
**git commit-graph write --reachable --changed-paths**.
A revision naming a tree or a blob, not through a commit, has no history to
show. Files are compared by their blob's object name, without being read:
two files are the same exactly when their blobs are. Symlinks are compared by
their targets, and not followed. A submodule, a commit of another repository,
is not read: it shows as **sub**, and two are compared by their commits, as
contents, marked **|** where they differ.
Its panel shows the commit as its type, and no size or mode. An object missing
from the repository, as one a partial clone left out, is an error where it is
read: a tree on its entry, and a file only in the panels and when its
differences are shown, so that two revisions of a clone without blobs can be
compared. Files in a revision open in the editor as read-only copies (see
[Editing](#editing)).

**binate** rejects a tree as corrupt if it contains a name that Git would
refuse to check out on Linux with **core.protectNTFS** on and
**core.protectHFS** off, regardless of the repository's settings. This
includes **.git** in any case and names that can refer to it on NTFS, such as
**.git.** and **git~1**. The same rule applies to **.gitmodules** and its
alternate names when the entry is a symlink. **binate** reports a listing error
for the directory and marks entries on the other side as unverified.

An error resolving a revision is written before the screen is taken.

### Work tree

Give **.** on either side, as in **binate -g HEAD .** or **agitate . HEAD**.
With a single revision, as in **binate -g main**, the work tree is on the right.
With no arguments, **binate -g** and **agitate** compare **HEAD** with the work
tree. Before the first commit, **HEAD** or **@** opposite the work tree is an
empty tree named **(no commits)**, as **git status** then lists every file as
new. The comparison starts at the repository's top, even when run from one of
its subdirectories. The revision must name a full tree. The repository needs a
discovered work tree.

The work-tree side shows tracked paths that exist on disk and untracked paths
allowed by Git's ignore rules. Rules are read from each directory's
**.gitignore**, the common Git directory's **info/exclude**, and the user's
global ignore file, in decreasing precedence. A deeper **.gitignore** takes
precedence over an ancestor's. With **core.ignoreCase** set, patterns match
ASCII letters of either case, as in Git. The global path comes from
**core.excludesFile** in the user's or the system's Git configuration, or from
**$XDG_CONFIG_HOME/git/ignore** by default, as in Git. **binate** reads the
user's and system's configuration before opening the repository. It follows
**include.path** and skips **includeIf**. As in Git, it skips a user
configuration file when permissions deny access. Other errors reading a
configuration file cause **binate** to exit before comparing the work tree.
It also exits if it can't expand a **~**_user_ path from the configuration.
A **core.excludesFile** in the repository's own configuration takes
precedence. **binate** reads that excludes file only if it resolves within
the repository root. A symlink in place of a
**.gitignore** is ignored, while an excludes file is opened through symlinks
that stay within the top, as Git does. As in Git, an ignore file that can't be
read adds no rules. A tracked file in an ignored directory remains visible. Git
metadata and untracked directories with no visible files are left out. A
**.GIT** directory, or **.git** in another case, is listed as untracked, as Git
lists it, unless **core.ignoreCase** is set. Untracked FIFOs, sockets and
devices, and a directory holding nothing else, are left out, as Git leaves them
out. An entry left out stays missing when it is read again after an edit,
though it can be read by its name.

If **binate** can search a directory but can't list it, as with mode **0111**,
it looks up the entries the index tracks there by name, as Git does. It shows
their Git status, including deletions. An entry only **HEAD** records, as a file
whose deletion is staged, is missing from the work tree even if it is on disk,
as Git takes it, also when it is read again after an edit. One in an untracked
directory there is missing too, as Git doesn't find the directory. The
directory still shows the listing error and is marked **?** because **binate**
can't discover untracked entries there. Entries found only on the other side
are unverified, also below an untracked directory there and when read again
after an edit, unless they are gone from disk by then. If **binate** also lacks
search permission, every entry below the directory is unverified and has no
status.

If a tree of **HEAD** can't be read, as where its object is missing, the
directory it records shows the error and is marked **?**, unless its own
attributes differ. The entries the index records there are still shown with
their statuses, which show the error too where they need the tree.

The index determines which paths are tracked. Versions 2 through 4 in SHA-1 and
SHA-256 repositories are supported. A split or sparse index is reported as an
error. As in Git, a skip-worktree entry is compared as the index records it, and
a skip-worktree **.gitignore** missing from disk is read from the index. The
exception is a skip-worktree entry with a file or symlink on disk in place of a
parent directory. **binate** shows it as missing from the work tree, and as only
in **HEAD** where **HEAD** records it, while **git status** reports only the
untracked file or symlink in its way. A file marked with
**git update-index --assume-unchanged** is compared as the index records it too,
as **git diff** compares it, even where deleted from disk. A directory in place
of a file compared as the index records it is read from disk where it has
something to list, as Git lists the untracked files in it, and the file then
differs as a type change. A skip-worktree or assume-unchanged entry has the size
of its blob, by which files of different sizes differ without being read, or
none known where the blob is missing, as in a partial clone. A rescan reloads
the index and the repository's ignore files as part of the new scan, which shows
an error reading them at the top. The user's and the system's files outside the
repository, as their configuration and attributes files, are read when the
comparison starts.

Files are compared by their on-disk bytes, without Git attribute filters.
Opposite a revision or the index, a file whose size, times, inode and owner
match those the index recorded when it was staged is unchanged since, as in Git,
and is compared by its staged blob's ID without being read. Its stat data is
read again for this just before it is compared. A file modified in the second
the index was last written, or later, is read, as its times may not show a later
change. As in Git, the second is whole. A file Git filters as it stages it, as
for line endings, is always read, as its blob may hold other bytes than the
disk. Its attributes tell, as Git assigns them from the repository's
**info/attributes**, the **.gitattributes** files in its directory and those
above it, on disk or else in the index, and the user's attributes file and the
system's, **/etc/gitattributes** unless **GIT_ATTR_NOSYSTEM** is true, with
macros. **GIT_CONFIG_NOSYSTEM**, **GIT_ATTR_NOSYSTEM**, **GIT_CONFIG_GLOBAL**
and **GIT_CONFIG_SYSTEM** are read as Git reads them, and a value of the first
two that is not a boolean makes **binate** exit with an error. A
**core.attributesFile** in the repository's own configuration takes the place of
the user's file. It is read only within the top, as the repository's excludes
file is. One outside the top can't be read, and every file is then taken as
filtered. Git filters a file where **text**, or else **crlf**, is set, **auto**
or **input**, or is not unset and **eol** or **core.autoCRLF** is set. It also
filters a file with **ident**, **working-tree-encoding** or a **filter** whose
driver is configured to clean. A file whose **filter** names a driver that isn't
configured is taken as filtered too, as the driver may have been when the file
was staged. If an attributes file can't be read, **binate** treats every file
as potentially filtered. If access to the user's attributes file is denied,
**binate** skips that file, as Git does. A file whose blob's size differs from
its own is read too, as filters that applied when it was staged, and no longer,
would change it. Nothing records which filters applied when a file was staged,
and a filter that keeps a file's size and that no attribute names any more can
leave a difference unseen. **git status** misses it too, unless the file was
modified in the second the index was last written. A file's executable bit is
compared using the modes Git records. With **core.fileMode** set to false, a
file's executable bit comes from the index as in Git, and an untracked file is
not executable. Symlinks are compared by their targets. With **core.symlinks**
set to false, a regular file where the index records a symlink is taken as that
symlink, as **git status** compares it. A checked-out submodule is compared by
its HEAD when that can be read within the repository's top. The directory of an
uninitialized submodule stands for its commit in the index. A submodule with no
commits stands for its commit in the index, as in Git. An untracked directory
whose **.git** is a valid git directory, a symlink to one or a file naming one
is shown as a submodule at its HEAD, as Git shows it as one entry. It shows
**(no commits)** if it has none, and also where its git directory is outside the
top, as its HEAD can't be read there. Its HEAD is read in its own object format,
which may differ from the repository's, as for a SHA-256 repository in a SHA-1
work tree. Its refs may be stored as reftable, which the repository compared
can't. Both sides of the comparison are read-only.

### Status

Each entry of the work tree shows its status before its type, in the two letters
**git status --short** gives it. The first says what is staged in the index
against **HEAD**, in green, and the second what changed on disk since and is not
staged, in red. A blank letter is no change.

- **A**: added.
- **M**: modified, in contents or executable bit.
- **D**: deleted.
- **T**: type changed, as a file replaced by a symlink.
- **??**: untracked, in red. An untracked directory has it, as does everything
  below it.
- **DD**, **AU**, **UD**, **UA**, **DU**, **AA**, **UU**: unmerged, in red, as
  Git names a conflict. **UU** is a file both sides of a merge modified. Git
  also reports **DD** if `git add -N` re-adds a path after it was removed from
  the index and disk. **binate** labels that case **deleted**.

An entry with no status, a tracked directory or an unchanged file, shows nothing
there. Where a side has no entry, its empty cell says the status in words,
dimmed. A file deleted from disk has **deleted, not staged** after its letters
on the work tree side where the **D** is second, and **deleted, staged** where
it is first. A file not in the revision has its status in words on the
revision's side, as **untracked** or **added, staged**. Below an untracked
directory, only the directory says it is untracked. The panel of the work tree
side says the status in words too, in a **git** row (see [Panels](#panels)). The
status bar counts the entries with something staged, not staged, untracked and
unmerged, and **?** lists the letters.

Statuses are always against **HEAD**, as **git status** gives them, whichever
revision is opposite the work tree. An entry with a status is shown even where
the two sides are the same, as a file whose deletion is staged while it is kept
on disk, along with the directories leading to it. It is not hidden as
identical, nor left out of a filter of differences. An entry on neither side, as
one in **HEAD** but not in an older revision, staged for deletion, or a file
added to the index and then deleted from disk, is shown for its status. Its type
and name are dimmed on the work tree's side, with no mark, and the other side
says its status in words. It counts only by its status in the status bar.
Entries recorded below a file staged in place of a directory are shown below it,
and the file can be expanded as a directory is.

A file whose size, times, inode and owner on disk match those the index recorded
when it was staged is not read, as in Git. Any other is hashed as Git would hash
it, without attribute filters, and compared with the index, and a rescan stops
the hashing. A file modified in the second the index was last written, or later,
is read, as it may have changed again since it was staged without its times
showing it. A file Git may filter as it stages it (see [Work tree](#work-tree))
is read only if modified at or after the moment, to the nanosecond, the index
was last written. Its unfiltered bytes can't show it unchanged where Git, which
filters it, would. A file in place of a tracked directory is untracked, and a
directory staged in place of a file in **HEAD** has the file's deletion.
**HEAD** and the index are read again on each rescan. Renames are not looked
for, and a renamed file is deleted at its old path and added at its new one, as
with **git status --no-renames**. A submodule's status follows its checked-out
commit, not changes inside it. As in Git, a file marked with **git update-index
--assume-unchanged** has no unstaged change, even where deleted from disk.

### Index

Give **:** on either side for the index, which holds what is staged for the
next commit. **agitate --cached**, or **binate -g HEAD :**, compares **HEAD**
with the index, as **git diff --cached** does. **agitate --cached main**
compares **main** with it instead. **agitate :** compares the index with the
work tree, as **git diff** does, along with untracked files. The revision
opposite the index must name a full tree, and the repository needs a
discovered work tree. Before the first commit, **HEAD** is an empty tree here
too.

The index's entries are named as Git names them, as **:src/a.c**, and are
compared by their blob IDs, as a revision's are. Their panels show the path,
type, size and mode. A file added with **git add -N** is left out, as Git
compares it as not staged. A path with a merge conflict has no version staged
and shows as **unmerged path**. A rescan reads the index again.

### Other repositories

A side may be in another repository than the one of the current directory. With
**-g**, or as **agitate**, an argument starting with **/**, **./**, **../** or
**~** names a repository's directory, then **@**, then what to compare there, as
**~/src/app@main**. Nothing after the **@** stands for **HEAD**, and **.** and
**:** for that repository's work tree and index, as in **~/src/app@.** and
**~/src/app@:**. No revision starts that way, and **.** alone is still the
current repository's work tree. The **@** taken is the last one with a directory
before it, which allows an **@** in the directory's name, as in
**~/pkg@1.2@main**, and in the revision, as in **./app@@~2**. A relative
directory is relative to **-C** if given. The repository is found from the
directory as from the current one, and a revision's path starting with **./**
or **../** is relative to the directory.

**agitate ~/src/app@main** compares **main** of that repository with the work
tree of the current one, as **agitate main** compares the current one's. With
both sides in other repositories, as in **agitate ~/a@main ~/b@main**, the
current directory is not searched for a repository. Without **-g**, the **git:**
backend names such a side, as in **binate git:~/src/app@v1.0 /mnt/app**, and
the other side may be a directory or **/dev/null** (see [Inputs](#inputs)). With
**-g**, **git:** starts a revision's path instead, as on a branch named **git**,
and a side that fails to resolve that way gets a hint to drop it. After
**git:**, any path names the directory, as in **git:app@main**. The shell
leaves the **~** after **git:** as it is, and **binate** expands a leading **~**
or **~/** itself.

Each side is read from its own repository. Files of two repositories of the same
object format are compared by their blobs' IDs without being read, and those of
repositories of different formats by their contents. Opposite a directory on
disk, a revision, index or work tree is compared as a revision is with a work
tree. Both sides have the modes Git records, a file **0644** or, if its owner
may run it, **0755**, a directory **0755** and a symlink **0777**, which the
directory's panels show too, and times and owners are not compared. The
directory's files can be edited. Opposite **/dev/null**, a revision's tree is
compared with an empty one.

Only one side can show statuses, and two work trees can't be compared. A work
tree or index can't be compared with itself, as the same repository's on both
sides, even where a symlink names its git directory by another path.

### Commits

The **Git** submenu of the menu, **g** (see [Menu](#menu)), lists three actions
on the commit that last changed the selected entry, the one its panel shows:
**Diff**, its key **d**, compares the trees before and after it, **Message**,
**m**, shows it, and **Stat**, **s**, counts the lines it changed. If both sides
share the same commit, the action opens it directly. Otherwise, a picker titled
**Select side's commit to show**, **to compare** or **to count** lists the
available commits with their 12-digit abbreviations and subjects.

Press **h** or **Left** for the left side, **l** or **Right** for the right
side, or **Enter** or **Space** for the selected side. If only one side has a
commit, the picker lists it and explains why the other side is unavailable.
The unavailable side's key does nothing. If neither side has a commit, an
error box explains why. While the commits are being looked up, the status bar
shows that the lookup is in progress.

Going back from a commit you chose reopens the picker with that side selected.
Pressing **Esc** in the picker or going back from a shared commit returns to
the Git submenu, in the tree or the diff view it was opened from, with the
original action selected.

**Message** shows it as **git show --no-patch** does, in git's medium
format: **commit** and its object name, **Merge:** and its parents abbreviated
if it has more than one, **Author:** and **Date:**, the time authored in its own
zone, then the message, indented by four spaces, tabs expanded and spaces at the
ends of lines left out. The author is as recorded: a **.mailmap** is not read,
and signatures are neither shown nor checked. Like Git, **binate** omits an
unreadable author field. It also omits the author and date when both the name
and email are empty and the date is unreadable. Git displays **Author:  <>**
and the epoch in that case. The text appears in a box across the screen after
a blank line, with lines wrapped to fit. **j**, **k**, **PgDn**, **PgUp**,
**gg**, **G** and their alternatives scroll it, and **Esc** goes back.

**Stat** shows the files the commit changed as
**git show --stat --summary --diff-merges=first-parent --no-renames** does,
without the message, after a blank line, at the width of the text, once counted
in the background: a line for each file it changed, from its first parent, or
from nothing if it has none: its name, quoted as git quotes it, the lines
changed and a graph of **+** and **-**, scaled to fit as git scales it, or for a
binary file **Bin** and its sizes before and after, then the totals, then the
files created and deleted and whose modes changed. A file renamed shows as one
deleted and one created. A file with a NUL in its first 8000 bytes is binary, as
one larger than 512 MiB; **.gitattributes** is not read. The fewest lines
changed are counted. For a large change git may count a few more, as it counts
lines found on both sides, such as blank ones, as changed among many others that
are. A commit changing no files, as an empty one, says **no files changed**.
**Esc** stops counting.

**Diff** opens the tree view on the commit's first parent's tree and its
own, named by the commit, abbreviated as **git rev-parse --short** does, with a
**^** for the parent's, as **1a2b3c4^** and **1a2b3c4**. The entry is selected
in them. A commit without parents is compared with an empty tree, named **(no
parent)**; for a merge, the status bar says it is compared with the first of its
parents. The trees are those of any other revisions: their entries have their
own last changes, and the menu and its commit actions work in them too.
**Esc**, once nothing else is left to close, goes back to the view they were
opened from, and the comparison is cancelled.

## Tar archives

Use **tar:**_file_, as in **tar:old.tar**, to compare a tar archive with a
directory, **/dev/null**, a git tree or another archive. **binate** detects
compression from the archive's first bytes. It accepts uncompressed tar and
gzip, bzip2, xz, lzma, zstd and lz4 compression, including the frame and legacy
lz4 formats.

A valid tar header takes precedence over a compression signature because the
header begins with a file name. Detection checks the first ten bytes for
bzip2 and validates the full lzma header. Zstd and lz4 streams can begin with
skippable frames. Errors name recognised but unsupported compression, such as
lzop or compress, or supported compression that contains something other than
a tar archive. The reader handles concatenated gzip members and ignores zero
padding after the last member. It also ignores trailing bytes after the last
bzip2 stream if those bytes do not begin another stream.

**binate** expands **~** and **~/** after **tar:** itself. With **-g**, an
argument beginning **tar:** is a git revision expression, as on a branch
named **tar**.

### Reading archives

A pipe or process substitution lets you compare a tree from another host or
container without first saving the archive to a file.

```
$ binate tar:<(ssh host tar -C /etc -c .) /etc
$ binate tar:<(docker export web) tar:<(docker export web-staging)
```

If either archive comes from a pipe, **binate** reads both concurrently so one
producer can finish writing either side first. It reads two archive files in
sequence. If a read fails, it stops reading the other archive. Opening a FIFO
doesn't wait for a writer. The loading screen stays active while the read
waits, and **Ctrl+c** opens the quit prompt. A directory, device, socket or
zero-byte input is rejected. A valid empty tar archive represents an empty
tree.

The child reads the archive before scanning the tree. The loading box shows
elapsed time, the entry count, the bytes read and the current path. It also
shows a progress bar and total size when the total is known. An archive in it,
given after a colon, adds its size to the total once it starts being read. The
child keeps entry metadata in memory and copies file contents into an unnamed
temporary file in **TMPDIR** (default **/tmp**). Its disk usage is roughly the
size of the uncompressed contents, with holes for blocks of zeros. The
child reads disk partitions, FAT files and most [ISO 9660
files](#iso-9660-images) directly from their images. If an image comes from a
pipe, the child copies the whole image to the temporary file first. The kernel
frees the file when **binate** exits. For a large archive, consider a different
**TMPDIR** such as **/var/tmp** if **/tmp** is backed by memory.

A stream compressed with xz, lzma or zstd declares the dictionary, or window,
that decompressing it needs, and **binate** may keep up to that much in memory
as it reads. A stream that declares more than 128 MiB fails to read, as the
**zstd** command refuses one. Every preset of **xz** and every level of **zstd**
stays within that. **BINATE_DICT_LIMIT** sets another limit (see
[Environment](#environment)). This applies to tar, zip and cpio archives,
initrds included, and to Debian packages. For a zip entry compressed with lzma,
**binate** applies the limit to the smaller of the declared dictionary size and
the entry's uncompressed size.

A read error opens a box titled **Unable to read the left side** or **Unable to
read the right side**. Pressing any key that doesn't scroll the box (see
[Keys](#keys)) closes it, prints the error and exits with status 2. On a
terminal too small for the box, **binate** prints the error and exits
immediately. Once an archive has loaded, **r** rescans the loaded tree. Restart
the comparison to reread a changed tar file. See [Disk images](#disk-images) for
how rescans handle changes to disk images.

### Tar entries and metadata

**binate** drops a leading **/** or **./** from entry names. An entry with a
**..** component appears as an error under the name GNU **tar** reports. For
example, **a/../x** appears as **x**. If a parent directory is missing, the
error appears there. These errors leave existing entries in place and give
way to valid entries added later. A directory holding only these errors
counts as empty when deciding whether another entry can replace it. For
hard-link targets, **binate** drops everything through the last **..**.
Entry names are read the same way with **GODEBUG=tarinsecurepath=0**, with
which Go's tar reader reports absolute names and names with **..** as
errors.

**binate** creates any parent directories the archive leaves implicit. The
panels show **—** for their mode, owner and time, and those attributes are
excluded from comparisons. Later entries replace earlier entries with the
same path. Repeating a directory entry preserves its contents, and a
non-directory entry can replace a directory only if the directory is empty.
Volume labels are skipped. An entry of a type GNU **tar** doesn't recognise
is read as a regular file with its contents, as GNU **tar** extracts it. A
file continued from another volume appears as an error, as GNU **tar**
refuses to extract it. **binate** doesn't join volumes, and a volume that
ends inside a file, as all but the last of a set do, ends early, as GNU
**tar** reports it. A Solaris extended header (type **X**) is skipped.
GNU **tar** applies its records to the next entry, but **binate** doesn't.

A hard link refers to the target as it existed when the link was read, and
keeps that target even if a later entry replaces its name. Each name counts
towards the link count. The target can be any entry type except a directory.
If the target is missing when the link is read, the panel shows an error.

Paths beneath symlinks to directories resolve through those symlinks,
including paths used as hard-link targets. If a symlink points to a file, a
missing entry, an absolute path or through **..**, a member beneath the link
replaces the link with a directory. A member beneath a regular file also
replaces that file with a directory. Symlinks with empty targets are skipped.

Global PAX owner and time fields apply to subsequent entries unless an entry
has its own value. The panels use recorded owner names where available and
compare owners by numeric ID. A tar archive's entries have no inode number or
birth time to show. When comparing against a git side, **binate** uses the
modes git records. The edit picker offers regular archive files as read-only
copies (see [Editing](#editing)).

Tar archives generally store timestamps in whole seconds. POSIX tar (PAX)
can store fractional seconds. When comparing an archive with disk, **binate**
compares whole-second timestamps by their seconds and treats fractional
timestamps less than a microsecond apart as equal. The tolerance accounts for
tools such as Python's **tarfile**, which may round a fractional timestamp
when writing the archive. This applies to **--compare +mtime** and **-q**.
Two archive timestamps are compared exactly.

## Zip archives

Use **zip:**_file_, as in **zip:old.zip**, to compare a zip archive from a file
or a pipe. The same input combinations are available as for [tar
archives](#tar-archives). Entries can be stored or compressed with deflate,
bzip2, zstd, xz or lzma. Both zip method numbers for zstd are supported. If an
entry is encrypted, uses unsupported compression such as deflate64, or fails
its checksum, its panel shows the error and the rest of the archive is still
read. A recorded checksum of 0 is checked too. With **-g**, an argument
beginning **zip:** is a git revision expression.

The zip central directory is at the end of the archive. **binate** reads it
directly from a file, or from where another archive opened in the tree stores
it. For a pipe, or a file in a git revision, it copies the archive into the
temporary file first, with holes for blocks of zeros, then frees the space used
by that copy where the filesystem supports it. The loading box shows read
progress for both kinds of input.

### Zip entries and metadata

An entry flagged as UTF-8 keeps its name. Otherwise, **binate** uses a matching
Info-ZIP Unicode path field if present, or the original bytes for names
created on Unix or macOS. macOS Finder, for example, writes UTF-8 names without
setting the flag. For other systems, **binate** decodes names using code page
437 even if the bytes also form valid UTF-8. For DOS and Windows FAT entries
whose names contain no slashes, backslashes act as path separators.

**binate** drops a leading **/** or **./** and removes each **..** path
component, so **a/../x** becomes **a/x**. A later entry can replace an earlier
one at the same path unless the earlier entry is a directory. A member beneath
a symlink replaces that link with a directory. Symlinks with empty targets
are skipped.

Unix and macOS entries can record Unix modes. Owners are recorded in extra
fields such as those written by Info-ZIP. If any entry lacks a mode, **binate**
omits modes for the entire archive. The same rule applies independently to
owners. The panels show **—** for omitted attributes, and [Compare](#compare)
reports them as unrecorded.

**binate** uses the most precise extra field available for modification time.
NTFS records it to 100 nanoseconds. The extended timestamp and Unix fields
record whole seconds since 1970. A value with the high bit set is treated as
unsigned if the DOS timestamp is dated 18 January 2038 or later. Otherwise
it is treated as a pre-1970 timestamp and **binate** uses another field or
falls back to DOS time, as **unzip** does. Info-ZIP may write 1980 in the DOS
field for a file dated before 1970.

A DOS timestamp has two-second resolution and is interpreted in local time.
When comparing against disk, **binate** treats timestamps whose whole seconds
differ by at most one as equal. This accounts for tools that round DOS
timestamps up or down. Two archive timestamps are compared exactly.

## Cpio archives and initrds

Use **cpio:**_file_, as in **cpio:/boot/initrd.img**, to compare a Linux initrd
from a file or a pipe. The same input combinations are available as for [tar
archives](#tar-archives). **binate** shows the tree Linux has after unpacking
the initrd at boot. An initrd is any mix of uncompressed cpio archives and
compressed streams of them, with zero padding between, as dracut and
initramfs-tools write an uncompressed early microcode archive followed by a
compressed main archive. All archives are applied in order to one tree.

Archives can be of the newc or crc format, and compressed with gzip, bzip2,
lzma, xz, lzo, lz4 or zstd, the compressions Linux supports. Compression is told
from each stream's first bytes, as Linux tells it. lz4 must be of the legacy
format, which Linux requires (**lz4 -l**). An archive may continue in the next
stream of the same compression, as when parts of it are compressed separately,
and an uncompressed archive may start at an offset that isn't a multiple of
four. Linux rejects both, and **binate** reads them anyway. A crc archive's
checksums are checked, and a bad one fails reading. Linux stops unpacking at an
archive of the odc format, keeping what it unpacked before. **binate** shows
that tree too, and warns in a popup over it that the rest isn't shown. A pipe is
still read to its end first, and an error decompressing the stream that holds
the odc archive still fails reading. A filesystem image that Linux would mount
as a RAM disk instead of unpacking is an error too. A file holding only zeros is
an empty tree. With **-g**, an argument beginning **cpio:** is a git revision
expression.

**binate** uses **pxy.se/go/initrd** to read initrds. Compressed parts are
decompressed into the same unnamed temporary file in **TMPDIR** that holds the
files' contents, and their space is freed once the files are copied, where the
filesystem supports it. A pipe is copied there first, as for a zip archive.

### Selecting archives

Append **@** and a selection to an initrd path to show only those archives.
Archives are numbered from 0 in the order they appear, so **cpio:initrd.img@1**
selects the second archive. Separate numbers with commas and use **-** for
ranges, as in **@0,2**, **@1-3**, **@2-** or **@-1**. **binate** reads the
archives in order and builds the tree from the selected entries. A selected hard
link can still get its contents from an entry in an unselected archive. If a
selected entry needs a missing parent directory, **binate** creates it and shows
**—** for its mode, owner and times. An archive number past the end of the
initrd is an error unless reading stopped at an odc archive. The **@** comes
before a colon and a path in the initrd, as in **cpio:initrd.img@1:usr/lib**,
and follows an initrd in another archive, as in **tar:boot.tar:initrd.img@1**
(see [Inputs](#inputs)). **imaginate** takes it after an initrd without a
prefix. Only initrds hold archives to select.

### Cpio entries and metadata

Entries are applied as Linux applies them, which differs from extracting a tar
archive. Each name is looked up when its entry is applied, through symlinks in
its parent directories, absolute ones from the root of the initrd. An entry
whose parent directory doesn't exist is skipped, as Linux skips it. One whose
lookup fails otherwise, as through a symlink loop, is skipped too. **binate**
creates no parent directories, unless archives are selected (see [Selecting
archives](#selecting-archives)). A later entry of a different type replaces the
existing entry unless it is a nonempty directory. For entries of the same type,
a regular file is overwritten, a directory or device node takes the new owner,
mode and mtime, and a symlink is replaced.

Hard links are matched by their inode and device numbers until a trailer entry,
as Linux matches them. A hard link may then refer to a file of an earlier
archive that has no trailer. The data of the last name that has any is the
file's. Device numbers beyond Linux's range wrap as Linux wraps them.
Directory mtimes are set from the corresponding archive entries after unpacking.
The root takes the mode, owner and mtime of a **.** entry. Without one, Linux's
rootfs keeps its own, and the panels show **—** for them. Entries Linux skips,
such as those of names longer than **PATH_MAX**, don't appear. A symlink with an
empty target, which Linux creates, doesn't appear either. A popup shows up to
five unpacking warnings and the number of additional warnings. Entry warnings
include the archive number when the initrd has multiple archives, counting
an odc archive that stops unpacking.

Every cpio entry records its mode, numeric owner and mtime to the second. When
comparing an archive with disk, **binate** compares mtimes by their seconds.

## Debian packages

Use **deb:**_file_, as in **deb:app_1.0_amd64.deb**, to compare a Debian binary
package from a file or a pipe. The same input combinations are available as for
[tar archives](#tar-archives). **binate** shows the layout that **dpkg-deb -R**
extracts and **dpkg-deb -b** packs. The files of the package are where dpkg
installs them, and its control files, such as **control** and **postinst**, are
in the directory **DEBIAN**. Give **DEBIAN** after the package and a colon, as
in **deb:app_1.0_amd64.deb:DEBIAN**, to compare only the control files. A
package that installs a **DEBIAN** of its own is shown without it, with a
warning. **dpkg-deb -R** fails on such a package.

**binate** reads packages with **pxy.se/go/deb**, which follows dpkg and doesn't
run it. Members can be uncompressed or compressed with gzip, xz or zstd. The
compressed files are decompressed into the unnamed temporary file in **TMPDIR**
that holds the files' contents, and the space of the decompressed archive is
freed once the files are copied, where the filesystem supports it. A pipe is
copied there first, as for a zip archive.

Every entry has the mode, owner and mtime that the package records, to the
second. A directory that the package leaves out is shown with **—** for them.
The owners' names are the recorded ones, but owners are compared by number, and
a package compared with an installed system can differ in the numbers of
dynamically created users.

A popup shows up to five warnings for each package about what dpkg is likely to
fail on or may install differently from what is shown, and the number of
additional warnings. An example is a file in a directory that the package leaves
out, as dpkg fails on it unless the system has that directory. A control file
without an **Architecture** gives a warning too, and so does a field that dpkg
reads in another way. Files that the maintainer scripts create aren't shown, and
those that they change are shown as the package has them.

Reading fails for a package that dpkg has a reason to reject, such as one with a
hard link to a missing file, or one whose control file is missing, damaged or
without a **Package** or **Version**. **binate** doesn't notice everything that
dpkg refuses. A package with a wrong value in a field, such as a **Version**
with a space in it, or with a mistake in its **triggers** file is shown without
a warning.

Reading also fails for some packages that dpkg reads:

- packages in the old format of **deb-old**(5)
- packages whose data member is compressed with bzip2 or lzma, which dpkg calls
  obsolete
- packages with an entry whose path goes through a symlink of the package
  itself, as what dpkg installs then depends on the system
- packages whose control member has a pax header, a symlink that leads out of
  the member or an entry whose path goes through a symlink

The compatibility document of **pxy.se/go/deb** describes these and the rarer
ones. With **-g**, an argument beginning **deb:** is a git revision expression.

## Unified kernel images

Use **uki:**_file_, as in **uki:/boot/efi/EFI/Linux/linux.efi**, to compare a
unified kernel image from a file or a pipe. The same input combinations are
available as for [tar archives](#tar-archives). A UKI is a PE image of a stub,
normally systemd-stub, with sections holding the kernel and what it boots with,
as its command line and initrds. **binate** shows its stub and sections as
files, with initrds left packed.

The file **stub** is the stub as it was before the UKI's sections were added,
its header fields restored and any signature dropped. Its **.sbat** section is
also the file **stub.sbat**. The UKI's own sections follow, numbered from 00 in
their order, as **00.osrel**, **01.cmdline** and **02.linux**. A UKI of
profiles has its section names several times, each under its own number. An
addon of systemd-addon has no kernel and is read too. Any other PE image
without a **.linux** section is an error, as is a section name that can't be a
file's, as one with a slash.

Text sections are shown as they are edited. **.osrel**, **.sbat** and
**.uname** lose their trailing NULs and end with a newline. **.cmdline** has
one argument per line, split as Linux splits it. A command line that a stub
could change, as of control characters, bytes beyond ASCII or an unclosed
quote, is shown as it is.

The **.initrd** and **.ucode** sections are files of the archives as they are
packed, and differ as a whole. Choose **Open** in the menu of one to open it as
an initrd and compare what it holds, as with another UKI's or an extracted
initrd (see [Opening](#opening) and [Cpio archives and
initrds](#cpio-archives-and-initrds)). Give one after the image and a colon, as
**uki:linux.efi:01.initrd**, to compare it from the start (see
[Inputs](#inputs)).

The image records no mode, owner or times of its sections. Their files have
mode 0644, and the panels show **—** for those, which aren't compared. With
**-g**, an argument beginning **uki:** is a git revision expression.

**binate** reads UKIs with **pxy.se/go/uki**. A pipe is copied to the unnamed
temporary file in **TMPDIR** first, as for a zip archive.

## EROFS images

Use **erofs:**_file_, as in **erofs:system.img**, to compare an EROFS image from
a file or a pipe. The same input combinations are available as for [tar
archives](#tar-archives). EROFS is a read-only file system of Linux, used for
container layers, Android system partitions and live systems. **binate** shows
its tree as Linux mounts it, each file's contents decompressed.

**binate** reads uncompressed files and files compressed with lz4, lzma,
deflate or zstd. It supports fragments, tail packing, deduplicated data,
48-bit block addresses and compressed metadata. An image with a bad superblock
checksum or an unsupported feature marked incompatible fails to open.

When the device table lists extra devices, **binate** treats the input as a
flattened image, as Linux does when it mounts an image without its extra
devices. It reads device data from the ranges in the table, including any
padding within those ranges when the input is larger than the image, as a
partition can be. **binate** marks a regular file unreadable if its extra device
has no address, if the input ends before the file's device data can be read, or
if the file uses an unsupported compression mapping. It still shows the rest of
the image.

**binate** keeps the image's filenames, modes, numeric owners and mtimes,
including nanoseconds. Entries that share an inode appear as hard links.
Extended attributes aren't shown. With **-g**, an argument beginning
**erofs:** is a git revision expression.

**binate** reads EROFS images with **pxy.se/go/erofs**. A pipe is copied to
the unnamed temporary file in **TMPDIR** first, as for a zip archive.

## Disk images

Use **disk:**_file_, as in **disk:disk.img**, to compare the partitions of a
disk image from a file or a pipe. It supports the same input combinations as
[tar archives](#tar-archives). **binate** reads GPT and MBR partition tables,
including logical partitions. It detects a GPT's sector size, from 512 to
4096 bytes, from the location of its header. It reads MBRs using 512-byte
sectors.

Each partition appears as a file named by its Linux partition number, such as
**p1**, or **p5** for the first logical partition. An extended partition serves
as a container for logical partitions and is omitted from the tree. The tree
shows the type dimmed after the partition name, as in
**p2  Linux root (x86-64)**. For unfamiliar types, it shows the GPT type GUID
or an MBR label such as **type 9c**. The panels show the partition's size
followed by its table details.

- **part**: its type, with an MBR type's number, as **Linux (83)**.
- **name** and **uuid**: a GPT partition's name, if it has one, and its GUID.
- **boot**: **yes** for an MBR partition with its boot flag set.
- **start**: where it starts in the image, in bytes and in sectors.
- **attrs**: a GPT partition's attribute flags, such as **read-only** for a
  Linux root partition, or **bit 48** for a flag without a name.

The panels align details by label and mark differences in the recorded values,
even when the displayed text is identical. A field present on one side only,
such as **boot**, is marked against a blank row. The tree mark compares only
the partitions' contents. The panels for a partition end after the table details
because a partition has no file mode, owner, link count or timestamps.

Choose **Open** in a partition's menu to open the archive, EROFS image, FAT file
system or ISO 9660 image it contains. To open it from the command line, append
the partition name after a colon, as in **disk:disk.img:p2** (see
[Opening](#opening) and [Inputs](#inputs)). With **-g**, an argument beginning
**disk:** is a git revision expression.

**binate** reads partition tables with **pxy.se/go/diskpart**. If the primary
GPT is corrupt, **binate** reads the backup at the end of the image, as fdisk
does. Linux also checks the backup against a valid primary and recovers from
it only when booted with the **gpt** option. An error reading an extended boot
record causes **binate** to reject the image. Linux keeps any logical partitions
it read before the error.

As on Linux, **binate** truncates an MBR partition that extends past the end of
the image. It skips MBR partitions starting beyond the image and GPT partitions
ending beyond it. Each truncation or omission of this kind produces a warning.

**binate** reads partitions directly from the image file or from the image's
location in an enclosing archive. For a pipe, it copies the image to the
unnamed temporary file in **TMPDIR** first, as for a zip archive.

Changes made in place are visible in the partition data. After such a change,
**r** rereads the partition table so moved partitions can be found, and repeats
any warnings about omitted partitions. If you replace an image by renaming
another file over it, reopen the image to read the replacement. Rescanning a
disk image opened inside a partition uses the partition's original location.

## FAT file systems

Use **fat:**_file_, as in **fat:esp.img**, to compare a FAT file system from a
file or a pipe. The same input combinations are available as for [tar
archives](#tar-archives). **binate** reads FAT12, FAT16 and FAT32, including
images of an ESP (EFI system partition) or a FAT-formatted memory card. It
uses **pxy.se/go/fatfs**, which follows Linux's vfat driver. To compare a FAT
file system inside a disk image, choose **Open** in its partition's menu or give
the partition on the command line, as in **disk:disk.img:p1**.

**binate** uses an entry's long name when available. It decodes short names
using code page 437 and applies the entry's lowercase flags. Name comparisons
are case-sensitive. **EFI/BOOT** and **efi/boot** appear as separate paths
even though Linux's vfat can look up either spelling.

Linux assigns owners and modes according to the mount options. **binate**
omits both from the FAT panels and from comparisons. It extracts files with
mode 0644 and directories with 0755. After the size, the panels show an
entry's short name if it also has a long name, and its FAT attributes, such as
**read-only** or **hidden**. They show **none** when no attributes are set.

**binate** interprets FAT timestamps as UTC and compares modification times
at FAT's two-second precision. The panels show the creation time as btime,
the access date as atime, and the modification time as both mtime and ctime,
as Linux does. The root directory has no recorded timestamps.

If an image is damaged, **binate** shows the parts it can read. A file is
unreadable if its cluster chain breaks, loops or ends before its recorded
size, or if its data lies beyond the end of the image. A nonempty file with
no first cluster reads as zeros up to its recorded size, as on Linux. An
entry with a long name but no short name appears in the listing and cannot
be opened.

A directory is unreadable if its chain breaks or loops. Subdirectories also
need at least two records marked as directories. Linux counts these as the
expected **.** and **..** entries without checking their names. If a
directory extends past the end of a truncated image, **binate** can show the
entries in its readable sectors. When two paths point to the same directory,
only the first can be read. Linux can revisit clusters in looping chains and
stops reading a looping directory at its 4 GiB limit.

**binate** reads file data directly from the image without copying it. For an
image file, changes to its data clusters during the session affect subsequent
reads. Once the image file has changed, **r** reads its directories and cluster
chains again. It keeps where the files' clusters are, in up to 64 MiB for an
image. Beyond that, as when many files share the same scattered clusters, it
finds a file's clusters as the file is read, and a broken chain then shows as an
error reading the file. It keeps those of the files read last in up to 64 MiB
more, or of the file read last alone when they take more, up to 192 MiB for a
FAT32 file of 4 GiB in clusters of 512 bytes, none right after the one before
it. An image inside another archive or a partition is read from where that
archive keeps it, such as the disk image file or the temporary file. If the
image comes from a pipe, **binate** copies it to the unnamed temporary file in
**TMPDIR** and reads from that copy.
With **-g**, an argument beginning **fat:** is a git revision expression.

## ISO 9660 images

Use **iso:**_file_, as in **iso:install.iso**, to compare an ISO 9660 image
from a file or a pipe. It supports the same input combinations as [tar
archives](#tar-archives). **binate** reads these images with
**pxy.se/go/iso9660**, which follows Linux's isofs driver. To compare an image
inside a disk image, choose **Open** in its partition's menu or specify the
partition on the command line, as in **disk:disk.img:p1**.

**binate** uses Rock Ridge names and attributes when available and Joliet
names otherwise. If the primary root directory is empty, Joliet takes
precedence over Rock Ridge, as on Linux. For plain ISO 9660 names, **binate**
uses lowercase and drops the **;1** version suffix. It omits associated
files and shows Rock Ridge directories relocated under names such as
**rr_moved** at their original paths.

**binate** converts Joliet names to UTF-8. Its name comparisons are case
sensitive. Linux ignores ASCII case in Joliet lookups by default. If two
records produce the same name, for example when Joliet names differ only
in trailing dots, **binate** shows the first record.

With Rock Ridge, the panels show the recorded modes, owners, link targets
and device numbers. Without Rock Ridge, Linux supplies owners and permissions
from the mount settings. **binate** omits those attributes from panels and
comparisons, as it does for FAT. Extraction uses mode 0644 for files and 0755
for directories, subject to the umask. In images that contain Rock Ridge
records without announcing the extension, entries such as symlinks keep
their types. **binate** compares modification times to the second. The
panels show the Rock Ridge timestamps when present and the entry's recording
time otherwise. They show **hidden** for entries with the hidden flag and
**compression** for zisofs files. Hidden entries still appear in the tree.

A file stored in several sections, such as a file larger than 4 GiB, appears
as one file. **binate** decompresses zisofs files into the unnamed temporary
file in **TMPDIR**. It reads other files directly from the image while their
extents fit within a 64 MiB metadata budget per image. When a file's extents
would exceed that budget, **binate** copies it to the temporary file.
Interleaved files appear unreadable. Linux reads them as empty.

If a directory record is damaged, the listing shows the entries before the
damage and reports the error. A damaged Rock Ridge record leaves any
attributes read before the damage intact. If an entry's name cannot be read,
it is omitted. Files whose data lies beyond the end of a truncated image are
unreadable. If two paths refer to the same directory, only the first is read.
A directory that points back to itself is unreadable. Linux lists it repeatedly.

If the image was opened from a file, changes to data read in place appear on
the next read. Files copied to **TMPDIR** keep their old contents until the
image is rescanned. Press **r** after the image changes to reread it and
refresh the copies.
**binate** reads the volume descriptors from 32 KiB into the image. Linux
reads those of the last session of a multisession disc in a drive.
With **-g**, an argument beginning **iso:** is a git revision expression.

## Imaginate

The **imaginate** symlink accepts cpio, deb, disk, erofs, fat, iso, tar, uki and
zip inputs as bare files or pipes, as in **imaginate old.tar.gz new.zip** or
**imaginate /boot/initrd.img-6.1 /boot/initrd.img-6.6**. It looks for a cpio or
tar header after decompressing the start if necessary, using up to 16 MiB of
input. A cpio header may follow zeros, as Linux skips them, and must be a whole
header of the newc, crc or odc format. A tar archive of a file named as a cpio
header's start isn't taken for one. It detects a Debian package by an ar archive
whose first member is **debian-binary**. It detects an EROFS image by the magic
number of its super block, 1024 bytes in, and a block size Linux takes. It
detects zip from an opening entry, a single-part split marker or the end record
of an empty zip or zip64 archive. It detects a UKI from its PE headers in the
first MiB, of a **.linux** section or the stub of an addon. UKI detection
ignores the COFF symbol table. It detects a disk image by a protective MBR, even
if the primary GPT header is corrupt, or by an MBR with valid boot flags and a
partition. Use **disk:** explicitly for an MBR image with no partitions. It
detects a FAT file system by checking its boot sector for a valid layout, a jump
instruction at the start and a signature at the end of the first 512 bytes. It
detects an ISO 9660 image by the identifier in its first volume descriptor,
32 KiB into the image. An image that also has a partition table, such as a USB
installer, is taken for an ISO 9660 image rather than a disk image only if it
has a primary or Joliet descriptor with a logical block size of 1024 or 2048
bytes, with no terminator of the descriptors before it. If the image ends
before the descriptor scan is complete, **imaginate** treats the input as a
disk image. The probe checks only the volume descriptors, and opening the ISO
can still fail. Use **disk:** to compare its partitions.

For a valid empty tar archive, use **tar:** explicitly because its leading
zeros are indistinguishable from other inputs such as disk images. Use
**zip:** explicitly for an archive preceded by other data, such as a
self-extracting zip. If detection fails, the error suggests using a prefix.
A zero-byte input is rejected. A stream compressed over the dictionary limit
can't be decompressed to tell its format, and detection fails with the limit's
error.

File detection runs in the child after applying Landlock and before the
comparison screen opens. **Ctrl+c** exits during detection. Pipe detection
runs on the loading screen so both sides can read concurrently. The header
uses a generic archive label until the pipe's format is known. Errors while
detecting a pipe appear in the same popup as archive read errors.

Directories, **/dev/null** and explicit **cpio:**, **deb:**, **disk:**,
**erofs:**, **fat:**, **iso:**, **tar:**, **uki:**, **zip:** and **git:** inputs
work as they do with **binate**.
**imaginate** rejects **-g**, **--cached** and **-C**. Use **agitate** or
**binate -g** for those options.

## Spectate

The **spectate** symlink shows a single input on its own instead of comparing
two. It accepts the same inputs as **imaginate**, which are a directory, an
archive or image with or without its prefix, or
**git:**_repository_**@**_revision_. Examples are **spectate rootfs.erofs** and
**spectate <(ssh host tar -C /etc -c .)**. As with **binate**, a colon and a
path after an archive show a directory or an archive inside it. **spectate**
rejects **/dev/null**, as there is nothing to show, and it rejects a file that
is not an archive. Use a pager such as **less**(1) to read a text file.

The tree takes the whole width, in one box without the mark column, and names
are drawn in the plain colour. The status bar counts the files, with their
total size, the directories, the symlinks and the other entries, as **[23
files, 1.2 MiB] [4 directories] [1 symlink]**. For a work tree, the git status
counts follow. The total size is left out for a git revision or the index, as
binate looks up file sizes there only for the selected file. The preview shows
the start of the selected file, ending in **more lines, Enter v shows all** when
it has more. In the menu that **Enter** opens, the row of the diff view is named
**View**, its key **v**, and shows the whole file in one box, with line numbers,
and the status bar counts its lines. **Open** opens a directory or an archive in
a single pane of its own. **Extract** offers the entry's own name in the session
directory (see [Extracting](#extracting)). **Edit** and **Edit (read-only)**
open the file in the editor without asking which side to edit. In the file
view, **Enter** opens the same menu without **View**.

The keys for comparing do nothing. In the tree, these are **c**, **\***, **n**
and **N** outside a search, **Shift+Down** and **Shift+Up**, and **Tab** in the
filter bar. In the file view, they are **f**, **n**, **N**, **Shift+Down** and
**Shift+Up**. **spectate** rejects **-g**, **--cached**, **-C**, **-c**, **-q**
and **-U**. The Actions and Git submenus of the menu work as they do in
**binate**. A commit's trees still compare two sides as usual.

## Comparing

**binate** walks both directory trees at once in the background, pairs entries
by name, and compares each pair. A loading box shows progress until the scan
finishes, when the tree rows and panels appear. Quitting and suspending remain
available while scanning.

By default it compares regular files by their contents, reading both in large
blocks and stopping at the first difference. Files of different sizes differ
without being read. With **-q**, it compares size and modification time
instead. In quick mode, files of the same size are marked unverified if their
modification times differ or either file has no recorded modification time, as
a UKI's section. While **binate** runs, **c** can leave quick mode, to read the
contents, or stop comparing them (see [Compare](#compare)).

During a directory scan, only regular files are opened for content comparison.
FIFOs, sockets and devices are compared by type without being opened, since
opening a FIFO can block forever and reading a device can have side effects: two
FIFOs, or two sockets, are the same, and two devices are the same when their
device numbers match. A file is checked to be regular before it is opened for
reading, through the same handle, so a device that takes a file's place during
the scan is never opened either. A directory is listed only if it still is one
when opened, so a FIFO, device or symlink put in its place is refused unopened.
Symlinks within the trees are compared by their stored targets without being
followed. A directory is compared by its entries. Files are reopened through
**/proc/self/fd**, and without /proc **binate** exits with an error at start.

Every type of entry, directories included, is also compared by its mode and
owner, and with **--compare**, by its modification time. Each one that differs
makes the pair differ, even when its contents could not be read. **--compare**
leaves out any of these comparisons, or the contents, targets or device numbers:
an entry whose remaining attributes are equal is the same. A pair present on one
side only, or of different types, differs, unless **--compare** leaves out
**left**, **right** or **type**: then it is hidden, as if excluded, with
everything below it, until they are compared again. With **content** left out,
files are never read, and **-q** has no effect.

Entries are listed directories first, then everything else, each sorted by name
byte for byte, independent of the locale.

A fixed number of workers, twice the number of CPUs, read and compare files.
Each worker opens at most two files at a time. An entry that can't be read
records the error and is marked unverified. The scan goes on. If a directory
can't be listed on one side, the entries found on the other side are unverified,
not one-sided: they may be there too. When possible, **binate** looks up work
tree entries recorded in the index or **HEAD** by name (see
[Work tree](#work-tree)).
If a root can't be listed and there is nothing to show, its error is shown in
its box.

### Marks

The column between the two sides marks each pair:

- **=**: No difference found.

- **|**: The data differs: the size or contents of a file, the target of a
  symlink, or the number of a device.

- **~**: The attributes differ: the mode or owner.

- **#**: The modification time differs, if compared (see **--compare**).

- **\***: More than one of the above differs.

- **?**: Not verified: a side could not be read, or, in quick mode, the size is
  the same but the modification time is not, or isn't recorded.

- **-**, **+**: Present on the left, or the right, side only.

- **!**: Different entry types, such as a file opposite a directory or a
  symlink.

A difference is only found in what **--compare** compares. A directory present
on both sides is marked by its own mode, owner and modification time alone:
**~**, **#** or **\*** if they differ, **?** if a side could not be listed, and
**=** otherwise, even when entries below it differ, or their number does.
Diffs-only mode keeps it all the same when something below it differs. Contents
that could not be read don't count: a file whose mode differs and whose contents
could not be read is marked **~**.

A pair not compared yet has no mark. Each mark but **=** and **\*** has a style
of its own (see [BINATE_COLORS](#environment)). **\*** takes that of the most
significant difference it stands for: data, then attributes, then modification
time. In the tree view, names take their mark's colour, never bold. Identical
entries and entries not yet compared use the normal text colour, directory names
included. A difference with a file or symlink on either side shows its name and
mark in the bright version of the mark's ANSI colour, which drops its bold. A
directory's mark and the **dir** type are not bold either. Other marks and types
keep their styles, so by default the **link**, **char**, **bdev** and **sock**
types, and the **file** type of an executable, are bold, as are **#** and a
**!** between two types that are neither files, symlinks nor directories. Rows
use the terminal's background. The selected row keeps its highlight.

## Tree view

The tree view pairs entries by name, with a row for each pair. An entry found in
only one tree has a blank cell opposite it. A box surrounds each tree, with its
root path in the title: home becomes **~**, and long paths lose their middle to
fit. In each row, the type precedes the escaped name (see [Showing text
safely](#showing-text-safely)), as **dir │ ▾ src/**. The types are **file**,
**dir**, **link** (symlink), **pipe** (FIFO), **char** and **bdev** (character
and block device), **sock** (socket), **sub** (a git submodule, see [Git](#git))
and **?** (one that could not be read), in the colours **ls** gives them by
default, an executable file in green. A directory has a **▸** or **▾** before
its name and a **/** after it. A symlink shows its target after **->**, and a
submodule the first 12 digits of its commit after **@**, or **(no commits)** for
a repository in the work tree with none yet. A disk image's partition shows its
type, dimmed, after its name, as **p1  EFI System** (see [Disk
images](#disk-images)). In a git work tree, the letters of
each entry's status come before the type (see [Status](#status)). The mark (see
[Marks](#marks)) is shown once per row, in a column of its own between the two
boxes. The bottom border of each box shows the selected row and the number of
rows shown, as **3/12**.

Once the initial scan finishes, all directories expand, including one-sided
ones. Identical entries start hidden. Directories with differences below them
stay shown. **\*** shows or hides them.

The bottom of each box is a panel describing the selected entry on that side,
read again after a rescan or an edit (see [Panels](#panels)). On a tall enough
terminal, a preview above the panels shows the first changes of a pair of files
whose contents differ, or of a file on one side only (see [Preview](#preview)).
The status bar counts the pairs of the whole tree, each count in brackets and in
the colour of its mark, leaving out those that are zero, as **[23523 items
total] [23500 identical] [3 left] [5 right] [5 type] [4 contents] [2 attrs] [30
mtime]**, then **unverified** and **pending**, and for a git work tree
**staged**, **unstaged**, **untracked** and **unmerged** (see
[Status](#status)). The total counts each pair once, except directories present
on both sides and nonempty one-sided directories, whose contents are counted
instead. Each kind of difference counts the pairs that differ in it, so a pair
that differs in more than one counts under each, and a directory on both sides
counts under its own attributes. While a scan runs, a centered white-on-blue box
replaces the status bar. Beside a spinner, it shows the number of entries read
so far, the elapsed time, and the directory or file being read, relative to the
roots. Entries are counted as they are read. The total is unknown until the scan
finishes, so no percentage is shown. Short terminals leave out the path. Tree
rows and entry panels are drawn once the scan finishes, when the box disappears
and the status bar returns. Rescanning shows the box again and keeps the
selection and expansion by path.

- **j**, **Down** / **k**, **Up**: Move the selection down or up.

- **PgDn**, **Ctrl+f** / **PgUp**, **Ctrl+b**: Move the selection by a screen.

- **Home**, **gg** / **End**, **G**: Move to the first or last row.

- **l**, **Right**: Expand the selected directory. On a filter result, leave
  the filter and show the entry in the tree. **F** opens the filter bar with
  the same text again.

- **L** (Shift+l), **Shift+Right**: Expand the selected directory and every
  directory below it, including one-sided ones, even if the selected directory
  is already expanded. Other directories keep their expansion. Unavailable while
  a filter is applied.

- **h**, **Left**: Collapse the selected directory, or if it is collapsed or not
  a directory, select its parent.

- **H** (Shift+h), **Shift+Left**: Collapse the selected directory and every
  directory below it, so expanding it again shows one level. On a file, do so
  for the directory holding it and select that directory. Other directories keep
  their expansion. Unavailable while a filter is applied.

- **+**, **=** / **-**: Expand every directory, one-sided ones included, or
  collapse every directory. Unavailable while a filter is applied.

- **\***: Show or hide identical entries. A hidden selection moves to its
  nearest shown parent, and returns when shown again unless the selection moved.
  While a filter is applied, it switches the filter between all and diffs-only
  mode instead (see Filter).

- **n**, **Shift+Down** / **N**, **Shift+Up**: Select the next or previous
  difference in tree order, expanding the directories above it, and wrapping
  around at the end. Unverified entries are not stops, and a directory on both
  sides is one only if its own attributes differ. Without a filter, a one-sided
  directory, or one opposite another type, is one stop, not one per entry in it.
  While a filter is applied, only the rows it lists are stops. While searching,
  **n** and **N** go between matches instead (see [Search](#search)).

- **Enter**: Open the menu of actions available for the selected entry (see
  [Menu](#menu)).

- **F**: Filter by name (see [Filter](#filter)).

- **/**: Search the names (see [Search](#search)).

- **c**: Choose what to compare (see [Compare](#compare)).

- **r**: Scan again, comparing what is chosen. A running scan is cancelled.

- **Esc**: Close an action's result, or else end a search, or else clear an
  applied filter, or else, in a commit's trees or a comparison opened with
  **Open**, go back to the view they were opened from.

### Panels

Below a line across each box, a panel shows the entry on that side, one field
per row:

- **path**: the full path, from the root made absolute, with home as **~**,
  shortened in the middle when long, and escaped. It is a hyperlink (OSC 8) to
  the full path, for terminals that support them, quoted for the shell (see
  [Showing text safely](#showing-text-safely)) rather than as a **file://** URL,
  as **'/home/al/it'\''s here'**, to paste into a command line. A side without
  the entry has its path dimmed, and no link. A side in a git revision has the
  path git names it by, as **main:src/a.c**: the part after the colon links to
  the entry's path from the top of the repository, as **'src/a.c'**, as git
  commands take it. When shortened, the revision is kept whole. A revision
  naming a tree or blob not through a commit, as **main^{tree}**, whose place in
  the repository isn't known, has no link.
- **type**: as in the tree, with a symlink's target after **→** and a device's
  major and minor number.
- **size**: in bytes, from 1 KiB also in binary units, as **4300 (4.2 KiB)**.
  For a directory, the number of entries the scan found.
- Additional details recorded by the input format, such as a partition's type
  and start. The panels mark differences in these fields. A partition's panel
  ends with these details (see [Disk images](#disk-images)).
- **mode**: the permission bits in octal, with setuid, setgid and sticky.
- **owner**: user and group, by name where **/etc/passwd** and **/etc/group**
  name them, then by number.
- **links**, **inode**: the number of hard links, and the inode number.
- **mtime**, **ctime**, **atime**, **btime**: the times of the last
  modification, status change and access, and of creation, in local time to the
  second, or **—** where the file system doesn't record one.

A work tree compared with a git revision shows the path, type, size, mode and
mtime, leaving out the owner, links, inode and other times, which Git neither
records nor compares. After the path, a **git** row says the entry's status in
words, as **modified, not staged** or **added, staged, then modified, not
staged**, **modified, partly staged** for **MM**, and **deleted** for **DD** on
a path without a merge conflict (see [Status](#status)). A Git revision shows
the path, type, size and mode. If the revision names a commit, **binate** looks
up the commit that last changed the entry in the background and displays its
details.

- **commit**: its object name.
- **author**: who made the change, by name and email, as **git show** shows it.
- **authored**, **committed**: when its author made the change, and when it was
  committed, in local time to the second.

Where they differ from the other side's, or the other side has none, they take
the colour of the entry in the tree, as **|** for a file whose contents differ,
or **-** for one on the left only.

Fields that differ between two sides that could be read are marked between the
panels with the tree's marks, and their values take the mark's colour on both
sides: **|** for a regular file's size, or a symlink's target or a device's
number in the type, **~** for the mode and owner, **#** for the mtime, and **!**
for one type opposite another, which then leaves the size unmarked. A
directory's number of entries, and a symlink's size, which is its target's
length, are not marked. A difference in entry type is always marked. Other
fields are marked only when chosen for comparison (see **--compare** and
[Compare](#compare)). The diff view's panels follow the tree's comparison
settings. The mtime is compared to the
nanosecond, as in the tree: two that differ within the same second show as much
of the fraction as tells them apart, as **14:10:00.4** and **14:10:00.5**. The
more recent one is marked **(newer)**, unless the other side is in a git
revision, which records no mtime, or the sides are compared as git compares
them, as a work tree with a directory, where the tree compares no mtimes. The
inode and the other times differ between almost any two trees, and are not
marked. A side with no entry says **missing**, and one that can't be read says
why. An entry the scan could not read fully starts with an **error** row, as
**error │ permission denied**, and the other side's rows move down with it, so
the fields stay side by side.

The panels are read in the background, without following symlinks, so a slow
file system doesn't hold the screen. They show **…** meanwhile. A box keeps at
least 5 rows for the tree above its panel, which grows to 11 rows on a tall
enough terminal. On a shorter one there is no panel, and the status bar shows
what could not be read of the selected entry instead, as **failed reading the
left side (permission denied)**.

### Preview

On a tall enough terminal, the tree gives some of its rows to a preview, between
lines above the panels. When the selected entry is a pair of files whose
contents differ, or a file on one side only, it shows the entry's first changes,
as the diff view shows them, with one unchanged line around each change and the
unchanged lines before the first left out. It doesn't scroll: when more changes
are left out, its last row says **more changes, Enter d shows all** on both
sides, or **Enter d shows all** in narrower panes, as **Enter** opens the menu,
where **d** opens the diff view. A side that can't be shown says why in its
pane, as the diff view does (see [Diff view](#diff-view)). For any other entry
it says why, dimmed and centered between dots on both sides, as **··· contents
identical ···**, **··· contents not verified ···** or **··· directories have no
preview ···**: its rows stay, so the tree keeps its height as the selection
moves. The preview takes a third of the tree's rows, from 3 to 8, and only while
the tree keeps at least 10, so a terminal needs about 31 rows for it. Like the
panels, the files are read in the background, showing **…** meanwhile, and again
after a rescan or an edit.

### Compare

**c** opens a popup, in the style of the Edit popup, listing what the tree
compares, **--compare** at first:

    [x]  left      entries on the left only (-)
    [x]  right     entries on the right only (+)
    [x]  type      entries of different types (!)
    [x]  content   files' size and contents
    [x]  target    symlinks' targets
    [x]  device    devices' numbers
    [x]  mode      permission bits
    [x]  owner     user and group
    [ ]  mtime     modification time

**j**, **k** and the other keys that move through Help move the selection.
**Space** or **Enter** changes the selected row. Each row also has a letter of
its own, highlighted in its name, that selects and changes it at once: **l**
left, **r** right, **y** type, **c** content, **a** target, **d** device, **m**
mode, **o** owner and **t** mtime. **\*** turns them all off if any is on, and
all on if none is, as the popup's last line says. **Esc** closes the popup.
Other keys are ignored. Started with **-q**, the **content** row shows **[q]**.
Changing it leaves quick mode for good, reading the contents in full, as quick
mode only saves reading at startup.

Each change applies at once: the scan keeps what it read of each entry, its
size, mode, owner, times, a symlink's target, a device's number, and the result
of comparing a pair of files' contents, so the tree is compared again without
reading anything, and the marks, colours, panels, counts, diffs-only mode and
difference jumps follow. Only contents the scan never read, as when it started
without them or in quick mode, need a new scan, which starts by itself, keeping
the expanded directories and the selection. A change while a scan runs also
starts it again. The status bar says why a new scan started. **r** scans again
with what is chosen.

### Menu

Press **Enter** to see the actions available for the selected entry. The menu
uses the style of the Compare popup. Its title is the entry's path, shortened
in the middle if it is wider than the rows. The example shows all the rows in
order.

    ┌──────────────────────────────────────────────┐
    │  images/rootfs.tar                           │
    ├──────────────────────────────────────────────┤
    │  Diff       Compare files in the diff view   │
    │  Edit       Edit file in external editor     │
    │  Open       Open as a comparison of its own  │
    │  Extract    Copy data to external directory  │
    ├──────────────────────────────────────────────┤
    │  Git     ›  Inspect last commit              │
    │  Actions ›  Other actions, checksums         │
    ├──────────────────────────────────────────────┤
    │  Enter or a key chooses, Esc closes          │
    └──────────────────────────────────────────────┘

Each row's name is in bold, with the letter of its key highlighted, the first
one in the name regardless of case, as the **D** of **Diff**. The letter takes
**quitkey**, yellow, or is underlined without colour (see
[Environment](#environment)). A name that lacks its key is followed by it in
parentheses. **Git** and **Actions** open submenus, which the **›** after their
names marks, and a rule sets them apart from the rows above. The descriptions
are dimmed for the names to stand out, except on the selected row. The menu
leaves out a row that can't be run.

**Diff** opens the diff view on a pair of files, or on a file present on one
side only, against an empty side (see [Diff view](#diff-view)). **Edit** edits
the entry (see [Editing](#editing)), **Open** opens a directory or an archive as
a comparison of its own (see [Opening](#opening)), and **Extract** copies the
entry into the extract directory (see [Extracting](#extracting)). **Git** and
**Actions** open submenus, described below. When a single side is shown on its
own, **View** (**v**) shows the file in the file view (see
[Spectate](#spectate)).

A row that can't apply to the entry is left out, as **Diff** on a symlink,
**Edit** when no editor is set, or **Extract** while extraction is off.
The menu says **Edit (read-only)** when the editor can only open copies (see
[Editing](#editing)).
**Diff** needs a regular file on a side, and an entry on neither side, shown in
git mode only for its status, as a directory whose deletion is staged, has
none. The rows shown keep this order. When no row applies, as on a pair of
symlinks while extraction is off, no menu opens, and the status bar says
**nothing can be done with this entry**.

The menu selects **Open** if either side is a directory or a detected archive.
For other entries it selects **Diff** or **View** if offered, with **Edit** as
the fallback. If none of these defaults applies, the menu opens with no row
selected.

When you press **Enter**, binate reads the first bytes of each regular file in
the background to check whether it is an archive. A file opposite a directory
is read too, for the popup that **Open** shows to choose a default side (see
[Opening](#opening)). When neither side is a directory and the check rules out
each regular file as an archive, the menu omits **Open**. If the check fails,
**Open** stays available, and opening that file says why it fails, for example
when it can't be read or a compressed stream exceeds **BINATE_DICT_LIMIT** (see
[Environment](#environment)). If the check takes a moment, the status bar says
**checking whether it is an archive…**. **Esc**, **Ctrl+c** and **Ctrl+z** stop
it without opening the menu. **Ctrl+c** then asks to quit and **Ctrl+z**
suspends, as usual. Other keys pressed meanwhile are kept, and the menu handles
them once it opens. **Enter** then **d**, typed quickly, opens the diff view.

In the diff view, **Enter** opens the same menu on the files shown, without
**Diff**, as they are shown already. It selects **Open** on an archive, and
otherwise **Edit** if a side can be edited. Its rows work there, over the diff
view. Editing a file in place reads the files again afterwards, **Open** goes
back to the diff view on **Esc**, and an action's result replaces the panels.
The menu acts on the files shown even when the tree no longer shows their
entry, as when an edit makes them identical.

**j**, **k** and the other keys that move through Help move the selection. With
no row selected, **j** or **Down** selects the first row and **k** or **Up** the
last. On a terminal too short for the whole menu, the first row is shown even
while no row is selected, with the title scrolled out of view. **Enter** runs
the selected row and has no effect until you select one. A row's key runs it
at once. When **Git** is shown, **g** opens its submenu. With no **Git** row,
**gg** moves to the first row. **Home** also moves to the first row. **Esc**
closes the menu. The entry can change while the menu is open, as when the scan
finds it identical and hides it. A row chosen then runs only if the entry is
still selected and the row still applies to it. Otherwise the menu closes, and
the status bar says **the entry is no longer shown** or **that can no longer be
done with this entry**. The popups that ask which sides to open or to extract
check the same when a side is chosen.

**a** opens the Actions submenu, titled **Actions**, listing actions to run on
the selected entry. The key of each is the digit highlighted in its name:

    SHA-256  Checksum of each side
    SHA-384  Checksum of each side
    SHA-512  Checksum of each side

The **Git** submenu lists the commit actions for the entry (see
[Commits](#commits)):

    Diff     Compare trees before and after commit
    Message  Show commit message, as git show
    Stat     List changed files, as git show --stat

**Git** appears when either side has a commit for the entry, including when that
side was given as a **git:** input. It also appears while the commit lookup is
in progress. Choosing a commit action during the lookup shows **still finding
the commit that last changed it**. The menu leaves **Actions** out for an entry
no checksum applies to, as a directory. A submenu opens with its first row
selected, and its keys work as the menu's do. **Esc** goes back to the menu, its
selection kept.

An action's result replaces the preview, below a divider titled with the
action's name, or, on a terminal too short for the preview, the panels. In the
diff view, it replaces the panels. On one
too short for either, the status bar says so, as
**SHA-256 needs a taller terminal**. A checksum is shown in hexadecimal, broken
into lines of the pane's width, and a side whose file is missing or not a
regular file says so instead. Reading shows **reading… 45%**, in the background,
so the tree stays usable. Once both sides are done, the mark between them is
**=** if the sums are the same, and **|** if they differ. A file that can't be
read says why, in red. Files are opened as the scan opens them: a symlink is not
followed, and only a regular file is read.

Each sum is a hyperlink (OSC 8), for terminals that support them, whose target
is the line **sha256sum**(1), **sha384sum**(1) or **sha512sum**(1) prints for
the file, with its path from its side's root, as **9f86d081… a/b/file**. Copying
the link gives a line to paste into a **SHA256SUMS** file, or to check with
**sha256sum -c** in either root. As GNU coreutils does, a name holding a
backslash, newline or carriage return has them escaped as **\\**, **\n** and
**\r**, and the line starts with a backslash. A name that is not valid UTF-8, or
holds another control character, as a tab, gets no link (see [Showing text
safely](#showing-text-safely)).

The result stays until **Esc**, until the selection moves, or until the entry
may have changed, as after an edit or a rescan. In the diff view, **Esc** closes
it before going back to the tree. Each of these stops a checksum
still being read.

A finished checksum is kept, in memory, until **binate** exits, and shown at
once when asked for again while the file is unchanged: the same device, inode,
size, mtime and ctime, to the nanosecond. Any write changes the ctime, which
can't be set back, so a changed file is read again. Since file systems record
times at a clock tick's resolution, a file that changed less than 2 seconds
before it was read is not kept, as a same-sized rewrite within the same tick
would keep its times. Neither is a sum of a file that changed while it was read,
or of one that was not the file found at the path, as when a directory above it
was swapped while it was opened, nor one that failed or was stopped. Up to
10,000 sums are kept, dropping the least recently used.

### Filter

**F** opens the filter bar at the bottom, white on blue and starting with
**Filter (all, regex):** or, in diffs-only mode, **Filter (diffs, regex):**. The
rows it matches are listed flat, each as **parent › name**: every entry of the
whole tree whose name matches the query, ignoring case, including hidden
identical entries. In diffs-only mode, entries found identical are left out,
while unverified entries remain shown. **\*** switches the applied filter
between the two modes. An empty query lists every remaining entry. While a
filter is applied, the status bar names it, as **[filter (diffs): name]**.

The query is a regular expression in Go's RE2 syntax, matched anywhere in the
name unless anchored with **^** or **$**. **Ctrl+r** switches to literal text,
shown as **literal** in place of **regex**, and back. While the expression is
invalid the label says **invalid regex**, and **Enter** does nothing. The bar
opens in the mode last applied. In the status bar, only literal text is marked,
as **[filter (all, literal): name]**.

The filter bar captures typing: printable keys add to the query, including those
that normally control the tree.

- **Left**, **Ctrl+b** / **Right**, **Ctrl+f**: Move the cursor by a character.

- **Home**, **Ctrl+a** / **End**, **Ctrl+e**: Move the cursor to the start or
  the end.

- **Alt+b** / **Alt+f**: Move the cursor to the start of the word, or of the one
  before, or to the end of the word, or of the next one. As in bash, a word is a
  run of letters and digits.

- **Backspace** / **Delete**, **Ctrl+d**: Delete the character before or at the
  cursor.

- **Alt+Backspace** / **Alt+d**: Delete back to the start of the word, or on to
  its end.

- **Ctrl+u** / **Ctrl+k**: Delete everything before the cursor, or from it to
  the end.

- **Tab**: Switch between all entries and diffs-only mode.

- **Ctrl+r**: Switch between a regular expression and literal text.

- **Up**, **Ctrl+p** / **Down**, **Ctrl+n**: Recall the previous or next query
  applied in this bar, with its mode, as in bash; past the newest, the query
  being typed returns. Queries the same as the one shown are skipped, and empty
  ones are not kept. The filter and search bars each have their own history of
  up to 100 queries, kept until binate exits.

- **Enter**: Apply the query and the mode together.

- **Esc**: Close the bar, keeping the filter as it was.

### Search

**/** opens the search bar at the bottom, white on blue and starting with
**Search (regex):**, with the same keys for editing as the filter bar but
**Tab**, and the same regular expressions, or with **Ctrl+r** literal text.
**Enter** selects the next entry after the selection, in tree order, whose name
matches the query, ignoring case, wrapping around at the end, and expands the
directories above it. **Esc** closes the bar instead. Entries inside collapsed
directories are searched too, but not identical entries while they are hidden
(see **\*** above), and while a filter is applied, only its results.

While searching, the status bar shows the query, as **[search: name]**, or
**[search (literal): name]**, and these keys go from match to match, wrapping
around at the end with a note in the status bar:

- **n** / **N**: Select the next or previous match.

**Esc** ends the search, and **n** and **N** jump between differences again.
**Shift+Down** and **Shift+Up** jump between differences throughout. A search
with an empty query ends searching too.

### Opening

**Open** in the menu, **o**, opens the selected entry as a comparison of its
own, in place of the tree (see [Menu](#menu)). A directory opens as itself. A
regular file is read as an archive of any format **imaginate** tells by its
start (see [Imaginate](#imaginate)). A side not opened keeps the whole tree it
had, which is then compared with what was opened on the other side. **Esc** goes
back to the tree it was opened from, with the same entry selected, or to the
diff view when opened from its menu.

If both sides have a directory or a regular file, a popup titled **Select sides
to open** asks which to open. **o** opens both, as does **Enter** on the first
row. The first row is selected by default. If the archive check rules out a
file or fails, the popup selects the other side alone when it is a directory
or an archive. **h** or **Left** opens the left side, **l** or **Right** opens
the right side, and **Esc** closes the popup. If only one side has a directory
or a regular file, **Open** tries that side at once. Symlinks, special files and
missing sides are ineligible. A directory on disk replaced by a symlink since
the scan doesn't open either.

If a recheck finds a type change before you choose **Open**, the menu discards
its earlier archive check for that side. If a file's contents change while the
menu or this popup is open and the file stays regular, the default can still
reflect the earlier check. Reopen the entry menu to check the file again.

Opening lines up what the sides given don't. Two release tarballs often hold a
directory named after each version, as **app-1.0/** and **app-1.1/**, on rows of
their own. Open **app-1.0/** on the left, then **app-1.1/** on the right, to
compare the two releases directly. An archive stored inside one given opens on
its side alone, to be compared with an extracted copy given on the other side.
Whatever is opened can be opened in turn, as a zip archive inside a tar archive
inside another. The same can be given on the command line, after the archive and
a colon (see [Inputs](#inputs)).

An archive is read as one given is (see [Reading archives](#reading-archives)),
with the loading box showing how far. **Esc** stops reading and goes back. A
file of an archive is read from where its contents are stored, and a file in a
git revision as a stream, its start kept to tell its format, as a pipe's is. If
reading fails, a box titled **Unable to read the left side** or **Unable to read
the right side** says why, as for a file that is no archive of those formats,
and closing it goes back to the tree or the diff view.

File contents copied when an archive is opened are appended to that side's
temporary file and stay there until **binate** exits. Disk partitions, FAT
files and most ISO 9660 files are read directly from their images
(see [Disk images](#disk-images), [FAT file systems](#fat-file-systems) and
[ISO 9660 images](#iso-9660-images)). Opening the archive again on either side
reuses the previous read unless the file has changed. Changes are detected
by its size, modification time or, in a git revision or the index, its blob.
For files on disk, **binate** also checks the inode and change time, since
**cp -p** can preserve a file's size and modification time. For an archive
read directly from a partition, **binate**
also checks the disk image's device, inode and change time. Rereading an outer
archive also invalidates cached archives inside it. A failed or canceled read
frees the space it used. Each side, **/dev/null** too, as a commit's
trees may put a revision in its place, creates its temporary file at the start,
before Landlock applies, as the restricted process can't create one later. If
that fails, opening an archive on that side says why, while the rest of
**binate** works as before.

The comparison opened compares what the tree did, as chosen with **c**, and also
what the tree was asked to compare but its sides didn't record, as owners and
times between two archives opened from git revisions. A tree comparing nothing,
as with **--compare none** or with everything turned off with **c**, opens
comparisons comparing nothing. An archive opened opposite a side of git has the
modes git records, as one given has (see
[Tar entries and metadata](#tar-entries-and-metadata)). Files in a directory
opened on disk can be edited, as in the tree it was opened from, and a file
edited is compared again in that tree too, as in each it was opened from in
turn. The header above the boxes still says what the sides given are.

### Extracting

Extraction copies the selected entry from a comparison side into the session
directory. By default, **binate** creates that directory at startup in
**TMPDIR**, or in **/tmp** when that is unset or empty, and names it after the
start time as **binate-**_yymmdd_**.**_HHMMSS_**-**_XXXXXX_, for example
**binate-261207.143012-k3Xq9Z**. The last six characters are random and keep
sessions started in the same second apart. The name doesn't reveal the inputs,
as other users can list **/tmp**. The directory is private. **/tmp** is often a
tmpfs that is cleared at boot, and systemd-tmpfiles may remove old files from
it. Move anything you want to keep. If the default directory can't be created,
**binate** warns and starts with extraction off, and the menu leaves **Extract**
out.

On exit, **binate** removes an empty session directory. If it contains
extracted entries, **binate** prints the directory's current path after
restoring the terminal, even if the directory or its parent was renamed.
The printed path resolves symlinks and escapes control characters.

To extract somewhere else, point **--extract-dir** or **BINATE_EXTRACT_DIR** at
an existing directory. An empty value turns extraction off. In that directory,
**binate** creates the session directory under _left_**@**_right_, or under
_side_**@** for **spectate**. Each side's name comes from the
last path component of its argument, with any backend prefix removed. The work
tree, index and empty side use **worktree**, **index** and **null**. For an
archive selector such as **a.tar:app**, **binate** uses the last component of
the cleaned selector, **app** in this example. It encodes colons in that
component because the session directory is created before the archive is read.
An archive read directly from **/dev/fd/**_N_, as in process substitution, uses
**fd:**_N_ when no inner path is selected.

Letters, digits and **\_.~%+-** are kept as written. Other bytes are encoded
as **=** and two hex digits, as **fork@main** becomes **fork=40main**. Each
side's name is limited to 120 bytes. The colon in **fd:**_N_ stays literal,
which gives descriptor inputs distinct names from paths. The session directory
uses the start time to the millisecond, for example **261126.143012.123**.
If that name is taken, **binate** tries the next millisecond. It creates the
comparison and session directories with private permissions and refuses
symlinks at either path. On exit it removes the session directory if empty,
then removes the comparison directory if empty. Startup retries if another
session removes the comparison directory. A session can't read what earlier
sessions extracted, unless it is under an input it is allowed to read (see
[Landlock](#landlock)).

Choose **Extract** in the menu, **x** (see [Menu](#menu)). If both sides have a
directory, file or symlink at the selected path, press **x** for both, **h** for
the left or **l** for the right. The Extract box asks for a destination for each
chosen side, starting on the left. It shows the source path and proposes
**left/**_name_ or **right/**_name_, or just _name_ for **spectate**, which you
can edit with the filter bar's editing keys. The proposed name preserves the
original filename bytes and shows invalid UTF-8 bytes as escapes such as
**\xff**. Press **Enter** to accept the name or **Esc** to cancel.

Choose a relative path inside the session directory, with no symlink among
its parent directories. When extracting both sides, choose distinct
destinations that do not contain one another. If a destination already exists,
press **y** to confirm replacing it and everything it contains. Press **n**
or **Esc** to return to editing the name. The box wraps paths and shortens
the source path when space is tight to make room for the destination and
overwrite warning.

The box estimates the total size, then shows a progress bar, the bytes copied
and the current file. **Esc** stops extraction and removes the output from
that operation, including output already written for the first side and any
parent directories created for either side. Quitting with **Ctrl+c** or
receiving a signal that ends **binate** also stops the extraction and removes
its output. The summary shows each destination, its entry and byte counts, the
number of entries skipped, the session directory and elapsed time. When both
sides are extracted, it also shows combined totals. Press any key to close it.

**binate** stages each side next to its destination under a temporary name
such as **.binate-**_hex_. It moves the result into place once copying for
that side finishes. A write error, cancellation before the move or an
extraction with no output leaves the previous destination in place. A
completed replacement discards the previous output, even if you then cancel
the second side.

Extraction skips unreadable files. If a directory listing fails, extraction
copies the entries already listed and reports the listing error. When the
listing returns no entries, extraction creates an empty directory. This
output can replace a previous extraction. If the selected file is unreadable,
**binate** also removes any parent directories it created for that
destination. The box counts read errors as they occur. The summary shows
the count in its title and for each side, and lists the first five paths and
their errors. A write error stops the extraction and removes the partial
output for that side. If the other side has already finished, its output
stays in place, and the **Unable to extract** popup gives its path.

When copying a directory, **binate** extracts files, directories and symlinks
recursively. It skips devices, FIFOs, sockets and git submodules and shows the
number skipped. Extracted entries keep their permissions subject to the umask,
with the setuid, setgid and sticky bits cleared. Work tree entries use the
permissions of their files, not git's modes. An archive entry with no recorded
mode gets **0644** for a file or **0755** for a directory, subject to the umask.
Modification times are preserved where the source records them, which git
doesn't. Extraction does not preserve ownership.

The tree leaves out the session directory when a compared directory contains
it, as when **TMPDIR** is inside an input, and it never shows as a difference.
Creating the session directory still changes the modification time of
**TMPDIR** itself. With **TMPDIR** inside an input, that directory can then
show as an **mtime** difference under **--compare=+mtime**. Point **TMPDIR**
or **--extract-dir** outside the inputs to avoid it.
When extracting a directory that contains the session directory, **binate**
skips the session directory. It also excludes the session directory and its
contents as extraction sources. If that leaves neither side eligible, the
menu leaves **Extract** out.

## Diff view

The diff view shows two files side by side, each in a box titled with its path
after a dimmed **(viewing)**, which distinguishes the diff view from the tree
view. Where the whole path doesn't fit after it, it is shortened to **(v)**
first, and then the path in the middle, but never left out. The lines have line
numbers, and a mark between the boxes: blank for an unchanged line, **|** for a
changed line, and **-** or **+** for a line on one side only. As in the tree,
the marks have their colours. A marked line has a faint background by side, as
in **git diff**, red on the left and green on the right, and the cell opposite a
line on one side only has none. Changed text inside a changed line has a
stronger one. It opens from **Diff** in the tree's menu (see [Menu](#menu)).

It shows UTF-8 encoded text of up to 10 MiB per side. A side that is not valid
UTF-8, such as a binary file, or is larger, does not open: the tree stays, and a
red box titled **Unable to open** says why, as
**Only UTF-8 encoded text files can be opened (the left side is not).**, wrapped
at 80 columns, or narrower on a narrower terminal, until a key closes it. When
the sides fail differently, the box lists each side's reason on its own line,
starting with **-**. The tree's menu offers **Diff** only when each side is a
regular file or missing, and leaves it out for symlinks and special entries.
Once open, as after an edit, each side that can't be shown says why in its own
box instead, in red, as **Unable to show data that is not UTF-8 encoded.**, and
the box of a side that could be says which side couldn't, as **Unable to compare
files due to an error on the left side.**

Lines are compared with an anchored diff: lines that appear once on each side
anchor the matching regions, so unrelated blank lines and closing braces are not
paired up. In each changed block, lines are paired as changed in order, and the
lines left over on the longer side are shown as one-sided. Inside a changed
pair, words, runs of spaces and other single characters are compared, and those
that differ are highlighted. A line longer than 10,000 characters, such as a
minified file on one line, is highlighted whole instead, since comparing it
would take too long.

Below the text, panels describe the two files as in the tree view (see
[Panels](#panels)), read again after an edit. An action's result from the menu
replaces them until **Esc** (see [Menu](#menu)).

Text is shown escaped (see [Showing text safely](#showing-text-safely)), with
tabs expanded to 4 columns. The status bar counts the lines changed, and on the
left or right only, as the tree's (**[1 changed] [2 right]**), then the scroll
position. A file that uses CR+LF throughout is marked **CRLF** in the status
bar. If only the line ends differ, the status bar says so. A last line without a
line feed differs from the same line with one.

By default, only changes are shown, with 3 lines of context (see **-U**). Each
run of lines left out is shown as one separator line. If there are no changed
lines, the whole file is shown.

- **j**, **Down** / **k**, **Up**: Scroll down or up.

- **PgDn**, **Ctrl+f** / **PgUp**, **Ctrl+b**: Scroll by a screen.

- **Home**, **gg** / **End**, **G**: Go to the start or end.

- **Left** / **Right**: Scroll sideways, when wrap is off.

- **n**, **Shift+Down** / **N**, **Shift+Up**: Go to the next or previous block
  of changes.

- **w**: Wrap long lines, or not (the default). A wide character that would
  cross the edge starts the next line.

- **f**: Show the full files, or only the changes with context.

- **Enter**: Open the menu of the files shown, as in the tree but without
  **Diff**, to edit them, open them as a comparison of their own, extract them,
  or run an action on them (see [Menu](#menu)).

- **Esc**: Close an action's result, or else go back to the tree.

## Editing

Choose **Edit** (**e**) from the menu to open one side of the selected entry or
one of the files shown in the diff view in an external editor (see
[Menu](#menu)). The editor is **VISUAL**, or else **EDITOR** (see
[Environment](#environment)).

A regular file in an archive, including a nested archive, or on a Git side
opens as a read-only temporary copy. For a revision or the index, the copy
contains the recorded blob. For a work tree side, it contains the bytes
**binate** reads for that side, which may come from the index. Regular files
on a directory side can be edited in place, including when that directory
is inside a work tree. A file that changes size while it is copied, or a Git
object that fails its checksum, opens no editor and shows an error instead.

The menu says **Edit (read-only)** if it can only offer copies. The picker
marks each side that opens as a copy **(read-only)**. **binate** discards the
copy and any saves to it when the editor exits. This works with extraction
turned off.
An editor that returns at once and keeps running in the background, as
**gvim** without **-f**, finds the copy already removed. Tell it to wait, as
**git** requires for commit messages.

While the copy is being prepared, the progress box shows how many bytes have
been copied. **Esc** cancels the copy and returns to the current view.
**Ctrl+c** cancels the copy and opens the quit prompt.

A box like Help, titled **Select side to edit**, lists the paths of the sides
that can be edited after their keys (home as **~**, shortened in the middle when
long, escaped), with the first one selected. **h** or **Left** opens the left
file at once, and **l** or **Right** the right one. **j**, **k**, **Down**,
**Up** and the other keys that move through Help move the selection, and
**Enter** or **Space** opens the selected file. **Esc** or **e** closes the box
without editing, and other keys are ignored meanwhile. A side can be edited only
if it is an existing regular file. Directories, missing sides, symlinks, and
**/dev/null** cannot be edited. If only one side can be edited, the box lists
it and shows a dimmed explanation for the unavailable side. The unavailable
side's key does nothing. The menu leaves **Edit** out when neither side can
be edited or no editor is set. If the editor fails to start or exits with an
error status, a red box titled **Failed to edit** says why. Any key that doesn't
scroll it closes it, without acting on the screen behind. **Ctrl+c** closes it
and asks to quit.

The editor is run by the unrestricted parent (see [Process
structure](#process-structure)), attached to the terminal, and runs without
Landlock. To edit in place, the child sends the parent which side to edit
and the path relative to that side's root. The parent opens that path beneath
the root with **openat2**(2) or, where that isn't possible, one name at a time,
without following symlinks or **..** out of it, and refuses anything but a
regular file. The editor starts in the file's directory, the very one the
parent opened, and is given only the file's name, as **./name**.

Once the editor exits, the file is read again by path, whether or not the
editor's exit status says it changed anything, so an editor that saves by
renaming a new file over the old one is followed. In the diff view, both sides
are read again and compared, keeping the view near the same line. A missing side
that the editor created is read too (or, if it can't be told whether it is
there, the error shown), and a file that is now gone, or no longer UTF-8 within
the size limit, shows that instead of its old contents. In the tree, the entry
is compared again in the scan's mode, after a running scan finishes, and its
mark and those of the directories above it follow: it may become identical,
different, unverified, or one-sided if the file was deleted. Where one side's
directory is inside the other's, as when comparing **base** with **base/a**, the
other side's entry that is the same file is compared again too, also where a
side is named through a symlink.

The editor is not restricted, and follows symlinks like any program, each time
it opens or saves the file. Starting it in the directory the parent checked
means a directory on the way, replaced by a symlink while you edit, can't lead
it out of the tree. The file itself can still be: if someone else who can write
to its directory replaces it with a symlink while you edit, the editor follows
it, and may save outside the tree. Only edit a file in a directory others can
write to if you trust them.

## Keys

**?** shows the keys of the current screen, over it, in columns, with the first
row selected. **j**, **k**, **Down**, **Up**, **Ctrl+f**, **PgDn**, **Ctrl+b**,
**PgUp**, **gg**, **Home**, **G** and **End** move the selection, scrolling as
needed, and any other key closes it, without acting on the screen behind. The
selection only marks a row. The same keys scroll a popup of an error or of
warnings that doesn't fit the screen. An arrow on its border shows that there is
more text above or below, and any other key closes it. These keys work
everywhere:

- **Ctrl+c**: Quit, once confirmed.

Quitting asks first, as **dialog**(1) does: "Are you sure you want to exit?",
with two buttons, **Exit** and **Cancel**, the second focused. **x**, **X** or a
second **Ctrl+c** quits. **Left** focuses **Exit**, **Right** **Cancel**, and
**Tab** the other one. **Enter** or **Space** presses the focused button. Any
other key cancels. **Esc** never quits.

- **Ctrl+z**: Suspend. The shell's **fg** resumes. **binate** releases the
  terminal, and the parent stops the whole job, as the shell expects. If it
  can't, a red box titled **Failed to suspend** says why, as **Failed stopping
  the job (operation not permitted).**

A terminal narrower than 40 columns or shorter than 5 rows shows only a
"terminal too small" message until it is resized. Only quitting, which then
needs no confirmation, and suspending work meanwhile.

Keys are read in raw mode. A lone **Esc** waits 25 ms for the rest of an escape
sequence. Over a slow connection, a sequence split for longer reads as **Esc**
and other keys.

## Showing text safely

File names and file contents can contain characters that would control the
terminal, such as escape sequences or the bidi override U+202E, or that are
invisible, such as zero-width spaces. **binate** never writes such a character
to the terminal. It shows an escaped form instead, highlighted with the
**escape** style, so it is never mistaken for the same text written literally in
the file: a file containing the seven characters **\x1b[0m** shows them plainly,
while a file containing the ESC byte shows a highlighted **\x1b**.

- **\x**_NN_ for C0 controls (below U+0020), DEL (U+007F), and each byte that is
  not part of valid UTF-8, such as truncated or overlong sequences and encoded
  surrogates.
- **\u**_XXXX_ (or **\U**_XXXXXXXX_ above U+FFFF) for C1 controls (U+0080 to
  U+009F), every other character that is not printable, and every character with
  no width: format characters such as zero-width spaces, joiners and bidi
  controls, spaces other than U+0020, unassigned and private-use characters, and
  combining marks.
- In file contents, a tab is expanded with spaces to the next multiple of 4
  columns. In names and paths it is shown as **\t**, and a line feed as **\n**.
- Line ends are not shown: a line feed ends a line, and so does CR+LF in a file
  that uses CR+LF throughout. Any other CR, such as a lone CR, or one in a file
  that otherwise uses line feeds, is shown as **\r**, so line-ending differences
  between the two sides are visible.
- A backslash is shown as itself. The highlight tells an escape apart from a
  literal backslash.
- The target of a path's hyperlink, which is not shown, is quoted for the shell
  as bash's **${path@Q}** quotes it, but in printable ASCII alone: in single
  quotes, or, if it holds any other byte, in **$'...'** with each such byte as
  an escape, as **\E** for ESC and **\303\245** for **å**. Unlike bash,
  printable characters beyond ASCII are escaped too, as invalid UTF-8 is.
- Any other hyperlink, as a checksum's (see [Menu](#menu)), is written
  only if its target is valid UTF-8 without control characters, C0, DEL or C1,
  which could end the sequence. Otherwise the text is shown without a link.

An escape takes as many columns as it has characters: 4 for **\x1b**, 6 for
**\u200b**. Text written with decomposed accents (**e** followed by U+0301)
therefore shows the accent as **\u0301**, and the variation selector and joiners
in emoji sequences show too. This keeps columns aligned and makes invisible
differences visible, at some cost to readability.

The same applies to everything from the file system that reaches the screen:
file contents, names in the tree and filter results, and paths in the boxes'
titles and the Edit popup. Messages on stderr, such as warnings and errors,
can't be highlighted, so there a literal backslash is doubled as `\\` to keep
escapes unambiguous.

## Environment

- **BINATE_COLORS**: Colours, as a list of *key*=*SGR* separated by colons, in
  the style of **LS_COLORS**, for example
  **changed=33:leftonly=31:dir=1;34:select=48;5;238**. The values are SGR
  parameters as the terminal takes them, so 16-colour, 256-colour (**38;5;**_N_)
  and truecolour (**38;2;**_R_**;**_G_**;**_B_) values all work. A value may
  contain only digits and **;**, so the variable can't add other escape
  sequences. A reset (**0**, or an empty parameter) is left out, with what comes
  before it, as a style is drawn over others. An unknown key or an invalid value
  prints a warning before the screen opens, and the default stays. See
  [Colours](#colours).

- **COLORTERM**, **TERM**: Whether the terminal shows truecolour, for the
  default backgrounds (see [BINATE_COLORS](#environment)).

- **NO_COLOR**: If set and not empty, turns colour off, and **BINATE_COLORS** is
  not read. The marks are then bold, changed text inside lines bold and
  underlined, escapes, the selected row, the filter bar and the boxes in reverse
  video, with Help's selected row not reversed, the quit prompt bold with its
  focused button bold instead and the **x** of **Exit** underlined, the borders
  dim, and rows and lines have no background. In the selected row and in reverse
  video, escapes are underlined instead.

- **VISUAL**, **EDITOR**: The editor that **Edit** in the menu runs, given the
  path to edit as its last argument: a relative path starts with **./**, so that
  no file name can be taken for an option (**-name**) or an editor command
  (**+name**). The parent reads it once, at startup, and splits it on spaces,
  without shell quoting. The one used,
  **VISUAL** unless it is empty or only spaces, may contain only ASCII letters,
  digits, spaces and **-\_./+=,:@%~**. If it contains anything else, **binate**
  exits with an error before it starts. The other one is not read. These are
  enough for an ordinary command, and keep control characters out of the
  editor's name, which the error popups quote.

- **BINATE_EXTRACT_DIR**: Directory to extract into instead of a new directory
  in **TMPDIR**. An empty value turns extraction off. **--extract-dir**
  overrides this variable, including when passed an empty value (see
  [Extracting](#extracting)).

- **BINATE_DICT_LIMIT**: The largest dictionary, or window, a stream compressed
  with xz, lzma or zstd may declare, as **256M** or **1G**. A size is in bytes
  or has **K**, **M** or **G** after it, of at least **1M**. **0** means no
  limit. The default is **128M**. An invalid value makes **binate** exit with
  an error before it starts. See [Reading archives](#reading-archives).

- **HOME**: Paths under it are shown with **~**.

- **TMPDIR** sets the directory for temporary archive data, read-only editor
  copies, and the default session directory for extractions. It defaults to
  **/tmp** when unset or empty. See [Reading archives](#reading-archives),
  [Editing](#editing) and [Extracting](#extracting).

### Colours

The keys of **BINATE_COLORS**, with their defaults:

- **changed** (33): the **|** mark.
- **attrs** (36): the **~** mark.
- **mtime** (1): the **#** mark.
- **leftinline**, **rightinline**: the background of changed text inside a
  changed line in the diff view, on the left and on the right, a stronger red
  and green.
- **dir** (1;34): the **dir** type.
- **link** (1;36): the **link** type.
- **pipe** (33): the **pipe** type.
- **device** (1;33): the **char** and **bdev** types.
- **socket** (1;35): the **sock** type.
- **exec** (1;32): the **file** type of a file with an execute bit.
- **leftonly** (31): the **-** mark.
- **rightonly** (32): the **+** mark.
- **unverified** (90): the **?** mark, grey.
- **type** (1;35): the **!** mark. If it is in reverse video, so is the name of
  an entry marked **!**, whose escapes are then underlined.
- **error** (1;31): why a file can't be shown in the diff view or the preview,
  why a checksum failed, and panel fields that could not be read. A directory
  that could not be listed is a note in the tree, in plain text.
- **staged** (32): the first letter of a git status, what is staged.
- **unstaged** (31): the second letter of a git status, what is not staged, and
  both letters of an untracked or unmerged entry.
- **leftbg**, **rightbg**: the background of a marked line in the diff view, on
  the left and on the right, dark red and green. Tree rows have no background
  by state.
- **select**: the background of the selected row, grey.
- **escape** (7): escaped characters (see [Showing text
  safely](#showing-text-safely)).
- **border** (2): the panes' borders, also the loading box's elapsed time and
  path, over **accent**.
- **status** (none): the status bar's background and its text other than counts.
  The brackets take **border**.
- **accent** (97;44): the filter bar, the loading box and Help, white on blue.
- **helpselect** (30;46): the selected row in Help, black on cyan.
- **quit** (97;41): the quit prompt and error popups, white on red.
- **quitfocus** (1;97;44): the quit prompt's focused button, bold white on blue.
- **quitkey** (1;93): the **x** of the **Exit** button, bold yellow, over the
  button's own colour, and the letters of the Compare popup's rows and of the
  menus' rows that are their keys.

Text and marks use only the 16 ANSI colours by default, so they follow the
terminal's palette, light or dark. The backgrounds are faint tints for a dark
terminal: in truecolour if the terminal says it shows it, with **COLORTERM** set
to **truecolor** or **24bit** or a **TERM** ending in **-direct**, and otherwise
from the 256-colour palette, which has only stronger ones. There is no reliable
way to ask a terminal. Over **ssh**(1), or in **tmux**(1) started without it,
**COLORTERM** is often unset, and setting it there gives the truecolour tints.
The defaults, as **BINATE_COLORS**, in truecolour:

    leftbg=48;2;46;24;26:rightbg=48;2;22;40;28:leftinline=48;2;104;38;42:
    rightinline=48;2;36;92;48:select=48;2;52;54;60

and in 256 colours:

    leftbg=48;5;52:rightbg=48;5;22:leftinline=48;5;88:rightinline=48;5;28:
    select=48;5;238

On a light terminal, set light ones, such as:

    leftbg=48;2;255;235;233:rightbg=48;2;230;255;236:
    leftinline=48;2;255;192;192:rightinline=48;2;172;242;189:
    select=48;2;214;214;214

(each as one line). **leftinline** and **rightinline** are background colours
and **escape** reverse video, so they never look alike.

## Exit status

- **0**: After a normal quit.

- **2**: On errors: bad arguments, unreadable inputs, or no terminal.

Unlike **diff**(1), the status does not say whether the inputs differ, since
**binate** is interactive. If binate is ended by a signal, the status is 128
plus the signal's number, as the shell reports it.

## Process structure

**binate** runs as two processes. The first, the parent, parses the arguments,
reads **VISUAL** and **EDITOR**, creates the session directory unless extraction
is off, saves the terminal settings and starts the child. The child scans,
compares and draws the trees, and handles extraction. Landlock and seccomp
restrict the child (see [Landlock](#landlock) and [Seccomp](#seccomp)). The
parent is not restricted, which lets it run your editor and stop the job for
**Ctrl+z**.

Landlock can't be lifted once applied, and every program a restricted process
starts inherits it. Restricting only some threads doesn't work in Go, which
moves goroutines between threads freely. Hence the second process.

The child reads input only while it holds the terminal, so it never competes
with the shell or the editor for keys. Landlock keeps it from signalling the
job, so for **Ctrl+z** it releases the terminal, asks the parent to stop the
job, and waits until the job is continued.

The parent restores the terminal settings it saved when the child exits for any
reason, leaves the alternate screen if the child held it, and starts a fresh,
cleared line for diagnostics and the shell's next prompt. The child clears its
last frame before leaving the alternate screen. A crash or **kill -9** of the
child leaves a usable terminal. **SIGTERM** sent to the parent, as by
**kill**(1), and **SIGHUP** are passed on to the child, which restores the
terminal and exits. **Ctrl+c** sends no signal while **binate** holds the
terminal. It is read as a key and quits, once confirmed.

## Landlock

The child restricts itself with Landlock before it reads any input:

- Directories compared as trees may be listed and read, with everything beneath
  them, including files created later, as by an editor saving by renaming a new
  file over the old one.
- Rules are placed on resolved paths: a directory given through a symlink gets
  its rule where the symlink leads, since that is where Landlock looks.
- Unless extraction is off, the child may create, write, list and remove
  entries under the session directory, and rename entries within the same
  parent directory. Reading those files requires a separate read rule,
  such as one covering a compared directory that contains them. The parent
  creates the session directory and passes the child an open descriptor,
  which Landlock uses to identify the directory.
- Nothing else may be written, no program run, no TCP connection made or port
  bound, no UDP port bound or datagram sent, and no process outside the child
  signalled, nor an abstract unix socket outside it reached, as far as the
  kernel's Landlock ABI restricts each (see below).
- **/etc/passwd** and **/etc/group**, which name the owners in the panels, are
  read before the restriction when a disk side or a work tree is shown. A
  work-tree comparison also reads, before restricting access, the user's and the
  system's Git configuration files and the files they include with
  **include.path**, the user's excludes file, and the user's attributes file and
  the system's, **/etc/gitattributes** (see [Work tree](#work-tree)). It reads
  **/etc/passwd** for a **~**_user_ in a path these files name. An excludes or
  attributes file named by a relative path is read from the top later, after the
  restriction, as are the repository's own files.
- The child opens the archive and its temporary file before applying Landlock,
  and a temporary file for each other side, **/dev/null** too, for archives
  opened in the tree (see [Opening](#opening)). These open files need no
  additional rules. The child detects the format,
  reads the entries and decompresses data after applying the sandbox.
- When an editor is set, the parent opens a temporary file in a private
  directory and passes its writable descriptor to the child. The child reuses
  it to stage each read-only file selected for editing. The parent gives the
  editor a temporary name for that file with read-only permissions.
- With **-g** or a **git:** side, before applying the sandbox, the child
  resolves symlinks along each repository's starting directory, possibly
  reading links outside the repository, then finds each repository's top by
  names without reading regular files. It restricts itself to reading beneath
  the tops, and what is compared on disk, before reading repository files, and
  then to their Git directories, common directories and object directories
  before reading their configuration, refs and objects. The second layer
  includes a top when comparing its work tree. Work-tree paths are opened
  relative to that directory without following symlinks.

The editor is run by the parent, and is not restricted (see
[Editing](#editing)).

The protection depends on the kernel. Each Landlock ABI adds restrictions, and
**binate** applies those the kernel has, leaving out the rest without failing:

- Writing and running programs are denied from ABI 1 (Linux 5.13), except
  truncating a file, which only ABI 3 (Linux 6.2) denies.
- TCP, connecting and binding, from ABI 4 (Linux 6.7).
- Signalling other processes and reaching abstract unix sockets outside the
  child from ABI 6 (Linux 6.12), with its fix for signal scoping.
- UDP, binding and sending, only from ABI 10.

The policy targets ABI 11, which adds no access restrictions beyond ABI 10.

Below ABI 3, a restricted child can still empty or shorten any file it can
reach, with **truncate**(2), though it can't otherwise change its contents.
Landlock restricts no other network protocol at any ABI, such as ICMP through
ping sockets, or netlink. So even on a recent kernel, the network protection is
partial: below ABI 10, a restricted child can still send UDP datagrams, as to a
DNS server. On a kernel without Landlock, or with it disabled, **binate** runs
unprotected without failing. **-v** reports whether Landlock is active and at
which ABI.

## Seccomp

The child inherits the terminal from the parent, and Landlock doesn't restrict
what a process does with a file it opened before. On a kernel that allows it,
the **TIOCSTI** request of **ioctl**(2) types a byte into a terminal as if from
its keyboard. A compromised child could type commands for the shell to run
once **binate** exits. **TIOCLINUX** can paste the selection of a virtual
console the same way. Before it opens the terminal or reads any input, the child
installs a seccomp filter on all its threads that refuses both with **EPERM**.

The filter compares only the request's low 32 bits, as the kernel does. It
refuses every syscall made through another architecture's interface, as the
32-bit one or x32 on x86-64, which number their syscalls differently. That
includes x32's own numbers without its bit, which kernels before Linux 5.4 still
ran as x32's. It also sets **no_new_privs**, as Landlock does. Since Linux 6.2,
the kernel itself refuses **TIOCSTI** to a process without **CAP_SYS_ADMIN**
when **dev.tty.legacy_tiocsti** is 0. The filter covers kernels where it is 1,
and older ones. On a kernel without seccomp filters, **binate** runs without
one, without failing. **-v** reports whether the filter is active.

## Caveats

A directory side is read by path each time an entry is read, as when its panels
or diff are shown, and nothing is kept open from the scan. A tree changed while
it is compared shows what is there when read. A directory replaced by a symlink
since the scan is followed to where the symlink leads, which Landlock keeps
within the sides. Edits are not affected, as the file to edit is reached from
the side given without following symlinks, and refused through one. A git work
tree is read from its top, kept open, without following symlinks.

A repository is kept open until **binate** exits, across rescans. A pack that
**git gc** deletes in the meantime stays open, with its index mapped into
memory, as **pxy.se/go/git** keeps the packs it has read open until the
repository is closed. Each **git gc** during a session therefore holds one more
file descriptor and mapping, and the disk space of the deleted packs is freed
only once **binate** exits. This is a known limitation that should be fixed.

Prefix a filename with **./** to prevent its first colon from being interpreted
as a backend prefix. The archive selector rules still apply. If the whole path
exists, it takes precedence. Otherwise, the last colon preceded by a regular
file or pipe separates the archive from the path inside it. The header and
loading box treat every colon in the path inside the archive as a separator
until the archive has been read.

**binate** assumes an xterm-style terminal, which includes the Linux console,
and always writes UTF-8, whatever the locale. The marks are ASCII, but the Help
box, the **›** in filter results and file names themselves need a UTF-8
terminal.

Column widths come from Unicode's East Asian Width property, which gets some
emoji wrong. Such characters can misalign columns. Characters with no width
can't, since they are escaped.

See also [**binate**(1)](binate.1.md), **diff**(1), **sdiff**(1) and
**git-rev-parse**(1).
