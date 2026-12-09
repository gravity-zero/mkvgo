package elementary

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"

	"github.com/gravity-zero/mkvgo/mkv"
)

// The PCM block span: 20 to 40 ms is the usual audio frame length, and within it the reader picks a block that is an
// exact number of nanoseconds, so DefaultDuration states it exactly; a rate with none in range gets 25 ms, rounded.
const (
	pcmBlockMinMs  = 20
	pcmBlockMaxMs  = 40
	pcmBlockLoneMs = 25
)

// maxPCMBlock caps a PCM block's bytes, which a high rate with many wide channels would otherwise push to tens of MB.
const maxPCMBlock = 1 << 22

// maxWAVRate is the highest sample rate read: past any audio format in use.
const maxWAVRate = 1_536_000

// maxFmtChunk caps the fmt chunk, which holds 16 to 40 bytes.
const maxFmtChunk = 1 << 12

// wavSubFormatTail is the KSDATAFORMAT_SUBTYPE GUID's last 14 bytes, after the 2-byte format tag it extends.
const wavSubFormatTail = "\x00\x00\x00\x00\x10\x00\x80\x00\x00\xAA\x00\x38\x9B\x71"

// wavStream reads a WAV data chunk a block at a time.
type wavStream struct {
	src     *source
	track   mkv.Track
	rate    int64
	align   int
	block   int   // sample frames a block
	left    int64 // bytes of the data chunk still to read, -1 to the end of input
	samples int64 // sample frames read
	err     error
}

// OpenWAV reads PCM in a RIFF/WAVE or RF64 file (.wav): integer PCM, IEEE float, or the extensible form of either, the
// chunks other than fmt and data skipped. A data size of 0 or 0xFFFFFFFF, left by a writer that could not seek back,
// reads to the end of input. The samples come in blocks of a fixed number of sample frames, the last one shorter.
func OpenWAV(r io.Reader) (Stream, error) {
	src := newSource(r)
	var h [12]byte
	if n, _ := src.readFull(h[:]); n < len(h) || (string(h[:4]) != "RIFF" && string(h[:4]) != "RF64") || string(h[8:12]) != "WAVE" {
		return nil, errors.New("not a WAV file: it does not open on a RIFF or RF64 WAVE header; give PCM audio in a .wav")
	}
	rf64 := string(h[:4]) == "RF64"
	var fmtBody []byte
	var ds64Size int64 = -1
	for {
		var ch [8]byte
		if n, _ := src.readFull(ch[:]); n < len(ch) {
			return nil, errors.New("WAV file holds no data chunk: the file ends before its audio")
		}
		id, size := string(ch[:4]), int64(binary.LittleEndian.Uint32(ch[4:]))
		switch id {
		case "data":
			if fmtBody == nil {
				return nil, errors.New("WAV data chunk comes before its fmt chunk, so its samples cannot be described; rewrite the file with fmt first")
			}
			if rf64 && size == 0xFFFFFFFF && ds64Size >= 0 {
				size = ds64Size
			} else if size == 0 || size == 0xFFFFFFFF {
				size = -1
			}
			return newWAVStream(src, fmtBody, size)
		case "fmt ", "ds64":
			if size > maxFmtChunk {
				return nil, fmt.Errorf("WAV %s chunk declares %d bytes, more than the %d it may hold; the file is damaged", id, size, maxFmtChunk)
			}
			body := make([]byte, size+size&1)
			if n, _ := src.readFull(body); n < len(body) && n < int(size) {
				return nil, fmt.Errorf("WAV file ends inside its %s chunk", id)
			}
			if id == "fmt " {
				fmtBody = body[:size]
			} else if size >= 16 {
				ds64Size = int64(binary.LittleEndian.Uint64(body[8:16]) & (1<<63 - 1))
			}
		default:
			if err := src.discard(size + size&1); err != nil {
				return nil, errors.New("WAV file holds no data chunk: the file ends before its audio")
			}
		}
	}
}

// newWAVStream describes the track from the fmt chunk, as the inverse of what Demux writes for a PCM track.
func newWAVStream(src *source, f []byte, size int64) (Stream, error) {
	if len(f) < 16 {
		return nil, fmt.Errorf("WAV fmt chunk of %d bytes is too short to describe the audio; the file is damaged", len(f))
	}
	tag := binary.LittleEndian.Uint16(f[0:2])
	channels := int(binary.LittleEndian.Uint16(f[2:4]))
	rate := int64(binary.LittleEndian.Uint32(f[4:8]))
	align := int(binary.LittleEndian.Uint16(f[12:14]))
	bits := int(binary.LittleEndian.Uint16(f[14:16]))
	if tag == 0xFFFE {
		if len(f) < 40 || string(f[26:40]) != wavSubFormatTail {
			return nil, errors.New("WAV in the extensible form names a sub-format other than PCM or IEEE float; only PCM audio can be read, convert it to PCM first")
		}
		tag = binary.LittleEndian.Uint16(f[24:26])
	}
	codec := map[uint16]string{1: "pcm", 3: "A_PCM/FLOAT/IEEE"}[tag]
	switch {
	case codec == "":
		return nil, fmt.Errorf("WAV of format %#04x is not PCM; only PCM and IEEE float audio can be read, convert it to PCM first", tag)
	case channels == 0 || channels > 255:
		return nil, fmt.Errorf("WAV states %d channels; a track holds 1 to 255", channels)
	case rate == 0 || rate > maxWAVRate:
		return nil, fmt.Errorf("WAV states a sample rate of %d Hz; 1 to %d Hz can be read", rate, maxWAVRate)
	case bits == 0 || bits%8 != 0 || bits > 64:
		return nil, fmt.Errorf("WAV of %d-bit samples is not supported: only whole-byte sizes up to 64 bits are; convert it to 16, 24 or 32 bits", bits)
	case codec != "pcm" && bits != 32 && bits != 64:
		return nil, fmt.Errorf("WAV of %d-bit float samples is not supported: IEEE float is 32 or 64 bits", bits)
	case align != channels*bits/8:
		return nil, fmt.Errorf("WAV block align %d does not match %d channels of %d bits; the file is damaged", align, channels, bits)
	}
	rateF, ch, bd := float64(rate), uint8(channels), uint8(bits)
	n := pcmBlockSamples(rate, align)
	return &wavStream{src: src, rate: rate, align: align, block: int(n), left: size, track: mkv.Track{
		ID: 1, Type: mkv.AudioTrack, Codec: codec, SampleRate: &rateF, Channels: &ch, BitDepth: &bd,
		DefaultDurationNs: (n*1_000_000_000 + rate/2) / rate,
	}}, nil
}

// pcmBlockSamples is how many sample frames a block holds at rate: the fewest of at least 20 ms that are an exact
// number of nanoseconds, if 40 ms or less, else 25 ms rounded; fewer when the block would pass maxPCMBlock.
func pcmBlockSamples(rate int64, align int) int64 {
	step := rate / gcd(rate, 1_000_000_000)
	lo := (rate*pcmBlockMinMs + 999) / 1000
	n := (lo + step - 1) / step * step
	if n*1000 > rate*pcmBlockMaxMs {
		n = max((rate*pcmBlockLoneMs+500)/1000, 1)
	}
	return max(min(n, int64(maxPCMBlock/align)), 1)
}

func gcd(a, b int64) int64 {
	for b != 0 {
		a, b = b, a%b
	}
	return a
}

func (s *wavStream) Track() mkv.Track { return s.track }

func (s *wavStream) Next() (mkv.Block, error) {
	if s.err != nil {
		return mkv.Block{}, s.err
	}
	start := s.src.off
	want := s.block * s.align
	if s.left >= 0 {
		want = int(min(int64(want), s.left))
	}
	if want == 0 {
		s.err = io.EOF
		return mkv.Block{}, s.err
	}
	data, got, err := s.src.readN(want)
	if s.left >= 0 {
		s.left -= int64(got)
	}
	whole := got - got%s.align
	switch {
	case got == want && whole == got:
	case got == 0 && s.left < 0 && errors.Is(err, io.EOF):
		s.err = io.EOF
		return mkv.Block{}, s.err
	case errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) || got == want:
		if s.left < 0 && whole == got {
			s.err = io.EOF // reading to the end of input: a whole number of sample frames ends it cleanly
		} else {
			s.err = s.src.cut(start + int64(whole))
		}
	default:
		s.err = err
	}
	if whole == 0 {
		return mkv.Block{}, s.err
	}
	tc := samplesMs(s.samples, s.rate)
	s.samples += int64(whole / s.align)
	return frameBlock(tc, true, data[:whole]), nil
}
