package ebml

import (
	"bytes"
	"testing"
)

// TestNullPadLen: 1 to MaxNullPad null bytes ended by another byte are padding; none, more, or a run the bytes do not
// see the end of are not.
func TestNullPadLen(t *testing.T) {
	pad := func(n int) []byte { return append(make([]byte, n), 0x1F) }
	for _, tc := range []struct {
		name string
		b    []byte
		want int
	}{
		{"empty", nil, 0},
		{"no run", []byte{0x1F, 0}, 0},
		{"one", pad(1), 1},
		{"max", pad(MaxNullPad), MaxNullPad},
		{"past max", pad(MaxNullPad + 1), 0},
		{"no end", make([]byte, 8), 0},
	} {
		if got := NullPadLen(tc.b); got != tc.want {
			t.Errorf("%s: %d, want %d", tc.name, got, tc.want)
		}
	}
}

// TestNullPadAt: the run counts only when the byte that ends it lies before end.
func TestNullPadAt(t *testing.T) {
	r := bytes.NewReader(append([]byte{0x1F, 0, 0, 0}, 0x1A, 0x45))
	for _, tc := range []struct {
		off, end, want int64
	}{
		{1, -1, 3},
		{1, 5, 3},
		{1, 4, 0},
		{0, -1, 0},
	} {
		if got := NullPadAt(r, tc.off, tc.end); got != tc.want {
			t.Errorf("at %d before %d: %d, want %d", tc.off, tc.end, got, tc.want)
		}
	}
}
