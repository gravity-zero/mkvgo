package dovi

import (
	"math/rand"
	"testing"

	"github.com/gravity-zero/mkvgo/internal/codec/bits"
)

// oldBitReader is the RPU bit reader as it was before it read through bits.Reader, kept as the oracle.
type oldBitReader struct {
	b   []byte
	pos int
	err error
}

func (r *oldBitReader) left() int { return len(r.b)*8 - r.pos }

func (r *oldBitReader) bits(n int) uint64 {
	if r.err != nil {
		return 0
	}
	if n > r.left() {
		r.err = errShort
		return 0
	}
	var v uint64
	for ; n > 0; n-- {
		v = v<<1 | uint64(r.b[r.pos>>3]>>(7-r.pos&7)&1)
		r.pos++
	}
	return v
}

func (r *oldBitReader) flag() bool { return r.bits(1) == 1 }

func (r *oldBitReader) ue() uint64 {
	zeros := 0
	for r.err == nil && r.bits(1) == 0 {
		if zeros++; zeros > 32 {
			r.err = errExpGolom
		}
	}
	return 1<<zeros - 1 + r.bits(zeros)
}

func (r *oldBitReader) align() bool {
	zero := true
	for r.err == nil && r.pos&7 != 0 {
		zero = r.bits(1) == 0 && zero
	}
	return zero
}

// TestBitReaderReadsAsTheOldOne: over random data, sparse enough for long Exp-Golomb codes, and random runs of
// every read an RPU parser makes, the reader gives the old one's value, error and position at every step.
func TestBitReaderReadsAsTheOldOne(t *testing.T) {
	rng := rand.New(rand.NewSource(1))
	for round := range 20000 {
		data := make([]byte, rng.Intn(24))
		for i := range data {
			if rng.Intn(3) == 0 {
				data[i] = byte(rng.Intn(256))
			}
		}
		start := rng.Intn(9)
		old, cur := &oldBitReader{b: data, pos: start}, &bitReader{Reader: bits.Reader{Data: data, Pos: start}}
		for step := range 30 {
			var a, b uint64
			switch rng.Intn(5) {
			case 0:
				a, b = old.ue(), cur.ue()
			case 1:
				if old.align() != cur.align() {
					t.Fatalf("round %d step %d: align differs", round, step)
				}
			case 2:
				if old.flag() != cur.flag() {
					t.Fatalf("round %d step %d: flag differs", round, step)
				}
			default:
				n := rng.Intn(72) - 1
				a, b = old.bits(n), cur.bits(n)
			}
			if a != b || old.err != cur.err || old.pos != cur.Pos || old.left() != cur.left() {
				t.Fatalf("round %d step %d: read %d, err %v, bit %d; the old reader %d, %v, %d", round, step, b, cur.err, cur.Pos, a, old.err, old.pos)
			}
		}
	}
}
