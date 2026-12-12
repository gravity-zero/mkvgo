package h26x

import "github.com/gravity-zero/mkvgo/internal/codec/bits"

// HEVCStage is a run of HEVC SPS fields, ending where a caller checks whether the read so far failed.
type HEVCStage uint8

const (
	// HEVCBitDepth runs from sps_video_parameter_set_id through bit_depth_luma_minus8.
	HEVCBitDepth HEVCStage = iota + 1
	// HEVCCodingBlock runs through log2_diff_max_min_luma_coding_block_size.
	HEVCCodingBlock
	// HEVCTransform runs through max_transform_hierarchy_depth_intra.
	HEVCTransform
	// HEVCSequence runs through strong_intra_smoothing_enabled_flag; vui_parameters_present_flag is read only after
	// a sequence read whole.
	HEVCSequence
	// HEVCAspect runs through the VUI's aspect ratio.
	HEVCAspect
	// HEVCColour runs through the VUI's video signal type.
	HEVCColour
	// HEVCFieldInfo runs through frame_field_info_present_flag.
	HEVCFieldInfo
	// HEVCDisplay runs through the VUI's default display window.
	HEVCDisplay
	// HEVCTiming runs through vui_time_scale, the last field read.
	HEVCTiming
)

// HEVCSPS is an HEVC sequence parameter set (7.3.2.2.1) read through its VUI timing (E.2.1). Each field holds what
// the read gave it, a failed read included; a field the SPS does not carry is 0.
type HEVCSPS struct {
	VPSID, MaxSubLayersMinus1         uint32
	TemporalIDNesting                 bool
	GeneralProfileIDC                 uint32
	GeneralProfileCompatibility       uint32
	GeneralLevelIDC                   uint32
	ID                                uint32
	ChromaFormatIDC                   uint32
	SeparateColourPlane               bool
	PicWidth, PicHeight               uint32
	ConformanceWindow                 bool
	ConfLeft, ConfRight               uint32
	ConfTop, ConfBottom               uint32
	BitDepthLumaMinus8                uint32
	BitDepthChromaMinus8              uint32
	Log2MaxPicOrderCntLsbMinus4       uint32
	MaxNumReorderPics                 uint32 // of the last sub-layer read
	SubLayerReorderPics               []uint32
	SAO                               bool
	Log2MinLumaCodingBlockSizeMinus3  uint32
	Log2DiffMaxMinLumaCodingBlockSize uint32
	VUI                               bool
	AspectRatioIDC                    uint32 // 0 when the VUI states none
	SARWidth, SARHeight               uint32 // of an EXTENDED_SAR
	VideoSignalType                   bool
	FullRange                         bool
	ColourDescription                 bool
	ColourPrimaries                   uint32
	TransferCharacteristics           uint32
	MatrixCoefficients                uint32
	FieldSeq, FrameFieldInfo          bool
	TimingInfo                        bool
	NumUnitsInTick, TimeScale         uint32
	// Sets, LongTermRefs, LongTermUsed and TemporalMVP are what a slice header needs of the fields from the
	// short-term reference picture sets on, read as 7.4.8 derives the sets; SetsRead is whether that read, and
	// every field before it, came through whole. The fields after the sets are placed by counting them instead, as
	// every reader of the VUI had them, the two differing on a set that predicts a delta of zero.
	Sets         []STRPS
	LongTermRefs bool
	LongTermUsed []bool
	TemporalMVP  bool
	SetsRead     bool
	// Failed is the first stage the read failed in, 0 when it never did; a failed read is never undone.
	Failed HEVCStage
}

// STRPS is a short-term reference picture set (7.4.8): the delta POCs before (S0) and after (S1) the picture, and
// which of them it uses.
type STRPS struct {
	S0, S1       []int32
	Used0, Used1 []bool
}

// NumDeltaPocs is the number of pictures in the set.
func (r STRPS) NumDeltaPocs() int { return len(r.S0) + len(r.S1) }

// SetReader is the bit source ParseSTRPS reads a set from: an SPS's or a slice header's.
type SetReader interface {
	Flag() bool
	UE() uint32
	UEMax(max uint32) uint32
	Failed() bool
}

type spsSets struct{ *bits.Reader }

func (r spsSets) Failed() bool { return r.Err }

// ParseSTRPS reads st_ref_pic_set(idx) (7.3.7) against the sets before it; idx == num is a slice header's own set.
// It reports false for a set out of the syntax's bounds or cut short.
func ParseSTRPS(r SetReader, sets []STRPS, idx, num int) (STRPS, bool) {
	var out STRPS
	if idx != 0 && r.Flag() { // inter_ref_pic_set_prediction_flag
		delta := 1
		if idx == num {
			d := r.UE() // delta_idx_minus1, kept unsigned: int(d)+1 went negative on 32 bits
			if d >= uint32(idx) {
				return out, false
			}
			delta = int(d) + 1
		}
		ref := sets[idx-delta]
		sign := r.Flag()
		abs := int32(r.UEMax(1<<15-1)) + 1 // abs_delta_rps_minus1, in 0..2^15-1
		if r.Failed() || abs > 1<<15 {
			return out, false
		}
		deltaRps := abs
		if sign {
			deltaRps = -abs
		}
		n := ref.NumDeltaPocs()
		used := make([]bool, n+1)
		use := make([]bool, n+1)
		for j := 0; j <= n; j++ {
			used[j] = r.Flag()
			use[j] = true
			if !used[j] {
				use[j] = r.Flag()
			}
		}
		neg := len(ref.S0)
		for j := len(ref.S1) - 1; j >= 0; j-- {
			if d := ref.S1[j] + deltaRps; d < 0 && use[neg+j] {
				out.S0, out.Used0 = append(out.S0, d), append(out.Used0, used[neg+j])
			}
		}
		if deltaRps < 0 && use[n] {
			out.S0, out.Used0 = append(out.S0, deltaRps), append(out.Used0, used[n])
		}
		for j := 0; j < neg; j++ {
			if d := ref.S0[j] + deltaRps; d < 0 && use[j] {
				out.S0, out.Used0 = append(out.S0, d), append(out.Used0, used[j])
			}
		}
		for j := neg - 1; j >= 0; j-- {
			if d := ref.S0[j] + deltaRps; d > 0 && use[j] {
				out.S1, out.Used1 = append(out.S1, d), append(out.Used1, used[j])
			}
		}
		if deltaRps > 0 && use[n] {
			out.S1, out.Used1 = append(out.S1, deltaRps), append(out.Used1, used[n])
		}
		for j := 0; j < len(ref.S1); j++ {
			if d := ref.S1[j] + deltaRps; d > 0 && use[neg+j] {
				out.S1, out.Used1 = append(out.S1, d), append(out.Used1, used[neg+j])
			}
		}
		return out, !r.Failed() && out.NumDeltaPocs() <= 32
	}
	neg, pos := r.UE(), r.UE()
	if neg > 16 || pos > 16 {
		return out, false
	}
	var poc int32
	for j := uint32(0); j < neg; j++ {
		poc -= int32(r.UEMax(1<<15-1)) + 1 // delta_poc_s0_minus1
		out.S0, out.Used0 = append(out.S0, poc), append(out.Used0, r.Flag())
	}
	poc = 0
	for j := uint32(0); j < pos; j++ {
		poc += int32(r.UEMax(1<<15-1)) + 1 // delta_poc_s1_minus1
		out.S1, out.Used1 = append(out.S1, poc), append(out.Used1, r.Flag())
	}
	return out, !r.Failed()
}

// readSets reads, on r, the short-term sets, the long-term pictures and sps_temporal_mvp_enabled_flag for a slice
// header.
func (s *HEVCSPS) readSets(r *bits.Reader) {
	n := r.UE() // num_short_term_ref_pic_sets
	if r.Err || n > 64 {
		return
	}
	for i := 0; i < int(n); i++ {
		set, ok := ParseSTRPS(spsSets{r}, s.Sets, i, int(n))
		if !ok {
			return
		}
		s.Sets = append(s.Sets, set)
	}
	if s.LongTermRefs = r.Flag(); s.LongTermRefs {
		lt := r.UE()
		if lt > 32 {
			return
		}
		for i := uint32(0); i < lt && !r.Err; i++ {
			r.U(int(s.Log2MaxPicOrderCntLsbMinus4) + 4)
			s.LongTermUsed = append(s.LongTermUsed, r.Flag())
		}
	}
	s.TemporalMVP = r.Flag()
	s.SetsRead = !r.Err
}

// Through reports whether every field up to the end of stage st read without failing.
func (s *HEVCSPS) Through(st HEVCStage) bool { return s.Failed == 0 || s.Failed > st }

// SkipSubLayers skips a profile_tier_level (7.3.3) past its general part for maxSub sub-layers.
func SkipSubLayers(r *bits.Reader, maxSub uint32) {
	prof := make([]bool, maxSub)
	lvl := make([]bool, maxSub)
	for i := range prof {
		prof[i], lvl[i] = r.Flag(), r.Flag()
	}
	if maxSub > 0 {
		r.U(2 * (8 - int(maxSub)))
	}
	for i := range prof {
		if prof[i] {
			r.U(32)
			r.U(32)
			r.U(24)
		}
		if lvl[i] {
			r.U(8)
		}
	}
}

// ParseHEVCSPS reads an HEVC SPS RBSP, the 2-byte NAL header left out. bounded reads each id and size through the
// bound the syntax gives it, a larger value failing the read and yielding 0; unbounded reads them as coded. The
// counts that size a loop past the coding block sizes are bounded either way.
func ParseHEVCSPS(rbsp []byte, bounded bool) HEVCSPS {
	r := &bits.Reader{Data: rbsp}
	ue := func(max uint32) uint32 {
		if bounded {
			return r.UEMax(max)
		}
		return r.UE()
	}
	var s HEVCSPS
	stage := func(st HEVCStage) {
		if r.Err && s.Failed == 0 {
			s.Failed = st
		}
	}
	s.VPSID, s.MaxSubLayersMinus1, s.TemporalIDNesting = r.U(4), r.U(3), r.Flag()
	head, compat := r.U(32), r.U(32) // general profile_tier_level
	s.GeneralProfileIDC, s.GeneralProfileCompatibility = head>>24&0x1F, head<<8|compat>>24
	r.U(24)
	s.GeneralLevelIDC = r.U(8)
	SkipSubLayers(r, s.MaxSubLayersMinus1)
	s.ID = ue(15)
	s.ChromaFormatIDC = ue(3)
	if s.ChromaFormatIDC == 3 {
		s.SeparateColourPlane = r.Flag()
	}
	s.PicWidth, s.PicHeight = ue(1<<16), ue(1<<16)
	if s.ConformanceWindow = r.Flag(); s.ConformanceWindow {
		s.ConfLeft, s.ConfRight, s.ConfTop, s.ConfBottom = r.UE(), r.UE(), r.UE(), r.UE()
	}
	s.BitDepthLumaMinus8 = ue(8)
	stage(HEVCBitDepth)
	s.BitDepthChromaMinus8 = ue(8)
	s.Log2MaxPicOrderCntLsbMinus4 = ue(12)
	from := s.MaxSubLayersMinus1
	if r.Flag() { // sps_sub_layer_ordering_info_present_flag
		from = 0
	}
	for i := from; i <= s.MaxSubLayersMinus1 && !r.Err; i++ {
		r.UE() // sps_max_dec_pic_buffering_minus1
		s.MaxNumReorderPics = r.UE()
		s.SubLayerReorderPics = append(s.SubLayerReorderPics, s.MaxNumReorderPics)
		r.UE() // sps_max_latency_increase_plus1
	}
	s.Log2MinLumaCodingBlockSizeMinus3 = ue(3)
	s.Log2DiffMaxMinLumaCodingBlockSize = ue(3)
	stage(HEVCCodingBlock)
	r.UE() // log2_min_luma_transform_block_size_minus2
	r.UE() // log2_diff_max_min_luma_transform_block_size
	r.UE() // max_transform_hierarchy_depth_inter
	r.UE() // max_transform_hierarchy_depth_intra
	stage(HEVCTransform)
	if r.Flag() { // scaling_list_enabled_flag
		if r.Flag() { // sps_scaling_list_data_present_flag
			skipHEVCScalingLists(r)
		}
	}
	r.U(1) // amp_enabled_flag
	s.SAO = r.Flag()
	if r.Flag() { // pcm_enabled_flag
		r.U(8)
		r.UE()
		r.UE()
		r.U(1)
	}
	sets := *r
	s.readSets(&sets)
	skipHEVCShortTermRPS(r, r.UEMax(64))
	if r.Flag() { // long_term_ref_pics_present_flag
		for n := r.UEMax(32); n > 0 && !r.Err; n-- {
			r.U(int(s.Log2MaxPicOrderCntLsbMinus4) + 4)
			r.U(1)
		}
	}
	r.U(1) // sps_temporal_mvp_enabled_flag
	r.U(1) // strong_intra_smoothing_enabled_flag
	stage(HEVCSequence)
	if !r.Err {
		s.VUI = r.Flag()
	}
	if s.VUI {
		readHEVCVUI(r, &s, stage)
	}
	stage(HEVCTiming)
	return s
}

// skipHEVCScalingLists skips scaling_list_data() (7.3.4).
func skipHEVCScalingLists(r *bits.Reader) {
	for size := 0; size < 4; size++ {
		step := 1
		if size == 3 {
			step = 3
		}
		for m := 0; m < 6 && !r.Err; m += step {
			if !r.Flag() { // scaling_list_pred_mode_flag
				r.UE()
				continue
			}
			coefs := min(64, 1<<(4+size<<1))
			if size > 1 {
				r.SE()
			}
			for i := 0; i < coefs && !r.Err; i++ {
				r.SE()
			}
		}
	}
}

// skipHEVCShortTermRPS skips num st_ref_pic_set() (7.3.7).
func skipHEVCShortTermRPS(r *bits.Reader, num uint32) {
	deltas := make([]uint32, num)
	for i := uint32(0); i < num && !r.Err; i++ {
		if i != 0 && r.Flag() { // inter_ref_pic_set_prediction_flag
			r.U(1)
			r.UE()
			var keep uint32
			for j := uint32(0); j <= deltas[i-1] && !r.Err; j++ {
				used := r.Flag() // used_by_curr_pic_flag, else use_delta_flag
				if used || r.Flag() {
					keep++
				}
			}
			deltas[i] = keep
			continue
		}
		neg, pos := r.UEMax(16), r.UEMax(16)
		deltas[i] = neg + pos
		for j := uint32(0); j < neg+pos && !r.Err; j++ {
			r.UE()
			r.U(1)
		}
	}
}

// readHEVCVUI reads the VUI (E.2.1) through its timing.
func readHEVCVUI(r *bits.Reader, s *HEVCSPS, stage func(HEVCStage)) {
	if r.Flag() { // aspect_ratio_info_present_flag
		if s.AspectRatioIDC = r.U(8); s.AspectRatioIDC == 255 { // EXTENDED_SAR
			s.SARWidth, s.SARHeight = r.U(16), r.U(16)
		}
	}
	stage(HEVCAspect)
	if r.Flag() { // overscan_info_present_flag
		r.U(1)
	}
	if s.VideoSignalType = r.Flag(); s.VideoSignalType {
		r.U(3) // video_format
		s.FullRange = r.Flag()
		if s.ColourDescription = r.Flag(); s.ColourDescription {
			s.ColourPrimaries, s.TransferCharacteristics, s.MatrixCoefficients = r.U(8), r.U(8), r.U(8)
		}
	}
	stage(HEVCColour)
	if r.Flag() { // chroma_loc_info_present_flag
		r.UE()
		r.UE()
	}
	r.U(1) // neutral_chroma_indication_flag
	s.FieldSeq, s.FrameFieldInfo = r.Flag(), r.Flag()
	stage(HEVCFieldInfo)
	if r.Flag() { // default_display_window_flag
		r.UE()
		r.UE()
		r.UE()
		r.UE()
	}
	stage(HEVCDisplay)
	if r.Err {
		return
	}
	if s.TimingInfo = r.Flag(); s.TimingInfo {
		s.NumUnitsInTick, s.TimeScale = r.U(32), r.U(32)
	}
}
