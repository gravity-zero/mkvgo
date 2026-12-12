// Package vorbis reads the block sizes a Vorbis stream's headers give its packets, and lays out and splits the
// Xiph-laced headers a CodecPrivate holds.
package vorbis

// Blocks is what a Vorbis audio packet's sample count takes: the two block sizes and each mode's blockflag.
type Blocks struct {
	size     [2]int
	long     []bool
	modeBits int
}

// BlockSize is the block an audio packet codes, 0 for an empty or a header packet or a mode the setup lacks.
func (vb Blocks) BlockSize(p []byte) int {
	if len(p) == 0 || p[0]&1 != 0 {
		return 0
	}
	mode := int(p[0]>>1) & (1<<vb.modeBits - 1)
	if mode >= len(vb.long) {
		return 0
	}
	if vb.long[mode] {
		return vb.size[1]
	}
	return vb.size[0]
}

// ParseBlocks reads the block sizes from the identification header and the modes' blockflags from the end of the
// setup header, read backwards from its framing bit as the modes are the last thing it holds; the codebooks before
// them need no parsing. The mode count is the last one whose 6-bit field agrees with the modes read.
func ParseBlocks(ident, setup []byte) (Blocks, bool) {
	var vb Blocks
	if len(ident) < 30 || len(setup) < 8 || setup[0] != 5 || string(setup[1:7]) != "vorbis" {
		return vb, false
	}
	e0, e1 := int(ident[28]&0x0F), int(ident[28]>>4)
	if e0 < 6 || e1 > 13 || e0 > e1 {
		return vb, false
	}
	vb.size = [2]int{1 << e0, 1 << e1}
	r := backBits{b: setup, pos: len(setup) * 8}
	for {
		bit, ok := r.read(1)
		if !ok {
			return vb, false
		}
		if bit == 1 {
			break
		}
	}
	var flags []bool
	count := 0
	for len(flags) < 64 && r.pos >= 41+6 {
		mapping, _ := r.read(8)
		transform, _ := r.read(16)
		window, _ := r.read(16)
		if mapping > 63 || transform != 0 || window != 0 {
			break
		}
		flag, _ := r.read(1)
		flags = append(flags, flag == 1)
		if n, _ := r.peek(6); int(n)+1 == len(flags) {
			count = len(flags)
		}
	}
	if count == 0 {
		return vb, false
	}
	for i := range count { // read last mode first
		vb.long = append(vb.long, flags[count-1-i])
	}
	for 1<<vb.modeBits < count {
		vb.modeBits++
	}
	return vb, true
}

// backBits reads an LSB-first bit stream backwards from bit pos, each value most significant bit first: a field
// written last comes back first, its value intact.
type backBits struct {
	b   []byte
	pos int
}

func (r *backBits) read(n int) (uint32, bool) {
	if r.pos < n {
		return 0, false
	}
	var v uint32
	for range n {
		r.pos--
		v = v<<1 | uint32(r.b[r.pos/8]>>(r.pos%8)&1)
	}
	return v, true
}

func (r backBits) peek(n int) (uint32, bool) { return r.read(n) }
