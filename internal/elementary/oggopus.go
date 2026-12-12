package elementary

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"

	"github.com/gravity-zero/mkvgo/mkv"
)

// oggOpusStream reads the packets of an Ogg Opus file, timed from 0 at 48 kHz as a Matroska Opus track is, the
// pre-skip in CodecDelay (RFC 7845).
type oggOpusStream struct {
	o       *oggReader
	track   mkv.Track
	queue   []mkv.Block
	pos     int64 // 48 kHz samples decoded so far
	started bool
}

// OpenOggOpus reads an Ogg Opus file: its OpusHead becomes the CodecPrivate, its OpusTags is dropped.
func OpenOggOpus(r io.Reader) (Stream, error) {
	o := newOggReader(r)
	first, err := o.headerPacket("OpusHead")
	if err != nil {
		return nil, err
	}
	if c := oggCodec(first); c != "opus" {
		return nil, notOggCodec(c, "Opus")
	}
	return openOggOpus(o, first)
}

// notOggCodec refuses an Ogg file opened as want that holds another codec.
func notOggCodec(found, want string) error {
	if found == "unknown" {
		return fmt.Errorf("the Ogg file does not hold %s but a codec mkvgo does not know", want)
	}
	return fmt.Errorf("the Ogg file holds %s, not %s: open it as what it holds", oggCodecName[found], want)
}

func openOggOpus(o *oggReader, head []byte) (Stream, error) {
	if len(head) < 19 || head[8]>>4 != 0 || head[9] == 0 || head[18] != 0 && len(head) < 21+int(head[9]) {
		return nil, errors.New("the OpusHead of the Ogg Opus file is malformed: the file is damaged; re-create it")
	}
	tags, err := o.headerPacket("OpusTags")
	if err != nil {
		return nil, err
	}
	if len(tags) < 8 || string(tags[:8]) != "OpusTags" {
		return nil, errors.New("the Ogg Opus file has no OpusTags after its OpusHead: the file is damaged; re-create it")
	}
	ch, rate := head[9], float64(48000)
	preSkip := int64(binary.LittleEndian.Uint16(head[10:12]))
	s := &oggOpusStream{o: o, track: mkv.Track{ID: 1, Type: mkv.AudioTrack, Codec: "opus", CodecPrivate: append([]byte(nil), head...),
		Channels: &ch, SampleRate: &rate, CodecDelay: (preSkip*1_000_000_000 + 24000) / 48000}}
	return s, nil
}

func (s *oggOpusStream) Track() mkv.Track { return s.track }

func (s *oggOpusStream) Next() (mkv.Block, error) {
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

// queuePage times the page's packets: the first page's granule places the stream's start (0 unless it says
// later), the last page's says how many samples of the last packet are padding.
func (s *oggOpusStream) queuePage(p oggPage) {
	var total int64
	for _, pkt := range p.packets {
		total += int64(opusSamples(pkt))
	}
	if !s.started && len(p.packets) > 0 {
		s.started = true
		if p.granule >= 0 && !p.eos {
			s.pos = max(p.granule-total, 0)
		}
	}
	for _, pkt := range p.packets {
		if len(pkt) == 0 {
			continue
		}
		start := s.pos
		s.pos += int64(opusSamples(pkt))
		s.queue = append(s.queue, audioFrame(pkt, start, s.pos, 48000))
	}
	if p.eos && p.granule >= 0 && p.granule < s.pos && len(s.queue) > 0 {
		trim := s.pos - p.granule
		s.queue[len(s.queue)-1].DiscardPaddingNs = (trim*1_000_000_000 + 47999) / 48000 // rounded up: a writer flooring it back finds trim
	}
}

// opusSamples is how many 48 kHz samples an Opus packet decodes to, from its TOC byte and frame count (RFC 6716
// 3.1); 0 for an empty or malformed packet.
func opusSamples(p []byte) int {
	if len(p) == 0 {
		return 0
	}
	cfg := p[0] >> 3
	var per int
	switch {
	case cfg < 12: // SILK: 10, 20, 40, 60 ms
		per = [4]int{480, 960, 1920, 2880}[cfg&3]
	case cfg < 16: // hybrid: 10, 20 ms
		per = [2]int{480, 960}[cfg&1]
	default: // CELT: 2.5, 5, 10, 20 ms
		per = [4]int{120, 240, 480, 960}[cfg&3]
	}
	switch p[0] & 3 {
	case 0:
		return per
	case 1, 2:
		return 2 * per
	}
	if len(p) < 2 {
		return 0
	}
	return int(p[1]&0x3F) * per
}
