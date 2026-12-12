package elementary

// The H.264 SPS reader as it stood before it moved to internal/codec/h26x, kept verbatim but for its names as the
// oracle TestAVCSPSMatchesOracle holds the new one to.

import (
	"errors"

	"github.com/gravity-zero/mkvgo/internal/codec/bits"
)

var oracleErrAVCSPS = h26xShort("its SPS cannot be read")

// oracleParseAVCSPS reads an SPS RBSP (the NAL header left out) through its VUI.
func oracleParseAVCSPS(rbsp []byte) (*avcSPS, error) {
	r := &bits.Reader{Data: rbsp}
	s := &avcSPS{reorder: -1, chroma: 1, depthY: 8, depthC: 8}
	s.profile, s.constraints, s.level = r.U(8), r.U(8), r.U(8)
	s.id = r.UEMax(31)
	switch s.profile {
	case 100, 110, 122, 244, 44, 83, 86, 118, 128, 138, 139, 134, 135:
		s.chroma = r.UEMax(3)
		if s.chroma == 3 {
			s.sepColour = r.Flag()
		}
		s.depthY, s.depthC = r.UEMax(6)+8, r.UEMax(6)+8
		r.U(1) // qpprime_y_zero_transform_bypass_flag
		if r.Flag() {
			n := 8
			if s.chroma == 3 {
				n = 12
			}
			for i := 0; i < n && !r.Err; i++ {
				if r.Flag() {
					size := 16
					if i >= 6 {
						size = 64
					}
					last, next := int32(8), int32(8)
					for j := 0; j < size && !r.Err; j++ {
						if next != 0 {
							next = (last + r.SE() + 256) % 256
						}
						if next != 0 {
							last = next
						}
					}
				}
			}
		}
	}
	s.log2MaxFrameNum = int(r.UEMax(12)) + 4
	s.pocType = r.UEMax(2)
	switch s.pocType {
	case 0:
		s.log2MaxPOCLsb = int(r.UEMax(12)) + 4
	case 1:
		s.deltaAlwaysZero = r.Flag()
		s.offNonRef, s.offTopBottom = r.SE(), r.SE()
		n := r.UEMax(255)
		for i := uint32(0); i < n && !r.Err; i++ {
			s.refOffsets = append(s.refOffsets, r.SE())
		}
	}
	r.UE() // max_num_ref_frames
	r.U(1) // gaps_in_frame_num_value_allowed_flag
	s.widthMbs = r.UEMax(1<<16) + 1
	mapUnits := r.UEMax(1<<16) + 1
	s.frameMbsOnly = r.Flag()
	s.heightMbs = mapUnits
	if !s.frameMbsOnly {
		s.heightMbs *= 2
		r.U(1) // mb_adaptive_frame_field_flag
	}
	r.U(1) // direct_8x8_inference_flag
	s.width, s.height = s.widthMbs*16, s.heightMbs*16
	if r.Flag() { // frame_cropping_flag, counted in chroma units
		cx, cy := uint32(2), uint32(2)
		switch {
		case s.chroma == 0 || s.sepColour:
			cx, cy = 1, 1
		case s.chroma == 2:
			cy = 1
		case s.chroma == 3:
			cx, cy = 1, 1
		}
		if !s.frameMbsOnly {
			cy *= 2
		}
		l, rt, t, b := r.UE(), r.UE(), r.UE(), r.UE()
		cw, ch := uint64(cx)*(uint64(l)+uint64(rt)), uint64(cy)*(uint64(t)+uint64(b))
		if cw >= uint64(s.width) || ch >= uint64(s.height) {
			return nil, errors.New("its SPS crops away the whole picture")
		}
		s.width, s.height = s.width-uint32(cw), s.height-uint32(ch)
	}
	if r.Flag() {
		oracleParseAVCVUI(r, s)
	}
	if r.Err {
		return nil, oracleErrAVCSPS
	}
	return s, nil
}

// oracleParseAVCVUI reads the VUI through its bitstream restriction: the timing and the reorder depth.
func oracleParseAVCVUI(r *bits.Reader, s *avcSPS) {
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
	if r.Flag() { // timing_info_present_flag
		s.units, s.scale = r.U(32), r.U(32)
		s.fixedRate = r.Flag()
		s.timing = !r.Err && s.units > 0 && s.scale > 0
	}
	nal, vcl := r.Flag(), false
	if nal {
		oracleAVCSkipHRD(r)
	}
	if vcl = r.Flag(); vcl {
		oracleAVCSkipHRD(r)
	}
	if nal || vcl {
		r.U(1) // low_delay_hrd_flag
	}
	r.U(1)        // pic_struct_present_flag
	if r.Flag() { // bitstream_restriction_flag
		r.U(1)
		r.UE()
		r.UE()
		r.UE()
		r.UE()
		n := r.UE() // max_num_reorder_frames
		r.UE()      // max_dec_frame_buffering
		if !r.Err {
			s.reorder = int(min(n, 16))
		}
	}
	if r.Err { // a VUI cut short keeps what came before it
		r.Err = false
	}
}

func oracleAVCSkipHRD(r *bits.Reader) {
	n := r.UEMax(31) + 1
	r.U(8)
	for i := uint32(0); i < n && !r.Err; i++ {
		r.UE()
		r.UE()
		r.U(1)
	}
	r.U(20)
}
