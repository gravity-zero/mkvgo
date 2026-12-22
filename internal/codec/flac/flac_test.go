package flac

import "testing"

func TestParseFrameHeader(t *testing.T) {
	seal := func(b ...byte) []byte { return append(b, CRC8(b)) }
	for _, c := range []struct {
		name string
		b    []byte
		want FrameHeader
		n    int
	}{
		{"fixed 4096", seal(0xFF, 0xF8, 0xC0, 0x18, 5), FrameHeader{Number: 5, BlockSize: 4096}, 6},
		{"variable, size on 16 bits", seal(0xFF, 0xF9, 0x70, 0x18, 0, 0x0F, 0x9F), FrameHeader{Variable: true, BlockSize: 4000}, 8},
		{"cut inside", []byte{0xFF, 0xF8, 0xC0, 0x18}, FrameHeader{}, -1},
		{"not a header", []byte{0xFC, 1, 2, 3, 4, 5}, FrameHeader{}, 0},
	} {
		h, n := ParseFrameHeader(c.b)
		if n != c.n || n > 0 && h != c.want {
			t.Errorf("%s: %+v, %d, want %+v, %d", c.name, h, n, c.want, c.n)
		}
	}
	bad := seal(0xFF, 0xF8, 0xC0, 0x18, 5)
	bad[5] ^= 1
	if _, n := ParseFrameHeader(bad); n != 0 {
		t.Errorf("a wrong checksum: length %d, want 0", n)
	}
}
