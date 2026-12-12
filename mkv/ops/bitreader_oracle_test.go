package ops

import (
	"math/rand"
	"testing"

	"github.com/gravity-zero/mkvgo/internal/codec/bits"
)

// TestSharedBitReaderReadsAsTheOldOne: on random bytes and random runs of reads, internal/codec/bits gives the
// values, the failure and, up to it, the positions the reader this package had gave. Past a failed read the two
// part: the old one read on from where it stood.
func TestSharedBitReaderReadsAsTheOldOne(t *testing.T) {
	rng := rand.New(rand.NewSource(7))
	for round := 0; round < 20000; round++ {
		data := make([]byte, rng.Intn(24))
		rng.Read(data)
		if rng.Intn(3) == 0 { // runs of zeros, for the long Exp-Golomb prefixes
			for i := range data {
				if rng.Intn(4) != 0 {
					data[i] = 0
				}
			}
		}
		old, shared := oracleExpGolomb{data: data}, bits.Reader{Data: data}
		for step := 0; step < 40 && !old.err; step++ {
			var a, b uint32
			n := -1
			switch rng.Intn(3) {
			case 0:
				a, b = old.ue(), shared.UE()
			case 1:
				n = rng.Intn(33)
				a, b = old.bits(n), shared.U(n)
			default:
				n = rng.Intn(80)
				old.bits(n)
				shared.Skip(n)
			}
			if a != b || old.err != shared.Err || (!old.err && old.pos != shared.Pos) {
				t.Fatalf("round %d, step %d (width %d) of %x: old %d, failed %v, at %d; shared %d, failed %v, at %d",
					round, step, n, data, a, old.err, old.pos, b, shared.Err, shared.Pos)
			}
		}
	}
}
