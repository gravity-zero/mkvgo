package elementary

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"math"
	"math/bits"

	"github.com/gravity-zero/mkvgo/internal/codec/av1"
	cbits "github.com/gravity-zero/mkvgo/internal/codec/bits"
	"github.com/gravity-zero/mkvgo/mkv"
)

// maxOBUUnit caps a temporal unit's size: past any real AV1 temporal unit, and allocated only as its bytes arrive.
const maxOBUUnit = 64 << 20

// AV1 OBU types this reader looks at.
const (
	obuTypeSequenceHeader     = 1
	obuTypeTemporalDelimiter  = 2
	obuTypeFrameHeader        = 3
	obuTypeFrame              = 6
	obuMaxHeaderAndSizeLength = 10 // a header, its extension byte and an 8-byte leb128 size
)

// ErrNoFrameRate refuses a raw video stream that states no frame rate when none is given: its frames cannot be timed.
var ErrNoFrameRate = errors.New("the stream states no frame rate: give the frame rate it plays at, in TrackInput.FrameRate")

// minFrameRate and maxFrameRate bound a frame rate, given or stated, to one whose frame times a millisecond count holds.
const (
	minFrameRate = 0.001
	maxFrameRate = 1_000_000
)

// frameClock times frame n of a constant-rate stream: the rate num/den the stream states, or a rate given.
type frameClock struct {
	num, den uint64 // frames per second num/den; both 0 when the rate was given
	rate     float64
}

// newFrameClock is the clock of a rate num/den the stream states, falling back to given; ErrNoFrameRate when neither.
func newFrameClock(num, den uint64, given float64) (frameClock, error) {
	if num > 0 && den > 0 {
		c := frameClock{num: num, den: den, rate: float64(num) / float64(den)}
		if c.rate < minFrameRate || c.rate > maxFrameRate {
			return frameClock{}, fmt.Errorf("the stream states a frame rate of %d/%d, outside %v to %v frames a second; the stream is damaged", num, den, minFrameRate, maxFrameRate)
		}
		return c, nil
	}
	if given == 0 {
		return frameClock{}, ErrNoFrameRate
	}
	if math.IsNaN(given) || given < minFrameRate || given > maxFrameRate {
		return frameClock{}, fmt.Errorf("frame rate %v is not one this reader times: give a frame rate from %v to %v frames a second", given, minFrameRate, maxFrameRate)
	}
	if n, d := RationalRate(given); n > 0 { // a rate given as a number names a fraction
		return frameClock{num: n, den: d, rate: float64(n) / float64(d)}, nil
	}
	return frameClock{rate: given}, nil
}

// ms is frame n's time in milliseconds, rounded to the nearest, from n; ok false when it overflows.
func (c frameClock) ms(n int64) (int64, bool) {
	if c.num == 0 {
		v := math.Round(float64(n) * 1000 / c.rate)
		return int64(v), v < 1<<62
	}
	if n < 0 || n > math.MaxInt64/1000 {
		return 0, false
	}
	return mulDivRound(uint64(n)*1000, c.den, c.num)
}

// frameNs is a frame's duration in nanoseconds, rounded to the nearest.
func (c frameClock) frameNs() int64 {
	if c.num == 0 {
		return int64(math.Round(1e9 / c.rate))
	}
	v, _ := mulDivRound(1e9, c.den, c.num) // fits: the rate is at least minFrameRate
	return v
}

// describe sets the track's frame rate and frame duration from the clock.
func (c frameClock) describe(t *mkv.Track) {
	r := c.rate
	t.FrameRate = &r
	t.DefaultDurationNs = c.frameNs()
}

// mulDivRound is a*b/c rounded to the nearest from the exact product; ok false when the result passes an int64.
func mulDivRound(a, b, c uint64) (int64, bool) {
	hi, lo := bits.Mul64(a, b)
	lo, carry := bits.Add64(lo, c/2, 0)
	hi += carry
	if c == 0 || hi >= c {
		return 0, false
	}
	q, _ := bits.Div64(hi, lo, c)
	return int64(q), q <= math.MaxInt64
}

// obuStream reads a low-overhead AV1 stream a temporal unit at a time.
type obuStream struct {
	src     *source
	track   mkv.Track
	clock   frameClock
	reduced bool // reduced_still_picture_header: every frame a key frame
	first   []byte
	start   int64 // where the first unit opened
	n       int64 // units handed out
	err     error
}

// OpenOBU reads an AV1 stream in the low-overhead OBU format (.obu), each temporal unit opened by a temporal
// delimiter, as one block a unit without its delimiter. The first unit's sequence header gives the picture size and
// the av1C CodecPrivate, and its timing info the frame rate; frameRate, 0 for none, times the units when it states none.
func OpenOBU(r io.Reader, frameRate float64) (Stream, error) {
	s := &obuStream{src: newSource(r)}
	unit, start, err := s.unit()
	switch {
	case errors.Is(err, io.EOF):
		return nil, errors.New("not an AV1 .obu stream: the file holds no OBU past its temporal delimiters; give an AV1 stream in the low-overhead OBU format (.obu)")
	case err != nil:
		return nil, err
	}
	t, seq, err := av1Track(unit, start)
	if err != nil {
		return nil, err
	}
	var num, den uint64
	if seq.timing && seq.equalInterval && seq.unitsInTick > 0 && seq.timeScale > 0 {
		num, den = uint64(seq.timeScale), uint64(seq.unitsInTick)*(uint64(seq.ticksMinus1)+1)
	}
	clock, err := newFrameClock(num, den, frameRate)
	if err != nil {
		if errors.Is(err, ErrNoFrameRate) {
			return nil, fmt.Errorf("AV1 sequence header states no constant frame rate: %w", err)
		}
		return nil, err
	}
	clock.describe(&t)
	s.track, s.clock, s.reduced, s.first, s.start = t, clock, seq.reduced, unit, start
	return s, nil
}

// av1Track is the track of a stream whose first temporal unit, read at byte start, is unit: the picture size and
// the av1C CodecPrivate from its sequence header, which it returns too.
func av1Track(unit []byte, start int64) (mkv.Track, obuSeqHeader, error) {
	var seqOBU, seqPayload []byte
	obuWalk(unit, func(typ byte, obu, payload []byte) bool {
		if typ == obuTypeSequenceHeader {
			seqOBU, seqPayload = obu, payload
			return false
		}
		return true
	})
	if seqOBU == nil {
		return mkv.Track{}, obuSeqHeader{}, fmt.Errorf("AV1 stream's first temporal unit, at byte %d, holds no sequence header: the stream cannot be decoded from its start; give the stream from a key frame with its sequence header", start)
	}
	seq, err := parseOBUSequenceHeader(seqPayload)
	if err != nil {
		return mkv.Track{}, obuSeqHeader{}, fmt.Errorf("AV1 sequence header in the temporal unit at byte %d cannot be read: %v; the stream is damaged", start, err)
	}
	w, h := seq.maxWidth, seq.maxHeight
	t := mkv.Track{ID: 1, Type: mkv.VideoTrack, Codec: "av1", CodecPrivate: append(seq.av1CHeader(), seqOBU...), Width: &w, Height: &h}
	return t, seq, nil
}

func (s *obuStream) Track() mkv.Track { return s.track }

// FrameClock is the clock the temporal units are timed by, see Clocked.
func (s *obuStream) FrameClock() (num, den uint64, rate float64) {
	return s.clock.num, s.clock.den, s.clock.rate
}

func (s *obuStream) Next() (mkv.Block, error) {
	if s.err != nil {
		return mkv.Block{}, s.err
	}
	b, err := s.next()
	s.err = err
	return b, err
}

func (s *obuStream) next() (mkv.Block, error) {
	unit, start := s.first, s.start
	s.first = nil
	if unit == nil {
		var err error
		if unit, start, err = s.unit(); err != nil {
			return mkv.Block{}, err
		}
	}
	tc, ok := s.clock.ms(s.n)
	if !ok {
		return mkv.Block{}, fmt.Errorf("AV1 temporal unit at byte %d is timed past what a millisecond count holds; give a higher frame rate or a shorter stream", start)
	}
	s.n++
	return frameBlock(tc, av1KeyUnit(&s.reduced, unit), unit), nil
}

// unit reads the next non-empty temporal unit: its delimiter skipped, its OBUs up to the next delimiter or the end.
func (s *obuStream) unit() ([]byte, int64, error) {
	for {
		start := s.src.off
		typ, n, err := s.peekOBU()
		if errors.Is(err, ErrTruncated) {
			return nil, start, s.cutAtEnd(start)
		}
		if err != nil {
			return nil, start, err
		}
		if typ != obuTypeTemporalDelimiter {
			return nil, start, fmt.Errorf("not an AV1 .obu stream: the OBU at byte %d opens no temporal unit on a temporal delimiter; give an AV1 stream in the low-overhead OBU format (.obu)", start)
		}
		if err := s.src.discard(n); err != nil {
			return nil, start, s.src.readErr(start, err)
		}
		var buf bytes.Buffer
		for {
			typ, n, err := s.peekOBU()
			if errors.Is(err, io.EOF) || typ == obuTypeTemporalDelimiter && (err == nil || errors.Is(err, ErrTruncated)) {
				break // a cut inside the next unit's delimiter leaves this one whole
			}
			if errors.Is(err, ErrTruncated) {
				return nil, start, s.cutAtEnd(start)
			}
			if err != nil {
				return nil, start, err
			}
			if int64(buf.Len())+n > maxOBUUnit {
				return nil, start, fmt.Errorf("AV1 temporal unit at byte %d runs past %d bytes, more than a unit may hold; the stream is damaged from there", start, maxOBUUnit)
			}
			m, err := io.CopyN(&buf, s.src.r, n)
			s.src.off += m
			if m < n {
				return nil, start, s.src.readErr(start, err)
			}
		}
		if buf.Len() > 0 { // a unit holding nothing decodes and times nothing
			return buf.Bytes(), start, nil
		}
	}
}

// peekOBU reads the header of the OBU at the read position without consuming it: its type and its whole length.
// io.EOF at a clean end, ErrTruncated when the input ends inside the header.
func (s *obuStream) peekOBU() (byte, int64, error) {
	at := s.src.off
	b, err := s.src.r.Peek(obuMaxHeaderAndSizeLength)
	if len(b) == 0 {
		if errors.Is(err, io.EOF) {
			return 0, 0, io.EOF
		}
		return 0, 0, err
	}
	if b[0]&0x80 != 0 {
		return 0, 0, fmt.Errorf("not an AV1 OBU at byte %d: its forbidden bit is set; the stream is damaged from there", at)
	}
	if b[0]&0x02 == 0 {
		return 0, 0, fmt.Errorf("AV1 OBU at byte %d states no size, which an .obu stream needs to find the next one; rewrite the stream with a size on every OBU", at)
	}
	head := 1 + int(b[0]>>2&1)
	typ := b[0] >> 3 & 0xF
	if len(b) <= head {
		return typ, 0, s.peekCut(err)
	}
	size, n := av1.Leb128(b[head:])
	if n == 0 {
		if len(b) < obuMaxHeaderAndSizeLength && errors.Is(err, io.EOF) {
			return typ, 0, s.peekCut(err)
		}
		return 0, 0, fmt.Errorf("AV1 OBU at byte %d states a size that does not end within 8 bytes; the stream is damaged from there", at)
	}
	if size > maxOBUUnit {
		return 0, 0, fmt.Errorf("AV1 OBU at byte %d states %d bytes, more than the %d a temporal unit may hold; the stream is damaged from there", at, size, maxOBUUnit)
	}
	return typ, int64(head+n) + int64(size), nil
}

// peekCut is ErrTruncated for a header the input ends inside, else the read failure.
func (s *obuStream) peekCut(err error) error {
	if errors.Is(err, io.EOF) {
		return ErrTruncated
	}
	return err
}

// cutAtEnd is the cut of the unit opened at start by an input that ends within the bytes still buffered.
func (s *obuStream) cutAtEnd(start int64) error {
	s.src.off += int64(s.src.r.Buffered())
	return s.src.cut(start)
}

// obuWalk steps through a unit's sized OBUs; fn gets each one's type, bytes and payload, and stops the walk with false.
func obuWalk(p []byte, fn func(typ byte, obu, payload []byte) bool) {
	for pos := 0; pos < len(p); {
		head := 1 + int(p[pos]>>2&1)
		if p[pos]&0x02 == 0 || pos+head > len(p) {
			return
		}
		size, n := av1.Leb128(p[pos+head:])
		end := pos + head + n + int(size)
		if n == 0 || size > uint64(len(p)) || end > len(p) {
			return
		}
		if !fn(p[pos]>>3&0xF, p[pos:end], p[pos+head+n:end]) {
			return
		}
		pos = end
	}
}

// av1KeyUnit reports whether the unit holds a shown key frame: a frame header with show_existing_frame 0, frame_type
// KEY_FRAME and show_frame 1, or any frame of a reduced still picture sequence (reduced, which a new sequence header
// in the unit sets).
func av1KeyUnit(reduced *bool, p []byte) bool {
	key := false
	obuWalk(p, func(typ byte, _, payload []byte) bool {
		switch typ {
		case obuTypeSequenceHeader:
			*reduced = len(payload) > 0 && payload[0]&0x08 != 0
		case obuTypeFrameHeader, obuTypeFrame:
			if *reduced {
				key = true
			} else if len(payload) > 0 {
				b := payload[0]
				key = b&0x80 == 0 && b>>5&3 == 0 && b&0x10 != 0
			}
		}
		return !key
	})
	return key
}

// av1DropDelimiters is the temporal unit p without the temporal delimiters it opens on: what a block holds.
func av1DropDelimiters(p []byte) []byte {
	for len(p) > 0 && p[0]>>3&0xF == obuTypeTemporalDelimiter && p[0]&0x82 == 0x02 {
		head := 1 + int(p[0]>>2&1)
		if head >= len(p) {
			return nil
		}
		size, n := av1.Leb128(p[head:])
		if n == 0 || size > uint64(len(p)-head-n) {
			return p
		}
		p = p[head+n+int(size):]
	}
	return p
}

// obuSeqHeader is what the reader takes from a sequence_header_obu (AV1 spec 5.5): the av1C fields, the picture's
// largest size and the timing info.
type obuSeqHeader struct {
	profile, level0, tier0           uint8
	reduced                          bool
	timing, equalInterval            bool
	unitsInTick, timeScale           uint32
	ticksMinus1                      uint32
	maxWidth, maxHeight              uint32
	highBitdepth, twelveBit, mono    bool
	subX, subY, chromaSamplePosition uint8
}

// av1CHeader is the 4-byte av1C record header (AV1 in ISOBMFF 2.3) of the sequence: marker and version 1, profile and
// level, tier, bit depth, chroma layout; no initial presentation delay.
func (h obuSeqHeader) av1CHeader() []byte {
	flag := func(b bool, shift uint) byte {
		if b {
			return 1 << shift
		}
		return 0
	}
	b2 := h.tier0<<7 | flag(h.highBitdepth, 6) | flag(h.twelveBit, 5) | flag(h.mono, 4) | h.subX<<3 | h.subY<<2 | h.chromaSamplePosition
	return []byte{0x81, h.profile<<5 | h.level0&0x1F, b2, 0}
}

// parseOBUSequenceHeader reads a sequence_header_obu payload as far as its color_config.
func parseOBUSequenceHeader(p []byte) (obuSeqHeader, error) {
	r := &cbits.Reader{Data: p}
	var h obuSeqHeader
	h.profile = uint8(r.U(3))
	r.U(1) // still_picture
	h.reduced = r.Flag()
	if h.reduced {
		h.level0 = uint8(r.U(5))
	} else {
		var bufferDelayLen int
		decoderModel := false
		if h.timing = r.Flag(); h.timing {
			h.unitsInTick, h.timeScale = r.U(32), r.U(32)
			if h.equalInterval = r.Flag(); h.equalInterval {
				h.ticksMinus1 = r.UVLC()
			}
			if decoderModel = r.Flag(); decoderModel {
				bufferDelayLen = int(r.U(5)) + 1
				r.U(32) // num_units_in_decoding_tick
				r.U(10) // buffer_removal_time_length_minus_1, frame_presentation_time_length_minus_1
			}
		}
		displayDelay := r.Flag()
		ops := int(r.U(5)) + 1
		for i := range ops {
			r.U(12) // operating_point_idc
			level := uint8(r.U(5))
			var tier uint8
			if level > 7 {
				tier = uint8(r.U(1))
			}
			if i == 0 {
				h.level0, h.tier0 = level, tier
			}
			if decoderModel && r.Flag() {
				r.Skip(2*bufferDelayLen + 1) // decoder and encoder buffer delays, low_delay_mode_flag
			}
			if displayDelay && r.Flag() {
				r.U(4) // initial_display_delay_minus_1
			}
			if r.Err {
				break
			}
		}
	}
	wBits, hBits := int(r.U(4))+1, int(r.U(4))+1
	h.maxWidth, h.maxHeight = r.U(wBits)+1, r.U(hBits)+1
	if !h.reduced && r.Flag() { // frame_id_numbers_present_flag
		r.U(7) // delta_frame_id_length_minus_2, additional_frame_id_length_minus_1
	}
	r.U(3) // use_128x128_superblock, enable_filter_intra, enable_intra_edge_filter
	if !h.reduced {
		r.U(4) // enable_interintra_compound, enable_masked_compound, enable_warped_motion, enable_dual_filter
		orderHint := r.Flag()
		if orderHint {
			r.U(2) // enable_jnt_comp, enable_ref_frame_mvs
		}
		screenContent := uint32(2) // SELECT_SCREEN_CONTENT_TOOLS
		if !r.Flag() {
			screenContent = r.U(1)
		}
		if screenContent > 0 && !r.Flag() { // seq_choose_integer_mv
			r.U(1) // seq_force_integer_mv
		}
		if orderHint {
			r.U(3) // order_hint_bits_minus_1
		}
	}
	r.U(3) // enable_superres, enable_cdef, enable_restoration
	h.highBitdepth = r.Flag()
	if h.profile == 2 && h.highBitdepth {
		h.twelveBit = r.Flag()
	}
	if h.profile != 1 {
		h.mono = r.Flag()
	}
	primaries, transfer, matrix := uint32(2), uint32(2), uint32(2)
	if r.Flag() { // color_description_present_flag
		primaries, transfer, matrix = r.U(8), r.U(8), r.U(8)
	}
	switch {
	case h.mono:
		r.U(1) // color_range
		h.subX, h.subY = 1, 1
	case primaries == 1 && transfer == 13 && matrix == 0: // sRGB: 4:4:4, full range
	default:
		r.U(1) // color_range
		switch {
		case h.profile == 0:
			h.subX, h.subY = 1, 1
		case h.profile == 2 && h.twelveBit:
			if h.subX = uint8(r.U(1)); h.subX == 1 {
				h.subY = uint8(r.U(1))
			}
		case h.profile == 2:
			h.subX = 1
		}
		if h.subX == 1 && h.subY == 1 {
			h.chromaSamplePosition = uint8(r.U(2))
		}
	}
	if r.Err {
		return obuSeqHeader{}, errors.New("it ends before its color_config")
	}
	if h.profile > 2 {
		return obuSeqHeader{}, fmt.Errorf("it states the reserved profile %d", h.profile)
	}
	return h, nil
}

// sniffOBU reports whether head opens on an AV1 .obu stream: a temporal delimiter of size 0, then sized OBUs up to the
// first frame, among them a sequence header that reads (as far as head holds it) before any frame.
func sniffOBU(head []byte) bool {
	if len(head) < 2 || head[0]&0xFB != 0x12 {
		return false
	}
	pos := 1 + int(head[0]>>2&1)
	if pos >= len(head) || head[pos] != 0 {
		return false
	}
	pos++
	for pos < len(head) {
		h := head[pos]
		if h&0x80 != 0 || h&0x02 == 0 {
			return false
		}
		typ := h >> 3 & 0xF
		hl := 1 + int(h>>2&1)
		if pos+hl >= len(head) {
			return false
		}
		size, n := av1.Leb128(head[pos+hl:])
		if n == 0 || size > maxOBUUnit {
			return false
		}
		body := pos + hl + n
		switch typ {
		case obuTypeSequenceHeader:
			if size == 0 {
				return false
			}
			if end := uint64(body) + size; end <= uint64(len(head)) {
				_, err := parseOBUSequenceHeader(head[body:end])
				return err == nil
			}
			return body < len(head) && head[body]>>5 <= 2 // the profile, when head holds no more
		case obuTypeTemporalDelimiter, obuTypeFrameHeader, obuTypeFrame, 7, 4: // a frame or tile group before the sequence header
			return false
		}
		if uint64(body)+size > uint64(len(head)) {
			return false
		}
		pos = body + int(size)
	}
	return false
}
