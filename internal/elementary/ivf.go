package elementary

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"

	"github.com/gravity-zero/mkvgo/mkv"
)

// ivfHeaderLen is the IVF file header's size; a header may declare more, which is skipped.
const ivfHeaderLen = 32

// maxIVFFrame caps an IVF frame's declared size: past any real VP8/VP9 frame, and allocated only as its bytes arrive.
const maxIVFFrame = 64 << 20

// ivfCodec maps an IVF FourCC to its codec; AV01 is named so Sniff knows it, and OpenIVF refuses it.
var ivfCodec = map[string]string{"VP80": "vp8", "VP90": "vp9", "AV01": "av1"}

// ivfStream reads an IVF file a frame at a time.
type ivfStream struct {
	src      *source
	track    mkv.Track
	num, den uint32
	err      error
}

// OpenIVF reads a VP8 or VP9 stream in IVF (.ivf): the file header gives the codec, the picture size and the
// timebase, each frame its size and timestamp. The track has no CodecPrivate: IVF carries no decoder configuration.
func OpenIVF(r io.Reader) (Stream, error) {
	src := newSource(r)
	var h [ivfHeaderLen]byte
	if n, _ := src.readFull(h[:]); n < len(h) || string(h[:4]) != "DKIF" {
		return nil, errors.New("not an IVF file: it does not open on a 32-byte DKIF header; give a VP8 or VP9 stream in IVF (.ivf)")
	}
	if hl := binary.LittleEndian.Uint16(h[6:8]); hl < ivfHeaderLen {
		return nil, fmt.Errorf("not an IVF file: its header declares %d bytes, less than the 32 it holds", hl)
	} else if err := src.discard(int64(hl) - ivfHeaderLen); err != nil {
		return nil, fmt.Errorf("IVF file ends inside its %d-byte header", hl)
	}
	fourcc := string(h[8:12])
	codec := ivfCodec[fourcc]
	switch codec {
	case "":
		return nil, fmt.Errorf("IVF of codec %q is not supported: only VP8 and VP9 are", fourcc)
	case "av1":
		return nil, errors.New("IVF holding AV1 is not supported: it carries no AV1 decoder configuration; give the AV1 stream as .obu or in a Matroska or MP4 file")
	}
	den, num := binary.LittleEndian.Uint32(h[16:20]), binary.LittleEndian.Uint32(h[20:24])
	if den == 0 || num == 0 {
		return nil, fmt.Errorf("IVF header states a timebase of %d/%d, which times no frame; fix the header's timebase", num, den)
	}
	t := mkv.Track{ID: 1, Type: mkv.VideoTrack, Codec: codec}
	if w := uint32(binary.LittleEndian.Uint16(h[12:14])); w > 0 {
		t.Width = &w
	}
	if ht := uint32(binary.LittleEndian.Uint16(h[14:16])); ht > 0 {
		t.Height = &ht
	}
	return &ivfStream{src: src, track: t, num: num, den: den}, nil
}

func (s *ivfStream) Track() mkv.Track { return s.track }

func (s *ivfStream) Next() (mkv.Block, error) {
	if s.err != nil {
		return mkv.Block{}, s.err
	}
	b, err := s.next()
	s.err = err
	return b, err
}

func (s *ivfStream) next() (mkv.Block, error) {
	for {
		start := s.src.off
		var fh [12]byte
		n, err := s.src.readFull(fh[:])
		if n == 0 && errors.Is(err, io.EOF) {
			return mkv.Block{}, io.EOF
		}
		if n < len(fh) {
			return mkv.Block{}, s.src.readErr(start, err)
		}
		size := binary.LittleEndian.Uint32(fh[:4])
		if size > maxIVFFrame {
			return mkv.Block{}, fmt.Errorf("IVF frame at byte %d declares %d bytes, more than the %d a frame may hold; the file is damaged from there", start, size, maxIVFFrame)
		}
		if size == 0 { // nothing to decode: an empty frame times nothing either
			continue
		}
		tc, ok := scaleMs(int64(binary.LittleEndian.Uint64(fh[4:])), s.num, s.den)
		if !ok {
			return mkv.Block{}, fmt.Errorf("IVF frame at byte %d has a timestamp past what a millisecond count holds; the file is damaged from there", start)
		}
		data, got, err := s.src.readN(int(size))
		if got < int(size) {
			return mkv.Block{}, s.src.readErr(start, err)
		}
		key := data[0]&1 == 0 // VP8: the frame tag's key_frame bit, 0 for a keyframe
		if s.track.Codec == "vp9" {
			key = vp9Keyframe(data)
		}
		return frameBlock(tc, key, data), nil
	}
}

// vp9Keyframe reads a VP9 frame's uncompressed header far enough to see its frame_type (VP9 spec 6.2): the frame
// marker, the profile bits (one more for profile 3), show_existing_frame (a shown copy is no keyframe), frame_type 0.
// The mp4 package has a fuller parser; this package does not import it.
func vp9Keyframe(p []byte) bool {
	if len(p) == 0 || p[0]>>6 != 2 {
		return false
	}
	bit := func(i uint) byte { return p[0] >> (7 - i) & 1 }
	pos := uint(4)
	if bit(2)|bit(3)<<1 == 3 {
		pos++ // reserved_zero
	}
	return bit(pos) == 0 && bit(pos+1) == 0
}
