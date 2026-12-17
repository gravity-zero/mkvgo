package ops

import (
	"bufio"
	"io"

	"github.com/gravity-zero/mkvgo/ebml"
)

// maxZeroGap is the longest run of null bytes a top-level walk steps over between two elements (ebml.MaxNullPad).
const maxZeroGap = ebml.MaxNullPad

// zeroGapLen is ebml.NullPadLen.
func zeroGapLen(b []byte) int { return ebml.NullPadLen(b) }

// zeroGapEnd reports where a run of null bytes at pos ends, when ebml.NullPadAt accepts it before segEnd (segEnd < 0:
// a Segment of unknown size).
func zeroGapEnd(f io.ReadSeeker, pos, segEnd int64) (int64, bool) {
	n := ebml.NullPadAt(f, pos, segEnd)
	return pos + n, n > 0
}

// peekZeroGap is zeroGapEnd for a buffered walk at pos: the length of the run r is at, 0 when there is none to step
// over. It reads nothing.
func peekZeroGap(r *bufio.Reader, pos, segEnd int64) int {
	b, _ := r.Peek(maxZeroGap + 1)
	n := zeroGapLen(b)
	if segEnd >= 0 && pos+int64(n) >= segEnd {
		return 0
	}
	return n
}
