package ogg

import (
	"hash/crc32"
	"testing"
)

// TestCRCIsTheUnreflectedCRC32: the table matches a bitwise reckoning, and continuing over two halves gives the whole.
func TestCRCIsTheUnreflectedCRC32(t *testing.T) {
	bitwise := func(b []byte) uint32 {
		var c uint32
		for _, x := range b {
			c ^= uint32(x) << 24
			for range 8 {
				if c&0x80000000 != 0 {
					c = c<<1 ^ 0x04C11DB7
				} else {
					c <<= 1
				}
			}
		}
		return c
	}
	b := []byte("OggS\x00\x02 a page that is not one, checksummed all the same")
	if got, want := CRC(0, b), bitwise(b); got != want {
		t.Fatalf("CRC %08x, bitwise %08x", got, want)
	}
	if CRC(CRC(0, b[:9]), b[9:]) != CRC(0, b) {
		t.Fatal("continuing over two halves differs from the whole")
	}
	if CRC(0, b) == crc32.ChecksumIEEE(b) {
		t.Fatal("the reflected IEEE checksum is not the Ogg one")
	}
}

// TestOpusPacketSamples: each mode's frame length, times the frames the TOC code states.
func TestOpusPacketSamples(t *testing.T) {
	for _, c := range []struct {
		p    []byte
		want int
	}{
		{nil, 0},
		{[]byte{0 << 3}, 480},
		{[]byte{3 << 3}, 2880},
		{[]byte{13 << 3}, 960},
		{[]byte{16 << 3}, 120},
		{[]byte{31<<3 | 1}, 1920},
		{[]byte{31<<3 | 2}, 1920},
		{[]byte{31<<3 | 3}, 0},
		{[]byte{31<<3 | 3, 0x45}, 5 * 960},
	} {
		if got := OpusPacketSamples(c.p); got != c.want {
			t.Errorf("% x: %d samples, want %d", c.p, got, c.want)
		}
	}
}
