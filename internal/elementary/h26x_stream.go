package elementary

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"

	"github.com/gravity-zero/mkvgo/mkv"
)

// h26xAU is one access unit: length-prefixed NAL units, and how many leading ones repeat the decoder record.
type h26xAU struct {
	data      []byte
	off       int64 // the first NAL unit's first byte
	first     bool  // the stream's first, which Demux always opens with the record
	nals      int
	strip     int  // leading NAL units equal to the record's, in order
	stripLen  int  // the bytes they take in data
	matching  bool // every NAL unit so far equals the record's at its index
	pic       bool
	key       bool
	intra     bool // every slice intra
	poc       int64
	newPeriod bool
	second    bool  // the second field of a frame
	halves    int64 // how long it displays, in half frames: 2, or 1 for a field
	idx       int64 // where it displays, in half frames from the first picture, -1 until known
}

// h26xStream is an H.264 or HEVC Annex-B stream read as a Stream. Access units are handed out in stream (decode)
// order, each timed by its display rank once the pictures it may display after have been read.
type h26xStream struct {
	nals   h26xNALs
	codec  h26xCodec
	track  mkv.Track
	record [][]byte // the run the stream opens on, as Demux repeats it from the decoder record ahead of keyframes
	recReq int      // how many of them an access unit must open on for them to be stripped
	cp     [][]byte // what the CodecPrivate is built from: the record, and parameter sets the lead holds past it
	// the clock: rank idx is at idx*1000*tdNum/tdDen ms when exact, else idx*1000/rate
	tdNum, tdDen uint32
	rate         float64
	fieldClock   bool // the clock counts fields, not frames: the stream opens on one
	depth        int  // pictures that may precede another in stream order and follow it in display order

	cur         *h26xAU
	held        []byte // a NAL unit read that opens the next access unit, with its parse
	heldInfo    h26xNAL
	heldOff     int64
	queue       []*h26xAU // stream order, not yet handed out
	window      []*h26xAU // not yet ranked, current period
	pendBytes   int
	nextIdx     int64
	lastPOC     int64
	ranked      bool // a picture of the current period was ranked
	skippedHead int64
	skipping    bool // pictures are left out up to the next one that opens a display period
	skipFrom    int64
	skips       []Span
	err         error
}

// h26xLead is the stream's leading NAL units through the first picture's first slice, with their parses.
type h26xLead struct {
	nals  [][]byte
	infos []h26xNAL
	offs  []int64
}

// HeadSkipper is a Stream that starts past the head of its file: SkippedHead is how many bytes it passed over to
// reach its first keyframe, 0 when the file opens on it.
type HeadSkipper interface{ SkippedHead() int64 }

func (s *h26xStream) SkippedHead() int64 { return s.skippedHead }

// Span is a run of a stream's bytes, End excluded.
type Span struct{ Start, End int64 }

// DamageSkipper is a Stream that reads on past pictures it cannot time - what a stream that lost a keyframe holds up
// to its next one: Skipped are the spans left out so far, complete once the stream is read to its end.
type DamageSkipper interface{ Skipped() []Span }

func (s *h26xStream) Skipped() []Span {
	if !s.skipping {
		return s.skips
	}
	return append(s.skips[:len(s.skips):len(s.skips)], Span{s.skipFrom, s.nals.src.off})
}

// h26xLeadAtKey is the lead of the stream's first keyframe and the offset it starts at when the stream does not open
// on it (else 0). Passed over: a picture a decoder cannot start from that comes ahead of any parameter set (a stream
// cut inside a group of pictures), with the units around it, then every picture that is no keyframe, its
// parameter sets kept.
func h26xLeadAtKey(n *h26xNALs, c h26xCodec, passed bool, opens func(nal []byte) int, key func(h26xLead) bool, again func()) (h26xLead, int64, error) {
	var carry h26xLead
	for {
		l, dropped, err := h26xReadLead(n, c, carry, opens)
		if err != nil {
			if (passed || dropped) && errors.Is(err, ErrTruncated) {
				err = fmt.Errorf("%s stream holds no keyframe, which a decoder needs to start: give a stream that holds one (%w)", c.name(), err)
			}
			return l, 0, err
		}
		passed = passed || dropped
		if key(l) {
			if !passed {
				return l, 0, nil
			}
			at := l.offs[len(carry.nals)]
			return h26xWithoutRepeats(l, len(carry.nals)), at, nil
		}
		passed, opens = true, nil
		carry = h26xLead{}
		for i, info := range l.infos {
			if info.param {
				carry.nals, carry.infos, carry.offs = append(carry.nals, l.nals[i]), append(carry.infos, info), append(carry.offs, l.offs[i])
			}
		}
		again()
	}
}

// What a NAL unit is to a stream's start: one a decoder can start from (a parameter set, a key picture), a picture
// it cannot start from, or anything else.
const (
	h26xOther = iota
	h26xOpensStream
	h26xNoStart
)

// h26xWithoutRepeats is l without the first n units (parameter sets kept from pictures passed over) that l carries
// again after them: the keyframe opens on its own, as in a stream that starts there.
func h26xWithoutRepeats(l h26xLead, n int) h26xLead {
	again := map[uint32]bool{}
	for _, info := range l.infos[n:] {
		if info.param {
			again[info.paramKey] = true
		}
	}
	var out h26xLead
	for i := range l.nals {
		if i < n && again[l.infos[i].paramKey] {
			continue
		}
		out.nals, out.infos, out.offs = append(out.nals, l.nals[i]), append(out.infos, l.infos[i]), append(out.offs, l.offs[i])
	}
	return out
}

// h26xReadLead reads the NAL units up to and including the next slice, after those of carry: what the track is
// described from. With opens, the units ahead of the first it accepts are passed over, which dropped reports.
func h26xReadLead(n *h26xNALs, c h26xCodec, carry h26xLead, opens func(nal []byte) int) (l h26xLead, dropped bool, err error) {
	l = carry
	total := 0
	for _, nal := range l.nals {
		total += len(nal)
	}
	for {
		nal, off, err := n.next()
		if errors.Is(err, io.EOF) {
			return l, dropped, fmt.Errorf("%s stream ends at byte %d before its first picture: %w", c.name(), n.src.off, ErrTruncated)
		}
		if err != nil {
			return l, dropped, err
		}
		if opens != nil && len(nal) > 0 {
			switch k := opens(nal); {
			case k == h26xOpensStream:
				opens = nil
			case k == h26xNoStart || dropped:
				l, dropped = carry, true // a picture no decoder can start from: it goes, with what led to it
				continue
			}
		}
		info, err := c.parse(nal)
		if err != nil {
			if n.done && h26xCut(err) {
				return l, dropped, fmt.Errorf("%s stream: %w: the NAL unit at byte %d stops at byte %d before the first picture is complete", c.name(), ErrTruncated, off, n.src.off)
			}
			return l, dropped, fmt.Errorf("%s stream: NAL unit at byte %d: %w", c.name(), off, err)
		}
		if total += len(nal); total > h26xMaxAU {
			return l, dropped, fmt.Errorf("%s stream opens on %d bytes without a picture; give an %s elementary stream (Annex-B)", c.name(), total, c.name())
		}
		l.nals = append(l.nals, append([]byte(nil), nal...))
		l.infos = append(l.infos, info)
		l.offs = append(l.offs, off)
		if info.kind == h26xSlice {
			return l, dropped, nil
		}
	}
}

// h26xRecord is the run Demux writes from the decoder record: the parameter sets (and record SEI) opening the stream,
// up to a repeated key or another kind of NAL unit; req is its length through its last parameter set.
func h26xRecord(l h26xLead) (rec [][]byte, req int) {
	seen := map[uint32]bool{}
	for i, info := range l.infos {
		switch {
		case info.param && !seen[info.paramKey]:
			seen[info.paramKey] = true
			rec = append(rec, l.nals[i])
			req = len(rec)
		case info.recordSEI && len(rec) > 0:
			rec = append(rec, l.nals[i])
		default:
			return rec, req
		}
	}
	return rec, req
}

// h26xOpen sets up the stream from its lead: the record, the first access unit begun with the lead's NAL units.
func h26xOpen(s *h26xStream, l h26xLead) error {
	s.record, s.recReq = h26xRecord(l)
	s.cp = append([][]byte(nil), s.record...)
	seen := map[uint32]bool{}
	for i, info := range l.infos {
		if info.param && !seen[info.paramKey] {
			seen[info.paramKey] = true
			if i >= len(s.record) {
				s.cp = append(s.cp, l.nals[i])
			}
		}
	}
	s.cur = s.newAU(l.offs[0])
	s.cur.first = true
	for i, nal := range l.nals {
		if err := s.add(s.cur, nal, l.infos[i]); err != nil {
			return err
		}
	}
	return nil
}

// setRate sets the clock: num/den pictures per second when both are given, else rate, as the fraction it names.
func (s *h26xStream) setRate(num, den uint32, rate float64) {
	if n, d := RationalRate(rate); (num == 0 || den == 0) && n > 0 { // a rate given as a number names a fraction
		num, den = uint32(n), uint32(d)
	}
	s.tdNum, s.tdDen, s.rate = den, num, rate
	if num > 0 && den > 0 {
		s.rate = float64(num) / float64(den)
	}
	s.track.DefaultDurationNs = int64(math.Round(1e9 / s.rate))
}

// setTicks sets the clock to scale/units pictures per second, the rate alone when units passes 32 bits.
func (s *h26xStream) setTicks(scale uint32, units uint64) {
	if units <= math.MaxUint32 {
		s.setRate(scale, uint32(units), 0)
		return
	}
	s.setRate(0, 0, float64(scale)/float64(units))
}

// ms is the time of the picture that displays idx half frames after the first, from that count, never accumulated.
func (s *h26xStream) ms(idx int64) int64 {
	num, den, rate := s.tdNum, uint64(s.tdDen), s.rate
	switch {
	case s.fieldClock: // the clock's unit is the field already
	case idx%2 == 0:
		idx /= 2
	default: // a field in a stream clocked in frames
		den, rate = 2*den, 2*rate
	}
	if num > 0 && den > 0 && den <= math.MaxUint32 {
		if v, ok := scaleMs(idx, num, uint32(den)); ok {
			return v
		}
	}
	return int64(min(math.Round(float64(idx)*1000/rate), math.MaxInt64/2))
}

// h26xRateOK reports whether a frame rate the caller gives can time frames: finite, at least one frame in 1000 s.
func h26xRateOK(rate float64) bool { return rate >= 0.001 && rate <= 1e6 }

func (s *h26xStream) Track() mkv.Track { return s.track }

// FrameClock is the clock the frames are timed by, see Clocked.
func (s *h26xStream) FrameClock() (num, den uint64, rate float64) {
	return uint64(s.tdDen), uint64(s.tdNum), s.rate
}

func (s *h26xStream) Next() (mkv.Block, error) {
	for {
		if len(s.queue) > 0 && s.queue[0].idx >= 0 {
			au := s.queue[0]
			s.queue[0] = nil
			s.queue = s.queue[1:]
			s.pendBytes -= len(au.data)
			data := au.data
			if s.recReq > 0 && au.strip >= s.recReq && (au.first || au.intra) {
				data = data[au.stripLen:]
			}
			return frameBlock(s.ms(au.idx), au.key, data), nil
		}
		if s.err != nil {
			return mkv.Block{}, s.err
		}
		if err := s.readAU(); err != nil {
			s.err = err
			s.flushWindow() // every queued unit is complete: it gets its rank and is handed out ahead of the error
		}
	}
}

func (s *h26xStream) newAU(off int64) *h26xAU {
	return &h26xAU{off: off, matching: true, intra: true, idx: -1}
}

// add appends one parsed NAL unit to the access unit.
func (s *h26xStream) add(au *h26xAU, nal []byte, info h26xNAL) error {
	if len(au.data)+4+len(nal) > h26xMaxAU {
		return fmt.Errorf("%s access unit at byte %d runs past %d bytes, more than one may hold here; the stream is damaged from there", s.codec.name(), au.off, h26xMaxAU)
	}
	if au.matching && au.nals < len(s.record) && bytes.Equal(nal, s.record[au.nals]) {
		au.strip++
		au.stripLen = len(au.data) + 4 + len(nal)
	} else {
		au.matching = false
	}
	au.nals++
	au.data = binary.BigEndian.AppendUint32(au.data, uint32(len(nal)))
	au.data = append(au.data, nal...)
	if info.kind == h26xSlice {
		if !au.pic {
			au.pic, au.key, au.poc, au.newPeriod = true, info.key, info.poc, info.newPeriod
			au.second, au.halves = info.second, 2
			if info.field {
				au.halves = 1
			}
		}
		au.intra = au.intra && info.intra
	}
	return nil
}

// readAU reads NAL units until an access unit is complete and queues it; io.EOF once the stream is spent.
func (s *h26xStream) readAU() error {
	for {
		var nal []byte
		var off int64
		var info h26xNAL
		if s.held != nil {
			nal, off, info = s.held, s.heldOff, s.heldInfo
			s.held = nil
		} else {
			var err error
			nal, off, err = s.nals.next()
			if errors.Is(err, io.EOF) {
				cur := s.cur
				s.cur = nil
				switch {
				case cur == nil:
					return io.EOF
				case !cur.pic:
					return fmt.Errorf("%s stream: %w: the access unit at byte %d stops at byte %d before its picture; the frames before it are complete", s.codec.name(), ErrTruncated, cur.off, s.nals.src.off)
				}
				if err := s.queueAU(cur); err != nil {
					return err
				}
				continue
			}
			if err != nil {
				return err
			}
			var perr error
			if info, perr = s.codec.parse(nal); perr != nil {
				if (info.kind != h26xSlice || info.newPic) && s.cur != nil && s.cur.pic {
					cur := s.cur // complete: what failed opens the next one
					s.cur = nil
					if err := s.queueAU(cur); err != nil {
						return err
					}
				}
				if s.nals.done && h26xCut(perr) {
					return fmt.Errorf("%s stream: %w: the NAL unit at byte %d stops at byte %d short of what its header states; the frames before it are complete", s.codec.name(), ErrTruncated, off, s.nals.src.off)
				}
				return fmt.Errorf("%s stream: NAL unit at byte %d: %w", s.codec.name(), off, perr)
			}
		}
		if s.cur == nil {
			s.cur = s.newAU(off)
		}
		if s.cur.pic && (info.kind == h26xOpener || info.kind == h26xSlice && info.newPic) {
			s.held, s.heldOff, s.heldInfo = append([]byte(nil), nal...), off, info
			cur := s.cur
			s.cur = s.newAU(off)
			return s.queueAU(cur)
		}
		if err := s.add(s.cur, nal, info); err != nil {
			return err
		}
	}
}

// queueAU puts a complete access unit among the pictures awaiting their display rank.
func (s *h26xStream) queueAU(au *h26xAU) error {
	switch {
	case au.newPeriod:
		if s.skipping {
			s.skips, s.skipping = append(s.skips, Span{s.skipFrom, au.off}), false
		}
		s.flushWindow()
	case s.skipping:
		return nil
	case s.ranked && (au.poc < s.lastPOC || au.poc == s.lastPOC && !au.second): // two fields of a frame may share a count
		// It displays before a picture already timed: pictures are missing ahead of it, a keyframe among them,
		// or the stream reorders deeper than it declares. Nothing up to the next display period can be timed.
		s.skipping, s.skipFrom = true, au.off
		return nil
	}
	if len(s.queue) >= h26xMaxPending || s.pendBytes+len(au.data) > h26xMaxPendingBytes {
		return fmt.Errorf("%s stream: more than %d pictures or %d bytes wait for their display order at byte %d; the stream is not one this reader can time", s.codec.name(), h26xMaxPending, h26xMaxPendingBytes, au.off)
	}
	s.queue = append(s.queue, au)
	s.window = append(s.window, au)
	s.pendBytes += len(au.data)
	for len(s.window) > s.depth {
		s.rankMin()
	}
	return nil
}

// rankMin gives the next display rank to the waiting picture of lowest order count, the earliest on a tie.
func (s *h26xStream) rankMin() {
	m := 0
	for i, a := range s.window {
		if a.poc < s.window[m].poc {
			m = i
		}
	}
	a := s.window[m]
	a.idx = s.nextIdx
	s.nextIdx += a.halves
	s.lastPOC, s.ranked = a.poc, true
	s.window = append(s.window[:m], s.window[m+1:]...)
}

// flushWindow ranks every waiting picture: the display order of the period is closed.
func (s *h26xStream) flushWindow() {
	for len(s.window) > 0 {
		s.rankMin()
	}
	s.ranked = false
}

// h26xOpenNALs places n on the stream's first NAL unit. cut reports a stream that does not open on a start code, as
// one cut inside a NAL unit does: the bytes up to its first start code are passed over. ok is false when it holds none.
func h26xOpenNALs(n *h26xNALs) (cut, ok bool) {
	if n.open() {
		return false, true
	}
	if _, _, err := n.next(); err != nil || n.done {
		return true, false
	}
	return true, true
}
