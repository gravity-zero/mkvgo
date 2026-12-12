package elementary

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"math"
	"math/bits"
	"runtime"
	"strings"
	"testing"
)

// obuBitWriter writes bits MSB first.
type obuBitWriter struct {
	b []byte
	n int
}

func (w *obuBitWriter) put(v uint64, n int) {
	for i := n - 1; i >= 0; i-- {
		if w.n%8 == 0 {
			w.b = append(w.b, 0)
		}
		if v>>uint(i)&1 == 1 {
			w.b[len(w.b)-1] |= 1 << (7 - w.n%8)
		}
		w.n++
	}
}

func (w *obuBitWriter) uvlc(v uint32) {
	x := uint64(v) + 1
	lz := bits.Len64(x) - 1
	w.put(0, lz)
	w.put(x, lz+1)
}

// obuFixtureSeq is the sequence header payload of internal/testdata/av1.mkv: no timing info, 160x120, 8-bit 4:2:0.
var obuFixtureSeq = []byte{0x00, 0x00, 0x00, 0x03, 0xb4, 0xff, 0x70, 0x0b, 0xe0, 0x01}

// obuSeqSpec is a sequence header obuSeqPayload writes: 640x360, profile 0, level 8, 10-bit 4:2:0, chroma sample
// position 1, with the timing info stated.
type obuSeqSpec struct {
	timing, equal            bool
	units, scale, ticksMinus uint32
	reduced                  bool
}

func obuSeqPayload(c obuSeqSpec) []byte {
	w := &obuBitWriter{}
	w.put(0, 3) // seq_profile
	w.put(0, 1) // still_picture
	if c.reduced {
		w.put(1, 1)
		w.put(8, 5)
	} else {
		w.put(0, 1)
		if c.timing {
			w.put(1, 1)
			w.put(uint64(c.units), 32)
			w.put(uint64(c.scale), 32)
			if c.equal {
				w.put(1, 1)
				w.uvlc(c.ticksMinus)
			} else {
				w.put(0, 1)
			}
			w.put(0, 1) // decoder_model_info_present_flag
		} else {
			w.put(0, 1)
		}
		w.put(0, 1)  // initial_display_delay_present_flag
		w.put(0, 5)  // operating_points_cnt_minus_1
		w.put(0, 12) // operating_point_idc
		w.put(8, 5)  // seq_level_idx
		w.put(0, 1)  // seq_tier
	}
	w.put(9, 4)
	w.put(9, 4)
	w.put(639, 10)
	w.put(359, 10)
	if !c.reduced {
		w.put(0, 1) // frame_id_numbers_present_flag
	}
	w.put(0, 3)
	if !c.reduced {
		w.put(0, 4)
		w.put(1, 1) // enable_order_hint
		w.put(0, 2)
		w.put(1, 1) // seq_choose_screen_content_tools
		w.put(1, 1) // seq_choose_integer_mv
		w.put(6, 3)
	}
	w.put(3, 3) // superres 0, cdef 1, restoration 1
	w.put(1, 1) // high_bitdepth
	w.put(0, 1) // mono_chrome
	w.put(0, 1) // color_description_present_flag
	w.put(0, 1) // color_range
	w.put(1, 2) // chroma_sample_position
	w.put(0, 1) // separate_uv_delta_q
	w.put(0, 1) // film_grain_params_present
	w.put(1, 1) // trailing bit
	return w.b
}

// obuSeqAV1C is the av1C header obuSeqPayload's sequence has.
var obuSeqAV1C = []byte{0x81, 0x08, 0x4D, 0x00}

func obuLeb(n int) []byte {
	var b []byte
	for {
		c := byte(n & 0x7F)
		n >>= 7
		if n == 0 {
			return append(b, c)
		}
		b = append(b, c|0x80)
	}
}

// obuOBU is an OBU of typ with a size field.
func obuOBU(typ byte, payload []byte) []byte {
	return append(append([]byte{typ<<3 | 2}, obuLeb(len(payload))...), payload...)
}

var obuTD = []byte{0x12, 0x00}

// obuFrame is a frame OBU whose header opens on first (show_existing_frame, frame_type, show_frame), padded to n bytes.
func obuFrame(first byte, n int) []byte {
	p := append([]byte{first}, bytes.Repeat([]byte{0x5A}, n-1)...)
	return obuOBU(obuTypeFrame, p)
}

// obuStreamOf joins units, each behind a temporal delimiter.
func obuStreamOf(units ...[]byte) []byte {
	var b []byte
	for _, u := range units {
		b = append(append(b, obuTD...), u...)
	}
	return b
}

func obuJoin(parts ...[]byte) []byte { return bytes.Join(parts, nil) }

// TestOBUUnitsTrackAndTiming: a unit a block without its delimiter, keyframes from a shown KEY_FRAME, times from the
// sequence header's timing info (which wins over the rate given), the av1C from the sequence header.
func TestOBUUnitsTrackAndTiming(t *testing.T) {
	seq := obuOBU(obuTypeSequenceHeader, obuSeqPayload(obuSeqSpec{timing: true, equal: true, units: 1001, scale: 30000}))
	units := [][]byte{
		obuJoin(seq, obuFrame(0x10, 40)),                                       // shown key frame
		obuFrame(0x30, 12),                                                     // shown inter frame
		obuOBU(obuTypeFrameHeader, []byte{0x80}),                               // show_existing_frame
		obuJoin(obuFrame(0x00, 9), obuFrame(0x30, 7)),                          // hidden key frame, then an inter frame
		obuJoin(obuOBU(5, []byte{1, 2}), obuFrame(0x30, 3), obuFrame(0x10, 5)), // metadata, then a shown key frame second
		obuJoin(obuOBU(15, []byte{0, 0}), seq, obuFrame(0x10, 4)),
	}
	wantKey := []bool{true, false, false, false, true, true}
	s, err := OpenOBU(bytes.NewReader(obuStreamOf(units...)), 25)
	if err != nil {
		t.Fatal(err)
	}
	tr := s.Track()
	if tr.ID != 1 || tr.Codec != "av1" || !bytes.Equal(tr.CodecPrivate, append(append([]byte{}, obuSeqAV1C...), seq...)) ||
		tr.Width == nil || *tr.Width != 640 || tr.Height == nil || *tr.Height != 360 ||
		tr.FrameRate == nil || *tr.FrameRate != 30000.0/1001 || tr.DefaultDurationNs != 33366667 {
		t.Fatalf("track %+v cp % x", tr, tr.CodecPrivate)
	}
	got, err := readAllFrames(t, s)
	if err != io.EOF || len(got) != len(units) {
		t.Fatalf("%d units, %v", len(got), err)
	}
	for i, b := range got {
		wantTC := int64(math.Round(float64(i) * 1001 / 30))
		if !bytes.Equal(b.Data, units[i]) || b.Keyframe != wantKey[i] || b.Timecode != wantTC || b.BlockTimecode != wantTC || b.TrackNumber != 1 {
			t.Errorf("unit %d: tc %d key %v data % x", i, b.Timecode, b.Keyframe, b.Data)
		}
	}
	if _, err := s.Next(); err != io.EOF {
		t.Fatalf("after the end: %v", err)
	}
}

// TestOBUFrameRateGiven: a sequence header without timing info, or with a variable picture interval, times the
// units by the rate given, and without one the stream is refused with ErrNoFrameRate.
func TestOBUFrameRateGiven(t *testing.T) {
	for _, payload := range [][]byte{obuFixtureSeq, obuSeqPayload(obuSeqSpec{timing: true, units: 1, scale: 90000})} {
		file := obuStreamOf(obuJoin(obuOBU(obuTypeSequenceHeader, payload), obuFrame(0x10, 8)), obuFrame(0x30, 4), obuFrame(0x30, 4), obuFrame(0x30, 4))
		if _, err := OpenOBU(bytes.NewReader(file), 0); !errors.Is(err, ErrNoFrameRate) || !strings.Contains(err.Error(), "give the frame rate") {
			t.Errorf("no rate: %v", err)
		}
		for _, bad := range []float64{-1, math.NaN(), math.Inf(1), 1e-9, 1e9} {
			if _, err := OpenOBU(bytes.NewReader(file), bad); err == nil || errors.Is(err, ErrNoFrameRate) {
				t.Errorf("rate %v: %v", bad, err)
			}
		}
		s, err := OpenOBU(bytes.NewReader(file), 24000.0/1001)
		if err != nil {
			t.Fatal(err)
		}
		if tr := s.Track(); tr.DefaultDurationNs != 41708333 || *tr.FrameRate != 24000.0/1001 {
			t.Errorf("track %+v", tr)
		}
		got, err := readAllFrames(t, s)
		if err != io.EOF || len(got) != 4 {
			t.Fatalf("%d units, %v", len(got), err)
		}
		for i, b := range got {
			if want := []int64{0, 42, 83, 125}[i]; b.Timecode != want {
				t.Errorf("unit %d at %d ms, want %d", i, b.Timecode, want)
			}
		}
	}
}

// TestOBUFixtureSequenceHeader: the av1.mkv sequence header gives its av1C header and its size.
func TestOBUFixtureSequenceHeader(t *testing.T) {
	h, err := parseOBUSequenceHeader(obuFixtureSeq)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(h.av1CHeader(), []byte{0x81, 0x00, 0x0C, 0x00}) || h.maxWidth != 160 || h.maxHeight != 120 || h.timing {
		t.Errorf("%+v av1C % x", h, h.av1CHeader())
	}
}

// TestOBUReducedStillPicture: every frame of a reduced still picture sequence is a key frame.
func TestOBUReducedStillPicture(t *testing.T) {
	seq := obuOBU(obuTypeSequenceHeader, obuSeqPayload(obuSeqSpec{reduced: true}))
	s, err := OpenOBU(bytes.NewReader(obuStreamOf(obuJoin(seq, obuFrame(0x00, 5)), obuFrame(0x00, 5))), 1)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(s.Track().CodecPrivate[:4], obuSeqAV1C) {
		t.Errorf("av1C % x", s.Track().CodecPrivate[:4])
	}
	got, err := readAllFrames(t, s)
	if err != io.EOF || len(got) != 2 || !got[0].Keyframe || !got[1].Keyframe || got[1].Timecode != 1000 {
		t.Fatalf("%+v %v", got, err)
	}
}

// TestOBUEmptyUnitsSkipped: a delimiter with nothing after it is no block and takes no time.
func TestOBUEmptyUnitsSkipped(t *testing.T) {
	file := obuJoin(obuTD, obuStreamOf(obuJoin(obuOBU(obuTypeSequenceHeader, obuFixtureSeq), obuFrame(0x10, 3))), obuTD, obuTD, obuStreamOf(obuFrame(0x30, 3)), obuTD)
	s, err := OpenOBU(bytes.NewReader(file), 10)
	if err != nil {
		t.Fatal(err)
	}
	got, err := readAllFrames(t, s)
	if err != io.EOF || len(got) != 2 || got[1].Timecode != 100 {
		t.Fatalf("%d units, %v", len(got), err)
	}
}

// TestOBUTruncated: a file cut inside a unit gives the complete units, then ErrTruncated naming the unit, every call.
func TestOBUTruncated(t *testing.T) {
	file := obuStreamOf(obuJoin(obuOBU(obuTypeSequenceHeader, obuFixtureSeq), obuFrame(0x10, 30)), obuFrame(0x30, 30), obuFrame(0x30, 30))
	lastAt := len(file) - 32 - 2
	for _, cut := range []int{len(file) - 1, len(file) - 30, lastAt + 3, lastAt + 1} {
		s, err := OpenOBU(bytes.NewReader(file[:cut]), 25)
		if err != nil {
			t.Fatal(err)
		}
		got, err := readAllFrames(t, s)
		if len(got) != 2 || !errors.Is(err, ErrTruncated) || !strings.Contains(err.Error(), fmt.Sprintf("frame at byte %d ", lastAt)) {
			t.Errorf("cut at %d: %d units, %v", cut, len(got), err)
		}
		if _, again := s.Next(); !errors.Is(again, ErrTruncated) {
			t.Errorf("cut at %d: then %v", cut, again)
		}
	}
}

// TestOBULyingSize: an OBU stating more bytes than the file holds costs no more than the bytes there are.
func TestOBULyingSize(t *testing.T) {
	head := obuStreamOf(obuJoin(obuOBU(obuTypeSequenceHeader, obuFixtureSeq), obuFrame(0x10, 3)))
	file := obuJoin(head, obuTD, []byte{0x32}, obuLeb(60<<20), bytes.Repeat([]byte{1}, 100))
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	s, err := OpenOBU(bytes.NewReader(file), 25)
	if err != nil {
		t.Fatal(err)
	}
	got, err := readAllFrames(t, s)
	runtime.ReadMemStats(&after)
	if len(got) != 1 || !errors.Is(err, ErrTruncated) {
		t.Fatalf("%d units, %v", len(got), err)
	}
	if spent := after.TotalAlloc - before.TotalAlloc; spent > 4<<20 {
		t.Errorf("%d bytes allocated", spent)
	}
}

// TestOBURefusals: what is not an .obu stream, or one this reader cannot step through, is refused with what to do.
func TestOBURefusals(t *testing.T) {
	seq := obuOBU(obuTypeSequenceHeader, obuFixtureSeq)
	key := obuFrame(0x10, 4)
	for name, c := range map[string]struct {
		file []byte
		want string
	}{
		"empty":        {nil, "holds no OBU"},
		"delimiters":   {obuJoin(obuTD, obuTD), "holds no OBU"},
		"no delimiter": {obuJoin(seq, key), "opens no temporal unit"},
		"no sequence":  {obuStreamOf(key), "holds no sequence header"},
		"bad sequence": {obuStreamOf(obuJoin(obuOBU(obuTypeSequenceHeader, []byte{0xE0}), key)), "cannot be read"},
		"unsized":      {obuStreamOf(obuJoin(seq, []byte{0x30, 0x10, 0x10})), "states no size"},
		"forbidden":    {obuStreamOf(obuJoin(seq, []byte{0xB2, 0x01, 0x10})), "forbidden bit"},
		"huge":         {obuStreamOf(obuJoin(seq, []byte{0x32}, obuLeb(maxOBUUnit+1))), "more than the"},
		"endless size": {obuStreamOf(obuJoin(seq, []byte{0x32, 0x80, 0x80, 0x80, 0x80, 0x80, 0x80, 0x80, 0x80, 0x01})), "does not end"},
		"first cut":    {obuStreamOf(obuJoin(seq, key))[:9], ErrTruncated.Error()},
	} {
		_, err := OpenOBU(bytes.NewReader(c.file), 25)
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v", name, err)
		}
	}
	// a damaged OBU past the first unit stops the stream there, after the units before it
	s, err := OpenOBU(bytes.NewReader(obuJoin(obuStreamOf(obuJoin(seq, key)), obuTD, []byte{0x30, 0x10})), 25)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := readAllFrames(t, s); len(got) != 1 || err == nil || !strings.Contains(err.Error(), "states no size") {
		t.Errorf("%d units, %v", len(got), err)
	}
}

// TestSniffOBU: a delimiter, then sized OBUs holding a sequence header that reads before any frame.
func TestSniffOBU(t *testing.T) {
	seq := obuOBU(obuTypeSequenceHeader, obuFixtureSeq)
	stream := obuStreamOf(obuJoin(seq, obuFrame(0x10, 20)))
	for name, c := range map[string]struct {
		head []byte
		want bool
	}{
		"stream":              {stream, true},
		"metadata first":      {obuStreamOf(obuJoin(obuOBU(5, []byte{1, 2, 3}), seq)), true},
		"extension delimiter": {obuJoin([]byte{0x16, 0x00, 0x00}, seq), true},
		"cut in the header":   {stream[:6], true},
		"cut before profile":  {stream[:4], false},
		"frame first":         {obuStreamOf(obuJoin(obuFrame(0x10, 4), seq)), false},
		"delimiter only":      {obuTD, false},
		"two delimiters":      {obuJoin(obuTD, obuTD, seq), false},
		"delimiter sized 1":   {obuJoin([]byte{0x12, 0x01, 0x00}, seq), false},
		"bad profile":         {obuStreamOf(obuOBU(obuTypeSequenceHeader, append([]byte{0xE0}, obuFixtureSeq[1:]...))), false},
		"sequence cut short":  {obuStreamOf(obuOBU(obuTypeSequenceHeader, []byte{0, 0})), false},
		"unsized":             {obuJoin(obuTD, []byte{0x08}, obuFixtureSeq), false},
		"ivf":                 {[]byte("DKIF\x00\x00\x20\x00AV01"), false},
		"zeros":               {make([]byte, 64), false},
	} {
		if got := sniffOBU(c.head); got != c.want {
			t.Errorf("%s: %v", name, got)
		}
	}
}
