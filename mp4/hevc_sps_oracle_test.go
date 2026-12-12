package mp4

// The HEVC SPS parser the encryption code had before it read the SPS through internal/codec/h26x, with the set
// parser it read the short-term sets with, kept as they were: TestHEVCSPSMatchesOracle holds the shared one to them.

type oracleSTRPS struct {
	s0, s1       []int32
	used0, used1 []bool
}

func (r oracleSTRPS) numDeltaPocs() int { return len(r.s0) + len(r.s1) }

func oracleParseHEVCSPS(r *nalReader) (uint32, *hevcSPS, bool) {
	r.skip(4) // sps_video_parameter_set_id
	maxSubLayersMinus1 := int(r.u(3))
	r.skip(1)
	if !oracleSkipProfileTierLevel(r, maxSubLayersMinus1) {
		return 0, nil, false
	}
	id := r.ue()
	sps := &hevcSPS{}
	var sets []oracleSTRPS
	defer func() {
		for _, s := range sets {
			sps.rps = append(sps.rps, stRPS{S0: s.s0, S1: s.s1, Used0: s.used0, Used1: s.used1})
		}
	}()
	chroma := r.ue()
	sps.chromaArrayType = chroma
	if chroma == 3 {
		sps.separateColourPlane = r.flag()
		if sps.separateColourPlane {
			sps.chromaArrayType = 0
		}
	}
	width, height := r.ue(), r.ue()
	if r.flag() { // conformance_window_flag
		r.ue()
		r.ue()
		r.ue()
		r.ue()
	}
	r.ue() // bit_depth_luma_minus8
	r.ue() // bit_depth_chroma_minus8
	sps.log2MaxPocLsb = int(r.ueMax(12)) + 4
	first := maxSubLayersMinus1
	if r.flag() { // sps_sub_layer_ordering_info_present_flag
		first = 0
	}
	for i := first; i <= maxSubLayersMinus1; i++ {
		r.ue()
		if n := r.ue(); n <= maxReorderDepth { // sps_max_num_reorder_pics: the highest sub-layer's is the stream's
			sps.numReorderPics = int(n)
		}
		r.ue()
	}
	log2MinCb := r.ue() + 3
	log2Ctb := log2MinCb + r.ue()
	r.ue() // log2_min_luma_transform_block_size_minus2
	r.ue() // log2_diff_max_min_luma_transform_block_size
	r.ue() // max_transform_hierarchy_depth_inter
	r.ue() // max_transform_hierarchy_depth_intra
	// scaling_list_enabled_flag, then sps_scaling_list_data_present_flag
	if scalingList := r.flag(); scalingList && r.flag() {
		skipScalingListData(r)
	}
	r.skip(1) // amp_enabled_flag
	sps.sao = r.flag()
	if r.flag() { // pcm_enabled_flag
		r.skip(8)
		r.ue()
		r.ue()
		r.skip(1)
	}
	if r.err || id > 15 || sps.log2MaxPocLsb > 16 || chroma > 3 || log2Ctb < 4 || log2Ctb > 6 || width == 0 || height == 0 || width > 1<<16 || height > 1<<16 {
		return 0, nil, false
	}
	ctb := uint32(1) << log2Ctb
	sps.picSizeInCtbs = ((width + ctb - 1) / ctb) * ((height + ctb - 1) / ctb)
	n := r.ue() // num_short_term_ref_pic_sets
	if n > 64 {
		return 0, nil, false
	}
	for i := 0; i < int(n); i++ {
		rps, ok := oracleParseSTRPS(r, sets, i, int(n))
		if !ok {
			return 0, nil, false
		}
		sets = append(sets, rps)
	}
	if sps.longTermRefs = r.flag(); sps.longTermRefs {
		lt := r.ue()
		if lt > 32 {
			return 0, nil, false
		}
		for i := uint32(0); i < lt; i++ {
			r.skip(sps.log2MaxPocLsb)
			sps.ltUsed = append(sps.ltUsed, r.flag())
		}
	}
	sps.temporalMVP = r.flag()
	if r.err {
		return 0, nil, false
	}
	return id, sps, true
}

func oracleSkipProfileTierLevel(r *nalReader, maxSubLayersMinus1 int) bool {
	r.skip(3)
	profile := r.u(5)
	compat := r.u(32)
	r.skip(4 + 43 + 1 + 8)
	if profile == 9 || compat&(1<<(31-9)) != 0 {
		return false
	}
	var profilePresent, levelPresent [8]bool
	for i := 0; i < maxSubLayersMinus1; i++ {
		profilePresent[i], levelPresent[i] = r.flag(), r.flag()
	}
	if maxSubLayersMinus1 > 0 {
		r.skip(2 * (8 - maxSubLayersMinus1))
	}
	for i := 0; i < maxSubLayersMinus1; i++ {
		if profilePresent[i] {
			r.skip(88)
		}
		if levelPresent[i] {
			r.skip(8)
		}
	}
	return !r.err
}

func oracleParseSTRPS(r *nalReader, sets []oracleSTRPS, idx, num int) (oracleSTRPS, bool) {
	var out oracleSTRPS
	if idx != 0 && r.flag() { // inter_ref_pic_set_prediction_flag
		delta := 1
		if idx == num {
			d := r.ue() // delta_idx_minus1, kept unsigned: int(d)+1 went negative on 32 bits
			if d >= uint32(idx) {
				return out, false
			}
			delta = int(d) + 1
		}
		ref := sets[idx-delta]
		sign := r.bit()
		abs := int32(r.ueMax(1<<15-1)) + 1 // abs_delta_rps_minus1, in 0..2^15-1
		if r.err || abs > 1<<15 {
			return out, false
		}
		deltaRps := abs
		if sign == 1 {
			deltaRps = -abs
		}
		n := ref.numDeltaPocs()
		used := make([]bool, n+1)
		use := make([]bool, n+1)
		for j := 0; j <= n; j++ {
			used[j] = r.flag()
			use[j] = true
			if !used[j] {
				use[j] = r.flag()
			}
		}
		neg := len(ref.s0)
		for j := len(ref.s1) - 1; j >= 0; j-- {
			if d := ref.s1[j] + deltaRps; d < 0 && use[neg+j] {
				out.s0, out.used0 = append(out.s0, d), append(out.used0, used[neg+j])
			}
		}
		if deltaRps < 0 && use[n] {
			out.s0, out.used0 = append(out.s0, deltaRps), append(out.used0, used[n])
		}
		for j := 0; j < neg; j++ {
			if d := ref.s0[j] + deltaRps; d < 0 && use[j] {
				out.s0, out.used0 = append(out.s0, d), append(out.used0, used[j])
			}
		}
		for j := neg - 1; j >= 0; j-- {
			if d := ref.s0[j] + deltaRps; d > 0 && use[j] {
				out.s1, out.used1 = append(out.s1, d), append(out.used1, used[j])
			}
		}
		if deltaRps > 0 && use[n] {
			out.s1, out.used1 = append(out.s1, deltaRps), append(out.used1, used[n])
		}
		for j := 0; j < len(ref.s1); j++ {
			if d := ref.s1[j] + deltaRps; d > 0 && use[neg+j] {
				out.s1, out.used1 = append(out.s1, d), append(out.used1, used[neg+j])
			}
		}
		return out, !r.err && out.numDeltaPocs() <= 32
	}
	neg, pos := r.ue(), r.ue()
	if neg > 16 || pos > 16 {
		return out, false
	}
	var poc int32
	for j := uint32(0); j < neg; j++ {
		poc -= int32(r.ueMax(1<<15-1)) + 1 // delta_poc_s0_minus1
		out.s0, out.used0 = append(out.s0, poc), append(out.used0, r.flag())
	}
	poc = 0
	for j := uint32(0); j < pos; j++ {
		poc += int32(r.ueMax(1<<15-1)) + 1 // delta_poc_s1_minus1
		out.s1, out.used1 = append(out.s1, poc), append(out.used1, r.flag())
	}
	return out, !r.err
}
