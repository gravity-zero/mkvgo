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

// supSeg is one .sup segment: "PG", the presentation time, a decoding time, then the segment as a block holds it.
func supSeg(pts uint32, typ byte, payload []byte) []byte {
	b := []byte{'P', 'G', 0, 0, 0, 0, 0, 0, 0, 7, typ, byte(len(payload) >> 8), byte(len(payload))}
	binary.BigEndian.PutUint32(b[2:], pts)
	return append(b, payload...)
}

// supBlock is the block holding segments: each one's type, size and payload.
func supBlock(segs ...[]byte) []byte {
	var out []byte
	for _, s := range segs {
		out = append(out, s[10:]...)
	}
	return out
}

// supReadAll opens data as a .sup and reads it to its end, returning the blocks and the error that ended them.
func supReadAll(t *testing.T, data []byte) ([]mkv.Block, error) {
	t.Helper()
	s, err := OpenSUP(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	if tr := s.Track(); tr.ID != 1 || tr.Type != mkv.SubtitleTrack || tr.Codec != "pgs" || tr.CodecPrivate != nil {
		t.Fatalf("track %+v", tr)
	}
	var out []mkv.Block
	for {
		b, err := s.Next()
		if err != nil {
			if _, again := s.Next(); again != err {
				t.Fatalf("error after the end: %v, then %v", err, again)
			}
			return out, err
		}
		if b.TrackNumber != 1 || !b.Keyframe || b.BlockTimecode != b.Timecode || b.Duration != 0 || b.Size != int64(len(b.Data)) {
			t.Fatalf("block %+v", b)
		}
		out = append(out, b)
	}
}

// Display sets end at their end segment, or where the next composition opens one; each is timed by its first
// segment's presentation time, truncated to the millisecond.
func TestOpenSUP_DisplaySets(t *testing.T) {
	pcs0, wds, pds, ods := supSeg(9045, 0x16, []byte{1, 2, 3}), supSeg(9045, 0x17, []byte{4}), supSeg(9045, 0x14, []byte{5, 6}), supSeg(9045, 0x15, bytes.Repeat([]byte{7}, 300))
	end0 := supSeg(9045, 0x80, nil)
	pcs1, end1 := supSeg(90*2500+89, 0x16, []byte{8}), supSeg(90*2500+89, 0x80, nil)
	pcs2 := supSeg(90*4000, 0x16, []byte{9}) // no end segment: the next composition closes it
	pcs3, pds3 := supSeg(90*5000, 0x16, []byte{10}), supSeg(90*5000, 0x14, []byte{11})
	file := bytes.Join([][]byte{pcs0, wds, pds, ods, end0, pcs1, end1, pcs2, pcs3, pds3}, nil)
	got, err := supReadAll(t, file)
	if !errors.Is(err, io.EOF) {
		t.Fatalf("end: %v", err)
	}
	want := []struct {
		tc   int64
		data []byte
	}{
		{100, supBlock(pcs0, wds, pds, ods, end0)},
		{2500, supBlock(pcs1, end1)},
		{4000, supBlock(pcs2)},
		{5000, supBlock(pcs3, pds3)}, // the file ends without its end segment
	}
	if len(got) != len(want) {
		t.Fatalf("%d blocks, want %d", len(got), len(want))
	}
	for i, w := range want {
		if got[i].Timecode != w.tc || !bytes.Equal(got[i].Data, w.data) {
			t.Errorf("block %d: %d ms % x, want %d ms % x", i, got[i].Timecode, got[i].Data, w.tc, w.data)
		}
	}
	if &got[0].Data[0] == &got[1].Data[0] {
		t.Error("blocks share their data")
	}
}

// A file that is not a .sup, or a segment that is not, is refused with what to do; a cut inside a segment ends the
// complete sets with ErrTruncated.
func TestOpenSUP_Refusals(t *testing.T) {
	for name, c := range map[string]struct {
		data []byte
		want string
	}{
		"empty":        {nil, "does not open on \"PG\""},
		"not PG":       {[]byte("XX0123456789abc"), "does not open on \"PG\""},
		"unknown type": {supSeg(0, 0x42, nil), "type 0x42"},
		"short header": {[]byte("PG\x00\x00"), "inside its first segment header"},
	} {
		if _, err := OpenSUP(bytes.NewReader(c.data)); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: err %v, want %q", name, err, c.want)
		}
	}
	set := append(supSeg(0, 0x16, []byte{1}), supSeg(0, 0x80, nil)...)
	junk := append(append([]byte{}, set...), []byte("XY0123456789abc")...)
	got, err := supReadAll(t, junk)
	if len(got) != 1 || err == nil || !strings.Contains(err.Error(), "the segment at byte 27 starts with \"XY\"") {
		t.Errorf("junk after a set: %d blocks, err %v", len(got), err)
	}
	full := append(append([]byte{}, set...), supSeg(900, 0x16, []byte{1, 2, 3, 4})...)
	for _, cut := range []int{len(set) + 5, len(full) - 1} {
		got, err := supReadAll(t, full[:cut])
		if len(got) != 1 || !errors.Is(err, ErrTruncated) || !strings.Contains(err.Error(), "frame at byte 27") {
			t.Errorf("cut at %d: %d blocks, err %v", cut, len(got), err)
		}
	}
}

// A display set past the cap is refused before its bytes are gathered.
func TestOpenSUP_Cap(t *testing.T) {
	seg := supSeg(0, 0x15, make([]byte, 0xFFFF))
	var file []byte
	for range supMaxDisplaySet/len(seg) + 1 {
		file = append(file, seg...)
	}
	got, err := supReadAll(t, file)
	if len(got) != 0 || err == nil || !strings.Contains(err.Error(), "holds more than 16777216 bytes") {
		t.Errorf("%d blocks, err %v", len(got), err)
	}
}

func TestSniffSUP(t *testing.T) {
	two := append(supSeg(0, 0x16, []byte{1, 2}), supSeg(0, 0x80, nil)...)
	for name, c := range map[string]struct {
		head []byte
		want bool
	}{
		"two segments":  {two, true},
		"one header":    {two[:13], true},
		"bad next":      {append(supSeg(0, 0x16, []byte{1, 2}), 'X', 'G'), false},
		"bad type":      {supSeg(0, 0x01, nil), false},
		"short":         {two[:12], false},
		"not PG":        {append([]byte("PX"), two[2:]...), false},
		"vobsub header": {[]byte(vobIndexMagic + ", v7"), false},
	} {
		if got := sniffSUP(c.head); got != c.want {
			t.Errorf("%s: %v, want %v", name, got, c.want)
		}
	}
}
