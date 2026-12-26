// SPDX-FileCopyrightText: 2026 Philip Eklöf
//
// SPDX-License-Identifier: MIT

package archive

import (
	"bytes"
	"encoding/binary"
	"errors"
	"io"
	"slices"
	"strings"
	"testing"
	"testing/iotest"

	"pxy.se/go/compress/zstd"
)

// TestParseDictLimit checks the sizes BINATE_DICT_LIMIT takes, 0 for none
// or one of at least 1M, and that others fail.
func TestParseDictLimit(t *testing.T) {
	for v, want := range map[string]int64{
		"":        DefaultDictLimit,
		"0":       0,
		"1M":      1 << 20,
		"1048576": 1 << 20,
		"4096K":   4 << 20,
		"256M":    256 << 20,
		"3G":      3 << 30,
	} {
		if got, err := ParseDictLimit(v); err != nil || got != want {
			t.Errorf("%q: got %d, %v", v, got, err)
		}
	}
	for _, v := range []string{"1", "1023K", "-1", "1.5G", "256m", "256MB", "M", " 1G", "9999999999G"} {
		if got, err := ParseDictLimit(v); err == nil {
			t.Errorf("%q: got %d", v, got)
		}
	}
}

func TestFormatSize(t *testing.T) {
	for n, want := range map[int64]string{128 << 20: "128M", 3 << 30: "3G", 1536 << 10: "1536K", 1<<20 + 1: "1048577"} {
		if got := formatSize(n); got != want {
			t.Errorf("%d: got %q", n, got)
		}
	}
}

// zstdFrame returns a zstd frame that holds data in one raw block. The
// window is 1 KiB shifted by the given number of bits.
func zstdFrame(shift byte, data string) []byte {
	b := []byte{0x28, 0xb5, 0x2f, 0xfd, 0, shift << 3}
	block := uint32(len(data))<<3 | 1
	b = append(b, byte(block), byte(block>>8), byte(block>>16))
	return append(b, data...)
}

// zstdSegment returns the start of a zstd frame of a single segment, whose
// window is its size.
func zstdSegment(size uint32) []byte {
	return binary.LittleEndian.AppendUint32([]byte{0x28, 0xb5, 0x2f, 0xfd, 2<<6 | 1<<5}, size)
}

// TestNewZstdReader checks that the frames of a stream are read one after
// another, and that only a frame whose window is over the dictionary limit
// fails with a DictLimitError, and not a damaged one with a block larger
// than its window.
func TestNewZstdReader(t *testing.T) {
	t.Cleanup(func() { SetDictLimit(DefaultDictLimit) })
	skippable := []byte{0x5f, 0x2a, 0x4d, 0x18, 3, 0, 0, 0, 'x', 'y', 'z'}
	large := strings.Repeat("a", 2<<10)
	for _, c := range []struct {
		name  string
		parts [][]byte
		want  string
		err   error
		// limited is set for an error of the dictionary limit.
		limited bool
	}{
		{name: "nothing"},
		{name: "one frame", parts: [][]byte{zstdFrame(0, "a")}, want: "a"},
		{name: "an empty frame between others", parts: [][]byte{zstdFrame(0, "a"), zstdFrame(0, ""), zstdFrame(1, large)}, want: "a" + large},
		{name: "skippable frames around others", parts: [][]byte{skippable, skippable, zstdFrame(0, "a"), skippable, zstdFrame(0, "b"), skippable}, want: "ab"},
		{name: "only a skippable frame", parts: [][]byte{skippable}},
		{name: "a window of the limit", parts: [][]byte{zstdFrame(10, "a")}, want: "a"},
		{name: "a window over the limit", parts: [][]byte{zstdFrame(11, "a")}, limited: true},
		{name: "a window over the limit later", parts: [][]byte{zstdFrame(0, "a"), skippable, zstdFrame(11, "b")}, want: "a", limited: true},
		{name: "a single segment over the limit", parts: [][]byte{zstdSegment(1<<20 + 1)}, limited: true},
		{name: "a block larger than the window", parts: [][]byte{zstdFrame(0, large)}, err: zstd.ErrWindowSizeExceeded},
		{name: "a block larger than the window later", parts: [][]byte{zstdFrame(0, "a"), skippable, zstdFrame(0, large)}, want: "a", err: zstd.ErrWindowSizeExceeded},
		{name: "text after a frame", parts: [][]byte{zstdFrame(0, "a"), []byte("text")}, want: "a", err: zstd.ErrMagicMismatch},
		{name: "a header cut short", parts: [][]byte{zstdFrame(0, "a"), zstdFrame(0, "b")[:5]}, want: "a", err: io.ErrUnexpectedEOF},
		{name: "a block cut short", parts: [][]byte{zstdFrame(0, "abc")[:10]}, err: io.ErrUnexpectedEOF},
		{name: "a skippable frame cut short", parts: [][]byte{zstdFrame(0, "a"), skippable[:9]}, want: "a", err: io.ErrUnexpectedEOF},
	} {
		t.Run(c.name, func(t *testing.T) {
			SetDictLimit(1 << 20)
			z, err := NewZstdReader(bytes.NewReader(slices.Concat(c.parts...)))
			if err != nil {
				t.Fatal(err)
			}
			got, err := io.ReadAll(z)
			if string(got) != c.want {
				t.Errorf("got %d bytes, want %d", len(got), len(c.want))
			}
			if _, limited := errors.AsType[*DictLimitError](err); limited != c.limited || !limited && !errors.Is(err, c.err) {
				t.Errorf("got error %v, want %v, of the limit %v", err, c.err, c.limited)
			}
			if _, again := z.Read(make([]byte, 1)); err != nil && again != err {
				t.Errorf("got error %v, and then %v", err, again)
			}
			if err := z.Close(); err != nil {
				t.Error(err)
			}
		})
	}
	SetDictLimit(0)
	z, err := NewZstdReader(bytes.NewReader(zstdFrame(11, "a")))
	if err != nil {
		t.Fatal(err)
	}
	if got, err := io.ReadAll(z); err != nil || string(got) != "a" {
		t.Errorf("without a limit: got %q, %v", got, err)
	}
	_ = z.Close()
}

// TestNewZstdReaderShort checks that short zstd frames are read without
// waiting for what follows them, where the stream fails here, as it does at
// the limit of what detecting a format reads.
func TestNewZstdReaderShort(t *testing.T) {
	stop := errors.New("read past the frames")
	data := slices.Concat(zstdFrame(0, "a"), []byte{0x50, 0x2a, 0x4d, 0x18, 0, 0, 0, 0}, zstdFrame(0, "b"))
	z, err := NewZstdReader(io.MultiReader(bytes.NewReader(data), iotest.ErrReader(stop)))
	if err != nil {
		t.Fatal(err)
	}
	if got, err := io.ReadAll(z); err != stop || string(got) != "ab" {
		t.Errorf("got %q, %v", got, err)
	}
	if err := z.Close(); err != nil {
		t.Error(err)
	}
}
