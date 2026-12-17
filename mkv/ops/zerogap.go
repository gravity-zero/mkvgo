package ops

import (
	"bufio"
	"io"
)

// maxZeroGap is the longest run of null bytes a top-level walk skips between two elements (a Void whose declared size
// is too small leaves such a run, 5 bytes on a real file). A longer run is damage. No element starts on 0x00.
const maxZeroGap = 64

// zeroGapLen is the length of the run of null bytes that opens b, when the run is at most maxZeroGap long and b holds
// the non-null byte that ends it; 0 otherwise.
func zeroGapLen(b []byte) int {
	for i, c := range b[:min(len(b), maxZeroGap+1)] {
		if c != 0 {
			return i
		}
	}
	return 0
}

// zeroGapEnd reports where a run of null bytes at pos ends, when zeroGapLen accepts it and the byte that ends it is
// inside the Segment (segEnd < 0: of unknown size).
func zeroGapEnd(f io.ReadSeeker, pos, segEnd int64) (int64, bool) {
	if _, err := f.Seek(pos, io.SeekStart); err != nil {
		return 0, false
	}
	var buf [maxZeroGap + 1]byte
	n, _ := io.ReadFull(f, buf[:])
	next := pos + int64(zeroGapLen(buf[:n]))
	return next, next > pos && (segEnd < 0 || next < segEnd)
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
