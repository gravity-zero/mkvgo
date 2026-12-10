package elementary

import (
	"errors"
	"fmt"
	"io"

	"github.com/gravity-zero/mkvgo/mkv"
)

// mpa.go - MPEG audio elementary streams (.mp3, .mp2, .mp1): frames one after the other, each opened by a header
// that states its layer, its sample rate, its bitrate and so its size.

// mpaHeader is what a frame's four header bytes state.
type mpaHeader struct {
	version  uint8 // 3: MPEG-1, 2: MPEG-2, 0: MPEG-2.5
	layer    int   // 1 to 3
	size     int   // the frame, bytes
	rate     int64
	samples  int64
	channels uint8
}

const mpaHeaderLen = 4

var (
	mpaRates    = [4][3]int64{0: {11025, 12000, 8000}, 2: {22050, 24000, 16000}, 3: {44100, 48000, 32000}}
	mpaBitrates = [5][15]int{ // kbit/s: MPEG-1 layers 1 to 3, then MPEG-2 and 2.5 layer 1 and layers 2 and 3
		{0, 32, 64, 96, 128, 160, 192, 224, 256, 288, 320, 352, 384, 416, 448},
		{0, 32, 48, 56, 64, 80, 96, 112, 128, 160, 192, 224, 256, 320, 384},
		{0, 32, 40, 48, 56, 64, 80, 96, 112, 128, 160, 192, 224, 256, 320},
		{0, 32, 48, 56, 64, 80, 96, 112, 128, 144, 160, 176, 192, 224, 256},
		{0, 8, 16, 24, 32, 40, 48, 56, 64, 80, 96, 112, 128, 144, 160},
	}
	mpaCodec = [4]string{1: "A_MPEG/L1", 2: "A_MPEG/L2", 3: "A_MPEG/L3"}
)

// parseMPAHeader reads a frame header; ok false for anything else, a free-format frame among it (no bitrate, so
// no size).
func parseMPAHeader(b []byte) (mpaHeader, bool) {
	if len(b) < mpaHeaderLen || b[0] != 0xFF || b[1]&0xE0 != 0xE0 {
		return mpaHeader{}, false
	}
	version, layer := b[1]>>3&3, 4-int(b[1]>>1&3)
	br, sr, pad := int(b[2]>>4), int(b[2]>>2&3), int(b[2]>>1&1)
	if version == 1 || layer == 4 || br == 0 || br == 15 || sr == 3 {
		return mpaHeader{}, false
	}
	h := mpaHeader{version: version, layer: layer, rate: mpaRates[version][sr], channels: 2}
	if b[3]>>6 == 3 {
		h.channels = 1
	}
	table := layer - 1
	if version != 3 {
		table = 3 + min(layer-1, 1)
	}
	bps := mpaBitrates[table][br] * 1000
	switch {
	case layer == 1:
		h.size, h.samples = (12*bps/int(h.rate)+pad)*4, 384
	case layer == 3 && version != 3:
		h.size, h.samples = 72*bps/int(h.rate)+pad, 576
	default:
		h.size, h.samples = 144*bps/int(h.rate)+pad, 1152
	}
	return h, h.size > mpaHeaderLen
}

// continues reports whether n is a frame of the stream h opened: the same version, layer and sample rate.
func (h mpaHeader) continues(n mpaHeader) bool {
	return n.version == h.version && n.layer == h.layer && n.rate == h.rate
}

// sniffMPA reports a head that opens on three MPEG audio frames of one stream, or on as many as it holds when it is
// the whole file; an ID3v2 tag ahead of them is looked past when head holds the whole tag.
func sniffMPA(head []byte) bool {
	if n, ok := id3Len(head); ok {
		if n > len(head) {
			return false
		}
		head = head[n:]
	}
	first, ok := parseMPAHeader(head)
	if !ok {
		return false
	}
	pos := first.size
	for range 2 {
		if pos+mpaHeaderLen > len(head) {
			return len(head) < SniffLen && pos >= len(head) // a file of one or two frames, whole
		}
		h, ok := parseMPAHeader(head[pos:])
		if !ok || !first.continues(h) {
			return false
		}
		pos += h.size
	}
	return true
}

// mpaInfoFrame reports a layer 3 frame that holds no audio but the encoder's index of the file (Xing, Info, VBRI).
func mpaInfoFrame(h mpaHeader, frame []byte) bool {
	if h.layer != 3 {
		return false
	}
	side := 17 // the side information after the header: by version and channel count
	switch {
	case h.version == 3 && h.channels == 2:
		side = 32
	case h.version != 3 && h.channels == 1:
		side = 9
	}
	tag := func(at int, names ...string) bool {
		if at+4 > len(frame) {
			return false
		}
		for _, n := range names {
			if string(frame[at:at+4]) == n {
				return true
			}
		}
		return false
	}
	return tag(mpaHeaderLen+side, "Xing", "Info") || tag(mpaHeaderLen+32, "VBRI")
}

type mpaStream struct {
	src     *source
	track   mkv.Track
	first   mpaHeader
	samples int64 // handed out so far
	started bool
	err     error
}

// OpenMPA reads an MPEG audio elementary stream (layer 1, 2 or 3), a block a frame, each timed by the samples before
// it. An ID3v2 tag ahead of the frames, the encoder's index frame and an ID3v1 tag after them are passed over.
func OpenMPA(r io.Reader) (Stream, error) {
	src := newSource(r)
	if head, _ := src.r.Peek(10); len(head) == 10 {
		if n, ok := id3Len(head); ok {
			if err := src.discard(int64(n)); err != nil {
				return nil, src.readErr(0, err)
			}
		}
	}
	head, _ := src.r.Peek(mpaHeaderLen)
	h, ok := parseMPAHeader(head)
	if !ok {
		return nil, errors.New("not an MPEG audio stream: no frame header at its start; give a raw .mp3, .mp2 or .mp1 file")
	}
	rate, channels := float64(h.rate), h.channels
	return &mpaStream{src: src, first: h, track: mkv.Track{
		ID: 1, Type: mkv.AudioTrack, Codec: mpaCodec[h.layer], SampleRate: &rate, Channels: &channels,
		DefaultDurationNs: (h.samples*1_000_000_000 + h.rate/2) / h.rate,
	}}, nil
}

func (s *mpaStream) Track() mkv.Track { return s.track }

func (s *mpaStream) Next() (mkv.Block, error) {
	if s.err != nil {
		return mkv.Block{}, s.err
	}
	b, err := s.next()
	s.err = err
	return b, err
}

func (s *mpaStream) next() (mkv.Block, error) {
	for {
		start := s.src.off
		head, err := s.src.r.Peek(mpaHeaderLen)
		switch {
		case len(head) == 0 && errors.Is(err, io.EOF):
			return mkv.Block{}, io.EOF
		case len(head) >= 3 && string(head[:3]) == "TAG": // an ID3v1 tag closes the file
			return mkv.Block{}, io.EOF
		case len(head) < mpaHeaderLen:
			if errors.Is(err, io.EOF) {
				s.src.off += int64(len(head))
				return mkv.Block{}, s.src.cut(start)
			}
			return mkv.Block{}, err
		}
		h, ok := parseMPAHeader(head)
		if !ok {
			return mkv.Block{}, fmt.Errorf("MPEG audio stream loses its sync at byte %d: what follows is not a frame; the frames before it were read", start)
		}
		if !s.first.continues(h) {
			return mkv.Block{}, fmt.Errorf("MPEG audio frame at byte %d does not continue the stream (another layer or sample rate); split the file there and add each part as its own track", start)
		}
		frame, got, err := s.src.readN(h.size)
		if got < h.size {
			return mkv.Block{}, s.src.readErr(start, err)
		}
		first := !s.started
		s.started = true
		if first && mpaInfoFrame(h, frame) {
			continue
		}
		tc := samplesMs(s.samples, s.first.rate)
		s.samples += h.samples
		return frameBlock(tc, true, frame), nil
	}
}
