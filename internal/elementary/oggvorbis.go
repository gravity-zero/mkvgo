package elementary

import (
	"encoding/binary"
	"errors"
	"io"

	"github.com/gravity-zero/mkvgo/internal/codec/vorbis"
	"github.com/gravity-zero/mkvgo/mkv"
)

// oggVorbisStream reads the audio packets of an Ogg Vorbis file. With the block sizes and the modes the headers
// give, a packet's samples are a quarter of its block and of the one before (none for the first), placed from the
// first page's granule; without them every packet completed on a page starts at the granule of the page before.
type oggVorbisStream struct {
	o        *oggReader
	track    mkv.Track
	rate     int64
	vb       vorbis.Blocks
	timed    bool // vb holds the modes
	queue    []mkv.Block
	pos      int64 // the end of the last packet, in samples
	prevSize int
	started  bool
}

// OpenOggVorbis reads an Ogg Vorbis file: its three headers become the CodecPrivate, Xiph-laced as Matroska keeps them.
func OpenOggVorbis(r io.Reader) (Stream, error) {
	o := newOggReader(r)
	first, err := o.headerPacket("identification header")
	if err != nil {
		return nil, err
	}
	if c := oggCodec(first); c != "vorbis" {
		return nil, notOggCodec(c, "Vorbis")
	}
	return openOggVorbis(o, first)
}

func openOggVorbis(o *oggReader, ident []byte) (Stream, error) {
	if len(ident) < 30 || binary.LittleEndian.Uint32(ident[7:11]) != 0 || ident[11] == 0 || ident[29]&1 == 0 {
		return nil, errors.New("the Vorbis identification header is malformed: the file is damaged; re-create it")
	}
	rate := int64(binary.LittleEndian.Uint32(ident[12:16]))
	if rate <= 0 {
		return nil, errors.New("the Vorbis identification header states no sample rate: the file is damaged; re-create it")
	}
	comment, err := o.headerPacket("comment header")
	if err != nil {
		return nil, err
	}
	setup, err := o.headerPacket("setup header")
	if err != nil {
		return nil, err
	}
	if len(comment) < 7 || string(comment[:7]) != "\x03vorbis" || len(setup) < 7 || string(setup[:7]) != "\x05vorbis" {
		return nil, errors.New("the Ogg Vorbis file lacks its comment or setup header: the file is damaged; re-create it")
	}
	cp := []byte{2}
	cp = vorbis.XiphLace(vorbis.XiphLace(cp, len(ident)), len(comment))
	cp = append(append(append(cp, ident...), comment...), setup...)
	ch, srate := ident[11], float64(rate)
	s := &oggVorbisStream{o: o, rate: rate,
		track: mkv.Track{ID: 1, Type: mkv.AudioTrack, Codec: "vorbis", CodecPrivate: cp, Channels: &ch, SampleRate: &srate}}
	s.vb, s.timed = vorbis.ParseBlocks(ident, setup)
	return s, nil
}

func (s *oggVorbisStream) Track() mkv.Track { return s.track }

func (s *oggVorbisStream) Next() (mkv.Block, error) {
	for len(s.queue) == 0 {
		p, err := s.o.nextPage()
		if err != nil {
			return mkv.Block{}, err
		}
		if s.timed {
			s.queueTimed(p)
		} else {
			s.queueByGranule(p)
		}
		if p.eos && len(s.queue) == 0 {
			return mkv.Block{}, io.EOF
		}
	}
	b := s.queue[0]
	s.queue = s.queue[1:]
	return b, nil
}

// queueTimed times the page's packets from their block sizes; the last page's granule short of their end is the
// last packet's padding.
func (s *oggVorbisStream) queueTimed(p oggPage) {
	sizes := make([]int, len(p.packets))
	prev, total := s.prevSize, int64(0)
	for i, pkt := range p.packets {
		if cur := s.vb.BlockSize(pkt); cur > 0 {
			if prev > 0 {
				total += int64(prev/4 + cur/4)
			}
			prev, sizes[i] = cur, cur
		}
	}
	if !s.started && len(p.packets) > 0 {
		s.started = true
		if p.granule >= 0 && !p.eos {
			s.pos = max(p.granule-total, 0)
		}
	}
	for i, pkt := range p.packets {
		start := s.pos
		if sizes[i] > 0 {
			if s.prevSize > 0 {
				s.pos += int64(s.prevSize/4 + sizes[i]/4)
			}
			s.prevSize = sizes[i]
		}
		if len(pkt) > 0 {
			s.queue = append(s.queue, audioFrame(pkt, start, s.pos, s.rate))
		}
	}
	if p.eos && p.granule >= 0 && p.granule < s.pos && len(s.queue) > 0 {
		trim := s.pos - p.granule
		s.queue[len(s.queue)-1].DiscardPaddingNs = (trim*1_000_000_000 + s.rate/2) / s.rate
	}
}

// queueByGranule starts every packet completed on the page where the page before ended, its duration unknown.
func (s *oggVorbisStream) queueByGranule(p oggPage) {
	for _, pkt := range p.packets {
		if len(pkt) > 0 {
			s.queue = append(s.queue, audioFrame(pkt, s.pos, s.pos, s.rate))
		}
	}
	if p.granule >= s.pos {
		s.pos = p.granule
	}
}
