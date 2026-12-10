package mp4

import (
	"math"
	"sort"

	"github.com/gravity-zero/mkvgo/internal/assemble"
)

// cadence times a video track whose source has no time but its frames' rank at one rate (a raw stream): the media
// timescale and frame duration that state that rate exactly, where the movie's milliseconds would round each frame.
type cadence struct {
	timescale uint32
	frame     int64   // one frame, in timescale units
	rate      float64 // the rate the source stamped its frames at, when it is not timescale/frame itself
}

// maxCadenceTimescale keeps a track of several hours within the 32 bits of its duration.
const maxCadenceTimescale = 120000

// newCadence is the cadence of a source's clock; nil when the millisecond timescale already states the rate exactly,
// or cannot be told from it (a frame under 2 ms, a rate no timescale of ordinary size states).
func newCadence(c assemble.Cadence) *cadence {
	num, den, rate := c.Num, c.Den, 0.0
	if num == 0 || den == 0 {
		if rate = c.Rate; !(rate > 0) {
			return nil
		}
		num, den = rationalRate(rate)
		if num == 0 {
			return nil
		}
	}
	g := gcdU64(num, den)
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
	return &cadence{timescale: uint32(num), frame: int64(den), rate: rate}
}

// rationalRate is a rate given as a number, as the fraction it stands for: whole, an NTSC rate (a multiple of
// 1000/1001, which 23.976 and 29.97 abbreviate), or thousandths; 0, 0 for any other.
func rationalRate(rate float64) (num, den uint64) {
	if rate > 1e6 {
		return 0, 0
	}
	near := func(n, d float64, tol float64) bool { return n > 0 && math.Abs(n/d-rate) <= rate*tol }
	if n := math.Round(rate); near(n, 1, 1e-9) {
		return uint64(n), 1
	}
	if n := math.Round(rate*1001/1000) * 1000; near(n, 1001, 2e-6) {
		return uint64(n), 1001
	}
	if n := math.Round(rate * 1000); near(n, 1000, 1e-9) {
		return uint64(n), 1000
	}
	return 0, 0
}

// rank is the frame the source stamped at ptsMs, and the time it stamps that frame at.
func (c *cadence) rank(ptsMs int64) (rank, ms int64) {
	if c.rate > 0 {
		rank = int64(math.Round(float64(ptsMs) * c.rate / 1000))
		return rank, int64(math.Round(float64(rank) * 1000 / c.rate))
	}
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
