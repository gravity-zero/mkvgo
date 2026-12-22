package mp4

import (
	"math"
	"sort"

	"github.com/gravity-zero/mkvgo/internal/arith"
	"github.com/gravity-zero/mkvgo/internal/assemble"
)

// cadence times a video track whose source has no time but its frames' rank at one rate (a raw stream): the media
// timescale and frame duration that state that rate exactly, where the movie's milliseconds would round each frame.
type cadence struct {
	timescale uint32
	frame     int64 // one frame, in timescale units
}

// maxCadenceTimescale keeps a track of several hours within the 32 bits of its duration.
const maxCadenceTimescale = 120000

// newCadence is the cadence of a source's clock; nil when the millisecond timescale already states the rate exactly,
// or cannot be told from it (a frame under 2 ms, a rate no timescale of ordinary size states).
func newCadence(c assemble.Cadence) *cadence {
	num, den := c.Num, c.Den
	if num == 0 || den == 0 { // a rate no fraction names: the milliseconds are all there is
		return nil
	}
	g := arith.GCD(num, den)
	num, den = num/g, den/g
	if (1000*den)%num == 0 { // whole milliseconds a frame
		return nil
	}
	for num < 10000 { // a timescale fine enough for a player to seek in
		num, den = num*10, den*10
	}
	if num > maxCadenceTimescale || num/den >= 500 {
		return nil
	}
	return &cadence{timescale: uint32(num), frame: int64(den)}
}

// rank is the frame the source stamped at ptsMs, and the time it stamps that frame at.
func (c *cadence) rank(ptsMs int64) (rank, ms int64) {
	ts, frame := int64(c.timescale), c.frame
	rank = (ptsMs*ts + 500*frame) / (1000 * frame)
	return rank, (rank*1000*frame + ts/2) / ts
}

// timing is the samples' timing in the cadence's timescale, every frame its exact length; ok false when a sample
// does not sit where the clock puts a frame, and the track is then timed from its milliseconds.
func (c *cadence) timing(samples []sample) (timing, bool) {
	n := len(samples)
	if n == 0 || n > math.MaxInt32 {
		return timing{}, false
	}
	ranks := make([]int64, n)
	for i := range samples {
		pts := samples[i].pts
		if pts < 0 || pts > math.MaxInt64/(2*maxCadenceTimescale) {
			return timing{}, false
		}
		rank, ms := c.rank(pts)
		if ms != pts {
			return timing{}, false
		}
		ranks[i] = rank
	}
	order := append([]int64(nil), ranks...)
	sort.Slice(order, func(i, j int) bool { return order[i] < order[j] })
	t := timing{durations: make([]int64, n), ctts: make([]int32, n)}
	for i := 0; i < n; i++ {
		t.durations[i] = c.frame
		if i < n-1 {
			if order[i+1] == order[i] {
				return timing{}, false
			}
			t.durations[i] = (order[i+1] - order[i]) * c.frame
		}
		off := (ranks[i] - order[i]) * c.frame
		if off < math.MinInt32 || off > math.MaxInt32 || t.durations[i] > math.MaxUint32 {
			return timing{}, false
		}
		t.ctts[i] = int32(off)
		t.hasCTTS = t.hasCTTS || off != 0
		t.total += t.durations[i]
	}
	if t.total > math.MaxUint32 {
		return timing{}, false
	}
	return t, true
}
