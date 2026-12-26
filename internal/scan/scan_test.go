// SPDX-FileCopyrightText: 2026 Philip Eklöf
//
// SPDX-License-Identifier: MIT

package scan

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"pxy.se/go/binate/internal/source"
)

func TestMain(m *testing.M) {
	// The modes of the files that the tests make depend on the umask.
	unix.Umask(0o022)
	os.Exit(m.Run())
}

// tree creates files from a map of path to contents. A trailing "/" makes
// a directory, "->target" a symlink, and "|fifo" a FIFO.
func tree(t *testing.T, files map[string]string) string {
	t.Helper()
	root := t.TempDir()
	for p, contents := range files {
		full := filepath.Join(root, p)
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		var err error
		switch {
		case strings.HasSuffix(p, "/"):
			err = os.MkdirAll(full, 0o755)
		case strings.HasPrefix(contents, "->"):
			err = os.Symlink(contents[2:], full)
		case contents == "|fifo":
			err = unix.Mkfifo(full, 0o644)
		default:
			err = os.WriteFile(full, []byte(contents), 0o644)
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	return root
}

func scanWait(t *testing.T, left, right string, opts Options) *Scan {
	t.Helper()
	s := Start(source.Disk(left), source.Disk(right), opts, nil)
	select {
	case <-s.done:
	case <-time.After(10 * time.Second):
		t.Fatal("the scan did not finish")
	}
	return s
}

// marks returns each node's path and mark, in tree order.
func marks(n *Node) string {
	var b strings.Builder
	var walk func(*Node)
	walk = func(n *Node) {
		for _, c := range n.Children {
			b.WriteString(string(c.Mark()) + " " + c.Path() + "\n")
			walk(c)
		}
	}
	walk(n)
	return b.String()
}

func TestStates(t *testing.T) {
	left := tree(t, map[string]string{
		"same":            "abc",
		"content":         "abc",
		"size":            "abc",
		"left-only":       "x",
		"type":            "x",
		"link-same":       "->target",
		"link-differ":     "->a",
		"link-vs-file":    "->a",
		"dir/same":        "x",
		"dir/differ":      "x",
		"onesided/a":      "x",
		"onesided/b/c":    "x",
		"empty/":          "",
		"zz-dir-vs-file/": "",
	})
	right := tree(t, map[string]string{
		"same":           "abc",
		"content":        "abd",
		"size":           "abcd",
		"right-only":     "x",
		"type/":          "",
		"link-same":      "->target",
		"link-differ":    "->b",
		"link-vs-file":   "a",
		"dir/same":       "x",
		"dir/differ":     "y",
		"empty/":         "",
		"zz-dir-vs-file": "x",
	})
	s := scanWait(t, left, right, Options{})
	want := `= dir
| dir/differ
= dir/same
= empty
- onesided
- onesided/b
- onesided/b/c
- onesided/a
! type
! zz-dir-vs-file
| content
- left-only
| link-differ
= link-same
! link-vs-file
+ right-only
= same
| size
`
	if got := marks(s.Root); got != want {
		t.Errorf("marks:\n%s\nwant:\n%s", got, want)
	}
	if s.Root.State != Differ {
		t.Errorf("root state %c, want |", s.Root.State.Mark())
	}
	if n, _ := s.Progress(); n != 18 {
		t.Errorf("scanned %d entries, want 18", n)
	}
	if p := s.Current(); p != "" {
		t.Errorf("current path %q once done, want none", p)
	}
	if p := s.current.Load(); p == nil || s.Root.Find(*p) == nil && *p != "" {
		t.Errorf("last path read %v is not in the tree", p)
	}
	d := s.Root.Find("dir")
	if d.L.Count != 2 || d.R.Count != 2 {
		t.Errorf("dir counts %d, %d", d.L.Count, d.R.Count)
	}
}

func TestIdenticalTrees(t *testing.T) {
	files := map[string]string{"a/b/c": "x", "d": "y", "e/": ""}
	s := scanWait(t, tree(t, files), tree(t, files), Options{})
	if s.Root.State != Same {
		t.Errorf("root state %c, want =\n%s", s.Root.State.Mark(), marks(s.Root))
	}
}

func TestOrder(t *testing.T) {
	files := map[string]string{"b": "", "B": "", "a/": "", "Z/": "", "é": "", "_": ""}
	s := scanWait(t, tree(t, files), tree(t, files), Options{})
	var names []string
	for _, c := range s.Root.Children {
		names = append(names, c.Name)
	}
	if got, want := strings.Join(names, " "), "Z a B _ b é"; got != want {
		t.Errorf("order %q, want %q", got, want)
	}
}

func TestExcludes(t *testing.T) {
	left := tree(t, map[string]string{"keep": "x", "skip.o": "x", ".git/config": "x", "sub/skip.o": "x"})
	right := tree(t, map[string]string{"keep": "x", "sub/": ""})
	s := scanWait(t, left, right, Options{Excludes: []string{"*.o", ".git"}})
	want := "= sub\n= keep\n"
	if got := marks(s.Root); got != want {
		t.Errorf("marks:\n%s\nwant:\n%s", got, want)
	}
}

// TestSameMtime checks mtimes compared as finely as one is recorded:
// exactly, to the second, as tar truncates them, or to two, as zip tools
// round a DOS time up or down, and two recorded so exactly, as extracting
// them makes them.
func TestSameMtime(t *testing.T) {
	base := time.Unix(1700000000, 0)
	for _, tc := range []struct {
		r         time.Time
		precision time.Duration
		want      bool
	}{
		{base, 0, true},
		{base.Add(time.Nanosecond), 0, false},
		{base.Add(99 * time.Nanosecond), 100 * time.Nanosecond, true},
		{base.Add(100 * time.Nanosecond), 100 * time.Nanosecond, false},
		// Apart by less than precision across its step, as a PAX record
		// from floating point rounds up.
		{base.Add(-50 * time.Nanosecond), 100 * time.Nanosecond, true},
		{base.Add(999 * time.Nanosecond), time.Microsecond, true},
		{base.Add(-999 * time.Nanosecond), time.Microsecond, true},
		{base.Add(time.Microsecond), time.Microsecond, false},
		// Centuries apart, more than a time.Duration holds, either way.
		{time.Date(1700, 1, 1, 0, 0, 0, 0, time.UTC), time.Microsecond, false},
		{time.Date(2400, 1, 1, 0, 0, 0, 0, time.UTC), time.Microsecond, false},
		{base.Add(999 * time.Millisecond), time.Second, true},
		{base.Add(time.Second), time.Second, false},
		{base.Add(-time.Nanosecond), time.Second, false},
		{base.Add(time.Second + 999*time.Millisecond), 2 * time.Second, true},
		{base.Add(-time.Second), 2 * time.Second, true},
		{base.Add(2 * time.Second), 2 * time.Second, false},
		{base.Add(-2 * time.Second), 2 * time.Second, false},
	} {
		if got := SameMtime(base, tc.r, 0, tc.precision); got != tc.want {
			t.Errorf("%v and %v to %v: %t, want %t", base, tc.r, tc.precision, got, tc.want)
		}
	}
	// Seconds further apart than an int64 holds, either way, as PAX
	// records can put them, also at the ends of the Unix seconds they can
	// hold, with a fraction, which time.Time's own seconds, from the year
	// 1, wrap past, and Before orders the other way.
	for _, ends := range [][2]time.Time{
		{time.Unix(-1<<62, 0), time.Unix(1<<62, 0)},
		{time.Unix(-1<<63, 500_000_000), time.Unix(1<<63-1, 500_000_000)},
	} {
		early, late := ends[0], ends[1]
		for _, precision := range []time.Duration{time.Microsecond, time.Second, 2 * time.Second} {
			if SameMtime(early, late, 0, precision) || SameMtime(late, early, precision, 0) {
				t.Errorf("%d and %d seconds to %v: the same", early.Unix(), late.Unix(), precision)
			}
		}
	}
	// The last second time.Time holds, 1<<63-1 since the year 1, with a
	// fraction, is the same as itself, and as one less than precision
	// before it, but not further.
	last := time.Unix(1<<63-1-62135596800, 999_999_999)
	for _, tc := range []struct {
		r    time.Time
		want bool
	}{
		{last, true},
		{last.Add(-999 * time.Nanosecond), true},
		{last.Add(-time.Microsecond), false},
	} {
		if SameMtime(last, tc.r, 0, time.Microsecond) != tc.want || SameMtime(tc.r, last, time.Microsecond, 0) != tc.want {
			t.Errorf("%v and %v to a microsecond: not %t", last, tc.r, tc.want)
		}
	}
	// Both recorded less finely, as in two archives, they are the same
	// only exactly: a second apart to the second and to two, as tar and
	// unzip would extract them, or two seconds apart to two each.
	for _, tc := range []struct {
		r      time.Time
		lp, rp time.Duration
		want   bool
	}{
		{base, time.Second, 2 * time.Second, true},
		{base.Add(time.Second), time.Second, 2 * time.Second, false},
		{base.Add(-2 * time.Second), 2 * time.Second, 2 * time.Second, false},
		{base.Add(time.Nanosecond), time.Microsecond, time.Microsecond, false},
	} {
		if SameMtime(base, tc.r, tc.lp, tc.rp) != tc.want || SameMtime(tc.r, base, tc.rp, tc.lp) != tc.want {
			t.Errorf("%v and %v to %v and %v: not %t", base, tc.r, tc.lp, tc.rp, tc.want)
		}
	}
}

func TestQuickMode(t *testing.T) {
	left := tree(t, map[string]string{"same": "abc", "touched": "abc", "size": "abc", "content": "abc"})
	right := tree(t, map[string]string{"same": "abc", "touched": "abc", "size": "abcd", "content": "abd"})
	old := time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC)
	for _, name := range []string{"same", "content"} {
		for _, root := range []string{left, right} {
			if err := os.Chtimes(filepath.Join(root, name), old, old); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := os.Chtimes(filepath.Join(left, "touched"), old, old); err != nil {
		t.Fatal(err)
	}
	s := scanWait(t, left, right, Options{Quick: true})
	// Same size and time pass in quick mode, even with other contents.
	want := "= content\n= same\n| size\n? touched\n"
	if got := marks(s.Root); got != want {
		t.Errorf("marks:\n%s\nwant:\n%s", got, want)
	}
}

func TestLargeFiles(t *testing.T) {
	a := strings.Repeat("x", 3*blockSize+17)
	b := a[:2*blockSize] + "y" + a[2*blockSize+1:]
	left := tree(t, map[string]string{"same": a, "late": a, "exact": a[:blockSize]})
	right := tree(t, map[string]string{"same": a, "late": b, "exact": a[:blockSize]})
	s := scanWait(t, left, right, Options{})
	want := "= exact\n| late\n= same\n"
	if got := marks(s.Root); got != want {
		t.Errorf("marks:\n%s\nwant:\n%s", got, want)
	}
}

func TestCompareContentsReuse(t *testing.T) {
	large := strings.Repeat("x", 3*blockSize+17)
	var comparer contentComparer
	for _, tc := range []struct {
		name        string
		left, right string
		want        State
	}{
		{"large", large, large, Same},
		{"late", large, large[:2*blockSize] + "y" + large[2*blockSize+1:], Differ},
		{"short", "x", "x", Same},
		{"length", "x", "xy", Differ},
		{"empty", "", "", Same},
		{"exact", large[:blockSize], large[:blockSize], Same},
		{"first", "y" + large[1:], large, Differ},
		{"short-again", "x", "x", Same},
	} {
		t.Run(tc.name, func(t *testing.T) {
			left := tree(t, map[string]string{"file": tc.left})
			right := tree(t, map[string]string{"file": tc.right})
			state, lErr, rErr := comparer.compareContents(context.Background(),
				source.Disk(left), source.Disk(right), "file")
			if state != tc.want || lErr != nil || rErr != nil {
				t.Fatalf("comparison: %v, %v, %v; want %v", state, lErr, rErr, tc.want)
			}
		})
	}
}

func TestUnreadable(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root reads everything")
	}
	left := tree(t, map[string]string{"file": "x", "dir/a": "x", "dir/sub/b": "x", "other": "x"})
	right := tree(t, map[string]string{"file": "x", "dir/a": "x", "dir/sub/b": "x", "other": "xy"})
	for _, p := range []string{"file", "dir"} {
		if err := os.Chmod(filepath.Join(right, p), 0); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(filepath.Join(right, p), 0o755) })
	}
	// The modes differ, a difference known without reading: leave them out.
	s := scanWait(t, left, right, Options{Compare: DefaultAttrs &^ Mode})
	file := s.Root.Find("file")
	if file.State != Unverified || file.R.Err == nil || !strings.Contains(file.R.Err.Error(), "permission denied") {
		t.Errorf("file: state %c, right error %v", file.State.Mark(), file.R.Err)
	}
	dir := s.Root.Find("dir")
	if dir.R.Err == nil || dir.State != Unverified || dir.R.Count != 0 {
		t.Errorf("dir: state %c, right error %v, right count %d", dir.State.Mark(), dir.R.Err, dir.R.Count)
	}
	// The unreadable side's entries may be there or not: they are unknown,
	// not missing, down to the bottom.
	for _, p := range []string{"dir/a", "dir/sub", "dir/sub/b"} {
		n := s.Root.Find(p)
		if n == nil || n.State != Unverified || n.R.Kind != Unknown || n.R.Err == nil ||
			!strings.Contains(n.R.Err.Error(), "failed listing its directory (permission denied)") {
			t.Errorf("%s = %+v", p, n)
		}
	}
	if marks := marks(s.Root); strings.Contains(marks, "-") {
		t.Errorf("one-sided entries:\n%s", marks)
	}
	// A size difference needs no reading.
	if o := s.Root.Find("other"); o.State != Differ {
		t.Errorf("other: state %c", o.State.Mark())
	}
	// Compared, the modes differ, unreadable or not.
	s = scanWait(t, left, right, Options{})
	if got := marks(s.Root); !strings.HasPrefix(got, "~ dir\n") || !strings.Contains(got, "~ file\n") {
		t.Errorf("with modes compared:\n%s", got)
	}
}

func TestUnreadableDirectoryIsUnverified(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root reads everything")
	}
	left := tree(t, map[string]string{"dir/": ""})
	right := tree(t, map[string]string{"dir/": ""})
	if err := os.Chmod(filepath.Join(right, "dir"), 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(filepath.Join(right, "dir"), 0o755) })
	s := scanWait(t, left, right, Options{Compare: DefaultAttrs &^ Mode})
	if d := s.Root.Find("dir"); d.State != Unverified {
		t.Errorf("dir: state %c, want ?", d.State.Mark())
	}
}

func TestSpecialFilesAreNotOpened(t *testing.T) {
	left := tree(t, map[string]string{"fifo": "|fifo", "fifo-vs-file": "|fifo", "file-vs-fifo": "x"})
	right := tree(t, map[string]string{"fifo": "|fifo", "fifo-vs-file": "x", "file-vs-fifo": "|fifo"})
	// A FIFO opened for reading would block forever: the scan must finish.
	s := scanWait(t, left, right, Options{})
	want := "= fifo\n! fifo-vs-file\n! file-vs-fifo\n"
	if got := marks(s.Root); got != want {
		t.Errorf("marks:\n%s\nwant:\n%s", got, want)
	}
}

// Data keeps what comparing a pair's data found apart from its
// attributes, which State doesn't tell for a pair whose attributes differ.
func TestData(t *testing.T) {
	file := func(perm uint32, mtime int64) Side {
		return Side{Kind: File, Size: 4, Perm: perm, Mtime: time.Unix(mtime, 0)}
	}
	for _, tt := range []struct {
		name        string
		l, r        Side
		opts        Options
		state, data State
	}{
		// Quick mode can't tell equal sizes with different mtimes apart.
		{"quick, mode and mtime", file(0o644, 1), file(0o600, 2), Options{Compare: DefaultAttrs, Quick: true}, Differ, Unverified},
		{"quick, mtime", file(0o644, 1), file(0o644, 2), Options{Compare: DefaultAttrs, Quick: true}, Unverified, Unverified},
		{"quick, mode", file(0o644, 1), file(0o600, 1), Options{Compare: DefaultAttrs, Quick: true}, Differ, Same},
		// Nor files of no recorded mtime, as of a UKI's sections.
		{"quick, no mtime", Side{Kind: File, Size: 4, Implied: true}, Side{Kind: File, Size: 4, Implied: true}, Options{Compare: DefaultAttrs, Quick: true}, Unverified, Unverified},
		{"to compare", file(0o644, 1), file(0o600, 2), Options{Compare: DefaultAttrs}, Pending, Pending},
		{"one side", file(0o644, 1), Side{Kind: Missing}, Options{Compare: DefaultAttrs}, LeftOnly, Pending},
	} {
		n := &Node{L: tt.l, R: tt.r}
		classify(n, tt.opts)
		if n.State != tt.state || n.Data != tt.data {
			t.Errorf("%s: state %c, data %c, want %c, %c", tt.name, n.State.Mark(), n.Data.Mark(), tt.state.Mark(), tt.data.Mark())
		}
	}
}

func TestDevices(t *testing.T) {
	// Devices are compared by number, and never opened.
	n := &Node{L: statSide(source.Disk("/dev/null"), "", false), R: statSide(source.Disk("/dev/zero"), "", false)}
	classify(n, Options{Compare: DefaultAttrs})
	if n.L.Kind != CharDev || n.State != Differ {
		t.Errorf("/dev/null vs /dev/zero: kind %v, state %c", n.L.Kind, n.State.Mark())
	}
	n = &Node{L: statSide(source.Disk("/dev/null"), "", false), R: statSide(source.Disk("/dev/null"), "", false)}
	classify(n, Options{Compare: DefaultAttrs})
	if n.State != Same {
		t.Errorf("/dev/null vs itself: state %c", n.State.Mark())
	}
}

func TestRecheck(t *testing.T) {
	left := tree(t, map[string]string{"dir/file": "abc", "dir/other": "x", "gone": "x"})
	right := tree(t, map[string]string{"dir/file": "abd", "dir/other": "x", "gone": "x"})
	s := scanWait(t, left, right, Options{})
	if s.Root.State != Differ {
		t.Fatalf("root state %c", s.Root.State.Mark())
	}

	// Edited to match: the entry and its parents become the same.
	if err := os.WriteFile(filepath.Join(right, "dir", "file"), []byte("abc"), 0o644); err != nil {
		t.Fatal(err)
	}
	s.Recheck("dir/file")
	if got := marks(s.Root); got != "= dir\n= dir/file\n= dir/other\n= gone\n" || s.Root.State != Same {
		t.Errorf("after the edit:\n%s", got)
	}

	// Replaced by rename, as editors save.
	tmp := filepath.Join(left, "dir", ".file.swp")
	if err := os.WriteFile(tmp, []byte("changed"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(tmp, filepath.Join(left, "dir", "file")); err != nil {
		t.Fatal(err)
	}
	s.Recheck("dir/file")
	if f := s.Root.Find("dir/file"); f.State != Differ || s.Root.State != Differ {
		t.Errorf("after the rename: %c", f.State.Mark())
	}

	// Deleted on one side: one-sided.
	if err := os.Remove(filepath.Join(left, "dir", "file")); err != nil {
		t.Fatal(err)
	}
	s.Recheck("dir/file")
	if f := s.Root.Find("dir/file"); f.State != RightOnly || s.Root.Find("dir").L.Count != 1 {
		t.Errorf("after deleting: %c", f.State.Mark())
	}

	// Deleted on both sides: gone.
	for _, root := range []string{left, right} {
		if err := os.Remove(filepath.Join(root, "gone")); err != nil {
			t.Fatal(err)
		}
	}
	s.Recheck("gone")
	if s.Root.Find("gone") != nil {
		t.Errorf("an entry missing on both sides was kept")
	}

	// When a file takes the place of its directory, an entry below it is
	// missing, not unknown.
	if err := os.RemoveAll(filepath.Join(left, "dir")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(left, "dir"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	s.Recheck("dir/other")
	if f := s.Root.Find("dir/other"); f.L.Kind != Missing || f.L.Err != nil || f.State != RightOnly {
		t.Errorf("below a file: %v (%v), %c", f.L.Kind, f.L.Err, f.State.Mark())
	}
}

func TestCancel(t *testing.T) {
	files := map[string]string{}
	for i := range 200 {
		files[filepath.Join("d", string(rune('a'+i%26)), strings.Repeat("f", 1+i/26))] = "x"
	}
	s := Start(source.Disk(tree(t, files)), source.Disk(tree(t, files)), Options{}, nil)
	s.Cancel()
	if !s.Done() {
		t.Error("not done after Cancel")
	}
	// The tree may be read once cancelled.
	s.Lock()
	_ = marks(s.Root)
	s.Unlock()
}

func TestParseAttrs(t *testing.T) {
	for _, tc := range []struct {
		in   string
		want Attrs
	}{
		{"content", Content},
		{"mode,owner", Mode | Owner},
		{"mtime,mtime", Mtime},
		{"+mtime", DefaultAttrs | Mtime},
		{"+mode", DefaultAttrs},
		{"-owner", DefaultAttrs &^ Owner},
		{"+mtime,-owner,-mode", Left | Right | Type | Content | Target | Device | Mtime},
		{"-left,-right", Type | Content | Target | Device | Mode | Owner},
		{"-mtime", DefaultAttrs},
		{"-left,-right,-type,-content,-target,-device,-mode,-owner", None},
		{"-left,-right,-type,-content,-target,-device,-mode,-owner,+mode", Mode},
		{"none", None},
		{None.String(), None},
	} {
		got, err := ParseAttrs(tc.in)
		if err != nil || got != tc.want {
			t.Errorf("ParseAttrs(%q) = %v, %v; want %v", tc.in, got, err, tc.want)
		}
	}
	for _, in := range []string{"", "+", "-", "size", "-size", "mode,", "mode,+mtime", "+mtime,owner",
		"++mtime", "+-mtime", " mode", "+mtime, -owner", "none,mode", "-none"} {
		if _, err := ParseAttrs(in); err == nil {
			t.Errorf("ParseAttrs(%q): no error", in)
		}
	}
	if got := (DefaultAttrs | Mtime).String(); got != "left,right,type,content,target,device,mode,owner,mtime" {
		t.Errorf("String() = %q", got)
	}
	if got := None.String(); got != "none" {
		t.Errorf("None.String() = %q", got)
	}
}

func TestCompareAttrs(t *testing.T) {
	files := map[string]string{
		"dir/": "", "mode": "x", "mtime": "x", "content": "x", "link": "->a", "same": "x",
	}
	left := tree(t, files)
	files["content"], files["link"] = "y", "->b"
	right := tree(t, files)
	if err := os.Chmod(filepath.Join(right, "mode"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(filepath.Join(right, "dir"), 0o700); err != nil {
		t.Fatal(err)
	}
	old := time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC)
	for _, root := range []string{left, right} {
		for _, name := range []string{"dir", "mode", "content", "link", "same"} {
			ts := []unix.Timespec{unix.NsecToTimespec(old.UnixNano()), unix.NsecToTimespec(old.UnixNano())}
			if err := unix.UtimesNanoAt(unix.AT_FDCWD, filepath.Join(root, name), ts, unix.AT_SYMLINK_NOFOLLOW); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := os.Chtimes(filepath.Join(left, "mtime"), old, old); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		compare Attrs
		want    string
	}{
		{0, "~ dir\n| content\n| link\n~ mode\n= mtime\n= same\n"},
		{DefaultAttrs, "~ dir\n| content\n| link\n~ mode\n= mtime\n= same\n"},
		{Content, "= dir\n| content\n= link\n= mode\n= mtime\n= same\n"},
		{Mode, "~ dir\n= content\n= link\n~ mode\n= mtime\n= same\n"},
		{Mode | Mtime, "~ dir\n= content\n= link\n~ mode\n# mtime\n= same\n"},
		{Mtime, "= dir\n= content\n= link\n= mode\n# mtime\n= same\n"},
		{None, "= dir\n= content\n= link\n= mode\n= mtime\n= same\n"},
	} {
		s := scanWait(t, left, right, Options{Compare: tc.compare})
		if got := marks(s.Root); got != tc.want {
			t.Errorf("%v:\n%s\nwant:\n%s", tc.compare, got, tc.want)
		}
	}
}

func TestCompareOwner(t *testing.T) {
	l := Side{Kind: File, Size: 1, Uid: 1, Gid: 1}
	for _, r := range []Side{{Kind: File, Size: 1, Uid: 2, Gid: 1}, {Kind: File, Size: 1, Uid: 1, Gid: 2}} {
		n := &Node{L: l, R: r}
		classify(n, Options{Compare: Owner})
		if n.State != Differ {
			t.Errorf("owner %d:%d vs %d:%d: state %c", l.Uid, l.Gid, r.Uid, r.Gid, n.State.Mark())
		}
		classify(n, Options{Compare: Content})
		if n.State != Pending {
			t.Errorf("owner not compared: state %c", n.State.Mark())
		}
	}
}

// TestCompareImplied checks that a directory an archive doesn't list,
// on either side, has no mode, owner or mtime to differ.
func TestCompareImplied(t *testing.T) {
	dir := Side{Kind: Dir, Perm: 0o700, Uid: 1000, Gid: 1000, Mtime: time.Unix(1700000000, 0)}
	implied := Side{Kind: Dir, Perm: 0o755, Implied: true}
	for _, tc := range []struct {
		name string
		l, r Side
		want Attrs
	}{
		{"listed", dir, Side{Kind: Dir, Perm: 0o755}, Mode | Owner | Mtime},
		{"left implied", implied, dir, 0},
		{"right implied", dir, implied, 0},
	} {
		if got := attrsDiffer(&tc.l, &tc.r, DefaultAttrs|Mtime); got != tc.want {
			t.Errorf("%s: %v differ, want %v", tc.name, got, tc.want)
		}
	}
}

func TestMarks(t *testing.T) {
	left := tree(t, map[string]string{
		"both": "x", "content": "x", "times/a": "x", "mixed/a": "x", "mixed/b": "x", "only/a": "x", "only/b": "x",
	})
	right := tree(t, map[string]string{
		"both": "y", "content": "y", "times/a": "x", "mixed/a": "y", "mixed/b": "x", "only/a": "x",
	})
	old := time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC)
	for _, root := range []string{left, right} {
		for _, p := range []string{"both", "content", "mixed/a", "mixed/b", "only/a", "mixed", "only", "times"} {
			if err := os.Chtimes(filepath.Join(root, p), old, old); err != nil {
				t.Fatal(err)
			}
		}
	}
	for _, p := range []string{"both", "mixed/b"} {
		if err := os.Chmod(filepath.Join(right, p), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Chtimes(filepath.Join(left, "times/a"), old, old); err != nil {
		t.Fatal(err)
	}
	// A directory is marked by its own attributes alone, not what differs
	// below it, though it differs.
	if err := os.Chmod(filepath.Join(right, "times"), 0o700); err != nil {
		t.Fatal(err)
	}
	s := scanWait(t, left, right, Options{Compare: DefaultAttrs | Mtime})
	want := "= mixed\n| mixed/a\n~ mixed/b\n= only\n= only/a\n- only/b\n~ times\n# times/a\n* both\n| content\n"
	if got := marks(s.Root); got != want {
		t.Errorf("marks:\n%s\nwant:\n%s", got, want)
	}
	for _, p := range []string{"mixed", "only", "times"} {
		if n := s.Root.Find(p); n.State != Differ {
			t.Errorf("%s: state %c", p, n.State.Mark())
		}
	}
	if n := s.Root.Find("both"); n.Own != Content|Mode {
		t.Errorf("both: own %v", n.Own)
	}

	// Edited to match, the content no longer counts.
	if err := os.WriteFile(filepath.Join(right, "both"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(filepath.Join(right, "both"), old, old); err != nil {
		t.Fatal(err)
	}
	s.Recheck("both")
	if n := s.Root.Find("both"); n.Mark() != '~' {
		t.Errorf("both after the edit: mark %c", n.Mark())
	}
}

func TestReclassify(t *testing.T) {
	left := tree(t, map[string]string{"content": "x", "mode": "x", "mtime": "x", "dir/a": "x"})
	right := tree(t, map[string]string{"content": "y", "mode": "x", "mtime": "x", "dir/a": "x"})
	if err := os.Chmod(filepath.Join(right, "mode"), 0o600); err != nil {
		t.Fatal(err)
	}
	old := time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC)
	for _, root := range []string{left, right} {
		for _, p := range []string{"content", "mode", "dir", "dir/a"} {
			if err := os.Chtimes(filepath.Join(root, p), old, old); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := os.Chtimes(filepath.Join(left, "mtime"), old, old); err != nil {
		t.Fatal(err)
	}
	s := scanWait(t, left, right, Options{})
	for _, tt := range []struct {
		opts   Options
		want   string
		unread bool
	}{
		{Options{Compare: Mtime}, "= dir\n= dir/a\n= content\n= mode\n# mtime\n", false},
		{Options{Compare: None}, "= dir\n= dir/a\n= content\n= mode\n= mtime\n", false},
		// Read by the scan, the contents are kept.
		{Options{Compare: Content | Mode}, "= dir\n= dir/a\n| content\n~ mode\n= mtime\n", false},
		{Options{Compare: Content, Quick: true}, "= dir\n= dir/a\n= content\n= mode\n? mtime\n", false},
		{Options{}, "= dir\n= dir/a\n| content\n~ mode\n= mtime\n", false},
	} {
		if unread := s.Reclassify(tt.opts); unread != tt.unread {
			t.Errorf("%v: unread %v", tt.opts, unread)
		}
		if got := marks(s.Root); got != tt.want {
			t.Errorf("%v:\n%s\nwant:\n%s", tt.opts, got, tt.want)
		}
		if got, want := s.Options().Compare, tt.opts.Compare; want != 0 && got != want {
			t.Errorf("options %v, want %v", got, want)
		}
	}
	if s.Root.State != Differ {
		t.Errorf("root state %c", s.Root.State.Mark())
	}

	// Contents not read by the scan must be read by another.
	s = scanWait(t, left, right, Options{Compare: Mode})
	if !s.Reclassify(Options{Compare: Content}) {
		t.Error("contents never read, but not reported unread")
	}
	if n := s.Root.Find("content"); n.State != Pending {
		t.Errorf("content: state %c, want pending", n.State.Mark())
	}
}

func TestIgnoredEntries(t *testing.T) {
	left := tree(t, map[string]string{"gone/a": "x", "gone/b/c": "x", "kind": "x", "same": "x"})
	right := tree(t, map[string]string{"new": "x", "kind/": "", "same": "x"})
	s := scanWait(t, left, right, Options{})
	if got, want := marks(s.Root), "- gone\n- gone/b\n- gone/b/c\n- gone/a\n! kind\n+ new\n= same\n"; got != want {
		t.Errorf("marks:\n%s\nwant:\n%s", got, want)
	}
	// Not compared, they are ignored, with what is below them, and the
	// tree is the same.
	for _, tt := range []struct {
		compare Attrs
		ignored []string
	}{
		{DefaultAttrs &^ Left, []string{"gone", "gone/a", "gone/b", "gone/b/c"}},
		{DefaultAttrs &^ Right, []string{"new"}},
		{DefaultAttrs &^ Type, []string{"kind"}},
	} {
		s.Reclassify(Options{Compare: tt.compare})
		for _, p := range tt.ignored {
			if n := s.Root.Find(p); n.State != Ignored {
				t.Errorf("%v: %s state %c", tt.compare, p, n.State.Mark())
			}
		}
		if s.Root.State != Differ {
			t.Errorf("%v: root %c", tt.compare, s.Root.State.Mark())
		}
	}
	s.Reclassify(Options{Compare: DefaultAttrs &^ (Left | Right | Type)})
	if s.Root.State != Same {
		t.Errorf("all ignored: root %c", s.Root.State.Mark())
	}
	s.Reclassify(Options{})
	if got := marks(s.Root); !strings.HasPrefix(got, "- gone\n- gone/b\n- gone/b/c\n- gone/a\n! kind\n") {
		t.Errorf("compared again:\n%s", got)
	}
}

// idRoot is a root on disk whose files have the IDs in ids, of scheme,
// and can't be opened: compared by their IDs, they need not be.
type idRoot struct {
	source.Disk
	scheme string
	ids    map[string]string
}

func (r idRoot) ContentID(rel string) (source.ContentID, bool) {
	id, ok := r.ids[rel]
	return source.ContentID{Scheme: r.scheme, Sum: id}, ok
}

func (r idRoot) Open(rel string, follow bool) (source.File, error) {
	return nil, errors.New("opened")
}

func TestContentIDs(t *testing.T) {
	files := map[string]string{"same": "x", "differ": "y", "noid": "z"}
	left := idRoot{source.Disk(tree(t, files)), "s", map[string]string{"same": "1", "differ": "2"}}
	right := idRoot{source.Disk(tree(t, files)), "s", map[string]string{"same": "1", "differ": "3"}}
	s := Start(left, right, Options{}, nil)
	s.Wait()
	// The IDs decide, though the contents are the same; without IDs, the
	// files are opened, which fails.
	for p, want := range map[string]State{"same": Same, "differ": Differ, "noid": Unverified} {
		if n := s.Root.Find(p); n.State != want {
			t.Errorf("%s: %c, want %c", p, n.State.Mark(), want.Mark())
		}
	}
	// IDs of different schemes say nothing.
	right.scheme = "other"
	s = Start(left, right, Options{}, nil)
	s.Wait()
	if n := s.Root.Find("same"); n.State != Unverified {
		t.Errorf("other scheme: %c", n.State.Mark())
	}
}

// statusRoot is a root on disk whose entries have the statuses in
// statuses, by path, each listed or not as listed records.
type statusRoot struct {
	source.Disk
	statuses map[string]string
	listed   *sync.Map
	// recorded are the entries recorded in each directory, and
	// recordedErr the error reading them, if any.
	recorded    map[string][]source.Recorded
	recordedErr map[string]error
	// hidden are the entries on disk the root doesn't show, as ignored
	// files, which its listing leaves out, and listedErr is the error
	// telling whether an entry is shown, if any.
	hidden    map[string]bool
	listedErr map[string]error
}

func (r statusRoot) Recorded(rel string) ([]source.Recorded, error) {
	return r.recorded[rel], r.recordedErr[rel]
}

func (r statusRoot) ReadDir(rel string) ([]string, error) {
	names, err := r.Disk.ReadDir(rel)
	return slices.DeleteFunc(names, func(name string) bool { return r.hidden[childPath(rel, name)] }), err
}

func (r statusRoot) Listed(rel string) (bool, error) {
	return !r.hidden[rel], r.listedErr[rel]
}

func (r statusRoot) Status(_ context.Context, rel string, e *source.Entry) (source.Status, error) {
	r.listed.Store(rel, e != nil)
	st := r.statuses[rel]
	if st == "" {
		return source.Status{}, nil
	}
	return source.Status{Staged: st[0], Unstaged: st[1]}, nil
}

func TestStatuses(t *testing.T) {
	left := tree(t, map[string]string{"same": "x", "gone": "x", "kept/f": "x", "plain/f": "x"})
	right := statusRoot{
		Disk:     source.Disk(tree(t, map[string]string{"same": "x", "new/f": "x", "kept/f": "x", "plain/f": "x"})),
		statuses: map[string]string{"gone": " D", "new": "??", "new/f": "??", "kept/f": "D "},
		listed:   new(sync.Map),
	}
	s := Start(source.Disk(left), right, Options{}, nil)
	s.Wait()
	if right, ok := s.StatusSide(); !right || !ok {
		t.Errorf("StatusSide = %v, %v", right, ok)
	}
	for p, want := range map[string]string{"same": "", "gone": " D", "new": "??", "new/f": "??", "kept/f": "D ", "plain/f": "", "kept": ""} {
		if got := s.Root.Find(p).Status.String(); got != want {
			t.Errorf("status of %s = %q, want %q", p, got, want)
		}
	}
	// A path the side has not is asked about without an entry.
	for p, want := range map[string]bool{"gone": false, "same": true, "new/f": true} {
		if got, _ := right.listed.Load(p); got != want {
			t.Errorf("%s listed = %v, want %v", p, got, want)
		}
	}
	// Identical, but with a status, as a file whose deletion is staged.
	for p, want := range map[string]bool{"kept": true, "kept/f": true, "plain": false, "same": false} {
		if got := s.Root.Find(p).HasStatus(); got != want {
			t.Errorf("%s has a status = %v, want %v", p, got, want)
		}
	}

	// Without statuses, none are read.
	s = scanWait(t, left, string(right.Disk), Options{})
	if _, ok := s.StatusSide(); ok || !s.Root.Find("new/f").Status.IsZero() {
		t.Error("statuses without a side having them")
	}
	// The left side may have them too.
	s = Start(right, source.Disk(left), Options{}, nil)
	s.Wait()
	if right, ok := s.StatusSide(); right || !ok || s.Root.Find("new").Status.String() != "??" {
		t.Errorf("StatusSide = %v, %v", right, ok)
	}

	// Recheck reads it again.
	s = Start(source.Disk(left), right, Options{}, nil)
	s.Wait()
	right.statuses["kept/f"] = " M"
	s.Recheck("kept/f")
	if got := s.Root.Find("kept/f").Status.String(); got != " M" {
		t.Errorf("status after Recheck = %q", got)
	}
	// One that can no longer be read has none, as below a symlink to
	// itself, which gives ELOOP.
	kept := filepath.Join(string(right.Disk), "kept")
	if err := os.RemoveAll(kept); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("kept", kept); err != nil {
		t.Fatal(err)
	}
	s.Recheck("kept/f")
	if n := s.Root.Find("kept/f"); n.R.Kind != Unknown || !n.Status.IsZero() {
		t.Errorf("unreadable after Recheck: %v, status %q", n.R.Kind, n.Status.String())
	}
}

func TestGoneEntries(t *testing.T) {
	left := tree(t, map[string]string{"same": "x"})
	right := statusRoot{
		Disk:     source.Disk(tree(t, map[string]string{"same": "x"})),
		statuses: map[string]string{"gone": "D ", "dir/f": "AD"},
		listed:   new(sync.Map),
		recorded: map[string][]source.Recorded{
			"":    {{Name: "same", Mode: unix.S_IFREG}, {Name: "gone", Mode: unix.S_IFREG}, {Name: "dir", Mode: unix.S_IFDIR}, {Name: "skip.o", Mode: unix.S_IFREG}},
			"dir": {{Name: "f", Mode: unix.S_IFREG}},
		},
	}
	s := Start(source.Disk(left), right, Options{Excludes: []string{"*.o"}}, nil)
	s.Wait()
	if got := marks(s.Root); got != "  dir\n  dir/f\n  gone\n= same\n" {
		t.Errorf("marks:\n%s", got)
	}
	for p, want := range map[string]Kind{"dir": Dir, "dir/f": File, "gone": File, "same": Missing} {
		if n := s.Root.Find(p); n.Gone != want {
			t.Errorf("%s gone as %v, want %v", p, n.Gone, want)
		}
	}
	if got := s.Root.Find("dir/f").Status.String(); got != "AD" || !s.Root.Find("dir").HasStatus() {
		t.Errorf("status below a directory gone: %q", got)
	}

	// Restored, it is compared again.
	if err := os.WriteFile(filepath.Join(string(right.Disk), "gone"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	s.Recheck("gone")
	if n := s.Root.Find("gone"); n.Gone != Missing || n.State != RightOnly || n.Mark() != '+' {
		t.Errorf("restored: gone %v, %c", n.Gone, n.Mark())
	}
	// Deleted from both sides again, it is gone as the type recorded.
	for _, root := range []string{left, string(right.Disk)} {
		if err := os.Symlink("x", filepath.Join(root, "ln")); err != nil {
			t.Fatal(err)
		}
	}
	right.statuses["ln"] = "D "
	right.recorded[""] = append(right.recorded[""], source.Recorded{Name: "ln", Mode: unix.S_IFLNK})
	s = Start(source.Disk(left), right, Options{Excludes: []string{"*.o"}}, nil)
	s.Wait()
	for _, root := range []string{left, string(right.Disk)} {
		if err := os.Remove(filepath.Join(root, "ln")); err != nil {
			t.Fatal(err)
		}
	}
	s.Recheck("ln")
	if n := s.Root.Find("ln"); n == nil || n.Gone != Symlink {
		t.Errorf("symlink deleted from both sides: %+v", n)
	}
}

func TestRecordedBelowFile(t *testing.T) {
	left := tree(t, map[string]string{"same": "x"})
	right := statusRoot{
		Disk:     source.Disk(tree(t, map[string]string{"same": "x", "repl": "file"})),
		statuses: map[string]string{"repl": "A ", "repl/old": "D "},
		listed:   new(sync.Map),
		recorded: map[string][]source.Recorded{
			"":     {{Name: "repl", Mode: unix.S_IFREG, Below: true}},
			"repl": {{Name: "old", Mode: unix.S_IFREG}},
		},
	}
	s := Start(source.Disk(left), right, Options{}, nil)
	s.Wait()
	n := s.Root.Find("repl")
	if n.IsDir() || !n.HasEntries() || n.State != RightOnly || n.Gone != Missing {
		t.Errorf("repl: dir %v, entries %v, %c, gone %v", n.IsDir(), n.HasEntries(), n.State.Mark(), n.Gone)
	}
	if old := s.Root.Find("repl/old"); old == nil || old.Gone != File || old.Status.String() != "D " || !n.HasStatus() {
		t.Errorf("repl/old: %+v", old)
	}
}

// TestUnlistedRecorded checks that the tracked entries recorded in a
// directory of the side with statuses that can be searched but not listed
// are looked up alone, with their statuses, on either side. One missing is
// gone, as is one recorded but not tracked, even though it is on disk, and
// the directory keeps the error listing it. Any other entry is unknown,
// also below an untracked directory there. Each is the same when read
// again, as after an edit, though those on disk can be read by name,
// except one not on disk, which is then found missing.
func TestUnlistedRecorded(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root reads everything")
	}
	for _, tc := range []struct {
		name  string
		right bool
	}{{"left", false}, {"right", true}} {
		right := tc.right
		t.Run(tc.name, func(t *testing.T) {
			plain := tree(t, map[string]string{"d/a": "x", "d/gone": "x", "d/other": "x", "d/staged": "s", "d/both": "b", "d/x/y": "y"})
			disk := tree(t, map[string]string{"d/a": "y", "d/untracked": "u", "d/staged": "s", "d/both": "b", "d/x/y": "y"})
			st := statusRoot{
				Disk:     source.Disk(disk),
				statuses: map[string]string{"d/a": " M", "d/gone": " D", "d/staged": "D "},
				listed:   new(sync.Map),
				recorded: map[string][]source.Recorded{
					"": {{Name: "d", Mode: unix.S_IFDIR, Below: true, Tracked: true}},
					"d": {
						{Name: "a", Mode: unix.S_IFREG, Tracked: true}, {Name: "gone", Mode: unix.S_IFREG, Tracked: true},
						{Name: "staged", Mode: unix.S_IFREG},
					},
				},
				hidden: map[string]bool{"d/untracked": true, "d/staged": true, "d/both": true, "d/x": true, "d/x/y": true},
			}
			d := filepath.Join(disk, "d")
			if err := os.Chmod(d, 0o111); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = os.Chmod(d, 0o755) })
			var s *Scan
			if right {
				s = Start(source.Disk(plain), st, Options{}, nil)
			} else {
				s = Start(st, source.Disk(plain), Options{}, nil)
			}
			s.Wait()
			side := func(n *Node) Side {
				if right {
					return n.R
				}
				return n.L
			}
			if n := s.Root.Find("d"); !errors.Is(side(n).Err, unix.EACCES) {
				t.Errorf("d: error %v, want EACCES", side(n).Err)
			}
			wants := map[string]struct {
				kind   Kind
				status string
			}{
				"d/a": {File, " M"}, "d/gone": {Missing, " D"}, "d/other": {Unknown, ""}, "d/staged": {Missing, "D "},
				"d/both": {Unknown, ""}, "d/x": {Unknown, ""}, "d/x/y": {Unknown, ""},
			}
			check := func(when string) {
				t.Helper()
				for p, want := range wants {
					n := s.Root.Find(p)
					var nl NotListedError
					if n == nil || side(n).Kind != want.kind || n.Status.String() != want.status ||
						(want.kind == Unknown) != errors.As(side(n).Err, &nl) {
						t.Errorf("%s: %s = %+v, want %v with status %q", when, p, n, want.kind, want.status)
					}
				}
			}
			check("scanned")
			if n := s.Root.Find("d/untracked"); n != nil {
				t.Errorf("d/untracked, not listed, is shown")
			}
			for p := range wants {
				s.Recheck(p)
			}
			// d/other, which isn't on disk, is found missing by its name.
			wants["d/other"] = struct {
				kind   Kind
				status string
			}{Missing, ""}
			check("read again")
		})
	}
}

// TestRecheckHidden checks that an entry on disk that the side with
// statuses doesn't show, as an ignored file, stays missing there when
// read again, as the scan left it, and that one that is shown is read
// again as it is. An error telling whether it is shown leaves the side
// unknown with the error.
func TestRecheckHidden(t *testing.T) {
	files := map[string]string{"ignored": "x", "shown": "x", "unsure": "x"}
	errListed := errors.New("index unreadable")
	st := statusRoot{
		Disk:      source.Disk(tree(t, files)),
		listed:    new(sync.Map),
		hidden:    map[string]bool{"ignored": true},
		listedErr: map[string]error{"unsure": errListed},
	}
	s := Start(source.Disk(tree(t, files)), st, Options{}, nil)
	s.Wait()
	if n := s.Root.Find("ignored"); n == nil || n.R.Kind != Missing {
		t.Fatalf("ignored = %+v, want missing", n)
	}
	for _, p := range []string{"ignored", "shown", "unsure"} {
		s.Recheck(p)
	}
	for p, want := range map[string]Kind{"ignored": Missing, "shown": File, "unsure": Unknown} {
		if n := s.Root.Find(p); n == nil || n.R.Kind != want {
			t.Errorf("%s read again = %+v, want %v", p, n, want)
		}
	}
	if n := s.Root.Find("unsure"); n != nil && !errors.Is(n.R.Err, errListed) {
		t.Errorf("unsure: error %v, want %v", n.R.Err, errListed)
	}
}

// TestRecheckParentGone checks that an entry on the side with statuses is
// missing when read again once its directory is removed, or replaced by a
// file or a symlink, as a new scan finds it, and not unknown, as one in a
// directory that can't be listed.
func TestRecheckParentGone(t *testing.T) {
	files := map[string]string{"gone/f": "x", "file/f": "x", "link/f": "x"}
	disk := tree(t, files)
	st := statusRoot{Disk: source.Disk(disk), listed: new(sync.Map)}
	s := Start(source.Disk(tree(t, files)), st, Options{}, nil)
	s.Wait()
	for _, dir := range []string{"gone", "file", "link"} {
		if err := os.RemoveAll(filepath.Join(disk, dir)); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(disk, "file"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("file", filepath.Join(disk, "link")); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{"gone/f", "file/f", "link/f"} {
		s.Recheck(p)
		if n := s.Root.Find(p); n == nil || n.R.Kind != Missing || n.R.Err != nil {
			t.Errorf("%s read again = %+v, want missing", p, n)
		}
	}
}

// TestRecordedError checks that an error reading what a directory of the
// side with statuses records leaves the directory unverified with the
// error, once, and that the entries read are shown with their statuses.
func TestRecordedError(t *testing.T) {
	plain := tree(t, map[string]string{"d/a": "x", "d/gone": "x"})
	disk := tree(t, map[string]string{"d/a": "x"})
	errTree := errors.New("tree missing")
	st := statusRoot{
		Disk:     source.Disk(disk),
		statuses: map[string]string{"d/gone": " D"},
		listed:   new(sync.Map),
		recorded: map[string][]source.Recorded{
			"":  {{Name: "d", Mode: unix.S_IFDIR, Below: true, Tracked: true}},
			"d": {{Name: "a", Mode: unix.S_IFREG, Tracked: true}, {Name: "gone", Mode: unix.S_IFREG, Tracked: true}},
		},
		recordedErr: map[string]error{"d": &fs.PathError{Op: "recorded", Path: "d", Err: errTree}},
	}
	s := Start(source.Disk(plain), st, Options{}, nil)
	s.Wait()
	d := s.Root.Find("d")
	if !errors.Is(d.R.Err, errTree) || d.R.Err.Error() != errTree.Error() || d.Mark() != '?' {
		t.Errorf("d: %q, mark %c, want the error once and ?", d.R.Err, d.Mark())
	}
	if n := s.Root.Find("d/gone"); n == nil || n.R.Kind != Missing || n.Status.String() != " D" {
		t.Errorf("d/gone = %+v, want missing with status \" D\"", n)
	}
	if n := s.Root.Find("d/a"); n == nil || n.State != Same {
		t.Errorf("d/a = %+v, want the same", n)
	}
}
