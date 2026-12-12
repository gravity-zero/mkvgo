package reader

// The H.264 and HEVC SPS parsers this package had before it read them through internal/codec/h26x, and the bit
// reader they read with, kept as they were: sps_diff_test.go holds the shared parser to them.

type oracleBitReader struct {
	data []byte
	pos  int // bit position
	err  bool
}

func (r *oracleBitReader) bit() uint32 {
	if r.pos >= len(r.data)*8 {
		r.err = true
		return 0
	}
	b := r.data[r.pos>>3]
	v := uint32((b >> (7 - uint(r.pos&7))) & 1)
	r.pos++
	return v
}

func (r *oracleBitReader) bits(n int) uint32 {
	// A value never needs more than 32 bits; a larger n only ever comes from a
	// forged length field, where looping n times would hang. Reject it.
	if n < 0 || n > 32 {
		r.err = true
		return 0
	}
	var v uint32
	for i := 0; i < n; i++ {
		v = (v << 1) | r.bit()
	}
	return v
}

func (r *oracleBitReader) ue() uint32 {
	zeros := 0
	for r.bit() == 0 {
		if r.err {
			return 0
		}
		zeros++
		if zeros > 31 { // malformed: bail
			r.err = true
			return 0
		}
	}
	if zeros == 0 {
		return 0
	}
	return (1 << uint(zeros)) - 1 + r.bits(zeros)
}

func (r *oracleBitReader) ueMax(max uint32) uint32 {
	v := r.ue()
	if v > max {
		r.err = true
		return 0
	}
	return v
}

func (r *oracleBitReader) se() int32 {
	k := r.ue()
	if k&1 == 1 {
		return int32((k + 1) / 2)
	}
	return -int32(k / 2)
}

func oracleParseAVCSPS(rbsp []byte) *bitstreamColour {
	r := &oracleBitReader{data: rbsp}
	bc := &bitstreamColour{}
	profileIDC := r.bits(8)
	constraints := r.bits(8)       // constraint_set0..5 flags (bits 7..2) + reserved
	bc.level = avcLevel(r.bits(8)) // level_idc (conventional level)
	bc.avc.id = r.ue()             // seq_parameter_set_id
	bc.profile = avcProfileName(profileIDC, constraints)

	bc.chroma = u16p(1) // Baseline/Main/Extended are always 4:2:0

	high := false
	switch profileIDC {
	case 100, 110, 122, 244, 44, 83, 86, 118, 128, 138, 139, 134, 135:
		high = true
	}
	if high {
		cf := r.ue() // chroma_format_idc
		if cf <= 3 {
			bc.chroma = u16p(uint16(cf))
		}
		if cf == 3 {
			bc.avc.separatePlanes = r.bit() == 1
		}
		bdl := r.ue() // bit_depth_luma_minus8
		r.ue()        // bit_depth_chroma_minus8
		bc.bitDepth = validBitDepth(bdl + 8)
		r.bit() // qpprime_y_zero_transform_bypass_flag
		if r.bit() == 1 {
			n := 8
			if cf == 3 {
				n = 12
			}
			for i := 0; i < n; i++ {
				if r.bit() == 1 {
					size := 16
					if i >= 6 {
						size = 64
					}
					oracleSkipAVCScalingList(r, size)
				}
			}
		}
	}
	bc.avc.frameNumBits = int(r.ue()) + 4 // log2_max_frame_num_minus4; the slice side bounds it
	pocType := r.ue()
	bc.avc.pocType = int(pocType)
	switch pocType {
	case 0:
		bc.avc.pocLsbBits = int(r.ue()) + 4 // log2_max_pic_order_cnt_lsb_minus4
	case 1:
		bc.avc.deltaAlwaysZero = r.bit() == 1
		r.se() // offset_for_non_ref_pic
		bc.avc.offsetTopBottom = r.se()
		for n := r.ueMax(255); n > 0; n-- {
			r.se() // num_ref_frames_in_pic_order_cnt_cycle (≤255)
		}
	}
	r.ue()                       // max_num_ref_frames
	r.bit()                      // gaps_in_frame_num_value_allowed_flag
	widthMbs := r.ue() + 1       // pic_width_in_mbs_minus1
	heightMapUnits := r.ue() + 1 // pic_height_in_map_units_minus1
	frameMbsOnly := r.bit() == 1 // 1 → progressive
	if frameMbsOnly {
		bc.scanType = "progressive"
	} else {
		bc.avc.fieldCoding = true // allowed only: the slices say whether a picture is a field
		bc.avc.mbaff = r.bit() == 1
	}
	r.bit() // direct_8x8_inference_flag
	heightUnits := uint32(2)
	if frameMbsOnly {
		heightUnits = 1
	}
	bc.width, bc.height = widthMbs*16, heightUnits*heightMapUnits*16
	if r.bit() == 1 { // frame_cropping_flag: the crop is counted in chroma units
		left, right, top, bottom := r.ue(), r.ue(), r.ue(), r.ue()
		cropX, cropY := chromaSubsampling(bc.chroma)
		bc.width, bc.height = croppedPicture(bc.width, bc.height, cropX*(left+right), cropY*heightUnits*(top+bottom))
	}
	if r.bit() == 1 { // vui_parameters_present_flag
		oracleParseAVCVUI(r, bc)
	}
	// AVC colour and bit depth come from the bitstream itself, so a parse error
	// makes the whole result untrustworthy - discard it and fall back to nil.
	if r.err || !bc.nonEmpty() {
		return nil
	}
	return bc
}

func oracleParseAVCVUI(r *oracleBitReader, bc *bitstreamColour) {
	if r.bit() == 1 { // aspect_ratio_info_present_flag
		oracleReadVUIAspectRatio(r, bc)
	}
	if r.bit() == 1 { // overscan_info_present_flag
		r.bit()
	}
	if r.bit() == 1 { // video_signal_type_present_flag
		r.bits(3) // video_format
		full := r.bit()
		p, t, m := oracleReadColourDescription(r)
		if r.err {
			return // do not commit partially-read colour
		}
		bc.rng = spsRange(full == 1)
		bc.primaries, bc.transfer, bc.matrix = p, t, m
	}
	if !r.err {
		bc.determined = true // VUI colour signalling parsed (explicit, or confirmed unspecified)
	}
	oracleVuiTiming(*r, bc, false)
}

func oracleAvcVUIPicTiming(r *oracleBitReader, bc *bitstreamColour) {
	nal := r.bit() == 1
	if nal {
		bc.avc.cpbLen, bc.avc.dpbLen = oracleAvcHRDDelayLengths(r)
	}
	vcl := r.bit() == 1
	if vcl {
		c, d := oracleAvcHRDDelayLengths(r)
		if !nal {
			bc.avc.cpbLen, bc.avc.dpbLen = c, d
		}
	}
	if nal || vcl {
		r.bit() // low_delay_hrd_flag
	}
	ps := r.bit() == 1
	if !r.err {
		bc.avc.cpbDpbDelays = nal || vcl
		bc.avc.picStruct = ps
	}
}

func oracleAvcHRDDelayLengths(r *oracleBitReader) (cpb, dpb int) {
	n := r.ueMax(31) + 1 // cpb_cnt_minus1
	r.bits(8)            // bit_rate_scale, cpb_size_scale
	for i := uint32(0); i < n && !r.err; i++ {
		r.ue()  // bit_rate_value_minus1
		r.ue()  // cpb_size_value_minus1
		r.bit() // cbr_flag
	}
	r.bits(5) // initial_cpb_removal_delay_length_minus1
	cpb = int(r.bits(5)) + 1
	dpb = int(r.bits(5)) + 1
	r.bits(5) // time_offset_length
	return cpb, dpb
}

func oracleVuiTiming(r oracleBitReader, bc *bitstreamColour, hevc bool) {
	if r.err {
		return
	}
	if r.bit() == 1 { // chroma_loc_info_present_flag
		r.ue()
		r.ue()
	}
	if hevc {
		r.bit() // neutral_chroma_indication_flag
		fieldSeq, ffi := r.bit() == 1, r.bit() == 1
		if !r.err {
			bc.hevcFieldSeq, bc.hevcFrameFieldInfo = fieldSeq, ffi
		}
		if r.bit() == 1 { // default_display_window_flag
			r.ue()
			r.ue()
			r.ue()
			r.ue()
		}
	}
	if r.bit() == 1 { // timing_info_present_flag: an H.264 frame lasts 2 ticks, an HEVC picture 1
		units, scale := r.bits(32), r.bits(32)
		bc.fpsFixed = hevc || r.bit() == 1 // fixed_frame_rate_flag: without it an H.264 timing may be a mere clock
		if !r.err && units > 0 && scale > 0 {
			bc.fpsNum, bc.fpsDen = scale, units
			if !hevc {
				bc.fpsDen = 2 * units
			}
		}
	}
	if !hevc && !r.err {
		oracleAvcVUIPicTiming(&r, bc)
	}
}

func oracleReadVUIAspectRatio(r *oracleBitReader, bc *bitstreamColour) {
	idc := r.bits(8)
	switch {
	case idc == 255: // Extended_SAR
		w := r.bits(16)
		h := r.bits(16)
		if !r.err {
			bc.sarWidth, bc.sarHeight = w, h
		}
	case idc >= 1 && idc <= 16:
		bc.sarWidth = uint32(avcSAR[idc][0])
		bc.sarHeight = uint32(avcSAR[idc][1])
	}
}

func oracleReadColourDescription(r *oracleBitReader) (primaries, transfer, matrix *uint16) {
	if r.bit() != 1 { // colour_description_present_flag
		return nil, nil, nil
	}
	return cicpOrNil(r.bits(8)), cicpOrNil(r.bits(8)), cicpOrNil(r.bits(8))
}

func oracleSkipAVCScalingList(r *oracleBitReader, size int) {
	last, next := 8, 8
	for j := 0; j < size; j++ {
		if next != 0 {
			next = (last + int(r.se()) + 256) % 256
		}
		if next != 0 {
			last = next
		}
	}
}

// It reports whether its read failed, which the parser it was did not tell.
func oracleParseHEVCSPS(rbsp []byte, bc *bitstreamColour) (failed bool) {
	r := &oracleBitReader{data: rbsp}
	defer func() { failed = r.err }()
	r.bits(4) // sps_video_parameter_set_id
	maxSub := r.bits(3)
	r.bit() // sps_temporal_id_nesting_flag
	oracleSkipHEVCProfileTierLevel(r, maxSub, bc)
	r.ue() // sps_seq_parameter_set_id
	cf := r.ue()
	if cf <= 3 {
		bc.chroma = u16p(uint16(cf))
	}
	if cf == 3 {
		r.bit() // separate_colour_plane_flag
	}
	bc.width = r.ue()  // pic_width_in_luma_samples
	bc.height = r.ue() // pic_height_in_luma_samples
	if r.bit() == 1 {  // conformance_window_flag: the window is counted in chroma units
		left, right, top, bottom := r.ue(), r.ue(), r.ue(), r.ue()
		cropX, cropY := chromaSubsampling(bc.chroma)
		bc.width, bc.height = croppedPicture(bc.width, bc.height, cropX*(left+right), cropY*(top+bottom))
	}
	if d := r.ue(); !r.err { // bit_depth_luma_minus8: the stream's own, over the hvcC header's
		bc.bitDepth, bc.spsDepth = validBitDepth(d+8), true
	}
	r.ue() // bit_depth_chroma_minus8
	log2PocLsb := r.ue() + 4
	subOrdering := r.bit()
	start := maxSub
	if subOrdering == 1 {
		start = 0
	}
	for i := start; i <= maxSub; i++ {
		r.ue()
		r.ue()
		r.ue()
	}
	r.ue()            // log2_min_luma_coding_block_size_minus3
	r.ue()            // log2_diff_max_min_luma_coding_block_size
	r.ue()            // log2_min_luma_transform_block_size_minus2
	r.ue()            // log2_diff_max_min_luma_transform_block_size
	r.ue()            // max_transform_hierarchy_depth_inter
	r.ue()            // max_transform_hierarchy_depth_intra
	if r.bit() == 1 { // scaling_list_enabled_flag
		if r.bit() == 1 { // sps_scaling_list_data_present_flag
			oracleSkipHEVCScalingListData(r)
		}
	}
	r.bit()           // amp_enabled_flag
	r.bit()           // sample_adaptive_offset_enabled_flag
	if r.bit() == 1 { // pcm_enabled_flag
		r.bits(4)
		r.bits(4)
		r.ue()
		r.ue()
		r.bit()
	}
	oracleSkipHEVCShortTermRPS(r, r.ue())
	if r.bit() == 1 { // long_term_ref_pics_present_flag
		for n := r.ueMax(64); n > 0; n-- { // num_long_term_ref_pics_sps (≤32)
			r.bits(int(log2PocLsb)) // lt_ref_pic_poc_lsb_sps (log2PocLsb ≤ 16; bits() guards)
			r.bit()                 // used_by_curr_pic_lt_sps_flag
		}
	}
	r.bit()           // sps_temporal_mvp_enabled_flag
	r.bit()           // strong_intra_smoothing_enabled_flag
	if r.bit() == 1 { // vui_parameters_present_flag
		oracleParseHEVCVUI(r, bc)
	}
	return failed
}

func oracleSkipHEVCProfileTierLevel(r *oracleBitReader, maxSub uint32, bc *bitstreamColour) {
	// general profile/tier/level: 2+1+5 +32 +4 +44 +8 = 96 bits.
	r.bits(8)                       // profile_space(2) tier(1) profile_idc(5)
	r.bits(32)                      // general_profile_compatibility_flags
	r.bits(32)                      // 4 source flags + 28 of the 44 reserved
	r.bits(16)                      // remaining 16 of reserved (4+44 = 48 total -> 32+16)
	bc.level = hevcLevel(r.bits(8)) // general_level_idc (conventional level, 30×level)
	prof := make([]uint32, maxSub)
	lvl := make([]uint32, maxSub)
	for i := uint32(0); i < maxSub; i++ {
		prof[i] = r.bit()
		lvl[i] = r.bit()
	}
	if maxSub > 0 {
		for i := maxSub; i < 8; i++ {
			r.bits(2) // reserved_zero_2bits
		}
	}
	for i := uint32(0); i < maxSub; i++ {
		if prof[i] == 1 {
			r.bits(32)
			r.bits(32)
			r.bits(24) // 88-bit sub-layer profile block (32+32+24)
		}
		if lvl[i] == 1 {
			r.bits(8)
		}
	}
}

func oracleSkipHEVCScalingListData(r *oracleBitReader) {
	for sizeID := 0; sizeID < 4; sizeID++ {
		step := 1
		if sizeID == 3 {
			step = 3
		}
		for matrixID := 0; matrixID < 6; matrixID += step {
			if r.bit() == 0 { // scaling_list_pred_mode_flag == 0
				r.ue() // scaling_list_pred_matrix_id_delta
				continue
			}
			coef := 64
			if c := 1 << uint(4+(sizeID<<1)); c < 64 {
				coef = c
			}
			if sizeID > 1 {
				r.se() // scaling_list_dc_coef_minus8
			}
			for i := 0; i < coef; i++ {
				r.se() // scaling_list_delta_coef
			}
			if r.err {
				return
			}
		}
	}
}

func oracleSkipHEVCShortTermRPS(r *oracleBitReader, num uint32) {
	if num > 64 { // SPS allows up to 64 short-term RPS
		r.err = true
		return
	}
	numDelta := make([]uint32, num)
	for idx := uint32(0); idx < num; idx++ {
		inter := uint32(0)
		if idx != 0 {
			inter = r.bit()
		}
		if inter == 1 {
			r.bit() // delta_rps_sign
			r.ue()  // abs_delta_rps_minus1
			ref := numDelta[idx-1]
			var keep uint32
			for j := uint32(0); j <= ref; j++ {
				used := r.bit()
				useDelta := uint32(1)
				if used == 0 {
					useDelta = r.bit()
				}
				if used == 1 || useDelta == 1 {
					keep++
				}
			}
			numDelta[idx] = keep
		} else {
			neg := r.ue()
			pos := r.ue()
			if neg > 1024 || pos > 1024 {
				r.err = true
				return
			}
			numDelta[idx] = neg + pos
			for i := uint32(0); i < neg; i++ {
				r.ue()
				r.bit()
			}
			for i := uint32(0); i < pos; i++ {
				r.ue()
				r.bit()
			}
		}
		if r.err {
			return
		}
	}
}

func oracleParseHEVCVUI(r *oracleBitReader, bc *bitstreamColour) {
	if r.bit() == 1 { // aspect_ratio_info_present_flag
		oracleReadVUIAspectRatio(r, bc)
	}
	if r.bit() == 1 { // overscan_info_present_flag
		r.bit()
	}
	if r.bit() == 1 { // video_signal_type_present_flag
		r.bits(3) // video_format
		full := r.bit()
		p, t, m := oracleReadColourDescription(r)
		if r.err {
			return // do not commit partially-read colour
		}
		bc.rng = spsRange(full == 1)
		bc.primaries, bc.transfer, bc.matrix = p, t, m
	}
	if !r.err {
		bc.determined = true // VUI colour signalling parsed (explicit, or confirmed unspecified)
	}
	oracleVuiTiming(*r, bc, true)
}
