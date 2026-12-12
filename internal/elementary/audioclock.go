package elementary

import (
	"fmt"
	"io"

	"github.com/gravity-zero/mkvgo/mkv"
)

// msOfSample is sample position n at rate in milliseconds, rounded to the nearest; split so a large n cannot overflow.
func msOfSample(n, rate int64) int64 {
	if rate <= 0 {
		return 0
	}
	return n/rate*1000 + (n%rate*2000+rate)/(2*rate)
}

// audioFrame is a keyframe of track 1 spanning samples [start, end) at rate, timed without accumulating rounding.
func audioFrame(data []byte, start, end, rate int64) mkv.Block {
	tc := msOfSample(start, rate)
	return mkv.Block{TrackNumber: 1, Timecode: tc, BlockTimecode: tc, Duration: msOfSample(end, rate) - tc, Keyframe: true, Data: data}
}

// truncatedAt is ErrTruncated with the offset where the file stops.
func truncatedAt(off int64) error { return fmt.Errorf("%w at byte %d", ErrTruncated, off) }

// readUpTo reads n bytes growing the buffer as they arrive, so a hostile length on a short file allocates only what is there.
func readUpTo(r io.Reader, n int64) ([]byte, error) {
	const step = 64 << 10
	var out []byte
	for int64(len(out)) < n {
		chunk := min(n-int64(len(out)), step)
		start := len(out)
		out = append(out, make([]byte, chunk)...)
		got, err := io.ReadFull(r, out[start:])
		if err != nil {
			return out[:start+got], err
		}
	}
	return out, nil
}

// countingReader tracks the offset of the next byte read.
type countingReader struct {
	r   io.Reader
	off int64
}

func (c *countingReader) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	c.off += int64(n)
	return n, err
}
