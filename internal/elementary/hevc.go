package elementary

import (
	"errors"
	"fmt"
	"io"

	"github.com/gravity-zero/mkvgo/internal/codec/bits"
	"github.com/gravity-zero/mkvgo/internal/codec/h26x"
	"github.com/gravity-zero/mkvgo/mkv"
)

// hevcSPS is what this reader takes from an HEVC sequence parameter set.
type hevcSPS struct {
	id, vps             uint32
	maxSub              uint32
	nesting             bool
	ptl                 []byte // general profile_tier_level, 12 bytes
	chroma              uint32
	sepColour           bool
	width, height       uint32 // cropped
	depthY, depthC      uint32
	log2MaxPOCLsb       int
	reorder             int // sps_max_num_reorder_pics of the highest sub-layer
	sliceAddrBits       int
	fieldSeq            bool
	timing              bool
	units, scale        uint32
	picWidth, picHeight uint32
}

type hevcPPS struct {
	sps                   uint32
	dependentSliceEnabled bool
	outputFlagPresent     bool
	extraSliceHeaderBits  int
}

// hevcCodec parses HEVC NAL units in stream order.
type hevcCodec struct {
	vpsTiming map[uint32][2]uint32
	sps       map[uint32]*hevcSPS
	pps       map[uint32]hevcPPS
	track     *hevcSPS
	rbsp      []byte
	firstPic  bool // no picture read yet
	afterEOS  bool // an end of sequence came since the last picture
	// the previous picture of TemporalId 0 that is no leading or sub-layer non-reference picture (8.3.1)
	prevLsb, prevMsb int64
	// the last slice segment read
	lastPPS   uint32
	lastIntra bool
	lastSlice bool
}

func (c *hevcCodec) name() string { return "HEVC" }

var errHEVCSPS = h26xShort("its SPS cannot be read")

// hevcSkipPTL skips a profile_tier_level past its general part for maxSub sub-layers.
func hevcSkipSubLayers(r *bits.Reader, maxSub uint32) {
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

// parseHEVCSPS reads an SPS RBSP (the 2-byte NAL header left out) through its VUI timing.
func parseHEVCSPS(rbsp []byte) (*hevcSPS, error) {
	r := &bits.Reader{Data: rbsp}
	s := &hevcSPS{}
	s.vps = r.U(4)
	s.maxSub = r.U(3)
	s.nesting = r.Flag()
	if s.maxSub > 6 || len(rbsp) < 13 {
		return nil, errHEVCSPS
	}
	s.ptl = append([]byte(nil), rbsp[1:13]...)
	r.U(32)
	r.U(32)
	r.U(32)
	hevcSkipSubLayers(r, s.maxSub)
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
		return nil, errHEVCSPS
	}
	size := uint32(1) << ctb
	ctbs := uint64((s.picWidth+size-1)/size) * uint64((s.picHeight+size-1)/size)
	for ctbs > 1<<s.sliceAddrBits {
		s.sliceAddrBits++
	}
	if r.Flag() { // scaling_list_enabled_flag
		if present := r.Flag(); present { // sps_scaling_list_data_present_flag
			hevcSkipScalingLists(r)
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
	hevcSkipShortTermRPS(r, r.UEMax(64))
	if r.Flag() { // long_term_ref_pics_present_flag
		for n := r.UEMax(32); n > 0 && !r.Err; n-- {
			r.U(s.log2MaxPOCLsb)
			r.U(1)
		}
	}
	r.U(1) // sps_temporal_mvp_enabled_flag
	r.U(1) // strong_intra_smoothing_enabled_flag
	if r.Err {
		return nil, errHEVCSPS
	}
	if r.Flag() { // vui_parameters_present_flag
		parseHEVCVUI(r, s)
	}
	return s, nil
}

func hevcSkipScalingLists(r *bits.Reader) {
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

func hevcSkipShortTermRPS(r *bits.Reader, num uint32) {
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

// parseHEVCVUI reads the VUI through its timing: field_seq_flag and the picture clock. A VUI cut short keeps what
// came before.
func parseHEVCVUI(r *bits.Reader, s *hevcSPS) {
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

// parseHEVCVPSTiming reads a VPS RBSP's id and, when it states one, its picture clock.
func parseHEVCVPSTiming(rbsp []byte) (id uint32, units, scale uint32, err error) {
	r := &bits.Reader{Data: rbsp}
	id = r.U(4)
	r.U(2)
	r.U(6) // vps_max_layers_minus1
	maxSub := r.U(3)
	r.U(17)
	if maxSub > 6 {
		return 0, 0, 0, h26xShort("its VPS cannot be read")
	}
	r.U(32)
	r.U(32)
	r.U(32)
	hevcSkipSubLayers(r, maxSub)
	from := maxSub
	if r.Flag() {
		from = 0
	}
	for i := from; i <= maxSub; i++ {
		r.UE()
		r.UE()
		r.UE()
	}
	maxLayerID := int(r.U(6))
	sets := r.UEMax(1023)
	for i := uint32(0); i < sets && !r.Err; i++ {
		r.U(maxLayerID + 1)
	}
	if r.Err {
		return id, 0, 0, nil // the id is enough; a VPS read short states no clock
	}
	if r.Flag() {
		units, scale = r.U(32), r.U(32)
		if r.Err {
			units, scale = 0, 0
		}
	}
	return id, units, scale, nil
}

// sameSequence reports whether o describes the stream s does, as far as a decoder record states it.
func (s *hevcSPS) sameSequence(o *hevcSPS) bool {
	return string(s.ptl) == string(o.ptl) && s.chroma == o.chroma && s.depthY == o.depthY && s.depthC == o.depthC &&
		s.width == o.width && s.height == o.height && s.fieldSeq == o.fieldSeq
}

func (s *hevcSPS) String() string {
	return fmt.Sprintf("profile %d, %dx%d, chroma format %d, %d bits", s.ptl[0]&0x1F, s.width, s.height, s.chroma, s.depthY)
}

// hevcRecordSEI reports whether a prefix SEI RBSP holds only messages a decoder record carries: user data
// unregistered (5), mastering display colour volume (137), content light level (144), alternative transfer (147).
func hevcRecordSEI(rbsp []byte) bool {
	i, n := 0, 0
	for ; i < len(rbsp) && rbsp[i] != 0x80; n++ {
		var typ, size int
		for i < len(rbsp) && rbsp[i] == 0xFF {
			typ += 255
			i++
		}
		if i >= len(rbsp) {
			return false
		}
		typ += int(rbsp[i])
		i++
		for i < len(rbsp) && rbsp[i] == 0xFF {
			size += 255
			i++
		}
		if i >= len(rbsp) {
			return false
		}
		size += int(rbsp[i])
		i += 1 + size
		switch typ {
		case 5, 137, 144, 147:
		default:
			return false
		}
	}
	return n > 0 && i == len(rbsp)-1
}

func (c *hevcCodec) parse(nal []byte) (h26xNAL, error) {
	if len(nal) < 2 {
		return h26xNAL{kind: h26xOpener}, errors.New("it is shorter than an HEVC NAL unit header")
	}
	t := nal[0] >> 1 & 0x3F
	layer := (nal[0]&1)<<5 | nal[1]>>3
	tid := int(nal[1]&7) - 1
	if nal[0]&0x80 != 0 || tid < 0 {
		return h26xNAL{kind: h26xOpener}, errors.New("its header is not a legal HEVC NAL unit header")
	}
	if layer != 0 {
		return h26xNAL{kind: h26xTail}, nil // another layer's: it goes with the access unit in progress
	}
	switch {
	case t <= 9 || t >= 16 && t <= 21:
		return c.parseSlice(nal, t, tid)
	case t <= 31:
		return h26xNAL{kind: h26xSlice}, fmt.Errorf("it is a slice of the reserved NAL unit type %d, which no decoder reads", t)
	case t == 32:
		info := h26xNAL{kind: h26xOpener, param: true}
		c.rbsp = h26x.AppendRBSP(c.rbsp[:0], nal[2:])
		id, units, scale, err := parseHEVCVPSTiming(c.rbsp)
		if err != nil {
			return info, err
		}
		c.vpsTiming[id] = [2]uint32{units, scale}
		info.paramKey = 32<<16 | id
		return info, nil
	case t == 33:
		info := h26xNAL{kind: h26xOpener, param: true}
		c.rbsp = h26x.AppendRBSP(c.rbsp[:0], nal[2:])
		s, err := parseHEVCSPS(c.rbsp)
		if err != nil {
			return info, err
		}
		if c.track != nil && !c.track.sameSequence(s) {
			return info, fmt.Errorf("its SPS changes the stream from %s to %s, which one track's CodecPrivate cannot describe; cut the stream there and give each part as its own track", c.track, s)
		}
		c.sps[s.id] = s
		info.paramKey = 33<<16 | s.id
		return info, nil
	case t == 34:
		info := h26xNAL{kind: h26xOpener, param: true}
		c.rbsp = h26x.AppendRBSP(c.rbsp[:0], nal[2:min(len(nal), 64)])
		r := &bits.Reader{Data: c.rbsp}
		id, sps := r.UEMax(63), r.UEMax(15)
		p := hevcPPS{sps: sps, dependentSliceEnabled: r.Flag(), outputFlagPresent: r.Flag(), extraSliceHeaderBits: int(r.U(3))}
		if r.Err {
			return info, h26xShort("its PPS cannot be read")
		}
		c.pps[id] = p
		info.paramKey = 34<<16 | id
		return info, nil
	case t == 36:
		c.afterEOS = true
		return h26xNAL{kind: h26xTail}, nil
	case t == 39:
		c.rbsp = h26x.AppendRBSP(c.rbsp[:0], nal[2:])
		return h26xNAL{kind: h26xOpener, recordSEI: hevcRecordSEI(c.rbsp)}, nil
	case t == 35, t >= 41 && t <= 44, t >= 48 && t <= 55:
		return h26xNAL{kind: h26xOpener}, nil
	}
	return h26xNAL{kind: h26xTail}, nil
}

// parseSlice reads a slice segment header up to its order count; a first segment opens a picture, whose order
// count it derives (8.3.1).
func (c *hevcCodec) parseSlice(nal []byte, t byte, tid int) (h26xNAL, error) {
	info := h26xNAL{kind: h26xSlice}
	c.rbsp = h26x.AppendRBSP(c.rbsp[:0], nal[2:min(len(nal), 96)])
	r := &bits.Reader{Data: c.rbsp}
	first := r.Flag()
	info.newPic = first // provisional, for a header cut short
	irap := t >= 16 && t <= 21
	if irap {
		r.U(1) // no_output_of_prior_pics_flag
	}
	ppsID := r.UEMax(63)
	if r.Err {
		return info, h26xShort("its slice header cannot be read")
	}
	pps, ok := c.pps[ppsID]
	if !ok {
		return info, fmt.Errorf("its slice names PPS %d, which the stream has not carried before it", ppsID)
	}
	sps, ok := c.sps[pps.sps]
	if !ok {
		return info, fmt.Errorf("its slice's PPS names SPS %d, which the stream has not carried before it", pps.sps)
	}
	c.lastPPS = ppsID
	if sps.fieldSeq {
		return info, errors.New("it codes fields as pictures of their own (field_seq_flag), which is not supported: only frames are; give the stream as frames, or mux the track from the container it came from")
	}
	dependent := false
	if !first {
		if pps.dependentSliceEnabled {
			dependent = r.Flag()
		}
		r.U(sps.sliceAddrBits)
	}
	if !first && !c.lastSlice {
		return info, errors.New("its slice segment continues a picture whose first segment the stream lacks")
	}
	if dependent {
		if r.Err {
			return info, h26xShort("its slice header is cut short")
		}
		info.intra, info.newPic = c.lastIntra, false
		return info, nil
	}
	r.U(pps.extraSliceHeaderBits)
	sliceType := r.UEMax(2)
	if pps.outputFlagPresent {
		r.U(1)
	}
	if sps.sepColour {
		r.U(2)
	}
	var lsb int64
	if t != 19 && t != 20 {
		lsb = int64(r.U(sps.log2MaxPOCLsb))
	}
	if r.Err {
		return info, h26xShort("its slice header is cut short")
	}
	info.intra = sliceType == 2
	c.lastIntra, c.lastSlice = info.intra, true
	if !first {
		return info, nil
	}
	info.key = irap
	noRasl := irap && (t >= 16 && t <= 20 || c.firstPic || c.afterEOS)
	maxLsb := int64(1) << sps.log2MaxPOCLsb
	msb := int64(0)
	if !noRasl {
		msb = c.prevMsb
		switch {
		case lsb < c.prevLsb && c.prevLsb-lsb >= maxLsb/2:
			msb += maxLsb
		case lsb > c.prevLsb && lsb-c.prevLsb > maxLsb/2:
			msb -= maxLsb
		}
	}
	info.poc = msb + lsb
	info.newPeriod = noRasl
	leadingOrSLNR := t >= 6 && t <= 9 || t <= 14 && t%2 == 0
	if tid == 0 && !leadingOrSLNR {
		c.prevLsb, c.prevMsb = info.poc&(maxLsb-1), info.poc-info.poc&(maxLsb-1)
	}
	c.firstPic, c.afterEOS = false, false
	return info, nil
}

// OpenHEVC reads an HEVC Annex-B stream (.hevc) as Demux writes it: an hvcC from its leading VPS/SPS/PPS, access units
// in stream order timed by display rank at the SPS VUI's rate, else the VPS's, else frameRate (0: none).
func OpenHEVC(r io.Reader, frameRate float64) (Stream, error) {
	s := &h26xStream{nals: h26xNALs{src: newSource(r)}}
	if frameRate != 0 && !h26xRateOK(frameRate) {
		return nil, fmt.Errorf("frame rate %v cannot time frames; give one between 0.001 and 1000000 frames per second, or 0 to take the stream's", frameRate)
	}
	cut, ok := h26xOpenNALs(&s.nals)
	if !ok {
		return nil, errors.New("not an HEVC elementary stream: it holds no start code; give an HEVC stream in Annex-B (.hevc)")
	}
	c := &hevcCodec{vpsTiming: map[uint32][2]uint32{}, sps: map[uint32]*hevcSPS{}, pps: map[uint32]hevcPPS{}, firstPic: true}
	s.codec = c
	// A stream cut inside a group of pictures starts at its first IRAP picture (IDR, CRA or BLA).
	opens := func(nal []byte) int {
		switch t := nal[0] >> 1 & 0x3F; {
		case t >= 16 && t <= 21 || t == 32 || t == 33:
			return h26xOpensStream
		case t <= 9:
			return h26xNoStart
		}
		return h26xOther
	}
	lead, skipped, err := h26xLeadAtKey(&s.nals, c, cut, opens, func(l h26xLead) bool { return l.infos[len(l.infos)-1].key }, func() { c.firstPic = true })
	if err != nil {
		return nil, err
	}
	s.skippedHead = skipped
	sps := c.sps[c.pps[c.lastPPS].sps]
	c.track = sps
	if err := h26xOpen(s, lead); err != nil {
		return nil, err
	}
	hvcC, err := buildHVCC(s.cp, sps)
	if err != nil {
		return nil, err
	}
	vps := c.vpsTiming[sps.vps]
	switch {
	case sps.timing:
		s.setTicks(sps.scale, uint64(sps.units))
	case vps[0] > 0 && vps[1] > 0:
		s.setTicks(vps[1], uint64(vps[0]))
	case h26xRateOK(frameRate):
		s.setRate(0, 0, frameRate)
	default:
		return nil, ErrNoFrameRate
	}
	s.depth = min(sps.reorder, 16)
	w, h := sps.width, sps.height
	s.track = mkv.Track{ID: 1, Type: mkv.VideoTrack, Codec: "hevc", CodecPrivate: hvcC, Width: &w, Height: &h, DefaultDurationNs: s.track.DefaultDurationNs}
	return s, nil
}

// buildHVCC is the HEVCDecoderConfigurationRecord of the record's NAL units, in arrays by type, NAL length 4 bytes.
func buildHVCC(rec [][]byte, sps *hevcSPS) ([]byte, error) {
	var order []byte
	arrays := map[byte][][]byte{}
	for _, n := range rec {
		t := n[0] >> 1 & 0x3F
		if arrays[t] == nil {
			order = append(order, t)
		}
		arrays[t] = append(arrays[t], n)
	}
	if arrays[32] == nil || arrays[33] == nil || arrays[34] == nil {
		return nil, errors.New("HEVC stream does not open on its VPS, SPS and PPS, which the track's CodecPrivate is built from; give the stream with its parameter sets ahead of the first picture")
	}
	out := []byte{1}
	out = append(out, sps.ptl...)
	nest := byte(0)
	if sps.nesting {
		nest = 1
	}
	out = append(out, 0xF0, 0, 0xFC, 0xFC|byte(sps.chroma), 0xF8|byte(sps.depthY-8), 0xF8|byte(sps.depthC-8), 0, 0,
		byte(sps.maxSub+1)<<3|nest<<2|3, byte(len(order)))
	for _, t := range order {
		list := arrays[t]
		out = append(out, t, byte(len(list)>>8), byte(len(list)))
		for _, n := range list {
			if len(n) > 0xFFFF {
				return nil, errors.New("HEVC parameter set longer than a decoder record holds (65535 bytes)")
			}
			out = append(out, byte(len(n)>>8), byte(len(n)))
			out = append(out, n...)
		}
	}
	return out, nil
}

// sniffHEVC: a start code, a first NAL unit of layer 0 that is a VPS, SPS, delimiter or prefix SEI, and an SPS whole
// in head that reads. H.264's SPS and delimiter read as HEVC layers past 0, its SEI as a slice, its PPS as type 52.
func sniffHEVC(head []byte) bool {
	nals := h26xSplitHead(head)
	if len(nals) == 0 || len(nals[0]) < 2 {
		return false
	}
	n0 := nals[0]
	if n0[0]&0x81 != 0 || n0[1]>>3 != 0 || n0[1]&7 == 0 {
		return false
	}
	switch n0[0] >> 1 {
	case 32, 33, 35, 39:
	default:
		return false
	}
	for _, n := range nals[:len(nals)-1] { // the last may be cut by the head's end
		if len(n) < 2 || n[0]&0x80 != 0 {
			return false
		}
		switch t := n[0] >> 1; {
		case t == 33 && n[0]&1 == 0 && n[1]>>3 == 0:
			_, err := parseHEVCSPS(h26x.AppendRBSP(nil, n[2:]))
			return err == nil
		case t <= 31:
			return false
		}
	}
	return false
}
