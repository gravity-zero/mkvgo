package mp4

// The SPS readers of the sample encryption and the reorder depth, and the bit reader they ran on, as they stood
// before the SPS moved to internal/codec/h26x, kept verbatim but for their names as the oracles the SPS tests hold the
// new ones to.

// oracleNALReader reads an escaped NAL payload bit by bit past its emulation prevention bytes; pos counts escaped bytes.
type oracleNALReader struct {
	data  []byte
	pos   int
	zeros int
	cur   byte
	left  int
	err   bool
}

func oracleNewNALReader(data []byte) *oracleNALReader { return &oracleNALReader{data: data} }

func (r *oracleNALReader) bit() uint32 {
	if r.left == 0 {
		if r.zeros >= 2 && r.pos < len(r.data) && r.data[r.pos] == 3 {
			r.pos++
			r.zeros = 0
		}
		if r.pos >= len(r.data) {
			r.err = true
			return 0
		}
		r.cur = r.data[r.pos]
		r.pos++
		r.left = 8
		if r.cur == 0 {
			r.zeros++
		} else {
			r.zeros = 0
		}
	}
	r.left--
	return uint32(r.cur>>r.left) & 1
}

func (r *oracleNALReader) u(n int) uint32 {
	var v uint32
	for ; n > 0; n-- {
		v = v<<1 | r.bit()
	}
	return v
}

func (r *oracleNALReader) flag() bool { return r.bit() == 1 }

// ueMax is ue bounded by the syntax element's range: a larger value marks the reader failed, where converted to an
// int it went negative on 32 bits and passed the guards that followed.
func (r *oracleNALReader) ueMax(max uint32) uint32 {
	v := r.ue()
	if v > max {
		r.err = true
		return 0
	}
	return v
}

func (r *oracleNALReader) skip(n int) {
	for ; n > 0 && !r.err; n-- {
		r.bit()
	}
}

// ue reads an Exp-Golomb code, at most 32 bits of value.
func (r *oracleNALReader) ue() uint32 {
	zeros := 0
	for r.bit() == 0 {
		if zeros++; zeros > 31 || r.err {
			r.err = true
			return 0
		}
	}
	return 1<<zeros - 1 + r.u(zeros)
}

func (r *oracleNALReader) se() int32 {
	v := r.ue()
	if v&1 == 1 {
		return int32(v/2 + 1)
	}
	return -int32(v / 2)
}

func oracleParseAVCSPS(r *oracleNALReader) (uint32, *avcSPS, bool) {
	profile := r.u(8)
	r.skip(16) // constraint flags, level_idc
	id := r.ue()
	sps := &avcSPS{chromaArrayType: 1}
	switch profile {
	case 100, 110, 122, 244, 44, 83, 86, 118, 128, 138, 139, 134, 135:
		chroma := r.ue()
		sps.chromaArrayType = chroma
		if chroma == 3 {
			sps.separateColourPlane = r.flag()
			if sps.separateColourPlane {
				sps.chromaArrayType = 0
			}
		}
		r.ue() // bit_depth_luma_minus8
		r.ue() // bit_depth_chroma_minus8
		r.skip(1)
		if r.flag() { // seq_scaling_matrix_present_flag
			lists := 8
			if chroma == 3 {
				lists = 12
			}
			for i := 0; i < lists; i++ {
				if r.flag() {
					size := 16
					if i >= 6 {
						size = 64
					}
					oracleSkipScalingList(r, size)
				}
			}
		}
	}
	sps.log2MaxFrameNum = int(r.ueMax(12)) + 4
	sps.pocType = r.ue()
	switch sps.pocType {
	case 0:
		sps.log2MaxPocLsb = int(r.ueMax(12)) + 4
	case 1:
		sps.deltaPicOrderAlwaysZero = r.flag()
		r.se()
		r.se()
		n := r.ue()
		if n > 255 {
			return 0, nil, false
		}
		for i := uint32(0); i < n; i++ {
			r.se()
		}
	}
	r.ue()    // max_num_ref_frames
	r.skip(1) // gaps_in_frame_num_value_allowed_flag
	r.ue()    // pic_width_in_mbs_minus1
	r.ue()    // pic_height_in_map_units_minus1
	sps.frameMbsOnly = r.flag()
	if r.err || id > 31 || sps.log2MaxFrameNum > 16 || sps.pocType > 2 || sps.log2MaxPocLsb > 16 || sps.chromaArrayType > 3 {
		return 0, nil, false
	}
	return id, sps, true
}

func oracleSkipScalingList(r *oracleNALReader, size int) {
	last, next := int32(8), int32(8)
	for j := 0; j < size && !r.err; j++ {
		if next != 0 {
			next = (last + r.se() + 256) % 256
		}
		if next != 0 {
			last = next
		}
	}
}

// oracleAVCReorderFrames reads an H.264 SPS through its VUI to max_num_reorder_frames (ITU-T H.264 E.1.1); false when the
// SPS carries no bitstream restriction or cannot be read.
func oracleAVCReorderFrames(r *oracleNALReader) (int, bool) {
	_, sps, ok := oracleParseAVCSPS(r)
	if !ok {
		return 0, false
	}
	if !sps.frameMbsOnly {
		r.skip(1) // mb_adaptive_frame_field_flag
	}
	r.skip(1)     // direct_8x8_inference_flag
	if r.flag() { // frame_cropping_flag
		r.ue()
		r.ue()
		r.ue()
		r.ue()
	}
	if !r.flag() { // vui_parameters_present_flag
		return 0, false
	}
	if r.flag() && r.u(8) == 255 { // aspect_ratio_info_present_flag, Extended_SAR
		r.skip(32)
	}
	if r.flag() { // overscan_info_present_flag
		r.skip(1)
	}
	if r.flag() { // video_signal_type_present_flag
		r.skip(4)
		if r.flag() { // colour_description_present_flag
			r.skip(24)
		}
	}
	if r.flag() { // chroma_loc_info_present_flag
		r.ue()
		r.ue()
	}
	if r.flag() { // timing_info_present_flag
		r.skip(65)
	}
	nalHRD := r.flag()
	if nalHRD {
		oracleSkipAVCHRD(r)
	}
	vclHRD := r.flag()
	if vclHRD {
		oracleSkipAVCHRD(r)
	}
	if nalHRD || vclHRD {
		r.skip(1) // low_delay_hrd_flag
	}
	r.skip(1)      // pic_struct_present_flag
	if !r.flag() { // bitstream_restriction_flag
		return 0, false
	}
	r.skip(1) // motion_vectors_over_pic_boundaries_flag
	r.ue()    // max_bytes_per_pic_denom
	r.ue()    // max_bits_per_mb_denom
	r.ue()    // log2_max_mv_length_horizontal
	r.ue()    // log2_max_mv_length_vertical
	n := r.ue()
	if r.err || n > maxReorderDepth {
		return 0, false
	}
	return int(n), true
}

func oracleSkipAVCHRD(r *oracleNALReader) {
	cnt := r.ueMax(31) // cpb_cnt_minus1
	r.skip(8)          // bit_rate_scale, cpb_size_scale
	for i := uint32(0); i <= cnt && !r.err; i++ {
		r.ue()
		r.ue()
		r.skip(1)
	}
	r.skip(20)
}
