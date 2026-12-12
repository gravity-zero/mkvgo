package elementary

// The HEVC SPS reader as it stood before it moved to internal/codec/h26x, kept verbatim but for its names as the
// oracle TestHEVCSPSMatchesOracle holds the new one to.

import (
	"errors"

	"github.com/gravity-zero/mkvgo/internal/codec/bits"
)

var oracleErrHEVCSPS = h26xShort("its SPS cannot be read")

// hevcSkipPTL skips a profile_tier_level past its general part for maxSub sub-layers.
func oracleHEVCSkipSubLayers(r *bits.Reader, maxSub uint32) {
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

// oracleParseHEVCSPS reads an SPS RBSP (the 2-byte NAL header left out) through its VUI timing.
func oracleParseHEVCSPS(rbsp []byte) (*hevcSPS, error) {
	r := &bits.Reader{Data: rbsp}
	s := &hevcSPS{}
	s.vps = r.U(4)
	s.maxSub = r.U(3)
	s.nesting = r.Flag()
	if s.maxSub > 6 || len(rbsp) < 13 {
		return nil, oracleErrHEVCSPS
	}
	s.ptl = append([]byte(nil), rbsp[1:13]...)
	r.U(32)
	r.U(32)
	r.U(32)
	oracleHEVCSkipSubLayers(r, s.maxSub)
	s.id = r.UEMax(15)
	s.chroma = r.UEMax(3)
	if s.chroma == 3 {
		s.sepColour = r.Flag()
	}
	s.picWidth, s.picHeight = r.UEMax(1<<16), r.UEMax(1<<16)
	s.width, s.height = s.picWidth, s.picHeight
	if r.Flag() { // conformance_window_flag, counted in chroma units
		cx, cy := uint64(2), uint64(2)
		switch {
		case s.chroma == 0 || s.sepColour || s.chroma == 3:
			cx, cy = 1, 1
		case s.chroma == 2:
			cy = 1
		}
		l, rt, t, b := r.UE(), r.UE(), r.UE(), r.UE()
		cw, ch := cx*(uint64(l)+uint64(rt)), cy*(uint64(t)+uint64(b))
		if cw >= uint64(s.width) || ch >= uint64(s.height) {
			return nil, errors.New("its SPS crops away the whole picture")
		}
		s.width, s.height = s.width-uint32(cw), s.height-uint32(ch)
	}
	s.depthY, s.depthC = r.UEMax(8)+8, r.UEMax(8)+8
	s.log2MaxPOCLsb = int(r.UEMax(12)) + 4
	from := s.maxSub
	if r.Flag() { // sps_sub_layer_ordering_info_present_flag
		from = 0
	}
	for i := from; i <= s.maxSub && !r.Err; i++ {
		r.UE()                  // sps_max_dec_pic_buffering_minus1
		s.reorder = int(r.UE()) // sps_max_num_reorder_pics
		r.UE()                  // sps_max_latency_increase_plus1
	}
	minCb := int(r.UEMax(3)) + 3
	ctb := minCb + int(r.UEMax(3))
	r.UE() // log2_min_luma_transform_block_size_minus2
	r.UE() // log2_diff_max_min_luma_transform_block_size
	r.UE() // max_transform_hierarchy_depth_inter
	r.UE() // max_transform_hierarchy_depth_intra
	if r.Err || ctb > 6 || s.picWidth == 0 || s.picHeight == 0 {
		return nil, oracleErrHEVCSPS
	}
	size := uint32(1) << ctb
	ctbs := uint64((s.picWidth+size-1)/size) * uint64((s.picHeight+size-1)/size)
	for ctbs > 1<<s.sliceAddrBits {
		s.sliceAddrBits++
	}
	if r.Flag() { // scaling_list_enabled_flag
		if present := r.Flag(); present { // sps_scaling_list_data_present_flag
			oracleHEVCSkipScalingLists(r)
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
	oracleHEVCSkipShortTermRPS(r, r.UEMax(64))
	if r.Flag() { // long_term_ref_pics_present_flag
		for n := r.UEMax(32); n > 0 && !r.Err; n-- {
			r.U(s.log2MaxPOCLsb)
			r.U(1)
		}
	}
	r.U(1) // sps_temporal_mvp_enabled_flag
	r.U(1) // strong_intra_smoothing_enabled_flag
	if r.Err {
		return nil, oracleErrHEVCSPS
	}
	if r.Flag() { // vui_parameters_present_flag
		oracleParseHEVCVUI(r, s)
	}
	return s, nil
}

func oracleHEVCSkipScalingLists(r *bits.Reader) {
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

func oracleHEVCSkipShortTermRPS(r *bits.Reader, num uint32) {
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

// oracleParseHEVCVUI reads the VUI through its timing: field_seq_flag and the picture clock. A VUI cut short keeps what
// came before.
func oracleParseHEVCVUI(r *bits.Reader, s *hevcSPS) {
	if r.Flag() { // aspect_ratio_info_present_flag
		if r.U(8) == 255 {
			r.U(32)
		}
	}
	if r.Flag() { // overscan_info_present_flag
		r.U(1)
	}
	if r.Flag() { // video_signal_type_present_flag
		r.U(4)
		if r.Flag() {
			r.U(24)
		}
	}
	if r.Flag() { // chroma_loc_info_present_flag
		r.UE()
		r.UE()
	}
	r.U(1) // neutral_chroma_indication_flag
	fieldSeq := r.Flag()
	r.U(1)        // frame_field_info_present_flag
	if r.Flag() { // default_display_window_flag
		r.UE()
		r.UE()
		r.UE()
		r.UE()
	}
	if r.Err {
		return
	}
	s.fieldSeq = fieldSeq
	if r.Flag() { // vui_timing_info_present_flag
		units, scale := r.U(32), r.U(32)
		if !r.Err && units > 0 && scale > 0 {
			s.timing, s.units, s.scale = true, units, scale
		}
	}
}
