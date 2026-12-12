package h26x

import "github.com/gravity-zero/mkvgo/internal/codec/bits"

// AVCStage is a run of H.264 SPS fields, ending where a caller checks whether the read so far failed.
type AVCStage uint8

const (
	// AVCSequence runs from profile_idc through frame_mbs_only_flag.
	AVCSequence AVCStage = iota + 1
	// AVCTiming runs through fixed_frame_rate_flag: the frame fields, the cropping and the VUI up to its timing.
	AVCTiming
	// AVCReorder runs through max_num_reorder_frames: the HRD and the bitstream restriction.
	AVCReorder
	// AVCEnd runs through max_dec_frame_buffering, the last field read.
	AVCEnd
)

// AVCSPS is an H.264 sequence parameter set (7.3.2.1.1) read through its VUI bitstream restriction (E.1.1). Each
// field holds what the read gave it, a failed read included; a field the SPS does not carry is 0, but for
// ChromaFormatIDC, 1 when the profile states none.
type AVCSPS struct {
	ProfileIDC, Constraints, LevelIDC uint32
	ID                                uint32
	ChromaFormatIDC                   uint32
	SeparateColourPlane               bool
	BitDepthLumaMinus8                uint32
	BitDepthChromaMinus8              uint32
	Log2MaxFrameNumMinus4             uint32
	PicOrderCntType                   uint32
	Log2MaxPicOrderCntLsbMinus4       uint32
	DeltaPicOrderAlwaysZero           bool
	OffsetForNonRefPic                int32
	OffsetForTopToBottomField         int32
	OffsetForRefFrame                 []int32
	PicWidthInMbsMinus1               uint32
	PicHeightInMapUnitsMinus1         uint32
	FrameMbsOnly                      bool
	MBAFF                             bool
	FrameCropping                     bool
	CropLeft, CropRight               uint32
	CropTop, CropBottom               uint32
	VUI                               bool
	AspectRatioIDC                    uint32 // 0 when the VUI states none
	SARWidth, SARHeight               uint32 // of an Extended_SAR
	VideoSignalType                   bool
	FullRange                         bool
	ColourDescription                 bool
	ColourPrimaries                   uint32
	TransferCharacteristics           uint32
	MatrixCoefficients                uint32
	// ColourRead is whether the read had not failed once the VUI's video signal type was read.
	ColourRead                bool
	TimingInfo                bool
	NumUnitsInTick, TimeScale uint32
	FixedFrameRate            bool
	NalHRD, VclHRD            bool
	// CpbRemovalDelayLength and DpbOutputDelayLength are the widths the first HRD read gives the two delays of a
	// picture timing SEI.
	CpbRemovalDelayLength, DpbOutputDelayLength int
	PicStruct                                   bool
	// PicStructRead is whether the read had not failed once pic_struct_present_flag was read.
	PicStructRead        bool
	BitstreamRestriction bool
	MaxNumReorderFrames  uint32
	// Failed is the first stage the read failed in, 0 when it never did; a failed read is never undone.
	Failed AVCStage
}

// Through reports whether every field up to the end of stage st read without failing.
func (s *AVCSPS) Through(st AVCStage) bool { return s.Failed == 0 || s.Failed > st }

// AVCHighProfile reports whether profile_idc carries the chroma format, bit depths and scaling lists.
func AVCHighProfile(p uint32) bool {
	switch p {
	case 100, 110, 122, 244, 44, 83, 86, 118, 128, 138, 139, 134, 135:
		return true
	}
	return false
}

// ParseAVCSPS reads an H.264 SPS RBSP, the NAL header left out. bounded reads each id, count and size through the
// bound the syntax gives it, a larger value failing the read and yielding 0; unbounded reads them as coded, but for
// cpb_cnt_minus1, bounded to 31 either way.
func ParseAVCSPS(rbsp []byte, bounded bool) AVCSPS {
	r := &bits.Reader{Data: rbsp}
	ue := func(max uint32) uint32 {
		if bounded {
			return r.UEMax(max)
		}
		return r.UE()
	}
	s := AVCSPS{ChromaFormatIDC: 1}
	stage := func(st AVCStage) {
		if r.Err && s.Failed == 0 {
			s.Failed = st
		}
	}
	s.ProfileIDC, s.Constraints, s.LevelIDC = r.U(8), r.U(8), r.U(8)
	s.ID = ue(31)
	if AVCHighProfile(s.ProfileIDC) {
		s.ChromaFormatIDC = ue(3)
		if s.ChromaFormatIDC == 3 {
			s.SeparateColourPlane = r.Flag()
		}
		s.BitDepthLumaMinus8, s.BitDepthChromaMinus8 = ue(6), ue(6)
		r.U(1)        // qpprime_y_zero_transform_bypass_flag
		if r.Flag() { // seq_scaling_matrix_present_flag
			n := 8
			if s.ChromaFormatIDC == 3 {
				n = 12
			}
			for i := 0; i < n && !r.Err; i++ {
				if r.Flag() {
					size := 16
					if i >= 6 {
						size = 64
					}
					skipAVCScalingList(r, size)
				}
			}
		}
	}
	s.Log2MaxFrameNumMinus4 = ue(12)
	s.PicOrderCntType = ue(2)
	switch s.PicOrderCntType {
	case 0:
		s.Log2MaxPicOrderCntLsbMinus4 = ue(12)
	case 1:
		s.DeltaPicOrderAlwaysZero = r.Flag()
		s.OffsetForNonRefPic, s.OffsetForTopToBottomField = r.SE(), r.SE()
		n := ue(255)
		for i := uint32(0); i < n && !r.Err; i++ {
			s.OffsetForRefFrame = append(s.OffsetForRefFrame, r.SE())
		}
	}
	r.UE() // max_num_ref_frames
	r.U(1) // gaps_in_frame_num_value_allowed_flag
	s.PicWidthInMbsMinus1 = ue(1 << 16)
	s.PicHeightInMapUnitsMinus1 = ue(1 << 16)
	s.FrameMbsOnly = r.Flag()
	stage(AVCSequence)
	if !s.FrameMbsOnly {
		s.MBAFF = r.Flag()
	}
	r.U(1) // direct_8x8_inference_flag
	if s.FrameCropping = r.Flag(); s.FrameCropping {
		s.CropLeft, s.CropRight, s.CropTop, s.CropBottom = r.UE(), r.UE(), r.UE(), r.UE()
	}
	if s.VUI = r.Flag(); s.VUI {
		readAVCVUI(r, &s, stage)
	}
	stage(AVCEnd)
	return s
}

// readAVCVUI reads the VUI (E.1.1) through max_dec_frame_buffering.
func readAVCVUI(r *bits.Reader, s *AVCSPS, stage func(AVCStage)) {
	if r.Flag() { // aspect_ratio_info_present_flag
		if s.AspectRatioIDC = r.U(8); s.AspectRatioIDC == 255 { // Extended_SAR
			s.SARWidth, s.SARHeight = r.U(16), r.U(16)
		}
	}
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
	s.ColourRead = !r.Err
	if r.Flag() { // chroma_loc_info_present_flag
		r.UE()
		r.UE()
	}
	if s.TimingInfo = r.Flag(); s.TimingInfo {
		s.NumUnitsInTick, s.TimeScale = r.U(32), r.U(32)
		s.FixedFrameRate = r.Flag()
	}
	stage(AVCTiming)
	if s.NalHRD = r.Flag(); s.NalHRD {
		s.CpbRemovalDelayLength, s.DpbOutputDelayLength = readAVCHRD(r)
	}
	if s.VclHRD = r.Flag(); s.VclHRD {
		if cpb, dpb := readAVCHRD(r); !s.NalHRD {
			s.CpbRemovalDelayLength, s.DpbOutputDelayLength = cpb, dpb
		}
	}
	if s.NalHRD || s.VclHRD {
		r.U(1) // low_delay_hrd_flag
	}
	s.PicStruct = r.Flag()
	s.PicStructRead = !r.Err
	if s.BitstreamRestriction = r.Flag(); s.BitstreamRestriction {
		r.U(1) // motion_vectors_over_pic_boundaries_flag
		r.UE() // max_bytes_per_pic_denom
		r.UE() // max_bits_per_mb_denom
		r.UE() // log2_max_mv_length_horizontal
		r.UE() // log2_max_mv_length_vertical
		s.MaxNumReorderFrames = r.UE()
		stage(AVCReorder)
		r.UE() // max_dec_frame_buffering
	}
}

// readAVCHRD reads hrd_parameters() (E.1.2) for the widths of cpb_removal_delay and dpb_output_delay.
func readAVCHRD(r *bits.Reader) (cpb, dpb int) {
	n := r.UEMax(31) + 1 // cpb_cnt_minus1
	r.U(8)               // bit_rate_scale, cpb_size_scale
	for i := uint32(0); i < n && !r.Err; i++ {
		r.UE() // bit_rate_value_minus1
		r.UE() // cpb_size_value_minus1
		r.U(1) // cbr_flag
	}
	r.U(5) // initial_cpb_removal_delay_length_minus1
	cpb, dpb = int(r.U(5))+1, int(r.U(5))+1
	r.U(5) // time_offset_length
	return cpb, dpb
}

// skipAVCScalingList skips a scaling_list() of size coefficients (7.3.2.1.1.1).
func skipAVCScalingList(r *bits.Reader, size int) {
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
