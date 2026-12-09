package elementary

import (
	"errors"
	"fmt"
	"io"

	"github.com/gravity-zero/mkvgo/mkv"
)

// adtsRates are the rates an ADTS sampling_frequency_index names; 13 and 14 are reserved, 15 is not allowed in ADTS.
var adtsRates = [13]int64{96000, 88200, 64000, 48000, 44100, 32000, 24000, 22050, 16000, 12000, 11025, 8000, 7350}

// aacFrameSamples is what one AAC raw data block decodes to; ADTS has no 960-sample form.
const aacFrameSamples = 1024

// adtsHeader is the fields of an ADTS header a track and a frame take.
type adtsHeader struct {
	mpeg2    bool
	profile  int // the object type less one
	rateIdx  int
	channels int // channel_configuration
	headLen  int // 7, or 9 with the CRC
	frameLen int // header included
	blocks   int // raw data blocks, number_of_raw_data_blocks_in_frame + 1
}

// sameStream reports whether h describes the stream o did.
func (h adtsHeader) sameStream(o adtsHeader) bool {
	return h.profile == o.profile && h.rateIdx == o.rateIdx && h.channels == o.channels
}

func (h adtsHeader) String() string {
	return fmt.Sprintf("object type %d, %d Hz, channel configuration %d", h.profile+1, adtsRates[h.rateIdx], h.channels)
}

var errNotADTS = errors.New("not an ADTS header")

// parseADTSHeader reads the header b opens on, refusing one whose fields are not legal.
func parseADTSHeader(b []byte) (adtsHeader, error) {
	if len(b) < 7 || b[0] != 0xFF || b[1]&0xF6 != 0xF0 { // sync word, layer 0
		return adtsHeader{}, errNotADTS
	}
	h := adtsHeader{
		mpeg2:    b[1]&0x08 != 0,
		profile:  int(b[2] >> 6),
		rateIdx:  int(b[2]>>2) & 0xF,
		channels: int(b[2]&1)<<2 | int(b[3]>>6),
		headLen:  7,
		frameLen: int(b[3]&3)<<11 | int(b[4])<<3 | int(b[5]>>5),
		blocks:   int(b[6]&3) + 1,
	}
	if b[1]&1 == 0 {
		h.headLen = 9
	}
	if h.rateIdx >= len(adtsRates) || h.frameLen < h.headLen || (h.mpeg2 && h.profile == 3) { // MPEG-2 has no LTP
		return adtsHeader{}, errNotADTS
	}
	return h, nil
}

// id3Len is the size of the ID3v2 tag b opens on, footer included; ok false when b does not open on one.
func id3Len(b []byte) (int, bool) {
	if len(b) < 10 || string(b[:3]) != "ID3" || b[3] == 0xFF || b[4] == 0xFF || (b[6]|b[7]|b[8]|b[9])&0x80 != 0 {
		return 0, false
	}
	n := 10 + (int(b[6])<<21 | int(b[7])<<14 | int(b[8])<<7 | int(b[9]))
	if b[5]&0x10 != 0 {
		n += 10
	}
	return n, true
}

// adtsStream reads an ADTS stream a frame at a time.
type adtsStream struct {
	src   *source
	first adtsHeader
	track mkv.Track
	rate  int64
	n     int64 // frames read
	err   error
}

// OpenADTS reads an AAC stream in ADTS (.aac): the first frame's header describes the track, an ID3v2 tag ahead of it
// skipped. Each frame comes without its header and CRC, as Matroska stores AAC, timed by its 1024 samples.
func OpenADTS(r io.Reader) (Stream, error) {
	src := newSource(r)
	if head, _ := src.r.Peek(10); len(head) == 10 {
		if n, ok := id3Len(head); ok {
			if err := src.discard(int64(n)); err != nil {
				return nil, fmt.Errorf("not an ADTS AAC stream: the file ends inside its %d-byte ID3 tag", n)
			}
		}
	}
	head, _ := src.r.Peek(7)
	h, err := parseADTSHeader(head)
	if err != nil {
		return nil, fmt.Errorf("not an ADTS AAC stream: no legal ADTS header at byte %d; give a raw AAC file in ADTS (.aac)", src.off)
	}
	if h.channels == 0 {
		return nil, fmt.Errorf("ADTS stream at byte %d declares its channels in a program config element, which cannot be carried here; convert it to a stream with a channel configuration", src.off)
	}
	rate := adtsRates[h.rateIdx]
	channels := uint8(h.channels)
	if h.channels == 7 {
		channels = 8
	}
	ot := h.profile + 1
	asc := []byte{byte(ot<<3 | h.rateIdx>>1), byte(h.rateIdx&1)<<7 | byte(h.channels<<3)} // frameLength 1024, no core coder, no extension
	rateF := float64(rate)
	return &adtsStream{src: src, first: h, rate: rate, track: mkv.Track{
		ID: 1, Type: mkv.AudioTrack, Codec: "aac", CodecPrivate: asc, SampleRate: &rateF, Channels: &channels,
		DefaultDurationNs: (aacFrameSamples*1_000_000_000 + rate/2) / rate,
	}}, nil
}

func (s *adtsStream) Track() mkv.Track { return s.track }

func (s *adtsStream) Next() (mkv.Block, error) {
	if s.err != nil {
		return mkv.Block{}, s.err
	}
	b, err := s.next()
	s.err = err
	return b, err
}

func (s *adtsStream) next() (mkv.Block, error) {
	start := s.src.off
	head, err := s.src.r.Peek(7)
	if len(head) == 0 && errors.Is(err, io.EOF) {
		return mkv.Block{}, io.EOF
	}
	if len(head) < 7 {
		if errors.Is(err, io.EOF) {
			s.src.off += int64(len(head))
			return mkv.Block{}, s.src.cut(start)
		}
		return mkv.Block{}, err
	}
	h, err := parseADTSHeader(head)
	if err != nil {
		return mkv.Block{}, fmt.Errorf("ADTS stream loses its sync at byte %d: what follows is not an ADTS frame; the frames before it were read", start)
	}
	if !h.sameStream(s.first) {
		return mkv.Block{}, fmt.Errorf("ADTS header at byte %d changes the stream from %v to %v; split the file there and add each part as its own track", start, s.first, h)
	}
	if h.blocks > 1 {
		return mkv.Block{}, fmt.Errorf("ADTS frame at byte %d packs %d AAC frames in one; only one AAC frame per ADTS frame is supported, rewrap the stream with one per header", start, h.blocks)
	}
	if h.frameLen == h.headLen {
		return mkv.Block{}, fmt.Errorf("ADTS frame at byte %d holds no AAC data", start)
	}
	frame, got, err := s.src.readN(h.frameLen)
	if got < h.frameLen {
		return mkv.Block{}, s.src.readErr(start, err)
	}
	tc := samplesMs(s.n*aacFrameSamples, s.rate)
	s.n++
	return frameBlock(tc, true, frame[h.headLen:]), nil
}
