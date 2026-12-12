package mp4

import (
	"math/rand"
	"testing"

	"github.com/gravity-zero/mkvgo/internal/codec/bits"
)

// bitReader is the bit reader the audio and encryption parsers had before they took the shared one, kept as it
// was: the tests that read a config box back use it, and TestSharedBitReaderReadsAsTheOldOne holds the shared one
// to it.
type bitReader struct {
	data []byte
	pos  uint // in bits
	err  bool
}

// bits reads n (<=32) bits big-endian. On overrun it sets err and returns 0.
func (r *bitReader) bits(n int) uint32 {
	var v uint32
	for i := 0; i < n; i++ {
		bytePos := r.pos >> 3
		if int(bytePos) >= len(r.data) {
			r.err = true
			return 0
		}
		bit := (r.data[bytePos] >> (7 - (r.pos & 7))) & 1
		v = v<<1 | uint32(bit)
		r.pos++
	}
	return v
}

func (r *bitReader) skip(n int) { r.pos += uint(n) }

// TestSharedBitReaderReadsAsTheOldOne: over random data and random runs of the reads and skips the parsers make
// (0 to 32 bits read, any count skipped), bits.Reader gives the old reader's values and its error at every step,
// and its position as long as neither failed, which is as long as a parser looks at it.
func TestSharedBitReaderReadsAsTheOldOne(t *testing.T) {
	rng := rand.New(rand.NewSource(1))
	for round := range 20000 {
		data := make([]byte, rng.Intn(12))
		rng.Read(data)
		old, shared := &bitReader{data: data}, &bits.Reader{Data: data}
		for step := range 40 {
			if rng.Intn(4) == 0 {
				n := rng.Intn(40)
				old.skip(n)
				shared.Advance(n)
			} else {
				n := rng.Intn(33)
				if n == 0 && int(old.pos) > len(data)*8 {
					n = 1 // no parser reads no bit after skipping past the end
				}
				if a, b := old.bits(n), shared.U(n); a != b {
					t.Fatalf("round %d step %d: %d bits read %d, the old reader %d", round, step, n, b, a)
				}
			}
			if old.err != shared.Err || (!old.err && int(old.pos) != shared.Pos) {
				t.Fatalf("round %d step %d: err %v at bit %d, the old reader err %v at bit %d", round, step, shared.Err, shared.Pos, old.err, old.pos)
			}
		}
	}
}
