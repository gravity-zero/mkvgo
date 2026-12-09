package elementary

import (
	"bytes"
	"errors"
	"strings"
	"testing"
)

// h26xHEVCOpts describes a test HEVC stream's VPS and SPS: Main profile, 64x64 in 16x16 CTBs, POC LSB on 8 bits.
type h26xHEVCOpts struct {
	vpsTiming, spsTiming bool
	units, scale         uint32
	reorder              uint32
	fieldSeq             bool
	width                uint32
}

func h26xHEVCDefaults() h26xHEVCOpts {
	return h26xHEVCOpts{spsTiming: true, units: 1, scale: 25, reorder: 2, width: 64}
}

func h26xHEVCHeader(t byte) []byte { return []byte{t << 1, 1} }

// h26xHEVCPTL writes a general profile_tier_level of Main, level 3.
func h26xHEVCPTL(w *h26xBitWriter) {
	w.u(8, 1)
	w.u(32, 0x60000000)
	w.u(48, 0x900000000000)
	w.u(8, 90)
}

func h26xHEVCVPS(o h26xHEVCOpts) []byte {
	w := &h26xBitWriter{}
	w.u(4, 0)
	w.u(2, 3)
	w.u(6, 0)
	w.u(3, 0)
	w.u(1, 1)
	w.u(16, 0xFFFF)
	h26xHEVCPTL(w)
	w.u(1, 1)
	w.ue(4)
	w.ue(o.reorder)
	w.ue(0)
	w.u(6, 0)
	w.ue(0)
	if o.vpsTiming {
		w.u(1, 1)
		w.u(32, uint64(o.units))
		w.u(32, uint64(o.scale))
		w.u(1, 0)
		w.ue(0)
	} else {
		w.u(1, 0)
	}
	w.u(1, 0)
	return h26xNALUnit(h26xHEVCHeader(32), w.trailing())
}

func h26xHEVCSPS(o h26xHEVCOpts) []byte {
	w := &h26xBitWriter{}
	w.u(4, 0)
	w.u(3, 0)
	w.u(1, 1)
	h26xHEVCPTL(w)
	w.ue(0)       // sps id
	w.ue(1)       // 4:2:0
	w.ue(o.width) // width
	w.ue(64)      // height
	w.u(1, 0)     // conformance window
	w.ue(0)
	w.ue(0)
	w.ue(4) // POC LSB on 8 bits
	w.u(1, 1)
	w.ue(4)
	w.ue(o.reorder)
	w.ue(0)
	w.ue(0) // min CB 8
	w.ue(1) // CTB 16
	w.ue(0)
	w.ue(1)
	w.ue(0)
	w.ue(0)
	w.u(4, 0) // scaling lists, amp, sao, pcm
	w.ue(1)   // one short-term RPS: one negative picture
	w.ue(1)
	w.ue(0)
	w.ue(0)
	w.u(1, 1)
	w.u(3, 0) // long-term, temporal mvp, strong intra smoothing
	w.u(1, 1) // vui
	w.u(4, 0) // aspect, overscan, video signal, chroma loc
	w.u(1, 0) // neutral chroma
	if o.fieldSeq {
		w.u(1, 1)
	} else {
		w.u(1, 0)
	}
	w.u(2, 0) // frame field info, default display window
	if o.spsTiming {
		w.u(1, 1)
		w.u(32, uint64(o.units))
		w.u(32, uint64(o.scale))
		w.u(2, 0)
	} else {
		w.u(1, 0)
	}
	w.u(1, 0) // bitstream restriction
	w.u(1, 0) // sps extension
	return h26xNALUnit(h26xHEVCHeader(33), w.trailing())
}

func h26xHEVCPPS() []byte {
	w := &h26xBitWriter{}
	w.ue(0)
	w.ue(0)
	w.u(1, 1) // dependent_slice_segments_enabled_flag
	w.u(1, 0)
	w.u(3, 0)
	return h26xNALUnit(h26xHEVCHeader(34), w.trailing())
}

// h26xHEVCSlice is a slice segment of NAL type t: first in its picture or at address addr (dependent or not),
// slice type (2 I, 1 P, 0 B), POC LSB.
func h26xHEVCSlice(t byte, first, dependent bool, addr uint32, sliceType uint32, lsb uint32, payload byte) []byte {
	w := &h26xBitWriter{}
	w.u(1, map[bool]uint64{true: 1}[first])
	if t >= 16 && t <= 23 {
		w.u(1, 0)
	}
	w.ue(0)
	if !first {
		w.u(1, map[bool]uint64{true: 1}[dependent])
		w.u(4, uint64(addr)) // 16 CTBs: 4 bits
	}
	if !dependent {
		w.ue(sliceType)
		if t != 19 && t != 20 {
			w.u(8, uint64(lsb))
		}
	}
	w.u(8, uint64(payload))
	return h26xNALUnit(h26xHEVCHeader(t), w.trailing())
}

func h26xHEVCStream(o h26xHEVCOpts, slices ...[]byte) []byte {
	if len(slices) == 0 {
		slices = [][]byte{h26xHEVCSlice(19, true, false, 0, 2, 0, 1)}
	}
	return h26xAnnexB(append([][]byte{h26xHEVCVPS(o), h26xHEVCSPS(o), h26xHEVCPPS()}, slices...)...)
}

func h26xOpenHEVCAll(t *testing.T, stream []byte, rate float64) ([]Frame264, error) {
	t.Helper()
	s, err := OpenHEVC(bytes.NewReader(stream), rate)
	if err != nil {
		return nil, err
	}
	return h26xReadAll(t, s)
}

// TestHEVCOpenGOPAndLeading: an IDR GOP, then a CRA with RASL pictures, are timed by display rank, the CRA a keyframe,
// the record repeated ahead of it (VPS, SPS, PPS, user-data SEI) left out, a dependent segment kept.
func TestHEVCOpenGOPAndLeading(t *testing.T) {
	o := h26xHEVCDefaults()
	vps, sps, pps := h26xHEVCVPS(o), h26xHEVCSPS(o), h26xHEVCPPS()
	sei := h26xNALUnit(h26xHEVCHeader(39), []byte{5, 2, 0xAB, 0xCD, 0x80})
	type pic struct {
		t    byte
		typ  uint32
		lsb  uint32
		rank int64
	}
	pics := []pic{{19, 2, 0, 0}, {1, 1, 3, 3}, {0, 0, 1, 1}, {0, 0, 2, 2}, {21, 2, 6, 6}, {8, 0, 4, 4}, {8, 0, 5, 5}, {1, 1, 9, 9}, {0, 0, 7, 7}, {0, 0, 8, 8}}
	var nals [][]byte
	var want [][]byte
	for i, p := range pics {
		sl := h26xHEVCSlice(p.t, true, false, 0, p.typ, p.lsb, byte(i))
		frame := [][]byte{sl}
		if i == 2 {
			dep := h26xHEVCSlice(p.t, false, true, 8, 0, 0, 0x77)
			frame = append(frame, dep)
		}
		if p.t == 19 || p.t == 21 {
			nals = append(nals, vps, sps, pps, sei)
		}
		nals = append(nals, frame...)
		want = append(want, h26xPrefixed(frame...))
	}
	s, err := OpenHEVC(bytes.NewReader(h26xAnnexB(nals...)), 0)
	if err != nil {
		t.Fatal(err)
	}
	tr := s.Track()
	if tr.Codec != "hevc" || *tr.Width != 64 || *tr.Height != 64 || tr.DefaultDurationNs != 40_000_000 {
		t.Fatalf("track %+v", tr)
	}
	cp := tr.CodecPrivate
	if len(cp) < 23 || cp[0] != 1 || cp[1] != 1 || cp[12] != 90 || cp[21]&3 != 3 || cp[22] != 4 || !bytes.Contains(cp, sei) || !bytes.Contains(cp, sps) {
		t.Errorf("hvcC % x", cp)
	}
	frames, err := h26xReadAll(t, s)
	if err != nil || len(frames) != len(pics) {
		t.Fatalf("%v, %d frames", err, len(frames))
	}
	for i, f := range frames {
		if f.tc != pics[i].rank*40 || f.key != (pics[i].t >= 16) || !bytes.Equal(f.data, want[i]) {
			t.Errorf("frame %d: tc %d key %v % x, want tc %d % x", i, f.tc, f.key, f.data, pics[i].rank*40, want[i])
		}
	}
}

// TestHEVCOpensOnCRA: a stream opening on a CRA ranks the RASL pictures that follow it (which a decoder drops) before it.
func TestHEVCOpensOnCRA(t *testing.T) {
	frames, err := h26xOpenHEVCAll(t, h26xHEVCStream(h26xHEVCDefaults(),
		h26xHEVCSlice(21, true, false, 0, 2, 8, 1), h26xHEVCSlice(8, true, false, 0, 0, 6, 2), h26xHEVCSlice(8, true, false, 0, 0, 7, 3),
		h26xHEVCSlice(1, true, false, 0, 1, 10, 4), h26xHEVCSlice(0, true, false, 0, 0, 9, 5)), 0)
	want := []int64{80, 0, 40, 160, 120}
	if err != nil || len(frames) != len(want) {
		t.Fatalf("%v, %d frames", err, len(frames))
	}
	for i, f := range frames {
		if f.tc != want[i] || f.key != (i == 0) {
			t.Errorf("frame %d at %d key %v, want %d", i, f.tc, f.key, want[i])
		}
	}
}

// TestHEVCFrameRate: the SPS VUI's clock first, then the VPS's, then the caller's rate, else ErrNoFrameRate.
func TestHEVCFrameRate(t *testing.T) {
	two := func(o h26xHEVCOpts) []byte {
		return h26xHEVCStream(o, h26xHEVCSlice(19, true, false, 0, 2, 0, 1), h26xHEVCSlice(1, true, false, 0, 1, 1, 2))
	}
	for _, c := range []struct {
		sps, vps bool
		arg      float64
		want     int64
		err      error
	}{
		{true, false, 50, 40, nil},
		{false, true, 50, 40, nil},
		{false, false, 50, 20, nil},
		{false, false, 0, 0, ErrNoFrameRate},
	} {
		o := h26xHEVCDefaults()
		o.spsTiming, o.vpsTiming = c.sps, c.vps
		frames, err := h26xOpenHEVCAll(t, two(o), c.arg)
		if !errors.Is(err, c.err) || err == nil && frames[1].tc != c.want {
			t.Errorf("%+v: %v %v", c, err, frames)
		}
	}
	o := h26xHEVCDefaults()
	o.units, o.scale = 1001, 30000
	frames, err := h26xOpenHEVCAll(t, two(o), 0)
	if err != nil || frames[1].tc != 33 {
		t.Errorf("29.97: %v %v", err, frames)
	}
}

// TestHEVCRefusals: what this reader cannot take is refused with what to do.
func TestHEVCRefusals(t *testing.T) {
	fields := h26xHEVCDefaults()
	fields.fieldSeq = true
	wider := h26xHEVCDefaults()
	wider.width = 128
	for _, c := range []struct {
		name   string
		stream []byte
		want   string
		frames int
	}{
		{"no start code", []byte("DKIF"), "give an HEVC stream in Annex-B", 0},
		{"no IRAP first", h26xHEVCStream(h26xHEVCDefaults(), h26xHEVCSlice(1, true, false, 0, 1, 3, 1)), "cut the stream so it opens on a keyframe", 0},
		{"field pictures", h26xHEVCStream(fields), "mux the track from the container it came from", 0},
		{"SPS change", h26xHEVCStream(h26xHEVCDefaults(), h26xHEVCSlice(19, true, false, 0, 2, 0, 1), h26xHEVCSPS(wider)), "give each part as its own track", 1},
		{"reserved type", h26xHEVCStream(h26xHEVCDefaults(), h26xHEVCSlice(19, true, false, 0, 2, 0, 1), h26xHEVCSlice(22, true, false, 0, 2, 0, 1)), "reserved NAL unit type 22", 0},
		{"orphan segment", h26xHEVCStream(h26xHEVCDefaults(), h26xHEVCSlice(19, false, false, 3, 2, 0, 1)), "lacks", 0},
		{"no VPS", h26xAnnexB(h26xHEVCSPS(h26xHEVCDefaults()), h26xHEVCPPS(), h26xHEVCSlice(19, true, false, 0, 2, 0, 1)), "give the stream with its parameter sets", 0},
		{"bad header", h26xHEVCStream(h26xHEVCDefaults(), h26xHEVCSlice(19, true, false, 0, 2, 0, 1), []byte{0x40, 0x08}), "not a legal HEVC NAL unit header", 1},
	} {
		frames, err := h26xOpenHEVCAll(t, c.stream, 25)
		if err == nil || !strings.Contains(err.Error(), c.want) || len(frames) != c.frames {
			t.Errorf("%s: %v after %d frames, want %q after %d", c.name, err, len(frames), c.want, c.frames)
		}
	}
}

// TestHEVCTruncated: a cut inside the last slice header hands out the complete frames, then ErrTruncated.
func TestHEVCTruncated(t *testing.T) {
	last := h26xHEVCSlice(1, true, false, 0, 1, 1, 2)
	full := h26xHEVCStream(h26xHEVCDefaults(), h26xHEVCSlice(19, true, false, 0, 2, 0, 1), last)
	frames, err := h26xOpenHEVCAll(t, full[:len(full)-len(last)+3], 0)
	if !errors.Is(err, ErrTruncated) || len(frames) != 1 {
		t.Errorf("%v after %d frames", err, len(frames))
	}
	if _, err := h26xOpenHEVCAll(t, full[:20], 0); !errors.Is(err, ErrTruncated) {
		t.Errorf("cut in the VPS: %v", err)
	}
}

// TestHEVCOtherLayersAndSuffix: NAL units of a layer past 0, a suffix SEI and an end of sequence go with the picture
// in progress; after the end of sequence a CRA restarts the order count.
func TestHEVCOtherLayersAndSuffix(t *testing.T) {
	el := []byte{0x02, 0x09, 0xAA} // TRAIL_R of layer 1
	suffix := h26xNALUnit(h26xHEVCHeader(40), []byte{132, 1, 0, 0x80})
	eos := h26xHEVCHeader(36)
	i0 := h26xHEVCSlice(19, true, false, 0, 2, 0, 1)
	p1 := h26xHEVCSlice(1, true, false, 0, 1, 1, 2)
	cra := h26xHEVCSlice(21, true, false, 0, 2, 200, 3) // POC 200 after the EOS restarts at its LSB
	p2 := h26xHEVCSlice(1, true, false, 0, 1, 201, 4)
	frames, err := h26xOpenHEVCAll(t, h26xHEVCStream(h26xHEVCDefaults(), i0, el, suffix, p1, eos, cra, p2), 0)
	if err != nil || len(frames) != 4 {
		t.Fatalf("%v, %d frames", err, len(frames))
	}
	if want := h26xPrefixed(i0, el, suffix); !bytes.Equal(frames[0].data, want) {
		t.Errorf("frame 0 % x", frames[0].data)
	}
	if want := h26xPrefixed(p1, eos); !bytes.Equal(frames[1].data, want) {
		t.Errorf("frame 1 % x", frames[1].data)
	}
	for i, tc := range []int64{0, 40, 80, 120} {
		if frames[i].tc != tc {
			t.Errorf("frame %d at %d, want %d", i, frames[i].tc, tc)
		}
	}
}

// TestSniffHEVC: an HEVC stream is told by its first NAL unit and a readable SPS; H.264 and junk are not.
func TestSniffHEVC(t *testing.T) {
	hevc := h26xHEVCStream(h26xHEVCDefaults())
	if !sniffHEVC(hevc) || !sniffHEVC(h26xAnnexB(h26xHEVCHeader(35), h26xHEVCSPS(h26xHEVCDefaults()), h26xHEVCPPS())) {
		t.Error("HEVC not sniffed")
	}
	if sniffH264(hevc) {
		t.Error("HEVC sniffed as H.264")
	}
	g, _ := h26xAVCGOP(1)
	for name, head := range map[string][]byte{
		"h264":       h26xAnnexB(append([][]byte{h26xAVCSPS(h26xAVCDefaults()), h26xAVCPPS()}, g...)...),
		"h264 aud":   h26xAnnexB([]byte{0x09, 0xF0}, h26xAVCSPS(h26xAVCDefaults())),
		"h264 sei":   h26xAnnexB([]byte{0x06, 0x05, 0x01, 0xAA, 0x80}, h26xAVCSPS(h26xAVCDefaults())),
		"cut SPS":    hevc[:30],
		"slice only": h26xAnnexB(h26xHEVCSlice(19, true, false, 0, 2, 0, 1), h26xHEVCSlice(1, true, false, 0, 1, 1, 2)),
		"mpeg4":      {0, 0, 1, 0xB0, 1, 0, 0, 1, 0xB5, 0x89},
	} {
		if sniffHEVC(head) {
			t.Errorf("%s sniffed as HEVC", name)
		}
	}
}
