package ops

// The SPS readers of the keyframe renumbering and their bit reader as they stood before the SPS moved to
// internal/codec/h26x, kept verbatim but for their names as the oracles the SPS tests hold the new ones to.

// oracleParseAVCSPSForPOC reads the SPS fields a slice header up to its POC LSB
// depends on.
func oracleParseAVCSPSForPOC(rbsp []byte) (uint32, avcSPSInfo, bool) {
	r := oracleExpGolomb{data: rbsp}
	profile := r.bits(8)
	r.bits(16) // constraint flags, level
	id := r.ue()
	var s avcSPSInfo
	switch profile {
	case 100, 110, 122, 244, 44, 83, 86, 118, 128, 138, 139, 134, 135:
		chroma := r.ue()
		if chroma == 3 {
			s.separateColourPlane = r.bits(1) == 1
		}
		r.ue() // bit_depth_luma_minus8
		r.ue() // bit_depth_chroma_minus8
		r.bits(1)
		if r.bits(1) == 1 { // seq_scaling_matrix_present_flag
			lists := 8
			if chroma == 3 {
				lists = 12
			}
			for i := 0; i < lists; i++ {
				if r.bits(1) == 0 {
					continue
				}
				size := 16
				if i >= 6 {
					size = 64
				}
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
		}
	}
	s.log2MaxFrameNum = int(r.ue()) + 4
	s.pocType = r.ue()
	switch s.pocType {
	case 0:
		s.log2MaxPOCLsb = int(r.ue()) + 4
	case 1:
		r.bits(1)
		r.se()
		r.se()
		n := r.ue()
		for i := uint32(0); i < n && !r.err; i++ {
			r.se()
		}
	}
	r.ue()    // max_num_ref_frames
	r.bits(1) // gaps_in_frame_num_value_allowed_flag
	r.ue()    // pic_width_in_mbs_minus1
	r.ue()    // pic_height_in_map_units_minus1
	s.frameMbsOnly = r.bits(1) == 1
	if r.err || s.log2MaxFrameNum > 16 || s.log2MaxPOCLsb > 16 || s.pocType > 2 {
		return 0, s, false
	}
	return id, s, true
}

// oracleExpGolomb is a bounds-checked MSB-first bit reader with ue(v).
type oracleExpGolomb struct {
	data []byte
	pos  int
	err  bool
}

func (r *oracleExpGolomb) bits(n int) uint32 {
	var v uint32
	for i := 0; i < n; i++ {
		if r.pos >= len(r.data)*8 {
			r.err = true
			return 0
		}
		v = v<<1 | uint32(r.data[r.pos>>3]>>(7-uint(r.pos&7))&1)
		r.pos++
	}
	return v
}

func (r *oracleExpGolomb) ue() uint32 {
	zeros := 0
	for r.bits(1) == 0 {
		if r.err || zeros >= 31 {
			r.err = true
			return 0
		}
		zeros++
	}
	return (1<<zeros - 1) + r.bits(zeros)
}

func (r *oracleExpGolomb) se() int32 {
	v := r.ue()
	if v&1 == 1 {
		return int32(v/2 + 1)
	}
	return -int32(v / 2)
}

// oracleParseHEVCSPSForPOC reads the SPS fields a slice header up to its POC LSB
// depends on.
func oracleParseHEVCSPSForPOC(rbsp []byte) (uint32, hevcSPSInfo, bool) {
	r := oracleExpGolomb{data: rbsp}
	r.bits(4) // sps_video_parameter_set_id
	maxSub := int(r.bits(3))
	r.bits(1)  // temporal_id_nesting
	r.bits(96) // general profile/tier/level
	profilePresent := make([]bool, maxSub)
	levelPresent := make([]bool, maxSub)
	for i := 0; i < maxSub; i++ {
		profilePresent[i], levelPresent[i] = r.bits(1) == 1, r.bits(1) == 1
	}
	if maxSub > 0 {
		r.bits(2 * (8 - maxSub))
	}
	for i := 0; i < maxSub; i++ {
		if profilePresent[i] {
			r.bits(88)
		}
		if levelPresent[i] {
			r.bits(8)
		}
	}
	id := r.ue()
	var s hevcSPSInfo
	if r.ue() == 3 { // chroma_format_idc
		s.separateColourPlane = r.bits(1) == 1
	}
	w, h := r.ue(), r.ue()
	if r.bits(1) == 1 { // conformance window
		r.ue()
		r.ue()
		r.ue()
		r.ue()
	}
	r.ue() // bit_depth_luma_minus8
	r.ue() // bit_depth_chroma_minus8
	s.log2MaxPOCLsb = int(r.ue()) + 4
	all := r.bits(1) == 1 // sps_sub_layer_ordering_info_present_flag
	from := maxSub
	if all {
		from = 0
	}
	for i := from; i <= maxSub; i++ {
		r.ue()
		r.ue()
		r.ue()
	}
	minCb := int(r.ue()) + 3
	ctb := minCb + int(r.ue())
	if r.err || s.log2MaxPOCLsb > 16 || ctb > 7 || w == 0 || h == 0 {
		return 0, s, false
	}
	size := uint32(1) << ctb
	ctbs := ((w + size - 1) / size) * ((h + size - 1) / size)
	for ctbs > 1<<s.sliceAddrBits {
		s.sliceAddrBits++
	}
	return id, s, true
}
