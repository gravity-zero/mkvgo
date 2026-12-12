// Package bits reads a bitstream MSB first, with the Exp-Golomb and uvlc codes H.264, HEVC and AV1 headers use.
package bits

// Reader reads Data MSB first from bit Pos; a read past the end sets Err, moves Pos to the end and yields 0.
type Reader struct {
	Data []byte
	Pos  int
	Err  bool
}

// U reads an n-bit unsigned value; n outside 0 to 32 sets Err and moves Pos to the end.
func (r *Reader) U(n int) uint32 {
	if n < 0 || n > 32 || r.Pos+n > len(r.Data)*8 {
		r.Err = true
		r.Pos = len(r.Data) * 8
		return 0
	}
	var v uint32
	for i := 0; i < n; i++ {
		v = v<<1 | uint32(r.Data[r.Pos>>3]>>(7-uint(r.Pos&7))&1)
		r.Pos++
	}
	return v
}

// Skip passes over n bits, any count; passing the end sets Err and moves Pos to the end.
func (r *Reader) Skip(n int) {
	if n < 0 || r.Pos+n > len(r.Data)*8 {
		r.Err = true
		r.Pos = len(r.Data) * 8
		return
	}
	r.Pos += n
}

// U64 reads an n-bit unsigned value of up to 64 bits, as U reads one of up to 32.
func (r *Reader) U64(n int) uint64 {
	if n <= 32 {
		return uint64(r.U(n))
	}
	if n > 64 || r.Pos+n > len(r.Data)*8 {
		r.Err = true
		r.Pos = len(r.Data) * 8
		return 0
	}
	hi := uint64(r.U(n - 32))
	return hi<<32 | uint64(r.U(32))
}

// Advance moves Pos n bits on without looking at the end: the read that follows tells whether it passed it.
func (r *Reader) Advance(n int) { r.Pos += n }

// Flag reads one bit as a bool.
func (r *Reader) Flag() bool { return r.U(1) == 1 }

// UE reads an Exp-Golomb ue(v) of at most 31 leading zeros; it yields 0 once Err is set.
func (r *Reader) UE() uint32 {
	zeros := 0
	for !r.Err && r.U(1) == 0 {
		if zeros++; zeros > 31 {
			r.Err = true
		}
	}
	if r.Err {
		return 0
	}
	return uint32((uint64(1)<<zeros)-1) + r.U(zeros)
}

// UEMax reads a ue(v) the syntax bounds by max; a larger value sets Err and yields 0, so a forged count cannot make
// a loop spin.
func (r *Reader) UEMax(max uint32) uint32 {
	v := r.UE()
	if v > max {
		r.Err = true
		return 0
	}
	return v
}

// SE reads a signed Exp-Golomb se(v).
func (r *Reader) SE() int32 {
	k := r.UE()
	if k&1 == 1 {
		return int32(k/2) + 1
	}
	return -int32(k / 2)
}

// UVLC reads an AV1 uvlc(): its leading zeros, then that many bits; 32 zeros or more yield 0xFFFFFFFF.
func (r *Reader) UVLC() uint32 {
	zeros := 0
	for !r.Flag() {
		if r.Err {
			return 0
		}
		zeros++
	}
	if zeros >= 32 {
		return 0xFFFFFFFF
	}
	return r.U(zeros) + (1<<zeros - 1)
}
