package elementary

import (
	"bytes"
	"encoding/binary"
	"errors"
	"io"
	"strings"
	"testing"

	"github.com/gravity-zero/mkvgo/mkv"
)

type ivfTestFrame struct {
	pts  int64
	data []byte
}

// ivfFile is an IVF of fourcc, 640x360, timebase num/den, holding frames.
func ivfFile(fourcc string, den, num uint32, frames []ivfTestFrame) []byte {
	b := append([]byte{'D', 'K', 'I', 'F', 0, 0, 32, 0}, fourcc...)
	b = binary.LittleEndian.AppendUint16(b, 640)
	b = binary.LittleEndian.AppendUint16(b, 360)
	b = binary.LittleEndian.AppendUint32(b, den)
	b = binary.LittleEndian.AppendUint32(b, num)
	b = binary.LittleEndian.AppendUint32(b, uint32(len(frames)))
	b = append(b, 0, 0, 0, 0)
	for _, f := range frames {
		b = binary.LittleEndian.AppendUint32(b, uint32(len(f.data)))
		b = binary.LittleEndian.AppendUint64(b, uint64(f.pts))
		b = append(b, f.data...)
	}
	return b
}

// TestIVFVP8: the frames come as stored, timed from the timebase, keyframes from the VP8 frame tag's low bit.
func TestIVFVP8(t *testing.T) {
	frames := []ivfTestFrame{{0, []byte{0x10, 1, 2}}, {1, []byte{0x11, 3}}, {2, []byte{0x31, 4, 5, 6}}, {3, []byte{0x50}}}
	s, err := OpenIVF(bytes.NewReader(ivfFile("VP80", 30000, 1001, frames)))
	if err != nil {
		t.Fatal(err)
	}
	tr := s.Track()
	if tr.ID != 1 || tr.Type != mkv.VideoTrack || tr.Codec != "vp8" || tr.CodecPrivate != nil || tr.Width == nil || *tr.Width != 640 || tr.Height == nil || *tr.Height != 360 {
		t.Fatalf("track %+v", tr)
	}
	got, err := readAllFrames(t, s)
	if err != io.EOF || len(got) != 4 {
		t.Fatalf("%d frames, %v", len(got), err)
	}
	for i, b := range got {
		wantTC := []int64{0, 33, 67, 100}[i]
		if !bytes.Equal(b.Data, frames[i].data) || b.Timecode != wantTC || b.BlockTimecode != wantTC || b.Keyframe != (frames[i].data[0]&1 == 0) {
			t.Errorf("frame %d: tc %d key %v data % x", i, b.Timecode, b.Keyframe, b.Data)
		}
	}
}

// TestVP9Keyframe: the uncompressed header's frame_type decides, after the profile bits (one more for profile 3) and
// show_existing_frame.
func TestVP9Keyframe(t *testing.T) {
	for _, c := range []struct {
		b    byte
		want bool
	}{
		{0x82, true},  // marker 2, profile 0, show_existing 0, frame_type 0
		{0x86, false}, // frame_type 1
		{0x88, false}, // show_existing_frame
		{0xA0, true},  // profile 1
		{0xB0, true},  // profile 3: reserved bit, then show_existing 0 and frame_type 0
		{0xB2, false}, // profile 3, frame_type 1
		{0x42, false}, // bad frame marker
	} {
		if got := vp9Keyframe([]byte{c.b}); got != c.want {
			t.Errorf("%#x: %v, want %v", c.b, got, c.want)
		}
	}
	if vp9Keyframe(nil) {
		t.Error("empty frame is a keyframe")
	}
}

// TestIVFTruncatedAndHostile: a cut frame ends on ErrTruncated after the complete ones; a frame size past the cap is
// refused before anything is allocated for it; an empty frame is skipped.
func TestIVFTruncatedAndHostile(t *testing.T) {
	file := ivfFile("VP90", 1000, 1, []ivfTestFrame{{0, []byte{0x82, 1}}, {40, nil}, {80, []byte{0x86, 2, 3}}})
	for _, cut := range []int{len(file) - 1, len(file) - 4, 32 + 14 + 12 + 5} {
		s, err := OpenIVF(bytes.NewReader(file[:cut]))
		if err != nil {
			t.Fatal(err)
		}
		got, err := readAllFrames(t, s)
		if len(got) != 1 || !errors.Is(err, ErrTruncated) {
			t.Errorf("cut %d: %d frames, %v", cut, len(got), err)
		}
	}
	s, _ := OpenIVF(bytes.NewReader(file))
	if got, err := readAllFrames(t, s); len(got) != 2 || err != io.EOF || got[1].Timecode != 80 {
		t.Errorf("empty frame: %d frames, %v", len(got), err)
	}
	huge := ivfFile("VP90", 1000, 1, nil)
	huge = binary.LittleEndian.AppendUint32(huge, 0xFFFFFFF0)
	huge = append(huge, make([]byte, 8+64)...)
	s, _ = OpenIVF(bytes.NewReader(huge))
	if _, err := s.Next(); err == nil || errors.Is(err, ErrTruncated) || !strings.Contains(err.Error(), "byte 32") {
		t.Errorf("huge frame: %v", err)
	}
	big := ivfFile("VP90", 1000, 1, nil)
	big = binary.LittleEndian.AppendUint32(big, 50<<20)
	big = append(big, make([]byte, 8+64)...)
	s, _ = OpenIVF(bytes.NewReader(big))
	if _, err := s.Next(); !errors.Is(err, ErrTruncated) {
		t.Errorf("a size beyond the input: %v", err)
	}
}

// TestIVFAV1: an AV1 IVF gives a block a frame without its temporal delimiter, timed by the frame's timestamp,
// keyframes from a shown KEY_FRAME, the av1C and the picture size from the first frame's sequence header.
func TestIVFAV1(t *testing.T) {
	seq := obuOBU(obuTypeSequenceHeader, obuSeqPayload(obuSeqSpec{}))
	units := [][]byte{obuJoin(seq, obuFrame(0x10, 40)), obuFrame(0x30, 12), obuJoin(seq, obuFrame(0x10, 9))}
	frames := []ivfTestFrame{{0, obuJoin(obuTD, units[0])}, {42, obuJoin(obuTD, units[1])}, {83, units[2]}}
	s, err := OpenIVF(bytes.NewReader(ivfFile("AV01", 1000, 1, frames)))
	if err != nil {
		t.Fatal(err)
	}
	tr := s.Track()
	if tr.Codec != "av1" || !bytes.Equal(tr.CodecPrivate, append(append([]byte{}, obuSeqAV1C...), seq...)) ||
		tr.Width == nil || *tr.Width != 640 || tr.Height == nil || *tr.Height != 360 {
		t.Fatalf("track %+v cp % x", tr, tr.CodecPrivate)
	}
	got, err := readAllFrames(t, s)
	if err != io.EOF || len(got) != len(units) {
		t.Fatalf("%d frames, %v", len(got), err)
	}
	for i, b := range got {
		if !bytes.Equal(b.Data, units[i]) || b.Keyframe != (i != 1) || b.Timecode != frames[i].pts {
			t.Errorf("frame %d: tc %d key %v data % x", i, b.Timecode, b.Keyframe, b.Data)
		}
	}
}

// TestIVFAV1NeedsItsSequenceHeader: an AV1 IVF whose first frame holds no sequence header, or that holds no frame,
// is refused, saying what the stream lacks.
func TestIVFAV1NeedsItsSequenceHeader(t *testing.T) {
	for name, frames := range map[string][]ivfTestFrame{
		"no sequence header": {{0, obuJoin(obuTD, obuFrame(0x10, 8))}},
		"no frame":           nil,
		"delimiters alone":   {{0, obuTD}},
	} {
		if _, err := OpenIVF(bytes.NewReader(ivfFile("AV01", 1000, 1, frames))); err == nil || !strings.Contains(err.Error(), "sequence header") {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// TestIVFRefusals: another codec, a zero timebase or a short header are refused, saying what to do.
func TestIVFRefusals(t *testing.T) {
	for name, c := range map[string]struct {
		file []byte
		want string
	}{
		"h264":      {ivfFile("H264", 1000, 1, nil), "VP8, VP9 and AV1"},
		"timebase":  {ivfFile("VP80", 0, 1, nil), "timebase"},
		"short":     {[]byte("DKIF\x00\x00"), "not an IVF"},
		"signature": {append([]byte("XXXX"), make([]byte, 40)...), "not an IVF"},
	} {
		if _, err := OpenIVF(bytes.NewReader(c.file)); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// TestScaleMs: timestamps round to the nearest millisecond from the exact product, negative ones too, and an
// overflow is reported rather than wrapped.
func TestScaleMs(t *testing.T) {
	for _, c := range []struct {
		v        int64
		num, den uint32
		want     int64
		ok       bool
	}{
		{1, 1001, 30000, 33, true},
		{2, 1001, 30000, 67, true},
		{-2, 1001, 30000, -67, true},
		{1 << 62, 1, 1000, 1 << 62, true},
		{1 << 62, 1 << 31, 1, 0, false},
	} {
		got, ok := scaleMs(c.v, c.num, c.den)
		if got != c.want || ok != c.ok {
			t.Errorf("scaleMs(%d, %d, %d) = %d, %v", c.v, c.num, c.den, got, ok)
		}
	}
}
