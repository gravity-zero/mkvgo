package elementary

import (
	"errors"
	"fmt"
	"io"

	"github.com/gravity-zero/mkvgo/mkv"
)

// ac3.go - AC-3 and E-AC-3 elementary streams (.ac3, .eac3): syncframes one after the other, each stating its size,
// its sample rate and how many samples it holds.

// ac3Header is what a syncframe's first bytes state.
type ac3Header struct {
	enhanced    bool // E-AC-3 (bsid 11 to 16)
	size        int  // the syncframe, bytes
	rate        int64
	samples     int64
	channels    uint8
	independent bool // E-AC-3: not a dependent substream
	substream   uint8
}

const ac3HeaderLen = 7

var (
	ac3Rates     = [3]int64{48000, 44100, 32000}
	ac3Bitrates  = [19]int{32, 40, 48, 56, 64, 80, 96, 112, 128, 160, 192, 224, 256, 320, 384, 448, 512, 576, 640}
	ac3Fronts    = [8]uint8{2, 1, 2, 3, 3, 4, 4, 5} // channels by acmod, the LFE apart
	eac3Blocks   = [4]int64{1, 2, 3, 6}
	errNotAC3    = errors.New("no AC-3 syncframe")
	ac3MaxFrames = 64 // syncframes a block may hold: the substreams of one access unit
)

// parseAC3Header reads a syncframe's header from its first ac3HeaderLen bytes.
func parseAC3Header(b []byte) (ac3Header, error) {
	if len(b) < ac3HeaderLen || b[0] != 0x0B || b[1] != 0x77 {
		return ac3Header{}, errNotAC3
	}
	switch bsid := b[5] >> 3; {
	case bsid <= 10:
		fscod, frmsizecod := int(b[4]>>6), int(b[4]&0x3F)
		if fscod == 3 || frmsizecod >= 2*len(ac3Bitrates) {
			return ac3Header{}, errNotAC3
		}
		kbps := ac3Bitrates[frmsizecod/2]
		words := 2 * kbps
		switch fscod {
		case 1:
			words = kbps*320/147 + frmsizecod&1
		case 2:
			words = 3 * kbps
		}
		acmod := b[6] >> 5
		bit := 3 // within b[6], after acmod: cmixlev, surmixlev, dsurmod where present, then lfeon
		if acmod&1 != 0 && acmod != 1 {
			bit += 2
		}
		if acmod&4 != 0 {
			bit += 2
		}
		if acmod == 2 {
			bit += 2
		}
		lfe := b[6] >> (7 - bit) & 1
		return ac3Header{size: 2 * words, rate: ac3Rates[fscod], samples: 1536, channels: ac3Fronts[acmod] + lfe, independent: true}, nil
	case bsid <= 16:
		strmtyp, id := b[2]>>6, b[2]>>3&7
		size := 2 * (int(b[2]&7)<<8 | int(b[3]) + 1)
		fscod, code := b[4]>>6, b[4]>>4&3
		rate, blocks := int64(0), int64(6)
		if fscod == 3 {
			if code == 3 {
				return ac3Header{}, errNotAC3
			}
			rate = ac3Rates[code] / 2
		} else {
			rate, blocks = ac3Rates[fscod], eac3Blocks[code]
		}
		if strmtyp == 3 || size < ac3HeaderLen {
			return ac3Header{}, errNotAC3
		}
		acmod, lfe := b[4]>>1&7, b[4]&1
		return ac3Header{enhanced: true, size: size, rate: rate, samples: 256 * blocks, channels: ac3Fronts[acmod] + lfe,
			independent: strmtyp != 1, substream: id}, nil
	}
	return ac3Header{}, errNotAC3
}

// sniffAC3 names "ac3" or "eac3" a head that opens on a syncframe followed by another, "" otherwise.
func sniffAC3(head []byte) string {
	h, err := parseAC3Header(head)
	if err != nil || !h.independent || h.substream != 0 {
		return ""
	}
	if len(head) >= h.size+ac3HeaderLen {
		if _, err := parseAC3Header(head[h.size:]); err != nil {
			return ""
		}
	} else if len(head) >= SniffLen {
		return ""
	}
	if h.enhanced {
		return "eac3"
	}
	return "ac3"
}

type ac3Stream struct {
	src     *source
	track   mkv.Track
	first   ac3Header
	samples int64 // handed out so far
	err     error
}

// OpenAC3 reads an AC-3 or E-AC-3 elementary stream, a block an access unit: one AC-3 syncframe, or an E-AC-3
// syncframe of substream 0 with the dependent and further substreams that follow it. Each is timed by the samples
// before it.
func OpenAC3(r io.Reader) (Stream, error) {
	src := newSource(r)
	head, _ := src.r.Peek(ac3HeaderLen)
	h, err := parseAC3Header(head)
	if err != nil || !h.independent || h.substream != 0 {
		return nil, errors.New("not an AC-3 or E-AC-3 stream: no syncframe of the first substream at its start; give a raw .ac3 or .eac3 file")
	}
	codec := "ac3"
	if h.enhanced {
		codec = "eac3"
	}
	rate, channels := float64(h.rate), h.channels
	return &ac3Stream{src: src, first: h, track: mkv.Track{
		ID: 1, Type: mkv.AudioTrack, Codec: codec, SampleRate: &rate, Channels: &channels,
		DefaultDurationNs: (h.samples*1_000_000_000 + h.rate/2) / h.rate,
	}}, nil
}

func (s *ac3Stream) Track() mkv.Track { return s.track }

func (s *ac3Stream) Next() (mkv.Block, error) {
	if s.err != nil {
		return mkv.Block{}, s.err
	}
	b, err := s.next()
	s.err = err
	return b, err
}

// peekHeader is the header of the syncframe at the read position: io.EOF at the end of the file.
func (s *ac3Stream) peekHeader() (ac3Header, error) {
	start := s.src.off
	head, err := s.src.r.Peek(ac3HeaderLen)
	if len(head) == 0 && errors.Is(err, io.EOF) {
		return ac3Header{}, io.EOF
	}
	if len(head) < ac3HeaderLen {
		if errors.Is(err, io.EOF) {
			s.src.off += int64(len(head))
			return ac3Header{}, s.src.cut(start)
		}
		return ac3Header{}, err
	}
	h, err := parseAC3Header(head)
	if err != nil {
		return ac3Header{}, fmt.Errorf("%s stream loses its sync at byte %d: what follows is not a syncframe; the frames before it were read", s.track.Codec, start)
	}
	return h, nil
}

func (s *ac3Stream) next() (mkv.Block, error) {
	start := s.src.off
	h, err := s.peekHeader()
	if err != nil {
		return mkv.Block{}, err
	}
	if h.enhanced != s.first.enhanced || h.rate != s.first.rate || !h.independent || h.substream != 0 {
		return mkv.Block{}, fmt.Errorf("%s syncframe at byte %d does not continue the stream (another format, sample rate or substream); split the file there and add each part as its own track", s.track.Codec, start)
	}
	var data []byte
	for n := 0; ; n++ {
		at := s.src.off
		frame, got, err := s.src.readN(h.size)
		if got < h.size {
			return mkv.Block{}, s.src.readErr(at, err)
		}
		data = append(data, frame...)
		next, err := s.peekHeader()
		if err != nil || !s.first.enhanced || (next.independent && next.substream == 0) {
			break // the next access unit, the end of the file, or what Next reports on its own turn
		}
		if n+1 >= ac3MaxFrames {
			return mkv.Block{}, fmt.Errorf("eac3 stream holds more than %d substream frames in the access unit at byte %d; the stream is damaged", ac3MaxFrames, start)
		}
		h = next
	}
	tc := samplesMs(s.samples, s.first.rate)
	s.samples += s.first.samples
	return frameBlock(tc, true, data), nil
}
