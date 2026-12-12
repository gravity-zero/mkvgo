package elementary

import (
	"errors"
	"fmt"
	"io"

	"github.com/gravity-zero/mkvgo/mkv"
)

// dts.go - DTS elementary streams (.dts): core frames one after the other, each stating its size, its sample rate
// and how many samples it holds, and each followed by the extension substreams of DTS-HD when the stream has them.

// dtsHeader is what a core frame's first bytes state.
type dtsHeader struct {
	size     int // the core frame, bytes
	rate     int64
	samples  int64
	channels uint8
}

const dtsHeaderLen = 11

var (
	dtsRates    = [16]int64{1: 8000, 2: 16000, 3: 32000, 6: 11025, 7: 22050, 8: 44100, 11: 12000, 12: 24000, 13: 48000}
	dtsChannels = [16]uint8{1, 2, 2, 2, 2, 3, 3, 4, 4, 5, 6, 6, 6, 7, 8, 8} // by audio mode, the LFE apart
)

// dtsMaxExtensions caps the extension substreams one access unit may hold.
const dtsMaxExtensions = 8

// parseDTSHeader reads a core frame header (big-endian, 16 bits a word); ok false for anything else.
func parseDTSHeader(b []byte) (dtsHeader, bool) {
	if len(b) < dtsHeaderLen || b[0] != 0x7F || b[1] != 0xFE || b[2] != 0x80 || b[3] != 0x01 {
		return dtsHeader{}, false
	}
	blocks := int64(b[4]&1)<<6 | int64(b[5]>>2)
	size := int(b[5]&3)<<12 | int(b[6])<<4 | int(b[7]>>4) + 1
	mode := b[7]&0x0F<<2 | b[8]>>6
	rate := dtsRates[b[8]>>2&0x0F]
	if blocks < 5 || size < 96 || mode >= 16 || rate == 0 {
		return dtsHeader{}, false
	}
	h := dtsHeader{size: size, rate: rate, samples: 32 * (blocks + 1), channels: dtsChannels[mode]}
	if b[10]>>1&3 != 0 {
		h.channels++
	}
	return h, true
}

// dtsExtensionLen is the size of the DTS-HD extension substream b opens on, 0 when it opens on none.
func dtsExtensionLen(b []byte) int {
	if len(b) < 10 || b[0] != 0x64 || b[1] != 0x58 || b[2] != 0x20 || b[3] != 0x25 {
		return 0
	}
	if b[5]&0x20 == 0 {
		return int(b[6]&0x1F)<<11 | int(b[7])<<3 | int(b[8]>>5) + 1
	}
	return int(b[6]&1)<<19 | int(b[7])<<11 | int(b[8])<<3 | int(b[9]>>5) + 1
}

// sniffDTS reports a head that opens on a DTS core frame followed by another frame or an extension substream.
func sniffDTS(head []byte) bool {
	h, ok := parseDTSHeader(head)
	if !ok {
		return false
	}
	if len(head) < h.size+dtsHeaderLen {
		return len(head) < SniffLen
	}
	_, core := parseDTSHeader(head[h.size:])
	return core || dtsExtensionLen(head[h.size:]) > 0
}

type dtsStream struct {
	src     *source
	track   mkv.Track
	first   dtsHeader
	samples int64 // handed out so far
	err     error
}

// OpenDTS reads a DTS elementary stream, a block an access unit: a core frame with the extension substreams that
// follow it. Each is timed by the samples before it.
func OpenDTS(r io.Reader) (Stream, error) {
	src := newSource(r)
	head, _ := src.r.Peek(dtsHeaderLen)
	h, ok := parseDTSHeader(head)
	if !ok {
		return nil, errors.New("not a DTS stream: no core frame at its start; give a raw .dts file of 16-bit big-endian frames")
	}
	rate, channels := float64(h.rate), h.channels
	return &dtsStream{src: src, first: h, track: mkv.Track{ID: 1, Type: mkv.AudioTrack, Codec: "dts", SampleRate: &rate, Channels: &channels}}, nil
}

func (s *dtsStream) Track() mkv.Track { return s.track }

func (s *dtsStream) Next() (mkv.Block, error) {
	if s.err != nil {
		return mkv.Block{}, s.err
	}
	b, err := s.next()
	s.err = err
	return b, err
}

func (s *dtsStream) next() (mkv.Block, error) {
	start := s.src.off
	head, err := s.src.r.Peek(dtsHeaderLen)
	if len(head) == 0 && errors.Is(err, io.EOF) {
		return mkv.Block{}, io.EOF
	}
	if len(head) < dtsHeaderLen {
		if errors.Is(err, io.EOF) {
			s.src.off += int64(len(head))
			return mkv.Block{}, s.src.cut(start)
		}
		return mkv.Block{}, err
	}
	h, ok := parseDTSHeader(head)
	if !ok {
		return mkv.Block{}, fmt.Errorf("dts stream loses its sync at byte %d: what follows is not a core frame; the frames before it were read", start)
	}
	if h.rate != s.first.rate {
		return mkv.Block{}, fmt.Errorf("dts frame at byte %d does not continue the stream (another sample rate); split the file there and add each part as its own track", start)
	}
	data, got, err := s.src.readN(h.size)
	if got < h.size {
		return mkv.Block{}, s.src.readErr(start, err)
	}
	for n := 0; ; n++ {
		ext, _ := s.src.r.Peek(10)
		size := dtsExtensionLen(ext)
		if size == 0 {
			break
		}
		if n >= dtsMaxExtensions {
			return mkv.Block{}, fmt.Errorf("dts stream holds more than %d extension substreams in the access unit at byte %d; the stream is damaged", dtsMaxExtensions, start)
		}
		more, got, err := s.src.readN(size)
		if got < size {
			return mkv.Block{}, s.src.readErr(start, err)
		}
		data = append(data, more...)
	}
	tc := samplesMs(s.samples, s.first.rate)
	s.samples += h.samples
	return frameBlock(tc, true, data), nil
}
