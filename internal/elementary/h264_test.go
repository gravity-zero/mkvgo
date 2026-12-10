package elementary

import (
	"bytes"
	"encoding/binary"
	"errors"
	"io"
	"math"
	"strings"
	"testing"
)

// h26xBitWriter writes the syntax elements of a test bitstream.
type h26xBitWriter struct {
	b []byte
	n int // bits written
}

func (w *h26xBitWriter) u(n int, v uint64) {
	for i := n - 1; i >= 0; i-- {
		if w.n%8 == 0 {
			w.b = append(w.b, 0)
		}
		w.b[len(w.b)-1] |= byte(v>>uint(i)&1) << (7 - uint(w.n%8))
		w.n++
	}
}

func (w *h26xBitWriter) ue(v uint32) {
	x := uint64(v) + 1
	l := 0
	for x>>uint(l) > 1 {
		l++
	}
	w.u(l, 0)
	w.u(l+1, x)
}

func (w *h26xBitWriter) se(v int32) {
	if v > 0 {
		w.ue(uint32(2*v - 1))
	} else {
		w.ue(uint32(-2 * v))
	}
}

// trailing ends the RBSP with its stop bit and alignment.
func (w *h26xBitWriter) trailing() []byte {
	w.u(1, 1)
	for w.n%8 != 0 {
		w.u(1, 0)
	}
	return w.b
}

// h26xNAL is a NAL unit of header and RBSP, emulation prevention added.
func h26xNALUnit(header []byte, rbsp []byte) []byte {
	out := append([]byte(nil), header...)
	zeros := 0
	for _, c := range rbsp {
		if zeros >= 2 && c <= 3 {
			out = append(out, 3)
			zeros = 0
		}
		if c == 0 {
			zeros++
		} else {
			zeros = 0
		}
		out = append(out, c)
	}
	return out
}

// h26xAnnexB joins NAL units behind 4-byte start codes.
func h26xAnnexB(nals ...[]byte) []byte {
	var out []byte
	for _, n := range nals {
		out = append(append(out, 0, 0, 0, 1), n...)
	}
	return out
}

// h26xPrefixed is NAL units prefixed with their 4-byte length, as a frame holds them.
func h26xPrefixed(nals ...[]byte) []byte {
	var out []byte
	for _, n := range nals {
		out = binary.BigEndian.AppendUint32(out, uint32(len(n)))
		out = append(out, n...)
	}
	return out
}

// h26xAVCSPSOpts describes a test H.264 SPS: Main profile, 64x48, frame_num on 4 bits.
type h26xAVCSPSOpts struct {
	pocType        uint32
	timing, fixed  bool
	units, scale   uint32
	reorder        int // -1: no bitstream restriction
	frameMbsOnly   bool
	width, height  uint32 // in macroblocks
	refOffsets     []int32
	offNonRef      int32
	level          uint32
	constraintSet3 bool
}

func h26xAVCDefaults() h26xAVCSPSOpts {
	return h26xAVCSPSOpts{timing: true, fixed: true, units: 1, scale: 50, reorder: 2, frameMbsOnly: true, width: 4, height: 3, level: 30}
}

func h26xAVCSPS(o h26xAVCSPSOpts) []byte {
	w := &h26xBitWriter{}
	w.u(8, 77)
	cs := uint64(0)
	if o.constraintSet3 {
		cs = 0x10
	}
	w.u(8, cs)
	w.u(8, uint64(o.level))
	w.ue(0) // sps id
	w.ue(0) // log2_max_frame_num_minus4
	w.ue(o.pocType)
	switch o.pocType {
	case 0:
		w.ue(2) // 6-bit lsb
	case 1:
		w.u(1, 0)
		w.se(o.offNonRef)
		w.se(0)
		w.ue(uint32(len(o.refOffsets)))
		for _, v := range o.refOffsets {
			w.se(v)
		}
	}
	w.ue(2) // max_num_ref_frames
	w.u(1, 0)
	w.ue(o.width - 1)
	if o.frameMbsOnly {
		w.ue(o.height - 1)
		w.u(1, 1)
	} else {
		w.ue(o.height/2 - 1)
		w.u(1, 0)
		w.u(1, 0) // mb_adaptive_frame_field_flag
	}
	w.u(1, 1) // direct_8x8_inference_flag
	w.u(1, 0) // frame_cropping_flag
	w.u(1, 1) // vui_parameters_present_flag
	w.u(4, 0) // aspect, overscan, video signal, chroma loc
	if o.timing {
		w.u(1, 1)
		w.u(32, uint64(o.units))
		w.u(32, uint64(o.scale))
		if o.fixed {
			w.u(1, 1)
		} else {
			w.u(1, 0)
		}
	} else {
		w.u(1, 0)
	}
	w.u(3, 0) // nal hrd, vcl hrd, pic_struct_present
	if o.reorder >= 0 {
		w.u(1, 1)
		w.u(1, 1)
		w.ue(0)
		w.ue(0)
		w.ue(16)
		w.ue(16)
		w.ue(uint32(o.reorder))
		w.ue(4)
	} else {
		w.u(1, 0)
	}
	return h26xNALUnit([]byte{0x67}, w.trailing())
}

func h26xAVCPPS() []byte {
	w := &h26xBitWriter{}
	w.ue(0)
	w.ue(0)
	w.u(1, 0)
	w.u(1, 0)
	w.ue(0) // num_slice_groups_minus1
	return h26xNALUnit([]byte{0x68}, w.trailing())
}

// h26xAVCSlice is a slice: IDR or not, its reference idc, slice type (2 I, 0 P, 1 B), frame_num, POC LSB or deltas.
func h26xAVCSlice(idr bool, refIdc byte, sliceType uint32, frameNum uint32, lsb uint32, pocType uint32, d0 int32, field bool, payload byte) []byte {
	w := &h26xBitWriter{}
	w.ue(0)
	w.ue(sliceType + 5)
	w.ue(0)
	w.u(4, uint64(frameNum))
	if field {
		w.u(1, 1)
		w.u(1, 0)
	}
	if idr {
		w.ue(0)
	}
	switch pocType {
	case 0:
		w.u(6, uint64(lsb))
	case 1:
		w.se(d0)
	}
	w.u(8, uint64(payload))
	t := byte(1)
	if idr {
		t = 5
	}
	return h26xNALUnit([]byte{refIdc<<5 | t}, w.trailing())
}

// h26xAVCGOP is a closed GOP in stream order, I P B B P B B, POC LSB twice the display rank: its slices and the
// display rank of each, from base.
func h26xAVCGOP(payload byte) ([][]byte, []int64) {
	type pic struct {
		idr     bool
		ref     byte
		typ     uint32
		fn, lsb uint32
		rank    int64
	}
	pics := []pic{{true, 3, 2, 0, 0, 0}, {false, 2, 0, 1, 6, 3}, {false, 0, 1, 2, 2, 1}, {false, 0, 1, 2, 4, 2},
		{false, 2, 0, 2, 12, 6}, {false, 0, 1, 3, 8, 4}, {false, 0, 1, 3, 10, 5}}
	var nals [][]byte
	var ranks []int64
	for i, p := range pics {
		nals = append(nals, h26xAVCSlice(p.idr, p.ref, p.typ, p.fn, p.lsb, 0, 0, false, payload+byte(i)))
		ranks = append(ranks, p.rank)
	}
	return nals, ranks
}

func h26xReadAll(t *testing.T, s Stream) ([]Frame264, error) {
	t.Helper()
	var out []Frame264
	for {
		b, err := s.Next()
		if err != nil {
			if errors.Is(err, io.EOF) {
				return out, nil
			}
			return out, err
		}
		out = append(out, Frame264{b.Timecode, b.Keyframe, b.Data})
	}
}

// Frame264 is a frame as a test compares it.
type Frame264 struct {
	tc   int64
	key  bool
	data []byte
}

// TestH264ReorderTimingAndRecord: two closed GOPs with B-frames read back in stream order, each frame timed by its
// display rank at the VUI's 25 fps, the SPS and PPS Demux repeats ahead of the second IDR left out, an SEI kept.
func TestH264ReorderTimingAndRecord(t *testing.T) {
	sps, pps := h26xAVCSPS(h26xAVCDefaults()), h26xAVCPPS()
	sei := []byte{0x06, 0x05, 0x01, 0xAA, 0x80}
	g1, r1 := h26xAVCGOP(0x10)
	g2, r2 := h26xAVCGOP(0x40)
	nals := [][]byte{sps, pps, sei}
	nals = append(nals, g1...)
	nals = append(nals, sps, pps)
	nals = append(nals, g2...)
	stream := h26xAnnexB(nals...)
	s, err := OpenH264(bytes.NewReader(stream), 0)
	if err != nil {
		t.Fatal(err)
	}
	tr := s.Track()
	if tr.Codec != "h264" || *tr.Width != 64 || *tr.Height != 48 || tr.DefaultDurationNs != 40_000_000 {
		t.Fatalf("track %+v", tr)
	}
	if want := append(append([]byte{1, 77, 0, 30, 0xFF, 0xE1, 0, byte(len(sps))}, sps...), append([]byte{1, 0, byte(len(pps))}, pps...)...); !bytes.Equal(tr.CodecPrivate, want) {
		t.Errorf("avcC % x\nwant % x", tr.CodecPrivate, want)
	}
	frames, err := h26xReadAll(t, s)
	if err != nil {
		t.Fatal(err)
	}
	if len(frames) != 14 {
		t.Fatalf("%d frames", len(frames))
	}
	for i, f := range frames {
		rank, nal := r1[i%7], g1[i%7]
		if i >= 7 {
			rank, nal = 7+r2[i-7], g2[i-7]
		}
		want := h26xPrefixed(nal)
		if i == 0 {
			want = h26xPrefixed(sei, nal)
		}
		if f.tc != rank*40 || f.key != (i%7 == 0) || !bytes.Equal(f.data, want) {
			t.Errorf("frame %d: tc %d (want %d) key %v, % x (want % x)", i, f.tc, rank*40, f.key, f.data, want)
		}
	}
}

// TestH264FrameRate: the VUI's fixed rate wins, a clock without the fixed flag yields to the caller's rate, and a
// stream with neither and no rate given is refused with ErrNoFrameRate.
func TestH264FrameRate(t *testing.T) {
	g, _ := h26xAVCGOP(1)
	for _, c := range []struct {
		timing, fixed bool
		arg           float64
		want          int64 // the second frame's display rank 3, in ms
		err           error
	}{
		{true, true, 30, 120, nil},
		{true, false, 30, 100, nil},
		{true, false, 0, 120, nil},
		{false, false, 30000.0 / 1001, 100, nil},
		{false, false, 0, 0, ErrNoFrameRate},
	} {
		o := h26xAVCDefaults()
		o.timing, o.fixed = c.timing, c.fixed
		s, err := OpenH264(bytes.NewReader(h26xAnnexB(append([][]byte{h26xAVCSPS(o), h26xAVCPPS()}, g...)...)), c.arg)
		if !errors.Is(err, c.err) {
			t.Fatalf("%+v: %v", c, err)
		}
		if err != nil {
			if !strings.Contains(err.Error(), "give the frame rate") {
				t.Errorf("refusal %q does not say what to do", err)
			}
			continue
		}
		frames, err := h26xReadAll(t, s)
		if err != nil || len(frames) != 7 || frames[1].tc != c.want {
			t.Errorf("%+v: %v, %d frames, second at %d", c, err, len(frames), frames[1].tc)
		}
	}
	for _, bad := range []float64{-25, math.NaN(), math.Inf(1), 1e-9} {
		if _, err := OpenH264(bytes.NewReader(h26xAnnexB(append([][]byte{h26xAVCSPS(h26xAVCDefaults()), h26xAVCPPS()}, g...)...)), bad); err == nil || !strings.Contains(err.Error(), "give one between") {
			t.Errorf("rate %v: %v", bad, err)
		}
	}
}

// TestH264OrderTypes: POC types 1 and 2 order the pictures as the decoder does, and a stream without a bitstream
// restriction takes its reorder depth from its level.
func TestH264OrderTypes(t *testing.T) {
	o := h26xAVCDefaults()
	o.pocType, o.refOffsets, o.offNonRef = 1, []int32{4}, -2
	// I (fn 0, POC 0), P (fn 1, POC 4), B non-ref (fn 2, POC 2), P (fn 2, POC 8)
	nals := [][]byte{h26xAVCSPS(o), h26xAVCPPS(),
		h26xAVCSlice(true, 3, 2, 0, 0, 1, 0, false, 1), h26xAVCSlice(false, 2, 0, 1, 0, 1, 0, false, 2),
		h26xAVCSlice(false, 0, 1, 2, 0, 1, 0, false, 3), h26xAVCSlice(false, 2, 0, 2, 0, 1, 0, false, 4)}
	h26xExpectTCs(t, "type 1", h26xAnnexB(nals...), []int64{0, 80, 40, 120})

	o = h26xAVCDefaults()
	o.pocType, o.reorder = 2, -1
	nals = [][]byte{h26xAVCSPS(o), h26xAVCPPS(), h26xAVCSlice(true, 3, 2, 0, 0, 2, 0, false, 1)}
	for fn := uint32(1); fn < 20; fn++ { // frame_num wraps at 16
		nals = append(nals, h26xAVCSlice(false, 2, 0, fn%16, 0, 2, 0, false, byte(fn)))
	}
	want := make([]int64, 20)
	for i := range want {
		want[i] = int64(i) * 40
	}
	h26xExpectTCs(t, "type 2", h26xAnnexB(nals...), want)

	o = h26xAVCDefaults()
	o.reorder = -1 // level 3.0 at 4x3 macroblocks: MaxDpbFrames 16
	g, ranks := h26xAVCGOP(1)
	want = nil
	for _, r := range ranks {
		want = append(want, r*40)
	}
	h26xExpectTCs(t, "inferred depth", h26xAnnexB(append([][]byte{h26xAVCSPS(o), h26xAVCPPS()}, g...)...), want)
	if d := (&avcSPS{reorder: -1, profile: 100, constraints: 0x10}).reorderDepth(); d != 0 {
		t.Errorf("intra profile depth %d", d)
	}
	if d := (&avcSPS{reorder: -1, profile: 77, level: 31, widthMbs: 80, heightMbs: 45}).reorderDepth(); d != 5 {
		t.Errorf("720p at level 3.1: depth %d, want 5", d)
	}
}

func h26xExpectTCs(t *testing.T, what string, stream []byte, want []int64) {
	t.Helper()
	s, err := OpenH264(bytes.NewReader(stream), 0)
	if err != nil {
		t.Fatalf("%s: %v", what, err)
	}
	frames, err := h26xReadAll(t, s)
	if err != nil || len(frames) != len(want) {
		t.Fatalf("%s: %v, %d frames", what, err, len(frames))
	}
	for i, f := range frames {
		if f.tc != want[i] {
			t.Errorf("%s: frame %d at %d, want %d", what, i, f.tc, want[i])
		}
	}
}

// TestH264MultiSliceAndAUD: the slices of one picture and the delimiters, SEI and end of sequence around them
// group into one frame each; a second picture is told by its order count.
func TestH264MultiSliceAndAUD(t *testing.T) {
	aud := []byte{0x09, 0xF0}
	i1 := h26xAVCSlice(true, 3, 2, 0, 0, 0, 0, false, 1)
	w := &h26xBitWriter{} // second slice of the IDR: first_mb_in_slice 6
	w.ue(6)
	w.ue(7)
	w.ue(0)
	w.u(4, 0)
	w.ue(0)
	w.u(6, 0)
	i2 := h26xNALUnit([]byte{0x65}, w.trailing())
	p1 := h26xAVCSlice(false, 2, 0, 1, 2, 0, 0, false, 2)
	eos := []byte{0x0A}
	s, err := OpenH264(bytes.NewReader(h26xAnnexB(aud, h26xAVCSPS(h26xAVCDefaults()), h26xAVCPPS(), i1, i2, aud, p1, eos)), 0)
	if err != nil {
		t.Fatal(err)
	}
	frames, err := h26xReadAll(t, s)
	if err != nil || len(frames) != 2 {
		t.Fatalf("%v, %d frames", err, len(frames))
	}
	sps, pps := h26xAVCSPS(h26xAVCDefaults()), h26xAVCPPS()
	if want := h26xPrefixed(aud, sps, pps, i1, i2); !bytes.Equal(frames[0].data, want) {
		t.Errorf("frame 0 % x\nwant % x", frames[0].data, want) // the record is stripped only when the unit opens on it
	}
	if want := h26xPrefixed(aud, p1, eos); !bytes.Equal(frames[1].data, want) || frames[1].tc != 40 {
		t.Errorf("frame 1 at %d: % x", frames[1].tc, frames[1].data)
	}
}

// TestH264Refusals: what is not a stream this reader can take is refused with what to do.
func TestH264Refusals(t *testing.T) {
	sps, pps := h26xAVCSPS(h26xAVCDefaults()), h26xAVCPPS()
	idr := h26xAVCSlice(true, 3, 2, 0, 0, 0, 0, false, 1)
	interlaced := h26xAVCDefaults()
	interlaced.frameMbsOnly, interlaced.height = false, 4
	bigger := h26xAVCDefaults()
	bigger.width = 8
	for _, c := range []struct {
		name   string
		stream []byte
		want   string
	}{
		{"no start code", []byte("RIFF....WAVE"), "give an H.264 stream in Annex-B"},
		{"no IDR first", h26xAnnexB(sps, pps, h26xAVCSlice(false, 2, 0, 1, 2, 0, 0, false, 1)), "holds no keyframe"},
		{"no PPS", h26xAnnexB(sps, idr), "PPS 0, which the stream has not carried"},
		{"SPS change", h26xAnnexB(sps, pps, idr, h26xAVCSPS(bigger), pps, idr), "cut the stream there and give each part as its own track"},
		{"data partition", h26xAnnexB(sps, pps, idr, []byte{0x42, 0x80}), "re-encode the stream without data partitioning"},
		{"forbidden bit", h26xAnnexB(sps, pps, idr, []byte{0x81, 0x80}), "not an H.264 NAL unit"},
		{"empty", nil, "give an H.264 stream"},
	} {
		s, err := OpenH264(bytes.NewReader(c.stream), 25)
		var frames []Frame264
		if err == nil {
			frames, err = h26xReadAll(t, s)
		}
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v, want %q", c.name, err, c.want)
		}
		if c.name == "SPS change" && len(frames) != 1 {
			t.Errorf("SPS change: %d frames before the refusal, want 1", len(frames))
		}
	}
}

// TestH264Truncated: a stream cut inside its last slice header or after its parameter sets hands out the complete
// frames, then ErrTruncated with the offsets; one cut before its first picture is refused at open.
func TestH264Truncated(t *testing.T) {
	g, _ := h26xAVCGOP(1)
	full := h26xAnnexB(append([][]byte{h26xAVCSPS(h26xAVCDefaults()), h26xAVCPPS()}, g...)...)
	last := g[len(g)-1]
	for _, c := range []struct {
		name   string
		stream []byte
		frames int
	}{
		{"inside a slice header", full[:len(full)-len(last)+2], 6},
		{"after the parameter sets", append(append([]byte(nil), full...), h26xAnnexB(h26xAVCSPS(h26xAVCDefaults()))...), 7},
	} {
		s, err := OpenH264(bytes.NewReader(c.stream), 0)
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		frames, err := h26xReadAll(t, s)
		if !errors.Is(err, ErrTruncated) || len(frames) != c.frames || !strings.Contains(err.Error(), "at byte") {
			t.Errorf("%s: %v after %d frames, want ErrTruncated after %d", c.name, err, len(frames), c.frames)
		}
		if _, again := s.Next(); !errors.Is(again, ErrTruncated) {
			t.Errorf("%s: the error is not sticky: %v", c.name, again)
		}
	}
	if _, err := OpenH264(bytes.NewReader(full[:30]), 0); !errors.Is(err, ErrTruncated) {
		t.Errorf("cut before the first picture: %v", err)
	}
}

// TestH264Caps: a NAL unit, an access unit or a reorder backlog past its cap is refused, the frames before it read.
func TestH264Caps(t *testing.T) {
	sps, pps := h26xAVCSPS(h26xAVCDefaults()), h26xAVCPPS()
	idr := h26xAVCSlice(true, 3, 2, 0, 0, 0, 0, false, 1)
	defer func(n, a, p int) { h26xMaxNAL, h26xMaxAU, h26xMaxPending = n, a, p }(h26xMaxNAL, h26xMaxAU, h26xMaxPending)
	h26xMaxNAL, h26xMaxAU = 1000, 1500
	big := append(h26xAVCSlice(false, 2, 0, 1, 2, 0, 0, false, 1), bytes.Repeat([]byte{0x55}, 1200)...)
	sei := append([]byte{0x06}, bytes.Repeat([]byte{0x55}, 900)...)
	for _, c := range []struct {
		name   string
		stream []byte
		want   string
		frames int // a unit in progress when its NAL unit fails may lack a slice: it is not handed out
	}{
		{"NAL", h26xAnnexB(sps, pps, idr, big), "a NAL unit may hold", 0},
		{"access unit", h26xAnnexB(sps, pps, idr, sei, sei), "more than one may hold", 1},
	} {
		s, err := OpenH264(bytes.NewReader(c.stream), 0)
		if err != nil {
			t.Fatal(err)
		}
		frames, err := h26xReadAll(t, s)
		if err == nil || !strings.Contains(err.Error(), c.want) || len(frames) != c.frames {
			t.Errorf("%s: %v after %d frames", c.name, err, len(frames))
		}
	}
	h26xMaxPending = 8
	o := h26xAVCDefaults()
	o.reorder = 1
	nals := [][]byte{h26xAVCSPS(o), pps, idr, h26xAVCSlice(false, 2, 0, 1, 30, 0, 0, false, 1)} // POC 30, then lower ones
	for i := uint32(1); i < 15; i++ {
		nals = append(nals, h26xAVCSlice(false, 0, 1, 2, 2*i, 0, 0, false, byte(i)))
	}
	s, err := OpenH264(bytes.NewReader(h26xAnnexB(nals...)), 0)
	if err != nil {
		t.Fatal(err)
	}
	frames, err := h26xReadAll(t, s)
	if err == nil || !strings.Contains(err.Error(), "wait for their display order") || len(frames) == 0 {
		t.Errorf("backlog: %v after %d frames", err, len(frames))
	}
}

// TestH264ReorderDeeperThanDeclared: a picture displayed before one already timed is left out with what follows it,
// not mistimed, and the span is told.
func TestH264ReorderDeeperThanDeclared(t *testing.T) {
	o := h26xAVCDefaults()
	o.reorder = 0
	g, _ := h26xAVCGOP(1)
	raw := h26xAnnexB(append([][]byte{h26xAVCSPS(o), h26xAVCPPS()}, g...)...)
	s, err := OpenH264(bytes.NewReader(raw), 0)
	if err != nil {
		t.Fatal(err)
	}
	frames, err := h26xReadAll(t, s)
	spans := s.(DamageSkipper).Skipped()
	if err != nil || len(frames) != 2 || len(spans) != 1 || spans[0].End != int64(len(raw)) || spans[0].Start <= 0 {
		t.Errorf("%v after %d frames, spans %+v; want 2 frames and the rest told as left out", err, len(frames), spans)
	}
}

// TestH264ResumesAtTheKeyframeAfterMissingPictures: a stream that lost a keyframe - its pictures display before ones
// already timed - is read on from the next keyframe, the span between told, where it was refused midway.
func TestH264ResumesAtTheKeyframeAfterMissingPictures(t *testing.T) {
	sps, pps := h26xAVCSPS(h26xAVCDefaults()), h26xAVCPPS()
	a, _ := h26xAVCGOP(1)
	b, _ := h26xAVCGOP(20)
	c, _ := h26xAVCGOP(40)
	head := h26xAnnexB(append(append([][]byte{sps, pps}, a...), b[1:]...)...) // the second group without its keyframe
	raw := append(append([]byte(nil), head...), h26xAnnexB(append([][]byte{sps, pps}, c...)...)...)
	s, err := OpenH264(bytes.NewReader(raw), 25)
	if err != nil {
		t.Fatal(err)
	}
	got, err := h26xReadAll(t, s)
	if err != nil {
		t.Fatalf("%v after %d frames, want the stream read on from its next keyframe", err, len(got))
	}
	whole, err := OpenH264(bytes.NewReader(h26xAnnexB(append([][]byte{sps, pps}, c...)...)), 25)
	if err != nil {
		t.Fatal(err)
	}
	last, err := h26xReadAll(t, whole)
	if err != nil || len(got) < len(a)+len(last) || len(got) >= len(a)+len(b)-1+len(last) {
		t.Fatalf("%v, %d frames; want the first group, less than all of the damaged one, and the last group", err, len(got))
	}
	base := got[len(got)-len(last)].tc
	seen := map[int64]bool{}
	for i, f := range got {
		if seen[f.tc] {
			t.Fatalf("two frames at %d ms", f.tc)
		}
		seen[f.tc] = true
		if j := i - (len(got) - len(last)); j >= 0 && (f.tc-base != last[j].tc || f.key != last[j].key || !bytes.Equal(f.data, last[j].data)) {
			t.Fatalf("frame %d of the last group differs from the group read alone", j)
		}
	}
	spans := s.(DamageSkipper).Skipped()
	if len(spans) != 1 || spans[0].Start <= 0 || spans[0].End != int64(len(head))+4 { // past the start code
		t.Fatalf("spans %+v, want one that ends at byte %d, the next keyframe's access unit", spans, len(head)+4)
	}
}

// h26xAVCField is a slice of a field picture: its parity beside what h26xAVCSlice takes, POC type 0 or 2.
func h26xAVCField(idr bool, refIdc byte, sliceType, frameNum, lsb, pocType uint32, bottom bool, payload byte) []byte {
	w := &h26xBitWriter{}
	w.ue(0)
	w.ue(sliceType + 5)
	w.ue(0)
	w.u(4, uint64(frameNum))
	w.u(1, 1)
	if bottom {
		w.u(1, 1)
	} else {
		w.u(1, 0)
	}
	if idr {
		w.ue(0)
	}
	if pocType == 0 {
		w.u(6, uint64(lsb))
	}
	w.u(8, uint64(payload))
	t := byte(1)
	if idr {
		t = 5
	}
	return h26xNALUnit([]byte{refIdc<<5 | t}, w.trailing())
}

// h26xFieldStream opens a field-capable stream at 25 frames per second on its SPS and PPS, then the slices.
func h26xFieldStream(t *testing.T, pocType uint32, slices ...[]byte) (Stream, []Frame264) {
	t.Helper()
	o := h26xAVCDefaults()
	o.frameMbsOnly, o.pocType = false, pocType
	s, err := OpenH264(bytes.NewReader(h26xAnnexB(append([][]byte{h26xAVCSPS(o), h26xAVCPPS()}, slices...)...)), 0)
	if err != nil {
		t.Fatal(err)
	}
	frames, err := h26xReadAll(t, s)
	if err != nil {
		t.Fatalf("%v after %d blocks", err, len(frames))
	}
	if sp := s.(DamageSkipper).Skipped(); len(sp) != 0 {
		t.Fatalf("spans left out: %+v", sp)
	}
	return s, frames
}

// TestH264FieldPicturesAreABlockEach: a field-coded stream gives a block a field, half a frame apart in display
// order, the keyframe the first field of an IDR picture alone, and a clock that counts fields.
func TestH264FieldPicturesAreABlockEach(t *testing.T) {
	type f struct {
		idr    bool
		ref    byte
		typ    uint32
		fn     uint32
		lsb    uint32
		bottom bool
		ms     int64
	}
	// I0 P3 B1 B2 as field pairs, top first: the order count twice the display rank of the frame, the bottom one more.
	fields := []f{{true, 3, 2, 0, 0, false, 0}, {false, 3, 0, 0, 1, true, 20},
		{false, 2, 0, 1, 12, false, 120}, {false, 2, 0, 1, 13, true, 140},
		{false, 0, 1, 2, 4, false, 40}, {false, 0, 1, 2, 5, true, 60},
		{false, 0, 1, 2, 8, false, 80}, {false, 0, 1, 2, 9, true, 100}}
	var slices [][]byte
	for i, x := range fields {
		slices = append(slices, h26xAVCField(x.idr, x.ref, x.typ, x.fn, x.lsb, 0, x.bottom, byte(i+1)))
	}
	s, got := h26xFieldStream(t, 0, slices...)
	if len(got) != len(fields) {
		t.Fatalf("%d blocks, want one a field, %d", len(got), len(fields))
	}
	for i, g := range got {
		if g.tc != fields[i].ms || g.key != (i == 0) {
			t.Errorf("field %d: at %d ms, key %v; want %d ms, key %v", i, g.tc, g.key, fields[i].ms, i == 0)
		}
	}
	if num, den, _ := s.(Clocked).FrameClock(); num != 50*den {
		t.Errorf("clock %d/%d, want 50 fields per second", num, den)
	}
	if d := s.Track().DefaultDurationNs; d != 20_000_000 {
		t.Errorf("DefaultDuration %d ns, want a field's, 20 ms", d)
	}
}

// TestH264SecondFieldOfAnIDRPictureIsNoKeyframe: the two fields of an IDR picture, both IDR slices, are two blocks of
// which the first alone is a keyframe; the second does not open a display period of its own.
func TestH264SecondFieldOfAnIDRPictureIsNoKeyframe(t *testing.T) {
	_, got := h26xFieldStream(t, 0,
		h26xAVCField(true, 3, 2, 0, 0, 0, false, 1), h26xAVCField(true, 3, 2, 0, 1, 0, true, 2),
		h26xAVCField(false, 2, 0, 1, 2, 0, false, 3), h26xAVCField(false, 2, 0, 1, 3, 0, true, 4))
	if len(got) != 4 || !got[0].key || got[1].key || got[2].key || got[3].key {
		t.Fatalf("blocks %d, keys %v; want four, the first alone a keyframe", len(got), []bool{got[0].key, got[1].key})
	}
	for i, g := range got {
		if g.tc != int64(i)*20 {
			t.Errorf("field %d at %d ms, want %d", i, g.tc, i*20)
		}
	}
}

// TestH264FieldsOfOneOrderCountAreNotDamage: under order count type 2 the two fields of a frame share their count;
// the second is timed after the first, not taken for a picture that displays too early.
func TestH264FieldsOfOneOrderCountAreNotDamage(t *testing.T) {
	_, got := h26xFieldStream(t, 2,
		h26xAVCField(true, 3, 2, 0, 0, 2, true, 1), h26xAVCField(false, 3, 0, 0, 0, 2, false, 2),
		h26xAVCField(false, 2, 0, 1, 0, 2, true, 3), h26xAVCField(false, 2, 0, 1, 0, 2, false, 4))
	if len(got) != 4 {
		t.Fatalf("%d blocks, want 4", len(got))
	}
	for i, g := range got {
		if g.tc != int64(i)*20 {
			t.Errorf("field %d at %d ms, want %d", i, g.tc, i*20)
		}
	}
}

// TestH264MixesFramesAndFieldPairs: a stream that opens on a frame keeps the frame clock; a field pair after it
// takes the time of one frame, its second field half a frame after the first.
func TestH264MixesFramesAndFieldPairs(t *testing.T) {
	frame := func(idr bool, ref byte, typ, fn, lsb uint32, payload byte) []byte { // field_pic_flag 0
		w := &h26xBitWriter{}
		w.ue(0)
		w.ue(typ + 5)
		w.ue(0)
		w.u(4, uint64(fn))
		w.u(1, 0)
		if idr {
			w.ue(0)
		}
		w.u(6, uint64(lsb))
		w.u(8, uint64(payload))
		nal := byte(1)
		if idr {
			nal = 5
		}
		return h26xNALUnit([]byte{ref<<5 | nal}, w.trailing())
	}
	s, got := h26xFieldStream(t, 0, frame(true, 3, 2, 0, 0, 1),
		h26xAVCField(false, 2, 0, 1, 2, 0, false, 2), h26xAVCField(false, 2, 0, 1, 3, 0, true, 3),
		frame(false, 2, 0, 2, 4, 4))
	want := []int64{0, 40, 60, 80}
	if len(got) != len(want) {
		t.Fatalf("%d blocks, want %d", len(got), len(want))
	}
	for i, g := range got {
		if g.tc != want[i] {
			t.Errorf("picture %d at %d ms, want %d", i, g.tc, want[i])
		}
	}
	if num, den, _ := s.(Clocked).FrameClock(); num != 25*den {
		t.Errorf("clock %d/%d, want the 25 frames per second the stream opens at", num, den)
	}
	if d := s.Track().DefaultDurationNs; d != 40_000_000 {
		t.Errorf("DefaultDuration %d ns, want a frame's, 40 ms", d)
	}
}

// TestSniffH264: an H.264 stream is told by its first NAL unit and a readable SPS; HEVC, MPEG-2 video and junk are not.
func TestSniffH264(t *testing.T) {
	g, _ := h26xAVCGOP(1)
	h264 := h26xAnnexB(append([][]byte{h26xAVCSPS(h26xAVCDefaults()), h26xAVCPPS()}, g...)...)
	if !sniffH264(h264) || !sniffH264(append([]byte{0, 0}, h264...)) || !sniffH264(h26xAnnexB(append([][]byte{{0x09, 0xF0}}, h26xAVCSPS(h26xAVCDefaults()), h26xAVCPPS())...)) {
		t.Error("H.264 not sniffed")
	}
	if sniffHEVC(h264) {
		t.Error("H.264 sniffed as HEVC")
	}
	for name, head := range map[string][]byte{
		"hevc":       h26xHEVCStream(h26xHEVCDefaults()),
		"mpeg2":      {0, 0, 1, 0xB3, 0x14, 0, 0xF0, 0x13, 0xFF, 0xFF, 0xE0, 0x18, 0, 0, 1, 0xB5},
		"cut SPS":    h264[:12],
		"slice only": h26xAnnexB(g[0], g[1]),
		"empty":      nil,
		"zeros":      make([]byte, 64),
	} {
		if sniffH264(head) {
			t.Errorf("%s sniffed as H.264", name)
		}
	}
}
