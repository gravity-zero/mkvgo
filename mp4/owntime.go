package mp4

import (
	"github.com/gravity-zero/mkvgo/internal/codec/flac"
	"github.com/gravity-zero/mkvgo/mkv"
	"github.com/gravity-zero/mkvgo/mkv/reader"
)

// Audio whose every frame states its own length (Opus, FLAC) in a track declaring none: the frames of a lace follow each other without a gap (RFC 9559 10.3.5) and each lasts what it holds, which is also the
// sample duration MP4 asks for (Opus in ISOBMFF 4.3.4, FLAC in ISOBMFF 3.3.4). The block's timecode places its first
// frame alone, so a window is timed from its own blocks, alike in every output.

// gridOwn is the grid stride of such a track: none.
const gridOwn = -3

// ownHeadBytes is what a header-only walk reads of a frame: the longest FLAC frame header.
const ownHeadBytes = 16

// ownLength is how many samples at the track's rate a frame says it holds, for the codecs whose frames may differ; 0 when it does not say.
func ownLength(t *mkv.Track, frame []byte) int64 {
	switch t.Codec {
	case "opus":
		return frameSamplesFromPayload(t, frame)
	case "flac":
		if h, n := flac.ParseFrameHeader(frame); n > 0 { // whatever its strategy bit: old encoders vary the size under a fixed one
			return int64(h.BlockSize)
		}
	}
	return 0
}

// statesLengths reports whether t's frames are to be asked for their length: what is known before any is read.
func statesLengths(t *mkv.Track) bool {
	return (t.Codec == "opus" || t.Codec == "flac") && t.Compression.Verbatim() && t.SampleRate != nil && *t.SampleRate > 0
}

// ownTimed reports whether t is timed on its frames' own lengths, once its first frame is learned.
func (t *outTrack) ownTimed() bool {
	return t.ownFirst > 0 && t.conv == nil && statesLengths(&t.mkv) && t.mkv.DefaultDurationNs <= 0
}

// frameHeads asks br for the head of the frames the timing reads, in the walks that skip payloads.
func frameHeads(br *reader.BlockReader, tracks []mkv.Track) {
	var ids []uint64
	for i := range tracks {
		if statesLengths(&tracks[i]) {
			ids = append(ids, tracks[i].ID)
		}
	}
	if len(ids) > 0 {
		br.SetFrameHeads(ownHeadBytes, ids...)
	}
}

// blockOwn is the length a frame states in ticks of its track's rate, 0 for none.
func blockOwn(t *mkv.Track, b mkv.Block) uint32 {
	if !statesLengths(t) {
		return 0
	}
	frame := b.Data
	if frame == nil {
		frame = b.Head
	}
	if len(t.HeaderStripping) > 0 {
		frame = append(append([]byte(nil), t.HeaderStripping...), frame[:min(len(frame), ownHeadBytes)]...)
	}
	return uint32(ownLength(t, frame))
}

// ownClock places blocks on a track's timeline and lays their frames out.
type ownClock struct {
	scale  func(int64) int64
	anchor int64
	unit   int64 // what blocks lie on multiples of, their true place recovered from a rounded timecode: 2.5 ms for Opus, else the first length
	slack  int64 // what rounding two timecodes to the millisecond moves a block by
	first  int64 // the length a frame that states none is given: the first frame's
}

func (t *outTrack) ownClock(mts uint32, firstMs int64) ownClock {
	c := ownClock{scale: tsScale(mts), unit: t.ownFirst, first: t.ownFirst}
	c.anchor, c.slack = c.scale(firstMs), c.scale(1)+1
	if t.mkv.Codec == "opus" {
		c.unit = 1
		if mts%400 == 0 {
			c.unit = int64(mts) / 400
		}
	}
	return c
}

// pos is the decode time of a block stored at ms.
func (c ownClock) pos(ms int64) int64 {
	rel := max(c.scale(ms)-c.anchor, 0)
	if near := (rel + c.unit/2) / c.unit * c.unit; max(near-rel, rel-near) <= c.slack {
		return near
	}
	return rel
}

// length is a frame's length, own as blockOwn gives it.
func (c ownClock) length(own uint32) int64 {
	if own == 0 {
		return c.first
	}
	return int64(own)
}

// trackEnd is where a track ends: its last block's place, then the frames it holds.
func (c ownClock) trackEnd(n int, blockPts func(int) int64, own func(int) uint32) int64 {
	last := blockPts(n - 1)
	end := c.pos(last)
	for i := n - 1; i >= 0 && blockPts(i) == last; i-- {
		end += c.length(own(i))
	}
	return end
}

// time lays n frames out up to end (their own end when -1). A block opens where the one before it ends when its timecode
// says so to the millisecond, else on its own place: the last frame before a gap lasts through it, and frames running past
// the next block share what room there is.
func (c ownClock) time(n int, blockPts func(int) int64, own func(int) uint32, end int64, set func(i int, dts, dur int64)) {
	start := c.pos(blockPts(0))
	for a := 0; a < n; {
		b, total := a, int64(0)
		for ; b < n && blockPts(b) == blockPts(a); b++ {
			total += c.length(own(b))
		}
		stop := start + total
		if b < n {
			if at := c.pos(blockPts(b)); max(at-stop, stop-at) > c.slack {
				stop = at
			}
		} else if end >= 0 {
			stop = end
		}
		stop = max(stop, start+int64(b-a))
		place := func(sum int64) int64 { return start + sum }
		if tail := total - c.length(own(b-1)); start+tail >= stop {
			place = func(sum int64) int64 { return start + sum*(stop-start)/total }
		}
		sum, dts := int64(0), start
		for i := a; i < b; i++ {
			sum += c.length(own(i))
			next := stop
			if i < b-1 {
				next = max(place(sum), dts+1)
			}
			set(i, dts, max(next-dts, 1))
			dts = next
		}
		a, start = b, stop
	}
}

// timeOwn times a whole track of samples, window by window as cut at bounds (one window when nil): what the on-demand
// plan derives for each window alone.
func (c ownClock) timeOwn(samples []fragSample, bounds []int64) (offsetMs, totalTS int64) {
	pts := func(from int) func(int) int64 { return func(i int) int64 { return samples[from+i].blockPtsMs } }
	own := func(from int) func(int) uint32 { return func(i int) uint32 { return samples[from+i].own } }
	totalTS = c.trackEnd(len(samples), pts(0), own(0))
	for from, k := 0, 0; from < len(samples); k++ {
		to := len(samples)
		if k+1 < len(bounds) {
			for to = from; to < len(samples) && samples[to].blockPtsMs < bounds[k+1]; {
				to++
			}
		}
		if to == from {
			continue
		}
		end := totalTS
		if to < len(samples) {
			end = c.pos(samples[to].blockPtsMs)
		}
		c.time(to-from, pts(from), own(from), end, func(i int, dts, dur int64) {
			s := &samples[from+i]
			s.dtsTS, s.durTS, s.ctsTS = dts, dur, 0
		})
		from = to
	}
	offsetMs = samples[0].ptsMs
	for i := range samples {
		offsetMs = min(offsetMs, samples[i].ptsMs)
	}
	return offsetMs, totalTS
}

// ownTiming is the sample table of a track of samples timed on their own lengths.
func (t *outTrack) ownTiming(samples []sample, mts uint32) timing {
	n := len(samples)
	tim := timing{durations: make([]int64, n), ctts: make([]int32, n)}
	if n == 0 {
		return tim
	}
	t.ownClock(mts, samples[0].blockPts).time(n, func(i int) int64 { return samples[i].blockPts },
		func(i int) uint32 { return samples[i].own }, -1, func(i int, _, dur int64) {
			tim.durations[i] = dur
			tim.total += dur
		})
	return tim
}

// shortTail is what the track's last frame lacks of a whole grid stride: a FLAC stream ends on a shorter one.
func shortTail(gridTS int64, own uint32) int64 {
	if gridTS <= 0 || own == 0 {
		return 0
	}
	return max(gridTS-int64(own), 0)
}
