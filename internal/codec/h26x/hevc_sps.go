package h26x

import "github.com/gravity-zero/mkvgo/internal/codec/bits"

// HEVCStage is a run of HEVC SPS fields, ending where a caller checks whether the read so far failed.
type HEVCStage uint8

const (
	// HEVCCodingBlock runs from sps_video_parameter_set_id through log2_diff_max_min_luma_coding_block_size.
	HEVCCodingBlock HEVCStage = iota + 1
	// HEVCTransform runs through max_transform_hierarchy_depth_intra.
	HEVCTransform
	// HEVCSequence runs through strong_intra_smoothing_enabled_flag; vui_parameters_present_flag is read only after
	// a sequence read whole.
	HEVCSequence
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
	Log2MinLumaCodingBlockSizeMinus3  uint32
	Log2DiffMaxMinLumaCodingBlockSize uint32
	VUI                               bool
	FieldSeq                          bool
	TimingInfo                        bool
	NumUnitsInTick, TimeScale         uint32
	// Failed is the first stage the read failed in, 0 when it never did; a failed read is never undone.
	Failed HEVCStage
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
	r.U(32) // general profile_tier_level
	r.U(32)
	r.U(32)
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
	s.BitDepthLumaMinus8, s.BitDepthChromaMinus8 = ue(8), ue(8)
	s.Log2MaxPicOrderCntLsbMinus4 = ue(12)
	from := s.MaxSubLayersMinus1
	if r.Flag() { // sps_sub_layer_ordering_info_present_flag
		from = 0
	}
	for i := from; i <= s.MaxSubLayersMinus1 && !r.Err; i++ {
		r.UE() // sps_max_dec_pic_buffering_minus1
		s.MaxNumReorderPics = r.UE()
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
	r.U(1)        // amp_enabled_flag
	r.U(1)        // sample_adaptive_offset_enabled_flag
	if r.Flag() { // pcm_enabled_flag
		r.U(8)
		r.UE()
		r.UE()
		r.U(1)
	}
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
		if r.U(8) == 255 { // EXTENDED_SAR
			r.U(32)
		}
	}
	if r.Flag() { // overscan_info_present_flag
		r.U(1)
	}
	if r.Flag() { // video_signal_type_present_flag
		r.U(4)
		if r.Flag() { // colour_description_present_flag
			r.U(24)
		}
	}
	if r.Flag() { // chroma_loc_info_present_flag
		r.UE()
		r.UE()
	}
	r.U(1) // neutral_chroma_indication_flag
	s.FieldSeq = r.Flag()
	r.U(1)        // frame_field_info_present_flag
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
