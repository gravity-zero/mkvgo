package elementary

import (
	"encoding/binary"
	"errors"
	"io"
	"math"

	"github.com/gravity-zero/mkvgo/internal/codec/vorbis"
	"github.com/gravity-zero/mkvgo/mkv"
)

// oggTheoraStream reads an Ogg Theora file as Demux writes it: a packet a frame, timed by the frame its page's
// granule position counts.
type oggTheoraStream struct {
	o        *oggReader
	track    mkv.Track
	frn, frd uint32 // the frame rate, frn/frd frames per second
	shift    uint   // the granule's low bits count the frames since the keyframe its high bits name
	oneBased bool   // the granule counts frames from 1 (bitstream 3.2.1 on)
	queue    []mkv.Block
	next     int64 // the frame the next packet is, when no granule says
}

// theoraIdent is what a Theora identification header states for a reader and a writer of its Ogg form; ok false
// when it is no such header or states no frame rate.
func theoraIdent(id []byte) (frn, frd uint32, shift uint, oneBased, ok bool) {
	if len(id) < 42 || string(id[:7]) != "\x80theora" {
		return 0, 0, 0, false, false
	}
	frn, frd = binary.BigEndian.Uint32(id[22:]), binary.BigEndian.Uint32(id[26:])
	shift = uint(id[40]&3)<<3 | uint(id[41]>>5)
	version := uint32(id[7])<<16 | uint32(id[8])<<8 | uint32(id[9])
	return frn, frd, shift, version >= 0x030201, frn > 0 && frd > 0
}

func openOggTheora(o *oggReader, ident []byte) (Stream, error) {
	frn, frd, shift, oneBased, ok := theoraIdent(ident)
	if !ok {
		return nil, errors.New("the Theora identification header is malformed or states no frame rate: the file is damaged; re-create it")
	}
	comment, err := o.headerPacket("comment header")
	if err != nil {
		return nil, err
	}
	setup, err := o.headerPacket("setup header")
	if err != nil {
		return nil, err
	}
	if len(comment) < 7 || string(comment[:7]) != "\x81theora" || len(setup) < 7 || string(setup[:7]) != "\x82theora" {
		return nil, errors.New("the Ogg Theora file lacks its comment or setup header: the file is damaged; re-create it")
	}
	cp := []byte{2}
	cp = vorbis.XiphLace(vorbis.XiphLace(cp, len(ident)), len(comment))
	cp = append(append(append(cp, ident...), comment...), setup...)
	w := uint32(ident[14])<<16 | uint32(ident[15])<<8 | uint32(ident[16])
	h := uint32(ident[17])<<16 | uint32(ident[18])<<8 | uint32(ident[19])
	if w == 0 || h == 0 {
		return nil, errors.New("the Theora identification header states no picture size: the file is damaged; re-create it")
	}
	s := &oggTheoraStream{o: o, frn: frn, frd: frd, shift: shift, oneBased: oneBased,
		track: mkv.Track{ID: 1, Type: mkv.VideoTrack, Codec: "V_THEORA", CodecPrivate: cp, Width: &w, Height: &h,
			DefaultDurationNs: int64(math.Round(1e9 * float64(frd) / float64(frn)))}}
	parn := uint32(ident[30])<<16 | uint32(ident[31])<<8 | uint32(ident[32])
	pard := uint32(ident[33])<<16 | uint32(ident[34])<<8 | uint32(ident[35])
	if parn > 0 && pard > 0 && parn != pard { // pixels that are not square: the size the picture displays at
		dw, dh := uint32(math.Round(float64(w)*float64(parn)/float64(pard))), h
		s.track.DisplayWidth, s.track.DisplayHeight = &dw, &dh
	}
	return s, nil
}

func (s *oggTheoraStream) Track() mkv.Track { return s.track }

// FrameClock is the clock the frames are timed by, see Clocked.
func (s *oggTheoraStream) FrameClock() (num, den uint64, rate float64) {
	return uint64(s.frn), uint64(s.frd), float64(s.frn) / float64(s.frd)
}

func (s *oggTheoraStream) Next() (mkv.Block, error) {
	for len(s.queue) == 0 {
		p, err := s.o.nextPage()
		if err != nil {
			return mkv.Block{}, err
		}
		s.queuePage(p)
		if p.eos && len(s.queue) == 0 {
			return mkv.Block{}, io.EOF
		}
	}
	b := s.queue[0]
	s.queue = s.queue[1:]
	return b, nil
}

// queuePage times the page's frames: its granule names the last one, the others come before it one frame apart.
func (s *oggTheoraStream) queuePage(p oggPage) {
	var frames [][]byte
	for _, pkt := range p.packets {
		if len(pkt) > 0 && pkt[0]&0x80 != 0 { // a header packet among the frames
			continue
		}
		frames = append(frames, pkt)
	}
	first := s.next
	if p.granule >= 0 && s.shift < 63 {
		last := p.granule>>s.shift + p.granule&(1<<s.shift-1)
		if s.oneBased {
			last--
		}
		first = max(last-int64(len(frames)-1), s.next) // never before a frame already timed
	}
	for i, pkt := range frames {
		idx := first + int64(i)
		tc, ok := scaleMs(idx, s.frd, s.frn)
		if !ok {
			tc = int64(math.Round(float64(idx) * 1000 * float64(s.frd) / float64(s.frn)))
		}
		s.queue = append(s.queue, frameBlock(tc, len(pkt) > 0 && pkt[0]&0x40 == 0, pkt))
		s.next = idx + 1
	}
}
