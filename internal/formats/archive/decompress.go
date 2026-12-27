// SPDX-FileCopyrightText: 2026 Philip Eklöf
//
// SPDX-License-Identifier: MIT

package archive

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"math"
	"regexp"
	"strconv"

	"pxy.se/go/compress/lzma"
	"pxy.se/go/compress/xz"
	"pxy.se/go/compress/zstd"
)

// DictLimitEnv is the environment variable of the dictionary limit (see
// SetDictLimit).
const DictLimitEnv = "BINATE_DICT_LIMIT"

// DefaultDictLimit is the dictionary limit unless DictLimitEnv sets
// another, as the zstd command's. It is of every preset of xz's, and of
// all zstd reads without --long or --memory.
const DefaultDictLimit = 128 << 20

// dictLimit is the dictionary limit, or 0 for none.
var dictLimit int64 = DefaultDictLimit

// SetDictLimit sets the largest dictionary, or window, a stream
// compressed with xz, lzma or zstd may declare, as a limit of the memory
// decompressing it takes, or 0 for none. A stream declaring a larger one
// fails with a DictLimitError.
func SetDictLimit(n int64) {
	dictLimit = n
}

// sizePattern is a size as DictLimitEnv gives one.
var sizePattern = regexp.MustCompile(`^([0-9]+)([KMG]?)$`)

// ParseDictLimit returns the dictionary limit v, the value of
// DictLimitEnv, gives: 0 for none or a size of at least 1M, in bytes or
// with K, M or G after it, as "256M". Of "", it's the default.
func ParseDictLimit(v string) (int64, error) {
	if v == "" {
		return DefaultDictLimit, nil
	}
	if m := sizePattern.FindStringSubmatch(v); m != nil {
		shift := map[string]int{"": 0, "K": 10, "M": 20, "G": 30}[m[2]]
		n, err := strconv.ParseInt(m[1], 10, 64)
		if err == nil && n <= math.MaxInt64>>shift && (n == 0 || n<<shift >= 1<<20) {
			return n << shift, nil
		}
	}
	return 0, fmt.Errorf("environment variable %s must be 0 or a size of at least 1M, as 256M or 1G, but is \"%s\"", DictLimitEnv, v)
}

// formatSize returns n as DictLimitEnv gives it, as "128M".
func formatSize(n int64) string {
	for _, u := range []struct {
		suffix string
		shift  int
	}{{"G", 30}, {"M", 20}, {"K", 10}} {
		if n%(1<<u.shift) == 0 {
			return strconv.FormatInt(n>>u.shift, 10) + u.suffix
		}
	}
	return strconv.FormatInt(n, 10)
}

// MaxWindow returns the dictionary limit as the MaxWindow of the options
// of pxy.se/go/initrd and pxy.se/go/deb takes it.
func MaxWindow() int64 {
	if dictLimit == 0 {
		return math.MaxInt64
	}
	return dictLimit
}

// dictCap returns the dictionary limit as lzma and xz take it, or 0 for
// none.
func dictCap() int {
	if dictLimit == 0 || dictLimit >= lzma.MaxDictCap || dictLimit >= math.MaxInt {
		return 0
	}
	return max(int(dictLimit), lzma.MinDictCap)
}

// NewXZReader returns a reader of the xz streams in r, decompressed, of
// dictionaries within the limit (see SetDictLimit).
func NewXZReader(r io.Reader) (io.Reader, error) {
	z, err := xz.ReaderConfig{DictCap: dictCap()}.NewReader(r)
	if err != nil {
		return nil, DictLimitErr(err)
	}
	return limitErrs{z}, nil
}

// NewLZMAReader returns a reader of the lzma stream in r, decompressed,
// of a dictionary within the limit (see SetDictLimit).
func NewLZMAReader(r io.Reader) (io.Reader, error) {
	c := lzma.ReaderConfig{DictCap: dictCap()}
	if c.DictCap == 0 {
		c.DictCap = int(min(lzma.MaxDictCap, math.MaxInt))
	}
	z, err := c.NewReader(r)
	if err != nil {
		return nil, DictLimitErr(err)
	}
	return limitErrs{z}, nil
}

// maxZstdWindow is the largest window zstd's decoder takes.
const maxZstdWindow = 1<<41 + 7<<38

// NewZstdReader returns a reader of the zstd frames in r, decompressed,
// of windows within the limit (see SetDictLimit).
func NewZstdReader(r io.Reader) (io.ReadCloser, error) {
	window := uint64(maxZstdWindow)
	if dictLimit != 0 {
		window = uint64(min(max(dictLimit, zstd.MinWindowSize), maxZstdWindow))
	}
	// Of a stream, the memory limit, of 64 GiB by default, caps only the
	// window.
	z, err := zstd.NewReader(nil, zstd.WithDecoderMultistream(false), zstd.WithDecoderMaxWindow(window), zstd.WithDecoderMaxMemory(window))
	if err != nil {
		return nil, err
	}
	f := &zstdFrames{br: bufio.NewReader(r), z: z}
	f.err = f.next()
	return f, nil
}

// zstdFrames reads zstd frames one after another. It checks the window in
// the header of each frame before the decoder reads it, as the decoder
// returns the same error for a window over the limit and for damaged data
// with a block that exceeds its size limit.
type zstdFrames struct {
	br *bufio.Reader
	z  *zstd.Decoder
	// err is how the stream ended, io.EOF or an error, once it has.
	err error
}

func (f *zstdFrames) Read(b []byte) (int, error) {
	for f.err == nil {
		n, err := f.z.Read(b)
		if n > 0 || err == nil {
			// The decoder returns the error again on the next read.
			return n, nil
		}
		if err == io.EOF {
			err = f.next()
		}
		f.err = err
	}
	return 0, f.err
}

// next starts the decoder on the next frame, after any skippable ones. It
// returns io.EOF if there is none, and a DictLimitError if the window of
// the frame is over the limit. It waits for no more than the header, as the
// stream may have nothing after a short frame for now, or fail there.
func (f *zstdFrames) next() error {
	for n := 1; ; n++ {
		head, err := f.br.Peek(n)
		if err == io.EOF && n > 1 {
			err = io.ErrUnexpectedEOF
		}
		if err != nil {
			return err
		}
		var h zstd.Header
		err = h.Decode(head)
		if err == io.ErrUnexpectedEOF {
			// The header is longer.
			continue
		}
		if err != nil {
			return err
		}
		if h.Skippable {
			_, err := io.CopyN(io.Discard, f.br, int64(h.HeaderSize)+int64(h.SkippableSize))
			if err == io.EOF {
				err = io.ErrUnexpectedEOF
			}
			if err != nil {
				return err
			}
			n = 0
			continue
		}
		window := h.WindowSize
		if h.SingleSegment {
			window = h.FrameContentSize
		}
		if dictLimit != 0 && window > uint64(dictLimit) {
			return &DictLimitError{Err: zstd.ErrWindowSizeExceeded, limit: dictLimit}
		}
		return f.z.Reset(f.br)
	}
}

func (f *zstdFrames) Close() error {
	f.z.Close()
	return nil
}

// limitErrs reads r, its errors of a stream over the dictionary limit
// DictLimitErrors.
type limitErrs struct {
	r io.Reader
}

func (l limitErrs) Read(b []byte) (int, error) {
	n, err := l.r.Read(b)
	return n, DictLimitErr(err)
}

// DictLimitError is the error of a stream declaring a dictionary, or
// window, over the limit (see SetDictLimit).
type DictLimitError struct {
	// Err is the decompressor's.
	Err   error
	limit int64
}

// Error says how to raise the limit.
func (e *DictLimitError) Error() string {
	return fmt.Sprintf("compressed with a dictionary larger than the limit of %s, which %s can raise", formatSize(e.limit), DictLimitEnv)
}

func (e *DictLimitError) Unwrap() error { return e.Err }

// DictLimitErr returns err, as a DictLimitError if it is of a stream of
// xz, lzma or zstd over the dictionary limit. It also takes the error of a
// damaged zstd block that exceeds its size limit for one, as the decoder
// returns the same error for both.
func DictLimitErr(err error) error {
	if err == nil || dictLimit == 0 {
		return err
	}
	if _, ok := errors.AsType[*DictLimitError](err); ok {
		return err
	}
	if _, ok := errors.AsType[*lzma.ErrDictSize](err); ok || errors.Is(err, zstd.ErrWindowSizeExceeded) || errors.Is(err, zstd.ErrDecoderSizeExceeded) {
		return &DictLimitError{Err: err, limit: dictLimit}
	}
	return err
}
