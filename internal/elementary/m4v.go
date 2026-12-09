package elementary

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"math/bits"
	"slices"

	"github.com/gravity-zero/mkvgo/mkv"
)

// maxM4VFrame caps an MPEG-4 Part 2 frame, its headers included: past any real frame; a frame grows as its bytes arrive.
const maxM4VFrame = 64 << 20

// maxM4VHeaders caps the headers ahead of the first frame (VOS, VO, VOL and their user data).
const maxM4VHeaders = 1 << 20

// m4vReadChunk is how much the reader asks of its input at a time.
const m4vReadChunk = 64 << 10

// MPEG-4 Part 2 start code values (ISO/IEC 14496-2 6.2.1).
const (
	m4vVOS      = 0xB0 // visual_object_sequence_start_code
	m4vVOSEnd   = 0xB1 // visual_object_sequence_end_code
	m4vUserData = 0xB2
	m4vGOV      = 0xB3 // group_of_vop_start_code
	m4vVO       = 0xB5 // visual_object_start_code
	m4vVOP      = 0xB6
)

// m4vCodec is the Matroska codec the reader names: the one the muxer writes for MPEG-4 Part 2 whatever its profile.
const m4vCodec = "V_MPEG4/ISO/ASP"

var m4vStartCode = []byte{0, 0, 1}

// m4vVOL is what the reader takes from a video_object_layer header.
type m4vVOL struct {
	resolution    uint32 // vop_time_increment_resolution: ticks a second
	incBits       int    // the width of vop_time_increment
	fixedInc      uint32 // fixed_vop_time_increment, 0 when the rate is not fixed
	width, height uint32 // 0 when the shape is not rectangular
}

// m4vStream reads an MPEG-4 Part 2 elementary stream a frame (a VOP and the headers ahead of it) at a time.
type m4vStream struct {
	src   *source
	track mkv.Track
	pend  []byte // bytes read and not handed out, from the start of the next frame
	pos   int64  // the file offset of pend[0]
	eof   bool
	err   error

	vol      *m4vVOL    // nil when the VOL could not be read: frames are timed by the clock
	clock    frameClock // the fallback clock when vol is nil
	n        int64      // frames handed out
	timeBase int64      // seconds of the last I, P or S VOP, or of the last GOV
	lastBase int64      // the time base before it, which a B-VOP counts from
	verid    uint32     // visual_object_verid, which a VOL may override
}

// OpenM4V reads an MPEG-4 Part 2 video stream (.m4v): the headers ahead of the first VOP (VOS, VO, VOL) become the
// CodecPrivate, each VOP with the headers just ahead of it a block, timed by its own time stamp against the VOL's
// clock and stored in decode order, so B-VOPs come with earlier times. frameRate, 0 for none, times the frames only
// when the VOL cannot be read. DivX packed B-frames are refused.
func OpenM4V(r io.Reader, frameRate float64) (Stream, error) {
	s := &m4vStream{src: newSource(r), verid: 1}
	if err := s.fill(4); err != nil {
		return nil, err
	}
	if len(s.pend) < 4 || !bytes.HasPrefix(s.pend, m4vStartCode) || !m4vHeaderCode(s.pend[3]) {
		return nil, errors.New("not an MPEG-4 Part 2 stream: it does not open on a VOS, VO or VOL start code; give an MPEG-4 Part 2 video stream (.m4v) from its headers")
	}
	headers, err := s.headers()
	if err != nil {
		return nil, err
	}
	if m4vPackedIn(headers) {
		return nil, errors.New("MPEG-4 Part 2 stream packs B-frames with the frame before them (DivX packed bitstream), which a block a frame cannot carry; unpack the B-frames first")
	}
	t := mkv.Track{ID: 1, Type: mkv.VideoTrack, Codec: m4vCodec, CodecPrivate: headers}
	vol, volErr := s.readHeaders(headers)
	if volErr != nil {
		clock, err := newFrameClock(0, 0, frameRate)
		if err != nil {
			if errors.Is(err, ErrNoFrameRate) {
				return nil, fmt.Errorf("MPEG-4 Part 2 stream's VOL cannot be read (%v), so its frames have no time: %w", volErr, ErrNoFrameRate)
			}
			return nil, err
		}
		s.clock = clock
		clock.describe(&t)
	} else {
		s.vol = &vol
		if vol.width > 0 && vol.height > 0 {
			w, h := vol.width, vol.height
			t.Width, t.Height = &w, &h
		}
		if vol.fixedInc > 0 {
			if c, err := newFrameClock(uint64(vol.resolution), uint64(vol.fixedInc), 0); err == nil {
				c.describe(&t)
			}
		}
	}
	s.track = t
	return s, nil
}

func (s *m4vStream) Track() mkv.Track { return s.track }

func (s *m4vStream) Next() (mkv.Block, error) {
	if s.err != nil {
		return mkv.Block{}, s.err
	}
	b, err := s.next()
	s.err = err
	return b, err
}

// fill reads until pend holds n bytes or the input ends.
func (s *m4vStream) fill(n int) error {
	for len(s.pend) < n && !s.eof {
		if err := s.more(); err != nil {
			return err
		}
	}
	return nil
}

// more appends the next chunk of the input to pend.
func (s *m4vStream) more() error {
	l := len(s.pend)
	s.pend = slices.Grow(s.pend, m4vReadChunk)[:l+m4vReadChunk]
	got, err := s.src.readFull(s.pend[l:])
	s.pend = s.pend[:l+got]
	if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
		s.eof = true
		return nil
	}
	return err
}

// take hands out pend's first n bytes as a fresh slice and keeps the rest.
func (s *m4vStream) take(n int) []byte {
	out := bytes.Clone(s.pend[:n])
	s.pend = append(s.pend[:0], s.pend[n:]...)
	s.pos += int64(n)
	return out
}

// startCode finds the next start code in pend at or after from, reading more as needed: its offset, or -1 at the end.
func (s *m4vStream) startCode(from, limit int) (int, error) {
	for scan := from; ; {
		i := bytes.Index(s.pend[min(scan, len(s.pend)):], m4vStartCode)
		if i >= 0 && scan+i+3 < len(s.pend) {
			return scan + i, nil
		}
		if s.eof {
			return -1, nil
		}
		if len(s.pend) > limit {
			return -1, errLimit
		}
		if i >= 0 {
			scan += i // a start code whose value is still to come
		} else {
			scan = max(scan, len(s.pend)-2) // only the last two bytes can open one
		}
		if err := s.more(); err != nil {
			return -1, err
		}
	}
}

var errLimit = errors.New("past the limit")

// errBVOPUntimed is a B-VOP met while the frames are timed by their count: its display time is not its place.
var errBVOPUntimed = errors.New("a B-VOP without the VOL's clock")

// headers reads the start codes ahead of the first frame: up to a GOV, a VOP, or a VOS, VO or VOL header that
// repeats one already read, which opens the first frame.
func (s *m4vStream) headers() ([]byte, error) {
	seen := map[int]bool{}
	for at := 0; ; {
		i, err := s.startCode(at, maxM4VHeaders)
		if errors.Is(err, errLimit) {
			return nil, fmt.Errorf("MPEG-4 Part 2 stream's headers run past %d bytes without a VOP; the stream is damaged or is not MPEG-4 Part 2", maxM4VHeaders)
		}
		if err != nil {
			return nil, err
		}
		if i < 0 {
			return s.take(len(s.pend)), nil
		}
		c := s.pend[i+3]
		class := m4vHeaderClass(c)
		if c == m4vGOV || c == m4vVOP || class != 0 && seen[class] {
			return s.take(i), nil
		}
		seen[class] = true
		at = i + 4
	}
}

// m4vHeaderClass sorts the header start codes a header set holds once: VOS, VO, video_object, VOL; 0 for others.
func m4vHeaderClass(c byte) int {
	switch {
	case c == m4vVOS:
		return 1
	case c == m4vVO:
		return 2
	case c <= 0x1F:
		return 3
	case c <= 0x2F:
		return 4
	}
	return 0
}

// m4vHeaderCode reports whether a stream may open on the start code c: a VOS, VO, video_object or VOL header.
func m4vHeaderCode(c byte) bool { return m4vHeaderClass(c) != 0 }

// readHeaders reads the visual object's verid and the VOL among headers.
func (s *m4vStream) readHeaders(headers []byte) (m4vVOL, error) {
	var vol m4vVOL
	err := errors.New("the headers hold no VOL")
	m4vEachStartCode(headers, func(c byte, body []byte) {
		switch {
		case c == m4vVO:
			if len(body) > 0 && body[0]&0x80 != 0 { // is_visual_object_identifier
				s.verid = uint32(body[0] >> 3 & 0xF)
			}
		case c >= 0x20 && c <= 0x2F && err != nil:
			vol, err = parseM4VVOL(body, s.verid)
		}
	})
	return vol, err
}

// m4vEachStartCode calls fn with each start code's value and the bytes up to the next one.
func m4vEachStartCode(p []byte, fn func(c byte, body []byte)) {
	i := bytes.Index(p, m4vStartCode)
	for i >= 0 && i+3 < len(p) {
		next := bytes.Index(p[i+4:], m4vStartCode)
		end := len(p)
		if next >= 0 {
			end = i + 4 + next
		}
		fn(p[i+3], p[i+4:end])
		if next < 0 {
			return
		}
		i = end
	}
}

// m4vBits reads a header MSB first; reading past its end sets err and yields zeros.
type m4vBits struct {
	p   []byte
	pos int
	err bool
}

func (r *m4vBits) bits(n int) uint32 {
	var v uint32
	for range n {
		if r.pos >= len(r.p)*8 {
			r.err = true
			return 0
		}
		v = v<<1 | uint32(r.p[r.pos/8]>>(7-r.pos%8)&1)
		r.pos++
	}
	return v
}

// marker reads a marker bit, which must be 1.
func (r *m4vBits) marker() bool { return r.bits(1) == 1 }

var errM4VVOL = errors.New("the VOL header is cut short or breaks its marker bits")

// parseM4VVOL reads a video_object_layer header's body (ISO/IEC 14496-2 6.2.3) as far as its picture size.
func parseM4VVOL(p []byte, verid uint32) (m4vVOL, error) {
	r := &m4vBits{p: p}
	r.bits(1) // random_accessible_vol
	if r.bits(8) == 0 {
		return m4vVOL{}, errors.New("the VOL states no video object type")
	}
	if r.bits(1) == 1 { // is_object_layer_identifier
		verid = r.bits(4)
		r.bits(3) // video_object_layer_priority
	}
	if r.bits(4) == 0xF { // aspect_ratio_info: extended PAR
		r.bits(16)
	}
	if r.bits(1) == 1 { // vol_control_parameters
		r.bits(3) // chroma_format, low_delay
		if r.bits(1) == 1 {
			r.bits(79) // vbv_parameters with their marker bits
		}
	}
	shape := r.bits(2)
	if shape == 3 && verid != 1 {
		r.bits(4) // video_object_layer_shape_extension
	}
	var v m4vVOL
	ok := r.marker()
	v.resolution = r.bits(16)
	ok = r.marker() && ok
	if v.resolution == 0 {
		return m4vVOL{}, errors.New("the VOL states a vop_time_increment_resolution of 0")
	}
	v.incBits = max(bits.Len32(v.resolution-1), 1)
	if r.bits(1) == 1 { // fixed_vop_rate
		v.fixedInc = r.bits(v.incBits)
	}
	if shape == 0 { // rectangular
		ok = r.marker() && ok
		v.width = r.bits(13)
		ok = r.marker() && ok
		v.height = r.bits(13)
		ok = r.marker() && ok
	}
	if r.err || !ok {
		return m4vVOL{}, errM4VVOL
	}
	return v, nil
}

// m4vPackedIn reports whether a user data start code among p names a DivX packed bitstream: DivX, a version, "b" or
// "Build", a build number, then "p".
func m4vPackedIn(p []byte) bool {
	packed := false
	m4vEachStartCode(p, func(c byte, body []byte) {
		if c == m4vUserData && m4vDivXPacked(body) {
			packed = true
		}
	})
	return packed
}

func m4vDivXPacked(ud []byte) bool {
	rest, ok := bytes.CutPrefix(ud, []byte("DivX"))
	digits := func() bool {
		n := 0
		for n < len(rest) && rest[n] >= '0' && rest[n] <= '9' {
			n++
		}
		rest = rest[n:]
		return n > 0
	}
	if !ok || !digits() {
		return false
	}
	if r, ok := bytes.CutPrefix(rest, []byte("Build")); ok {
		rest = r
	} else if r, ok := bytes.CutPrefix(rest, []byte("b")); ok {
		rest = r
	} else {
		return false
	}
	return digits() && len(rest) > 0 && rest[0] == 'p'
}

// frameEnd finds where the frame pend opens on ends: at the first start code after its VOP that is not the end of
// the sequence, or at the input's end. vop is the VOP start code's offset, -1 when the frame holds none.
func (s *m4vStream) frameEnd() (end, vop int, err error) {
	vop = -1
	for at := 0; ; {
		i, err := s.startCode(at, maxM4VFrame)
		if errors.Is(err, errLimit) {
			return 0, 0, fmt.Errorf("MPEG-4 Part 2 frame at byte %d runs past %d bytes, more than a frame may hold; the stream is damaged from there", s.pos, maxM4VFrame)
		}
		if err != nil {
			return 0, 0, err
		}
		if i < 0 {
			return len(s.pend), vop, nil
		}
		c := s.pend[i+3]
		switch {
		case vop < 0 && c == m4vVOP:
			vop = i
		case vop >= 0 && c != m4vVOSEnd:
			return i, vop, nil
		}
		at = i + 4
	}
}

func (s *m4vStream) next() (mkv.Block, error) {
	if err := s.fill(1); err != nil {
		return mkv.Block{}, err
	}
	if len(s.pend) == 0 {
		return mkv.Block{}, io.EOF
	}
	start := s.pos
	end, vop, err := s.frameEnd()
	if err != nil {
		return mkv.Block{}, err
	}
	atEnd := end == len(s.pend) && s.eof
	if vop < 0 || atEnd && bytes.HasSuffix(s.pend, m4vStartCode) {
		return mkv.Block{}, fmt.Errorf("%w: the frame at byte %d stops at byte %d before its VOP is complete; the frames before it are complete", ErrTruncated, start, s.src.off)
	}
	data := s.take(end)
	if err := s.readFrameHeaders(data[:vop], start); err != nil {
		return mkv.Block{}, err
	}
	vopType, tc, err := s.vopTime(data[vop+4:])
	if errors.Is(err, errBVOPUntimed) {
		return mkv.Block{}, fmt.Errorf("MPEG-4 Part 2 B-VOP at byte %d cannot be timed without the VOL's clock, which could not be read; give the stream with a VOL this reader reads", start+int64(vop))
	}
	if err != nil {
		if atEnd {
			return mkv.Block{}, fmt.Errorf("%w: the frame at byte %d stops at byte %d inside its VOP header; the frames before it are complete", ErrTruncated, start, s.src.off)
		}
		return mkv.Block{}, fmt.Errorf("MPEG-4 Part 2 VOP at byte %d: %v; the stream is damaged from there", start+int64(vop), err)
	}
	s.n++
	return frameBlock(tc, vopType == 0, data), nil
}

// readFrameHeaders follows the headers ahead of a frame's VOP: a GOV sets the time base, a VOL its clock, and user
// data naming a DivX packed bitstream is refused.
func (s *m4vStream) readFrameHeaders(p []byte, start int64) error {
	var err error
	m4vEachStartCode(p, func(c byte, body []byte) {
		switch {
		case c == m4vGOV && len(body) >= 3:
			h, m, sec := int64(body[0]>>3), int64(body[0]&7)<<3|int64(body[1]>>5), int64(body[1]&0xF)<<2|int64(body[2]>>6)
			s.timeBase = h*3600 + m*60 + sec
		case c == m4vUserData && m4vDivXPacked(body):
			err = fmt.Errorf("MPEG-4 Part 2 frame at byte %d declares B-frames packed with the frame before them (DivX packed bitstream), which a block a frame cannot carry; unpack the B-frames first", start)
		case c >= 0x20 && c <= 0x2F && s.vol != nil:
			if v, verr := parseM4VVOL(body, s.verid); verr == nil {
				s.vol = &v
			}
		}
	})
	return err
}

// vopTime reads a VOP header's vop_coding_type and its time in milliseconds: modulo_time_base seconds past the time
// base (an I, P or S VOP's own, a B-VOP's the one before), then vop_time_increment ticks of the VOL's clock.
func (s *m4vStream) vopTime(p []byte) (uint32, int64, error) {
	r := &m4vBits{p: p}
	vopType := r.bits(2)
	if s.vol == nil {
		if r.err {
			return 0, 0, errors.New("its header is cut short")
		}
		if vopType == 2 {
			return 0, 0, errBVOPUntimed
		}
		tc, ok := s.clock.ms(s.n)
		if !ok {
			return 0, 0, errors.New("its time passes what a millisecond count holds")
		}
		return vopType, tc, nil
	}
	var incr int64
	for r.bits(1) == 1 && !r.err {
		incr++
	}
	r.marker()
	inc := r.bits(s.vol.incBits)
	if r.err {
		return 0, 0, errors.New("its header is cut short")
	}
	base := s.lastBase + incr
	if vopType != 2 {
		s.lastBase = s.timeBase
		s.timeBase += incr
		base = s.timeBase
	}
	ticks := base*int64(s.vol.resolution) + int64(inc)
	if base < 0 || base > 1<<40 || ticks < 0 {
		return 0, 0, errors.New("its time passes what a millisecond count holds")
	}
	tc, ok := mulDivRound(uint64(ticks), 1000, uint64(s.vol.resolution))
	if !ok {
		return 0, 0, errors.New("its time passes what a millisecond count holds")
	}
	return vopType, tc, nil
}

// sniffM4V reports whether head opens on MPEG-4 Part 2 headers: a VOS, VO, video_object or VOL start code first, header
// start codes only up to the first VOL, and that VOL read with its marker bits right.
func sniffM4V(head []byte) bool {
	if len(head) < 4 || !bytes.HasPrefix(head, m4vStartCode) || !m4vHeaderCode(head[3]) {
		return false
	}
	verid, found, ok := uint32(1), false, true
	m4vEachStartCode(head, func(c byte, body []byte) {
		switch {
		case found || !ok:
		case c == m4vVO:
			if len(body) > 0 && body[0]&0x80 != 0 {
				verid = uint32(body[0] >> 3 & 0xF)
			}
		case c >= 0x20 && c <= 0x2F:
			_, err := parseM4VVOL(body, verid)
			found, ok = err == nil, err == nil
		case c != m4vVOS && c != m4vUserData && c > 0x1F:
			ok = false
		}
	})
	return found && ok
}
