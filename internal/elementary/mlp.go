package elementary

import (
	"errors"
	"fmt"
	"io"
	"math/bits"

	"github.com/gravity-zero/mkvgo/mkv"
)

// mlp.go - TrueHD and MLP elementary streams (.thd, .truehd, .mlp): access units one after the other, each stating
// its size, some opening on a major sync that states the sample rate and the channels.

const (
	mlpUnitHeaderLen = 4
	mlpSyncLen       = 12 // the unit header and the major sync as far as the channels
)

// mlpSync is what a major sync states.
type mlpSync struct {
	codec    string // "truehd" or "A_MLP"
	rate     int64
	samples  int64 // an access unit holds
	channels uint8
}

var (
	mlpChannels    = [32]uint8{1, 2, 3, 4, 3, 4, 5, 3, 4, 5, 4, 5, 6, 4, 5, 4, 5, 6, 5, 5, 6}
	truehdChannels = [13]uint8{2, 1, 1, 2, 2, 2, 2, 1, 1, 2, 2, 1, 1} // the speakers each bit of an arrangement names
)

func truehdCount(arrangement uint16) uint8 {
	var n uint8
	for a := arrangement; a != 0; a &= a - 1 {
		n += truehdChannels[bits.TrailingZeros16(a)]
	}
	return n
}

// parseMLPSync reads the major sync of the access unit b opens on; ok false when it has none.
func parseMLPSync(b []byte) (mlpSync, bool) {
	if len(b) < mlpSyncLen || b[4] != 0xF8 || b[5] != 0x72 || b[6] != 0x6F || b[7]&0xFE != 0xBA {
		return mlpSync{}, false
	}
	s := mlpSync{codec: "truehd"}
	ratebits := b[8] >> 4
	if b[7] == 0xBB {
		s.codec, ratebits = "A_MLP", b[9]>>4
		s.channels = mlpChannels[b[11]&0x1F]
	} else {
		s.channels = truehdCount(uint16(b[9]&0x0F)<<1 | uint16(b[10]>>7))
		if eight := uint16(b[10]&0x1F)<<8 | uint16(b[11]); eight != 0 {
			s.channels = truehdCount(eight)
		}
	}
	if ratebits == 0x0F || ratebits&7 > 2 || s.channels == 0 {
		return mlpSync{}, false
	}
	base := int64(48000)
	if ratebits&8 != 0 {
		base = 44100
	}
	s.rate, s.samples = base<<(ratebits&7), 40<<(ratebits&7)
	return s, true
}

// mlpUnitLen is the size of the access unit b opens on.
func mlpUnitLen(b []byte) int { return 2 * (int(b[0]&0x0F)<<8 | int(b[1])) }

func sniffMLP(head []byte) bool {
	_, ok := parseMLPSync(head)
	return ok && mlpUnitLen(head) >= mlpSyncLen
}

type mlpStream struct {
	src     *source
	track   mkv.Track
	first   mlpSync
	samples int64 // handed out so far
	err     error
}

// OpenMLP reads a TrueHD or MLP elementary stream, a block an access unit, a keyframe where it opens on a major
// sync. Each is timed by the samples before it.
func OpenMLP(r io.Reader) (Stream, error) {
	src := newSource(r)
	head, _ := src.r.Peek(mlpSyncLen)
	h, ok := parseMLPSync(head)
	if !ok {
		return nil, errors.New("not a TrueHD or MLP stream: no major sync in its first access unit; give a raw .thd or .mlp file")
	}
	rate, channels := float64(h.rate), h.channels
	return &mlpStream{src: src, first: h, track: mkv.Track{ID: 1, Type: mkv.AudioTrack, Codec: h.codec, SampleRate: &rate, Channels: &channels}}, nil
}

func (s *mlpStream) Track() mkv.Track { return s.track }

func (s *mlpStream) Next() (mkv.Block, error) {
	if s.err != nil {
		return mkv.Block{}, s.err
	}
	b, err := s.next()
	s.err = err
	return b, err
}

func (s *mlpStream) next() (mkv.Block, error) {
	start := s.src.off
	head, err := s.src.r.Peek(mlpSyncLen)
	if len(head) == 0 && errors.Is(err, io.EOF) {
		return mkv.Block{}, io.EOF
	}
	if len(head) < mlpUnitHeaderLen {
		if errors.Is(err, io.EOF) {
			s.src.off += int64(len(head))
			return mkv.Block{}, s.src.cut(start)
		}
		return mkv.Block{}, err
	}
	size := mlpUnitLen(head)
	if size < mlpUnitHeaderLen {
		return mkv.Block{}, fmt.Errorf("%s stream loses its sync at byte %d: what follows is not an access unit; the ones before it were read", s.first.codec, start)
	}
	h, key := parseMLPSync(head)
	if key && (h.codec != s.first.codec || h.rate != s.first.rate) {
		return mkv.Block{}, fmt.Errorf("%s access unit at byte %d does not continue the stream (another format or sample rate); split the file there and add each part as its own track", s.first.codec, start)
	}
	data, got, err := s.src.readN(size)
	if got < size {
		return mkv.Block{}, s.src.readErr(start, err)
	}
	tc := samplesMs(s.samples, s.first.rate)
	s.samples += s.first.samples
	return frameBlock(tc, key, data), nil
}
