package av1

import "testing"

// TestLeb128: values end on the first byte without its high bit, within 8 bytes; a cut or longer one reads as none.
func TestLeb128(t *testing.T) {
	for _, c := range []struct {
		b []byte
		v uint64
		n int
	}{
		{[]byte{0}, 0, 1},
		{[]byte{0x7F, 0xFF}, 127, 1},
		{[]byte{0x80, 0x01}, 128, 2},
		{[]byte{0xE5, 0x8E, 0x26}, 624485, 3},
		{[]byte{0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0x7F}, 1<<56 - 1, 8},
		{nil, 0, 0},
		{[]byte{0x80}, 0, 0},
		{[]byte{0x80, 0x80, 0x80, 0x80, 0x80, 0x80, 0x80, 0x80, 0x01}, 0, 0},
	} {
		if v, n := Leb128(c.b); v != c.v || n != c.n {
			t.Errorf("% x: %d, %d; want %d, %d", c.b, v, n, c.v, c.n)
		}
	}
}
