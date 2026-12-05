// SPDX-FileCopyrightText: 2026 Philip Eklöf
//
// SPDX-License-Identifier: MIT

package archive

import "testing"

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
