package h26x

import (
	"reflect"
	"testing"

	"github.com/gravity-zero/mkvgo/internal/codec/h26x/h26xtest"
)

// spsBits writes an SPS bit by bit.
type spsBits struct {
	b []byte
	n int
}

func (w *spsBits) u(n int, v uint32) {
	for i := n - 1; i >= 0; i-- {
		if w.n&7 == 0 {
			w.b = append(w.b, 0)
		}
		w.b[w.n>>3] |= byte(v>>uint(i)&1) << (7 - uint(w.n&7))
		w.n++
	}
}

func (w *spsBits) ue(v uint32) {
	n := 0
	for x := uint64(v) + 1; x > 1; x >>= 1 {
		n++
	}
	w.u(n, 0)
	w.u(n+1, v+1)
}

func (w *spsBits) se(v int32) {
	if v > 0 {
		w.ue(uint32(2*v - 1))
		return
	}
	w.ue(uint32(-2 * v))
}

// rbsp is what was written, closed by its stop bit.
func (w *spsBits) rbsp() []byte {
	c := spsBits{b: append([]byte(nil), w.b...), n: w.n}
	c.u(1, 1)
	return c.b
}

// avcSPSBits is a High profile SPS of chroma format chroma, whose scaling matrix lists writes, followed by a VUI
// stating 48000/1001 and 2 reorder frames.
func avcSPSBits(chroma uint32, lists func(w *spsBits)) *spsBits {
	w := &spsBits{}
	w.u(8, 100)
	w.u(8, 0)
	w.u(8, 40)
	w.ue(0) // seq_parameter_set_id
	w.ue(chroma)
	if chroma == 3 {
		w.u(1, 0)
	}
	w.ue(0)
	w.ue(0)
	w.u(1, 0)
	if lists == nil {
		w.u(1, 0)
	} else {
		w.u(1, 1) // seq_scaling_matrix_present_flag
		lists(w)
	}
	w.ue(3) // log2_max_frame_num_minus4
	w.ue(0)
	w.ue(5) // log2_max_pic_order_cnt_lsb_minus4
	w.ue(2)
	w.u(1, 0)
	w.ue(119)
	w.ue(67)
	w.u(1, 1) // frame_mbs_only_flag
	w.u(1, 1)
	w.u(1, 0)
	w.u(1, 1) // vui_parameters_present_flag
	w.u(4, 0) // no aspect ratio, overscan, video signal type, chroma location
	w.u(1, 1) // timing_info_present_flag
	w.u(32, 1001)
	w.u(32, 48000)
	w.u(1, 1)
	w.u(3, 0) // no HRD, no pic_struct
	w.u(1, 1) // bitstream_restriction_flag
	w.u(1, 1)
	w.ue(0)
	w.ue(0)
	w.ue(0)
	w.ue(0)
	w.ue(2) // max_num_reorder_frames
	w.ue(4)
	return w
}

// avcLists writes n scaling lists: the first cut to its default after two deltas, the third coded whole, the
// seventh, of 64 coefficients, cut the same way, the others absent.
func avcLists(n int) func(w *spsBits) {
	return func(w *spsBits) {
		for i := 0; i < n; i++ {
			switch i {
			case 0, 6:
				w.u(1, 1)
				w.se(0)
				w.se(-8) // next scale 0: the rest of the list is not coded
			case 2:
				w.u(1, 1)
				for j := 0; j < 16; j++ {
					w.se(1)
				}
			default:
				w.u(1, 0)
			}
		}
	}
}

// TestAVCSPSPassesItsScalingLists: the fields after a scaling matrix read as coded, the matrix holding 8 lists or,
// in 4:4:4, 12, of 16 or 64 coefficients, coded whole or cut short by a scale of 0.
func TestAVCSPSPassesItsScalingLists(t *testing.T) {
	for _, chroma := range []uint32{1, 3} {
		n := 8
		if chroma == 3 {
			n = 12
		}
		for _, bounded := range []bool{false, true} {
			s := ParseAVCSPS(avcSPSBits(chroma, avcLists(n)).rbsp(), bounded)
			if s.Failed != 0 || s.ChromaFormatIDC != chroma || s.Log2MaxFrameNumMinus4 != 3 || s.Log2MaxPicOrderCntLsbMinus4 != 5 ||
				s.PicWidthInMbsMinus1 != 119 || s.PicHeightInMapUnitsMinus1 != 67 || !s.FrameMbsOnly ||
				s.NumUnitsInTick != 1001 || s.TimeScale != 48000 || !s.FixedFrameRate || s.MaxNumReorderFrames != 2 {
				t.Errorf("chroma %d, bounded %v: %+v", chroma, bounded, s)
			}
			if plain := ParseAVCSPS(avcSPSBits(chroma, nil).rbsp(), bounded); !reflect.DeepEqual(s, plain) {
				t.Errorf("chroma %d, bounded %v: the scaling lists change the fields read:\n%+v\n%+v", chroma, bounded, s, plain)
			}
		}
	}
	// 12 lists read where 8 are coded take the fields that follow for lists.
	if s := ParseAVCSPS(avcSPSBits(3, avcLists(8)).rbsp(), true); s.Failed == 0 && s.TimeScale == 48000 {
		t.Errorf("4:4:4 with 8 lists read as if it held 12: %+v", s)
	}
}

// TestAVCSPSCutInAScalingList: an SPS that ends inside a scaling list fails in its sequence, and the read stops.
func TestAVCSPSCutInAScalingList(t *testing.T) {
	w := &spsBits{}
	w.u(8, 100)
	w.u(16, 40)
	w.ue(0)
	w.ue(1)
	w.ue(0)
	w.ue(0)
	w.u(1, 0)
	w.u(1, 1) // seq_scaling_matrix_present_flag
	w.u(1, 1) // first list present
	for _, bounded := range []bool{false, true} {
		if s := ParseAVCSPS(w.b, bounded); s.Failed != AVCSequence || s.Through(AVCSequence) {
			t.Errorf("bounded %v: failed at %d, want %d", bounded, s.Failed, AVCSequence)
		}
	}
}

// hevcSPSParts are the parts of a test HEVC SPS that vary; a nil one is absent.
type hevcSPSParts struct {
	subLayers uint32
	subLayer  func(w *spsBits) // the sub-layer flags and fields of the profile_tier_level
	scaling   func(w *spsBits) // scaling_list_data()
	sets      func(w *spsBits) // num_short_term_ref_pic_sets and the sets
	longTerm  func(w *spsBits) // num_long_term_ref_pics_sps and the pictures
}

// hevcSPSBits is a Main profile 1920x1080 SPS of p's parts, followed by a VUI stating 60000/1001.
func hevcSPSBits(p hevcSPSParts) *spsBits {
	w := &spsBits{}
	w.u(4, 0)
	w.u(3, p.subLayers)
	w.u(1, 1)
	w.u(8, 1) // general_profile_space, tier, profile_idc
	w.u(32, 0x60000000)
	w.u(32, 0)
	w.u(16, 0)
	w.u(8, 93) // general_level_idc
	if p.subLayer != nil {
		p.subLayer(w)
	}
	w.ue(0) // sps_seq_parameter_set_id
	w.ue(1)
	w.ue(1920)
	w.ue(1080)
	w.u(1, 0)
	w.ue(0)
	w.ue(0)
	w.ue(4)   // log2_max_pic_order_cnt_lsb_minus4
	w.u(1, 1) // sps_sub_layer_ordering_info_present_flag
	for i := uint32(0); i <= p.subLayers; i++ {
		w.ue(4)
		w.ue(i + 1) // sps_max_num_reorder_pics
		w.ue(0)
	}
	w.ue(0)
	w.ue(3)
	w.ue(0)
	w.ue(3)
	w.ue(0)
	w.ue(0)
	if p.scaling == nil {
		w.u(1, 0)
	} else {
		w.u(2, 3) // scaling_list_enabled_flag, sps_scaling_list_data_present_flag
		p.scaling(w)
	}
	w.u(1, 0)
	w.u(1, 1) // sample_adaptive_offset_enabled_flag
	w.u(1, 0)
	if p.sets == nil {
		w.ue(0)
	} else {
		p.sets(w)
	}
	if p.longTerm == nil {
		w.u(1, 0)
	} else {
		w.u(1, 1)
		p.longTerm(w)
	}
	w.u(1, 1) // sps_temporal_mvp_enabled_flag
	w.u(1, 1)
	w.u(1, 1) // vui_parameters_present_flag
	w.u(8, 0) // no aspect ratio, overscan, video signal type, chroma location, field or display window
	w.u(1, 1) // vui_timing_info_present_flag
	w.u(32, 1001)
	w.u(32, 60000)
	return w
}

// hevcRead reports whether s read whole to the timing hevcSPSBits writes.
func hevcRead(s HEVCSPS) bool {
	return s.Failed == 0 && s.PicWidth == 1920 && s.PicHeight == 1080 && s.Log2MaxPicOrderCntLsbMinus4 == 4 && s.SAO &&
		s.Log2DiffMaxMinLumaCodingBlockSize == 3 && s.VUI && s.TimingInfo && s.NumUnitsInTick == 1001 && s.TimeScale == 60000
}

// hevcScaling writes a scaling_list_data(): in each of the four sizes the first matrix coded, with its DC
// coefficient from 16x16 up, the others predicted.
func hevcScaling(w *spsBits) {
	for size := 0; size < 4; size++ {
		step := 1
		if size == 3 {
			step = 3
		}
		for m := 0; m < 6; m += step {
			if m != 0 {
				w.u(1, 0) // scaling_list_pred_mode_flag
				w.ue(0)
				continue
			}
			w.u(1, 1)
			if size > 1 {
				w.se(0)
			}
			for i := 0; i < min(64, 1<<(4+size<<1)); i++ {
				w.se(int32(i%3) - 1)
			}
		}
	}
}

// TestHEVCSPSPassesItsScalingLists: the fields after a scaling_list_data() read as coded.
func TestHEVCSPSPassesItsScalingLists(t *testing.T) {
	for _, bounded := range []bool{false, true} {
		s := ParseHEVCSPS(hevcSPSBits(hevcSPSParts{scaling: hevcScaling}).rbsp(), bounded)
		if !hevcRead(s) || !s.SetsRead || !s.TemporalMVP {
			t.Errorf("bounded %v: %+v", bounded, s)
		}
		if plain := ParseHEVCSPS(hevcSPSBits(hevcSPSParts{}).rbsp(), bounded); !reflect.DeepEqual(s, plain) {
			t.Errorf("bounded %v: the scaling lists change the fields read:\n%+v\n%+v", bounded, s, plain)
		}
	}
}

// TestHEVCSPSCutInItsScalingLists: an SPS that ends where its scaling_list_data() starts, or inside it, fails in
// its sequence, the fields before it read.
func TestHEVCSPSCutInItsScalingLists(t *testing.T) {
	at := 0
	whole := hevcSPSBits(hevcSPSParts{scaling: func(w *spsBits) {
		at = len(w.b)
		hevcScaling(w)
	}})
	for _, cut := range [][]byte{nil, whole.b[:at], whole.b[:at+20]} {
		for _, bounded := range []bool{false, true} {
			s := ParseHEVCSPS(cut, bounded)
			if s.Failed == 0 || s.SetsRead || s.VUI {
				t.Errorf("%d bytes, bounded %v: read whole: %+v", len(cut), bounded, s)
			}
			if len(cut) > 0 && (s.Failed != HEVCSequence || !s.Through(HEVCTransform) || s.PicWidth != 1920) {
				t.Errorf("%d bytes, bounded %v: failed at %d, want %d with the fields before it read", len(cut), bounded, s.Failed, HEVCSequence)
			}
		}
	}
}

// hevcSets writes three short-term sets: one coded, of a picture before and one after, one predicted from it one
// picture later, and an empty one.
func hevcSets(w *spsBits) {
	w.ue(3)
	w.ue(1) // num_negative_pics
	w.ue(1) // num_positive_pics
	w.ue(0)
	w.u(1, 1)
	w.ue(0)
	w.u(1, 1)
	w.u(1, 1) // inter_ref_pic_set_prediction_flag
	w.u(1, 0) // delta_rps_sign
	w.ue(0)   // abs_delta_rps_minus1
	w.u(1, 1) // used
	w.u(2, 1) // not used, kept
	w.u(2, 0) // not used, dropped
	w.u(1, 0)
	w.ue(0)
	w.ue(0)
}

// TestHEVCSPSReadsItsReferenceSets: the short-term sets, a predicted one included, and the long-term pictures are
// read as 7.4.8 derives them, and the fields after them as coded.
func TestHEVCSPSReadsItsReferenceSets(t *testing.T) {
	longTerm := func(w *spsBits) {
		w.ue(2)
		w.u(8, 0x21)
		w.u(1, 1)
		w.u(8, 0x42)
		w.u(1, 0)
	}
	want := []STRPS{
		{S0: []int32{-1}, S1: []int32{1}, Used0: []bool{true}, Used1: []bool{true}},
		{S1: []int32{2}, Used1: []bool{false}},
		{},
	}
	for _, bounded := range []bool{false, true} {
		s := ParseHEVCSPS(hevcSPSBits(hevcSPSParts{sets: hevcSets, longTerm: longTerm}).rbsp(), bounded)
		if !hevcRead(s) || !s.SetsRead || !s.TemporalMVP || !s.LongTermRefs || !reflect.DeepEqual(s.LongTermUsed, []bool{true, false}) {
			t.Errorf("bounded %v: %+v", bounded, s)
		}
		if !reflect.DeepEqual(s.Sets, want) {
			t.Errorf("bounded %v: sets %+v, want %+v", bounded, s.Sets, want)
		}
	}
}

// TestHEVCSPSRefusesReferenceSetsOutOfBounds: more than 64 sets, more than 16 pictures on a side of one and more
// than 32 long-term pictures fail the read in its sequence, with no VUI read from what follows.
func TestHEVCSPSRefusesReferenceSetsOutOfBounds(t *testing.T) {
	side := func(neg, pos uint32) func(w *spsBits) {
		return func(w *spsBits) {
			w.ue(1)
			w.ue(neg)
			w.ue(pos)
			for i := uint32(0); i < neg+pos; i++ {
				w.ue(0)
				w.u(1, 1)
			}
		}
	}
	cases := map[string]hevcSPSParts{
		"65 sets":               {sets: func(w *spsBits) { w.ue(65) }},
		"17 pictures before":    {sets: side(17, 0)},
		"17 pictures after":     {sets: side(0, 17)},
		"1025 pictures before":  {sets: func(w *spsBits) { w.ue(1); w.ue(1025); w.ue(0) }},
		"33 long-term pictures": {longTerm: func(w *spsBits) { w.ue(33) }},
	}
	for name, parts := range cases {
		for _, bounded := range []bool{false, true} {
			s := ParseHEVCSPS(hevcSPSBits(parts).rbsp(), bounded)
			if s.Failed != HEVCSequence || !s.Through(HEVCTransform) || s.SetsRead || s.VUI || s.TimingInfo {
				t.Errorf("%s, bounded %v: failed at %d, sets read %v, VUI %v: want a failed sequence", name, bounded, s.Failed, s.SetsRead, s.VUI)
			}
		}
	}
	for _, bounded := range []bool{false, true} {
		if s := ParseHEVCSPS(hevcSPSBits(hevcSPSParts{sets: side(16, 16)}).rbsp(), bounded); !hevcRead(s) || !s.SetsRead || s.Sets[0].NumDeltaPocs() != 32 {
			t.Errorf("16 pictures a side, bounded %v: %+v", bounded, s)
		}
	}
}

// TestHEVCSPSPassesItsSubLayers: the profile and level of the sub-layers a profile_tier_level carries are passed
// over, each by the flags that say it is there, and the fields after them read as coded.
func TestHEVCSPSPassesItsSubLayers(t *testing.T) {
	layers := func(present [][2]uint32) func(w *spsBits) {
		return func(w *spsBits) {
			for _, p := range present {
				w.u(1, p[0])
				w.u(1, p[1])
			}
			w.u(2*(8-len(present)), 0)
			for _, p := range present {
				if p[0] == 1 {
					w.u(32, 0xFFFFFFFF)
					w.u(32, 0xFFFFFFFF)
					w.u(24, 0xFFFFFF)
				}
				if p[1] == 1 {
					w.u(8, 0xFF)
				}
			}
		}
	}
	for _, present := range [][][2]uint32{{{1, 1}, {0, 1}}, {{0, 0}}, {{1, 0}, {0, 0}, {1, 1}, {0, 1}, {1, 1}, {0, 0}}} {
		sub := uint32(len(present))
		for _, bounded := range []bool{false, true} {
			s := ParseHEVCSPS(hevcSPSBits(hevcSPSParts{subLayers: sub, subLayer: layers(present)}).rbsp(), bounded)
			if !hevcRead(s) || s.MaxSubLayersMinus1 != sub || s.GeneralProfileIDC != 1 || s.GeneralLevelIDC != 93 ||
				s.GeneralProfileCompatibility != 0x60000000 || len(s.SubLayerReorderPics) != int(sub)+1 || s.MaxNumReorderPics != sub+1 {
				t.Errorf("sub-layers %v, bounded %v: %+v", present, bounded, s)
			}
		}
	}
}

// FuzzParseSPS: neither parser panics nor reads past its bounds on any bytes, a failed read names its stage, and a
// read the bounds let through whole is the unbounded one.
func FuzzParseSPS(f *testing.F) {
	for _, hevc := range []bool{false, true} {
		for _, nal := range h26xtest.SPS(f, "../../testdata", hevc) {
			header := 1
			if hevc {
				header = 2
			}
			rbsp := RBSP(nal[header:])
			f.Add(rbsp, hevc, false)
			f.Add(rbsp, hevc, true)
		}
	}
	f.Add(avcSPSBits(3, avcLists(12)).rbsp(), false, true)
	f.Add(hevcSPSBits(hevcSPSParts{scaling: hevcScaling, sets: hevcSets}).rbsp(), true, true)
	f.Add(hevcSPSBits(hevcSPSParts{subLayers: 2, sets: func(w *spsBits) { w.ue(65) }}).rbsp(), true, false)
	f.Fuzz(func(t *testing.T, rbsp []byte, hevc, bounded bool) {
		if len(rbsp) > 4096 {
			return
		}
		if hevc {
			s := ParseHEVCSPS(rbsp, bounded)
			if s.Failed > HEVCTiming || s.Through(HEVCTiming) != (s.Failed == 0) {
				t.Fatalf("failed stage %d", s.Failed)
			}
			if len(s.Sets) > 64 || len(s.LongTermUsed) > 32 || len(s.SubLayerReorderPics) > 8 {
				t.Fatalf("%d sets, %d long-term pictures, %d sub-layers", len(s.Sets), len(s.LongTermUsed), len(s.SubLayerReorderPics))
			}
			for _, set := range s.Sets {
				if set.NumDeltaPocs() > 32 || len(set.S0) != len(set.Used0) || len(set.S1) != len(set.Used1) {
					t.Fatalf("set %+v", set)
				}
			}
			if (s.VUI || s.TimingInfo) && !s.Through(HEVCSequence) {
				t.Fatalf("a VUI read after a sequence that failed at stage %d", s.Failed)
			}
			if bounded && s.Failed == 0 {
				if s.ID > 15 || s.ChromaFormatIDC > 3 || s.PicWidth > 1<<16 || s.PicHeight > 1<<16 || s.BitDepthLumaMinus8 > 8 ||
					s.BitDepthChromaMinus8 > 8 || s.Log2MaxPicOrderCntLsbMinus4 > 12 || s.Log2MinLumaCodingBlockSizeMinus3 > 3 ||
					s.Log2DiffMaxMinLumaCodingBlockSize > 3 {
					t.Fatalf("out of the bounds: %+v", s)
				}
				if loose := ParseHEVCSPS(rbsp, false); !reflect.DeepEqual(s, loose) {
					t.Fatalf("bounded and unbounded differ:\n%+v\n%+v", s, loose)
				}
			}
			return
		}
		s := ParseAVCSPS(rbsp, bounded)
		if s.Failed > AVCEnd || s.Through(AVCEnd) != (s.Failed == 0) {
			t.Fatalf("failed stage %d", s.Failed)
		}
		if s.CpbRemovalDelayLength > 32 || s.DpbOutputDelayLength > 32 {
			t.Fatalf("delay widths %d and %d", s.CpbRemovalDelayLength, s.DpbOutputDelayLength)
		}
		if bounded && s.Failed == 0 {
			if s.ID > 31 || s.ChromaFormatIDC > 3 || s.BitDepthLumaMinus8 > 6 || s.BitDepthChromaMinus8 > 6 || s.Log2MaxFrameNumMinus4 > 12 ||
				s.PicOrderCntType > 2 || s.Log2MaxPicOrderCntLsbMinus4 > 12 || len(s.OffsetForRefFrame) > 255 ||
				s.PicWidthInMbsMinus1 > 1<<16 || s.PicHeightInMapUnitsMinus1 > 1<<16 {
				t.Fatalf("out of the bounds: %+v", s)
			}
			if loose := ParseAVCSPS(rbsp, false); !reflect.DeepEqual(s, loose) {
				t.Fatalf("bounded and unbounded differ:\n%+v\n%+v", s, loose)
			}
		}
	})
}
