// Package flac reads the header a FLAC frame opens on.
package flac

// FrameHeader is what a frame header says about the frame's place in the stream.
type FrameHeader struct {
	Variable  bool // each frame states its own size, else all but the last hold BlockSize
	Number    uint64
	BlockSize int
}

// ParseFrameHeader parses the frame header b opens on: its length, 0 when b holds none, -1 when b ends inside one.
func ParseFrameHeader(b []byte) (FrameHeader, int) {
	var h FrameHeader
	if len(b) < 4 {
		if len(b) >= 1 && b[0] != 0xFF || len(b) >= 2 && b[1]&0xFE != 0xF8 {
			return h, 0
		}
		return h, -1
	}
	if b[0] != 0xFF || b[1]&0xFE != 0xF8 {
		return h, 0
	}
	h.Variable = b[1]&1 == 1
	bsCode, srCode, chans, size := b[2]>>4, b[2]&0x0F, b[3]>>4, b[3]>>1&7
	if bsCode == 0 || srCode == 15 || chans > 10 || size == 3 || b[3]&1 != 0 {
		return h, 0
	}
	pos := 4
	if len(b) == pos {
		return h, -1
	}
	numLen := 0
	switch c := b[pos]; {
	case c < 0x80:
		numLen = 1
	case c&0xE0 == 0xC0:
		numLen = 2
	case c&0xF0 == 0xE0:
		numLen = 3
	case c&0xF8 == 0xF0:
		numLen = 4
	case c&0xFC == 0xF8:
		numLen = 5
	case c&0xFE == 0xFC:
		numLen = 6
	case c == 0xFE && h.Variable:
		numLen = 7
	default:
		return h, 0
	}
	extra := codeBytes(bsCode, 6) + codeBytes(srCode, 12)
	if len(b) < pos+numLen+extra+1 {
		return h, -1
	}
	if numLen == 1 {
		h.Number = uint64(b[pos])
	} else {
		h.Number = uint64(b[pos] & (0x7F >> numLen))
		for _, c := range b[pos+1 : pos+numLen] {
			if c&0xC0 != 0x80 {
				return h, 0
			}
			h.Number = h.Number<<6 | uint64(c&0x3F)
		}
	}
	pos += numLen
	switch {
	case bsCode == 1:
		h.BlockSize = 192
	case bsCode <= 5:
		h.BlockSize = 576 << (bsCode - 2)
	case bsCode == 6:
		h.BlockSize = int(b[pos]) + 1
		pos++
	case bsCode == 7:
		h.BlockSize = int(b[pos])<<8 | int(b[pos+1]) + 1
		pos += 2
	default:
		h.BlockSize = 256 << (bsCode - 8)
	}
	pos += codeBytes(srCode, 12)
	if CRC8(b[:pos]) != b[pos] {
		return h, 0
	}
	return h, pos + 1
}

// codeBytes is how many bytes a block size code (base 6) or a sample rate code (base 12) adds to the header.
func codeBytes(code, base byte) int {
	switch {
	case code == base:
		return 1
	case code == base+1 || base == 12 && code == 14:
		return 2
	}
	return 0
}

var crc8Table = func() (t [256]byte) {
	for i := range t {
		c := byte(i)
		for range 8 {
			c = c<<1 ^ byte(0x07*int(c>>7))
		}
		t[i] = c
	}
	return t
}()

// CRC8 is the frame header checksum: polynomial 0x07, initial 0.
func CRC8(b []byte) byte {
	var c byte
	for _, x := range b {
		c = crc8Table[c^x]
	}
	return c
}
