package elementary

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"math"

	"github.com/gravity-zero/mkvgo/mkv"
)

// mpv.go - MPEG-1 and MPEG-2 video elementary streams (.m1v, .m2v): pictures in decode order behind start codes, the
// sequence header ahead of the first stating the picture size and the frame rate.

// MPEG-1/2 video start code values (ISO/IEC 13818-2 6.2.1).
const (
	mpvPicture   = 0x00
	mpvSliceMax  = 0xAF
	mpvSequence  = 0xB3
	mpvExtension = 0xB5
	mpvGOP       = 0xB8
)

// maxMPVFrame caps a picture with its headers; maxMPVGroup the pictures held until the next I or P picture times them.
const (
	maxMPVFrame = 64 << 20
	maxMPVGroup = 256
)

var mpvRates = [9][2]uint64{1: {24000, 1001}, 2: {24, 1}, 3: {25, 1}, 4: {30000, 1001}, 5: {30, 1}, 6: {50, 1}, 7: {60000, 1001}, 8: {60, 1}}

// mpvPic is a frame read and not yet timed: an I or P picture is shown after the B pictures that follow it.
type mpvPic struct {
	data   []byte
	kind   byte  // picture_coding_type: 1 I, 2 P, 3 B
	fields int64 // how long it is shown, in fields
}

type mpvStream struct {
	sc          m4vStream // the start code scanner: its input, its pending bytes and their offset
	track       mkv.Track
	clock       frameClock // of the frames
	fieldClock  frameClock // of the fields, which the frames are timed in
	progressive bool       // progressive_sequence: a repeated frame is shown whole
	group       []mpvPic   // an I or P picture and the B pictures after it
	out         []mkv.Block
	fields      int64 // shown so far
	end         error // what the input ended on, told once the frames read are handed out
	err         error
}

// sniffMPV reports a head that opens on an MPEG-1 or MPEG-2 sequence header stating a size and a frame rate.
func sniffMPV(head []byte) bool {
	return len(head) >= 8 && bytes.HasPrefix(head, m4vStartCode) && head[3] == mpvSequence &&
		head[4]|head[5]>>4 != 0 && head[5]&0x0F|head[6] != 0 && head[7]&0x0F >= 1 && head[7]&0x0F <= 8 && head[7]>>4 != 0
}

// OpenMPV reads an MPEG-1 or MPEG-2 video stream, a block a frame with the headers ahead of it (the two pictures of a
// frame coded as fields together), in decode order. A frame is timed by the frames shown before it at the rate the
// sequence header states, a repeated field counted, a B picture ahead of the I or P picture it follows in the file.
func OpenMPV(r io.Reader) (Stream, error) {
	s := &mpvStream{sc: m4vStream{src: newSource(r)}}
	if err := s.sc.fill(12); err != nil {
		return nil, err
	}
	if !sniffMPV(s.sc.pend) {
		return nil, errors.New("not an MPEG-1 or MPEG-2 video stream: it does not open on a sequence header; give a raw .m1v or .m2v file from its sequence header")
	}
	p := s.sc.pend
	w, h := uint32(p[4])<<4|uint32(p[5]>>4), uint32(p[5]&0x0F)<<8|uint32(p[6])
	aspect, rate := p[7]>>4, mpvRates[p[7]&0x0F]
	codec := "V_MPEG1"
	s.progressive = true
	next, err := s.sc.startCode(4, maxM4VHeaders)
	if err != nil && !errors.Is(err, errLimit) {
		return nil, err
	}
	if next >= 0 {
		if err := s.sc.fill(next + 10); err != nil {
			return nil, err
		}
		if e := s.sc.pend[next:]; len(e) >= 10 && e[3] == mpvExtension && e[4]>>4 == 1 { // sequence_extension: MPEG-2
			codec = "V_MPEG2"
			s.progressive = e[5]&0x08 != 0
			w |= (uint32(e[5]&1)<<1 | uint32(e[6]>>7)) << 12
			h |= uint32(e[6]>>5&3) << 12
			rate[0] *= uint64(e[9]>>5&3) + 1
			rate[1] *= uint64(e[9]&0x1F) + 1
		}
	}
	if s.clock, err = newFrameClock(rate[0], rate[1], 0); err != nil {
		return nil, err
	}
	s.fieldClock = frameClock{num: 2 * rate[0], den: rate[1], rate: 2 * s.clock.rate}
	s.track = mkv.Track{ID: 1, Type: mkv.VideoTrack, Codec: codec, Width: &w, Height: &h}
	s.clock.describe(&s.track)
	if dar := [4][2]uint32{2: {4, 3}, 3: {16, 9}}[aspect&3]; codec == "V_MPEG2" && aspect < 4 && dar[0] != 0 && w*dar[1] != h*dar[0] {
		dw, dh := uint32(math.Round(float64(h)*float64(dar[0])/float64(dar[1]))), h
		s.track.DisplayWidth, s.track.DisplayHeight = &dw, &dh
	}
	return s, nil
}

func (s *mpvStream) Track() mkv.Track { return s.track }

// FrameClock is the clock the frames are timed by, see Clocked.
func (s *mpvStream) FrameClock() (num, den uint64, rate float64) {
	return s.clock.num, s.clock.den, s.clock.rate
}

func (s *mpvStream) Next() (mkv.Block, error) {
	for len(s.out) == 0 {
		if s.err != nil {
			return mkv.Block{}, s.err
		}
		if s.end != nil {
			if s.err = s.flush(); s.err == nil {
				s.err = s.end
			}
			continue
		}
		pic, err := s.read()
		if err != nil {
			s.end = err
			continue
		}
		if pic.kind != 3 || len(s.group) == 0 { // an I or P picture shows the one held, with the B pictures behind it
			if s.err = s.flush(); s.err != nil {
				continue
			}
		}
		if len(s.group) >= maxMPVGroup {
			s.err = fmt.Errorf("MPEG video stream holds more than %d B pictures in a row before byte %d; the stream is damaged from there", maxMPVGroup, s.sc.pos)
			continue
		}
		s.group = append(s.group, pic)
	}
	b := s.out[0]
	s.out = s.out[1:]
	return b, nil
}

// flush times the pictures held and queues them in the order they were read: the B pictures are shown first, in
// their order, then the I or P picture read ahead of them.
func (s *mpvStream) flush() error {
	n := len(s.group)
	if n == 0 {
		return nil
	}
	shown := make([]int, 0, n) // the pictures in the order they are shown
	for i := 1; i < n; i++ {
		shown = append(shown, i)
	}
	if s.group[0].kind == 3 { // B pictures with no picture ahead of them: in their order
		shown = append([]int{0}, shown...)
	} else {
		shown = append(shown, 0)
	}
	times := make([]int64, n)
	for _, i := range shown {
		times[i] = s.fields
		s.fields += s.group[i].fields
	}
	for i, p := range s.group {
		tc, ok := s.fieldClock.ms(times[i])
		if !ok {
			return errors.New("MPEG video stream runs past what a millisecond count holds; the stream is damaged")
		}
		s.out = append(s.out, frameBlock(tc, p.kind == 1, p.data))
	}
	s.group = s.group[:0]
	return nil
}

// read cuts the next frame from the input: its headers, its picture (two when coded as fields) and their slices, up
// to the sequence header, group header or picture that opens the next one.
func (s *mpvStream) read() (mpvPic, error) {
	sc := &s.sc
	if err := sc.fill(1); err != nil {
		return mpvPic{}, err
	}
	if len(sc.pend) == 0 {
		return mpvPic{}, io.EOF
	}
	start := sc.pos
	pic := mpvPic{fields: 2}
	pictures, slices, field := 0, false, false
	end := -1
	for at := 0; end < 0; {
		i, err := sc.startCode(at, maxMPVFrame)
		if errors.Is(err, errLimit) {
			return mpvPic{}, fmt.Errorf("MPEG video frame at byte %d runs past %d bytes, more than a frame may hold; the stream is damaged from there", start, maxMPVFrame)
		}
		if err != nil {
			return mpvPic{}, err
		}
		if i < 0 {
			end = len(sc.pend)
			break
		}
		if err := sc.fill(i + 9); err != nil {
			return mpvPic{}, err
		}
		c, body := sc.pend[i+3], sc.pend[i+4:]
		switch {
		case c == mpvPicture && slices && (!field || pictures != 1):
			end = i
		case c == mpvPicture:
			if pictures++; pictures == 1 && len(body) >= 2 {
				pic.kind = body[1] >> 3 & 7
			}
			slices = false
		case c <= mpvSliceMax:
			slices = true
		case (c == mpvSequence || c == mpvGOP) && slices:
			end = i
		case c == mpvExtension && pictures == 1 && !slices && len(body) >= 5 && body[0]>>4 == 8: // picture_coding_extension
			structure, top, repeat, whole := body[2]&3, body[3]&0x80 != 0, body[3]&0x02 != 0, body[4]&0x80 != 0
			field = structure != 3
			switch {
			case field || !repeat:
			case s.progressive && top:
				pic.fields = 6
			case s.progressive:
				pic.fields = 4
			case whole:
				pic.fields = 3
			}
		}
		at = i + 4
	}
	if !slices || pic.kind < 1 || pic.kind > 3 {
		if sc.eof && end == len(sc.pend) {
			sc.pos += int64(len(sc.pend))
			sc.pend = sc.pend[:0]
			return mpvPic{}, fmt.Errorf("%w: the frame at byte %d stops at byte %d before its picture is complete; the frames before it are complete", ErrTruncated, start, sc.src.off)
		}
		return mpvPic{}, fmt.Errorf("MPEG video stream holds no picture this reader times at byte %d; the stream is damaged from there", start)
	}
	pic.data = sc.take(end)
	return pic, nil
}
