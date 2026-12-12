package elementary

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"io"

	"github.com/gravity-zero/mkvgo/mkv"
)

// wv.go - WavPack files (.wv): blocks one after the other, each behind a 32-byte header that states its size, its
// samples and its flags; a frame of more than two channels is several blocks, from the one flagged initial to the
// one flagged final.

const (
	wvHeaderLen = 32
	wvMaxBlock  = 16 << 20 // past any block: the format caps one at 1 MiB
	wvMaxBlocks = 256      // blocks of one frame: a block is one or two channels

	wvMono    = 0x4
	wvHybrid  = 0x8
	wvInitial = 0x800
	wvFinal   = 0x1000
	wvSingle  = wvInitial | wvFinal // a frame of one block: Matroska stores it without its size
)

var wvRates = [15]int64{6000, 8000, 9600, 11025, 12000, 16000, 22050, 24000, 32000, 44100, 48000, 64000, 88200, 96000, 192000}

// wvHeader is what a block's header states.
type wvHeader struct {
	size    int // the bytes after the header
	version uint16
	samples uint32
	flags   uint32
	crc     uint32
}

func parseWVHeader(b []byte) (wvHeader, bool) {
	if len(b) < wvHeaderLen || string(b[:4]) != "wvpk" {
		return wvHeader{}, false
	}
	size := int64(binary.LittleEndian.Uint32(b[4:])) - (wvHeaderLen - 8)
	h := wvHeader{size: int(size), version: binary.LittleEndian.Uint16(b[8:]), samples: binary.LittleEndian.Uint32(b[20:]),
		flags: binary.LittleEndian.Uint32(b[24:]), crc: binary.LittleEndian.Uint32(b[28:])}
	return h, size >= 0 && size <= wvMaxBlock && h.version >= 0x402 && h.version <= 0x410
}

func sniffWV(head []byte) bool {
	_, ok := parseWVHeader(head)
	return ok
}

// wvStatedRate is the sample rate a block's metadata states when its flags name none: the sub-block of ID 0x27.
func wvStatedRate(body []byte) int64 {
	for len(body) >= 2 {
		id, words, at := body[0], int(body[1]), 2
		if id&0x80 != 0 {
			if len(body) < 4 {
				return 0
			}
			words, at = int(body[1])|int(body[2])<<8|int(body[3])<<16, 4
		}
		if at+2*words > len(body) {
			return 0
		}
		if id&0x3F == 0x27 && words >= 2 {
			return int64(body[at]) | int64(body[at+1])<<8 | int64(body[at+2])<<16
		}
		body = body[at+2*words:]
	}
	return 0
}

// wvTagsLimit bounds what is read past the last block to tell tags from damage: a tag may hold a cover picture.
const wvTagsLimit = 16 << 20

// endsInTags reads what the file holds from here on and reports whether it is the tags WavPack files end with and
// nothing else. It is called where a block should start and none does: the stream ends there either way.
func (s *wvStream) endsInTags() bool {
	rest, err := io.ReadAll(io.LimitReader(s.src.r, wvTagsLimit+1))
	return err == nil && len(rest) <= wvTagsLimit && wvTags(rest)
}

// wvTags reports whether rest is, to its last byte, an APE tag, an ID3v1 tag, or the first followed by the second.
func wvTags(rest []byte) bool {
	const id3v1 = 128
	if apeTagWhole(rest) {
		return true
	}
	if n := len(rest); n >= id3v1 && string(rest[n-id3v1:n-id3v1+3]) == "TAG" {
		return n == id3v1 || apeTagWhole(rest[:n-id3v1])
	}
	return false
}

// apeTagWhole reports whether p is one APE tag and nothing else: the footer that closes it, the items it counts
// filling the size it states, and ahead of them the header a version 2 tag says it has, matching the footer.
func apeTagWhole(p []byte) bool {
	const (
		end       = 32
		hasHeader = 1 << 31
		isHeader  = 1 << 29
	)
	if len(p) < end {
		return false
	}
	foot := p[len(p)-end:]
	u32 := func(b []byte, at int) uint32 { return binary.LittleEndian.Uint32(b[at:]) }
	version, size, count, flags := u32(foot, 8), u32(foot, 12), u32(foot, 16), u32(foot, 20)
	if string(foot[:8]) != "APETAGEX" || (version != 1000 && version != 2000) || flags&isHeader != 0 || size < end || uint64(size) > uint64(len(p)) {
		return false
	}
	lead, items := p[:len(p)-int(size)], p[len(p)-int(size):len(p)-end]
	if version == 2000 && flags&hasHeader != 0 {
		if len(lead) != end || string(lead[:8]) != "APETAGEX" || u32(lead, 8) != version || u32(lead, 12) != size ||
			u32(lead, 16) != count || u32(lead, 20)&isHeader == 0 {
			return false
		}
	} else if len(lead) != 0 {
		return false
	}
	for ; count > 0; count-- {
		if len(items) < 8 {
			return false
		}
		value := u32(items, 0)
		items = items[8:]
		key := bytes.IndexByte(items, 0)
		if key < 2 || key > 255 || uint64(value) > uint64(len(items)-key-1) {
			return false
		}
		for _, c := range items[:key] {
			if c < 0x20 || c > 0x7E {
				return false
			}
		}
		items = items[key+1+int(value):]
	}
	return len(items) == 0
}

type wvStream struct {
	src     *source
	track   mkv.Track
	rate    int64
	first   uint32 // samples of the first frame: a frame of another length states its own
	samples int64  // handed out so far
	held    *mkv.Block
	heldLen uint32
	hybrid  bool // what the first block's flags say
	err     error
}

// OpenWV reads a WavPack file, a block a frame as Matroska stores it: the frame's sample count, then each of its
// blocks without the header (its flags, its checksum, its size when the frame is several blocks, its bytes). Blocks
// that hold no audio are passed over. A hybrid stream is read as the lossy stream it is without its correction
// file, which this reader does not take: Hybrid tells a caller to look for one.
func OpenWV(r io.Reader) (Stream, error) {
	s := &wvStream{src: newSource(r)}
	head, _ := s.src.r.Peek(wvHeaderLen)
	h, ok := parseWVHeader(head)
	if !ok {
		return nil, errors.New("not a WavPack file: no block header at its start; give a .wv file")
	}
	blk, n, channels, rate, err := s.frame()
	if err != nil {
		if err == io.EOF {
			return nil, errors.New("the WavPack file holds no audio block; re-create it")
		}
		return nil, err
	}
	if rate <= 0 {
		return nil, errors.New("the WavPack file states no sample rate this reader knows; re-create it at a standard rate")
	}
	s.held, s.heldLen, s.rate, s.first = &blk, n, rate, n
	s.hybrid = len(blk.Data) >= 8 && binary.LittleEndian.Uint32(blk.Data[4:])&wvHybrid != 0
	r64, bits := float64(rate), uint8(h.flags&3+1)*8
	s.track = mkv.Track{ID: 1, Type: mkv.AudioTrack, Codec: "A_WAVPACK4", CodecPrivate: []byte{byte(h.version), byte(h.version >> 8)},
		SampleRate: &r64, Channels: &channels, BitDepth: &bits, DefaultDurationNs: (int64(n)*1_000_000_000 + rate/2) / rate}
	return s, nil
}

func (s *wvStream) Track() mkv.Track { return s.track }

// Hybrid reports a stream coded in the hybrid mode: lossy, and lossless only with the correction file (.wvc) its
// encoder may have written beside it.
func (s *wvStream) Hybrid() bool { return s.hybrid }

func (s *wvStream) Next() (mkv.Block, error) {
	if s.err != nil {
		return mkv.Block{}, s.err
	}
	var (
		blk mkv.Block
		n   uint32
	)
	if s.held != nil {
		blk, n, s.held = *s.held, s.heldLen, nil
	} else if blk, n, _, _, s.err = s.frame(); s.err != nil {
		return mkv.Block{}, s.err
	}
	tc := samplesMs(s.samples, s.rate)
	s.samples += int64(n)
	blk.Timecode, blk.BlockTimecode = tc, tc
	if n != s.first { // the last frame, as a rule: how long it lasts
		blk.Duration = samplesMs(s.samples, s.rate) - tc
	}
	return blk, nil
}

// frame reads the blocks of the next frame that holds audio: its Matroska payload, its samples, and what its
// first block states of the stream.
func (s *wvStream) frame() (blk mkv.Block, samples uint32, channels uint8, rate int64, err error) {
	var data []byte
	start := s.src.off
	for n := 0; ; {
		at := s.src.off
		head, perr := s.src.r.Peek(wvHeaderLen)
		if len(head) == 0 && errors.Is(perr, io.EOF) && n == 0 {
			return mkv.Block{}, 0, 0, 0, io.EOF
		}
		if len(head) < wvHeaderLen {
			if errors.Is(perr, io.EOF) {
				s.src.off += int64(len(head))
				return mkv.Block{}, 0, 0, 0, s.src.cut(start)
			}
			return mkv.Block{}, 0, 0, 0, perr
		}
		h, ok := parseWVHeader(head)
		if !ok && n == 0 && s.endsInTags() {
			return mkv.Block{}, 0, 0, 0, io.EOF
		}
		if !ok {
			return mkv.Block{}, 0, 0, 0, fmt.Errorf("WavPack file loses its sync at byte %d: what follows is not a block; the frames before it were read", at)
		}
		block, got, rerr := s.src.readN(wvHeaderLen + h.size)
		if got < wvHeaderLen+h.size {
			return mkv.Block{}, 0, 0, 0, s.src.readErr(start, rerr)
		}
		if h.samples == 0 { // a block of metadata alone
			if n == 0 {
				start = s.src.off
			}
			continue
		}
		switch {
		case n == 0 && h.flags&wvInitial == 0, n > 0 && (h.flags&wvInitial != 0 || h.samples != samples):
			return mkv.Block{}, 0, 0, 0, fmt.Errorf("WavPack block at byte %d does not continue its frame; the file is damaged from there", at)
		case n >= wvMaxBlocks:
			return mkv.Block{}, 0, 0, 0, fmt.Errorf("WavPack frame at byte %d holds more than %d blocks; the file is damaged", start, wvMaxBlocks)
		}
		if n == 0 {
			samples = h.samples
			data = binary.LittleEndian.AppendUint32(data, samples)
			if i := h.flags >> 23 & 0xF; i < 15 {
				rate = wvRates[i]
			} else {
				rate = wvStatedRate(block[wvHeaderLen:])
			}
		}
		data = binary.LittleEndian.AppendUint32(data, h.flags)
		data = binary.LittleEndian.AppendUint32(data, h.crc)
		if h.flags&wvSingle != wvSingle {
			data = binary.LittleEndian.AppendUint32(data, uint32(h.size))
		}
		data = append(data, block[wvHeaderLen:]...)
		channels += 2
		if h.flags&wvMono != 0 {
			channels--
		}
		n++
		if h.flags&wvFinal != 0 {
			return frameBlock(0, true, data), samples, channels, rate, nil
		}
	}
}
