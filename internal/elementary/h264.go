package elementary

import (
	"bytes"
	"errors"
	"fmt"
	"io"

	"github.com/gravity-zero/mkvgo/internal/codec/bits"
	"github.com/gravity-zero/mkvgo/internal/codec/h26x"
	"github.com/gravity-zero/mkvgo/mkv"
)

// avcSPS is what this reader takes from an H.264 sequence parameter set.
type avcSPS struct {
	id                             uint32
	profile, constraints, level    uint32
	chroma, depthY, depthC         uint32
	sepColour                      bool
	log2MaxFrameNum, log2MaxPOCLsb int
	pocType                        uint32
	deltaAlwaysZero                bool
	offNonRef, offTopBottom        int32
	refOffsets                     []int32
	frameMbsOnly                   bool
	widthMbs, heightMbs            uint32 // the frame's, in macroblocks
	width, height                  uint32 // cropped
	timing, fixedRate              bool
	units, scale                   uint32
	reorder                        int // max_num_reorder_frames, -1 when the VUI states none
}

// avcPPS is what a slice header needs from an H.264 picture parameter set.
type avcPPS struct {
	sps  uint32
	bfpo bool // bottom_field_pic_order_in_frame_present_flag
}

// avcSlice is a slice header's fields up to its picture order count, the ones that tell pictures apart.
type avcSlice struct {
	nalType, refIdc       byte
	sliceType, pps        uint32
	frameNum, idrPicID    uint32
	lsb                   uint32
	deltaBottom, d0, d1   int32
	field, bottom, intra  bool
	pocType               uint32
	hasDeltaBottom, hasD1 bool
}

// avcCodec parses H.264 NAL units in stream order.
type avcCodec struct {
	sps   map[uint32]*avcSPS
	pps   map[uint32]avcPPS
	track *avcSPS // the sequence the track is described from: a later SPS must not change it
	rbsp  []byte
	prev  avcSlice
	slice bool // prev holds a slice
	// firstField: the picture prev belongs to is a field whose frame's other field has not come
	firstField bool
	// order-count state (8.2.1)
	prevRefMsb, prevRefLsb int64
	prevFrameNum           uint32
	prevFrameNumOffset     int64
}

func (c *avcCodec) name() string { return "H.264" }

// avcLevelMaxDpbMbs is MaxDpbMbs per level_idc (Table A-1), for the reorder depth an SPS without one implies.
var avcLevelMaxDpbMbs = map[uint32]uint32{9: 396, 10: 396, 11: 900, 12: 2376, 13: 2376, 20: 2376, 21: 4752, 22: 8100, 30: 8100,
	31: 18000, 32: 20480, 40: 32768, 41: 32768, 42: 34816, 50: 110400, 51: 184320, 52: 184320, 60: 696320, 61: 696320, 62: 696320}

// reorderDepth is the VUI's max_num_reorder_frames, else 0 for POC type 2 or an intra profile, else the level's
// MaxDpbFrames (E.2.1), 16 for an unknown level.
func (s *avcSPS) reorderDepth() int {
	switch {
	case s.reorder >= 0:
		return min(s.reorder, 16)
	case s.pocType == 2:
		return 0
	}
	switch s.profile {
	case 44, 86, 100, 110, 122, 244:
		if s.constraints&0x10 != 0 { // constraint_set3_flag: intra only
			return 0
		}
	}
	mbs, ok := avcLevelMaxDpbMbs[s.level]
	if !ok || s.widthMbs*s.heightMbs == 0 {
		return 16
	}
	return int(min(mbs/(s.widthMbs*s.heightMbs), 16))
}

var errAVCSPS = h26xShort("its SPS cannot be read")

// parseAVCSPS reads an SPS RBSP (the NAL header left out) through its VUI.
func parseAVCSPS(rbsp []byte) (*avcSPS, error) {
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
		parseAVCVUI(r, s)
	}
	if r.Err {
		return nil, errAVCSPS
	}
	return s, nil
}

// parseAVCVUI reads the VUI through its bitstream restriction: the timing and the reorder depth.
func parseAVCVUI(r *bits.Reader, s *avcSPS) {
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
		avcSkipHRD(r)
	}
	if vcl = r.Flag(); vcl {
		avcSkipHRD(r)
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

func avcSkipHRD(r *bits.Reader) {
	n := r.UEMax(31) + 1
	r.U(8)
	for i := uint32(0); i < n && !r.Err; i++ {
		r.UE()
		r.UE()
		r.U(1)
	}
	r.U(20)
}

// sameSequence reports whether o describes the stream s does, as far as a decoder record states it.
func (s *avcSPS) sameSequence(o *avcSPS) bool {
	return s.profile == o.profile && s.chroma == o.chroma && s.depthY == o.depthY && s.depthC == o.depthC &&
		s.width == o.width && s.height == o.height && s.frameMbsOnly == o.frameMbsOnly
}

func (c *avcCodec) parse(nal []byte) (h26xNAL, error) {
	if nal[0]&0x80 != 0 {
		return h26xNAL{kind: h26xOpener}, errors.New("its header sets the forbidden bit: this is not an H.264 NAL unit")
	}
	t := nal[0] & 0x1F
	switch t {
	case 1, 5:
		return c.parseSlice(nal)
	case 2, 3, 4:
		return h26xNAL{kind: h26xSlice}, errors.New("it is a data-partitioned slice (Extended profile), which is not supported; re-encode the stream without data partitioning")
	case 7:
		info := h26xNAL{kind: h26xOpener, param: true}
		c.rbsp = h26x.AppendRBSP(c.rbsp[:0], nal[1:])
		s, err := parseAVCSPS(c.rbsp)
		if err != nil {
			return info, err
		}
		if c.track != nil && !c.track.sameSequence(s) {
			return info, fmt.Errorf("its SPS changes the stream from %s to %s, which one track's CodecPrivate cannot describe; cut the stream there and give each part as its own track", c.track, s)
		}
		c.sps[s.id] = s
		info.paramKey = 7<<16 | s.id
		return info, nil
	case 8:
		info := h26xNAL{kind: h26xOpener, param: true}
		c.rbsp = h26x.AppendRBSP(c.rbsp[:0], nal[1:min(len(nal), 64)])
		r := &bits.Reader{Data: c.rbsp}
		id, sps := r.UEMax(255), r.UEMax(31)
		r.U(1) // entropy_coding_mode_flag
		bfpo := r.Flag()
		if r.Err {
			return info, h26xShort("its PPS cannot be read")
		}
		c.pps[id] = avcPPS{sps: sps, bfpo: bfpo}
		info.paramKey = 8<<16 | id
		return info, nil
	case 13:
		c.rbsp = h26x.AppendRBSP(c.rbsp[:0], nal[1:min(len(nal), 16)])
		r := &bits.Reader{Data: c.rbsp}
		id := r.UEMax(31)
		return h26xNAL{kind: h26xTail, param: !r.Err, paramKey: 13<<16 | id}, nil
	case 6, 9, 14, 15, 16, 17, 18:
		return h26xNAL{kind: h26xOpener}, nil
	}
	return h26xNAL{kind: h26xTail}, nil
}

func (s *avcSPS) String() string {
	return fmt.Sprintf("profile %d, %dx%d, chroma format %d, %d bits", s.profile, s.width, s.height, s.chroma, s.depthY)
}

// parseSlice reads a slice header up to its order count, tells whether it opens a picture (7.4.1.2.4) and, when
// it does, derives the picture's order count (8.2.1).
func (c *avcCodec) parseSlice(nal []byte) (h26xNAL, error) {
	info := h26xNAL{kind: h26xSlice}
	c.rbsp = h26x.AppendRBSP(c.rbsp[:0], nal[1:min(len(nal), 96)])
	r := &bits.Reader{Data: c.rbsp}
	sl := avcSlice{nalType: nal[0] & 0x1F, refIdc: nal[0] >> 5 & 3}
	info.newPic = r.UE() == 0 && !r.Err // first_mb_in_slice: provisional, for a header cut short
	sl.sliceType = r.UEMax(9)
	sl.pps = r.UEMax(255)
	if r.Err {
		return info, h26xShort("its slice header cannot be read")
	}
	pps, ok := c.pps[sl.pps]
	if !ok {
		return info, fmt.Errorf("its slice names PPS %d, which the stream has not carried before it", sl.pps)
	}
	sps, ok := c.sps[pps.sps]
	if !ok {
		return info, fmt.Errorf("its slice's PPS names SPS %d, which the stream has not carried before it", pps.sps)
	}
	if sps.sepColour {
		r.U(2)
	}
	sl.frameNum = r.U(sps.log2MaxFrameNum)
	if !sps.frameMbsOnly {
		if sl.field = r.Flag(); sl.field {
			sl.bottom = r.Flag()
		}
	}
	if sl.nalType == 5 {
		sl.idrPicID = r.UEMax(65535)
	}
	sl.pocType = sps.pocType
	switch sps.pocType {
	case 0:
		sl.lsb = r.U(sps.log2MaxPOCLsb)
		if sl.hasDeltaBottom = pps.bfpo && !sl.field; sl.hasDeltaBottom {
			sl.deltaBottom = r.SE()
		}
	case 1:
		if !sps.deltaAlwaysZero {
			sl.d0 = r.SE()
			if sl.hasD1 = pps.bfpo && !sl.field; sl.hasD1 {
				sl.d1 = r.SE()
			}
		}
	}
	if r.Err {
		return info, h26xShort("its slice header is cut short")
	}
	sl.intra = sl.sliceType%5 == 2 || sl.sliceType%5 == 4
	info.intra = sl.intra
	info.newPic = !c.slice || c.newPicture(sl)
	if info.newPic {
		// A field is the second of its frame when the picture before it is that frame's other field, alone so far.
		info.field = sl.field
		info.second = c.slice && c.firstField && sl.field && sl.bottom != c.prev.bottom && sl.frameNum == c.prev.frameNum &&
			(sl.nalType != 5 || c.prev.nalType == 5)
		c.firstField = sl.field && !info.second
		info.poc = c.order(sl, sps)
		info.key = sl.nalType == 5 && !info.second
		info.newPeriod = info.key
	}
	c.prev, c.slice = sl, true
	return info, nil
}

// newPicture reports whether sl opens a picture the previous slice did not belong to (7.4.1.2.4).
func (c *avcCodec) newPicture(sl avcSlice) bool {
	p := c.prev
	switch {
	case sl.frameNum != p.frameNum, sl.pps != p.pps, sl.field != p.field, sl.bottom != p.bottom,
		(sl.refIdc == 0) != (p.refIdc == 0), (sl.nalType == 5) != (p.nalType == 5),
		sl.nalType == 5 && p.nalType == 5 && sl.idrPicID != p.idrPicID, sl.pocType != p.pocType:
		return true
	case sl.pocType == 0:
		return sl.lsb != p.lsb || sl.deltaBottom != p.deltaBottom
	case sl.pocType == 1:
		return sl.d0 != p.d0 || sl.d1 != p.d1
	}
	return false
}

// order derives the picture's order count: a frame's is the lower of its two fields', a field's its own (8.2.1). A memory management
// operation 5 is not seen: it would need the whole slice header.
func (c *avcCodec) order(sl avcSlice, sps *avcSPS) int64 {
	idr := sl.nalType == 5
	frameNumOffset := c.prevFrameNumOffset
	switch {
	case idr:
		frameNumOffset = 0
	case c.prevFrameNum > sl.frameNum:
		frameNumOffset += int64(1) << sps.log2MaxFrameNum
	}
	defer func() { c.prevFrameNum, c.prevFrameNumOffset = sl.frameNum, frameNumOffset }()
	var top, bottom int64
	switch sps.pocType {
	case 0:
		if idr {
			c.prevRefMsb, c.prevRefLsb = 0, 0
		}
		maxLsb := int64(1) << sps.log2MaxPOCLsb
		lsb, msb := int64(sl.lsb), c.prevRefMsb
		switch {
		case lsb < c.prevRefLsb && c.prevRefLsb-lsb >= maxLsb/2:
			msb += maxLsb
		case lsb > c.prevRefLsb && lsb-c.prevRefLsb > maxLsb/2:
			msb -= maxLsb
		}
		if sl.refIdc != 0 {
			c.prevRefMsb, c.prevRefLsb = msb, lsb
		}
		top = msb + lsb
		bottom = top + int64(sl.deltaBottom)
	case 1:
		n := int64(len(sps.refOffsets))
		abs := int64(0)
		if n != 0 {
			abs = frameNumOffset + int64(sl.frameNum)
		}
		if sl.refIdc == 0 && abs > 0 {
			abs--
		}
		expected := int64(0)
		if abs > 0 {
			var cycleDelta int64
			for _, o := range sps.refOffsets {
				cycleDelta += int64(o)
			}
			cycle, in := (abs-1)/n, (abs-1)%n
			expected = cycle * cycleDelta
			for i := int64(0); i <= in; i++ {
				expected += int64(sps.refOffsets[i])
			}
		}
		if sl.refIdc == 0 {
			expected += int64(sps.offNonRef)
		}
		top = expected + int64(sl.d0)
		bottom = top + int64(sps.offTopBottom) + int64(sl.d1)
	default:
		if !idr {
			top = 2 * (frameNumOffset + int64(sl.frameNum))
			if sl.refIdc == 0 {
				top--
			}
		}
		bottom = top
	}
	switch {
	case sl.field && sl.bottom:
		return bottom
	case sl.field:
		return top
	}
	return min(top, bottom)
}

// OpenH264 reads an H.264 Annex-B stream (.h264) as Demux writes it: an avcC from its leading SPS/PPS, access units in
// stream order timed by display rank at the VUI's fixed rate, else frameRate (0: none), else the VUI clock
// though not marked fixed: a variable-rate stream comes back on that constant grid.
func OpenH264(r io.Reader, frameRate float64) (Stream, error) {
	s := &h26xStream{nals: h26xNALs{src: newSource(r)}}
	if frameRate != 0 && !h26xRateOK(frameRate) {
		return nil, fmt.Errorf("frame rate %v cannot time frames; give one between 0.001 and 1000000 frames per second, or 0 to take the stream's", frameRate)
	}
	cut, ok := h26xOpenNALs(&s.nals)
	if !ok {
		return nil, errors.New("not an H.264 elementary stream: it holds no start code; give an H.264 stream in Annex-B (.h264)")
	}
	c := &avcCodec{sps: map[uint32]*avcSPS{}, pps: map[uint32]avcPPS{}}
	s.codec = c
	// A stream cut inside a group of pictures starts at its first IDR picture: what comes before cannot be decoded.
	opens := func(nal []byte) int {
		switch t := nal[0] & 0x1F; {
		case t == 5 || t == 7:
			return h26xOpensStream
		case t >= 1 && t <= 4:
			return h26xNoStart
		}
		return h26xOther
	}
	lead, skipped, err := h26xLeadAtKey(&s.nals, c, cut, opens, func(h26xLead) bool { return c.prev.nalType == 5 }, func() {})
	if err != nil {
		return nil, err
	}
	s.skippedHead = skipped
	first := c.prev
	sps := c.sps[c.pps[first.pps].sps]
	c.track = sps
	if err := h26xOpen(s, lead); err != nil {
		return nil, err
	}
	avcC, err := buildAVCC(s.cp)
	if err != nil {
		return nil, err
	}
	// A stream that opens on a field is clocked in fields, each a block half a frame long; one that opens on a frame
	// in frames, a field in it falling half a frame after the picture before it.
	perFrame := uint64(2)
	if s.fieldClock = first.field; s.fieldClock {
		perFrame = 1
	}
	switch {
	case sps.timing && sps.fixedRate:
		s.setTicks(sps.scale, perFrame*uint64(sps.units))
	case h26xRateOK(frameRate):
		s.setRate(0, 0, frameRate*float64(2/perFrame))
	case sps.timing: // not marked fixed, as most encoders leave it: the stream's own clock, which frameRate overrides
		s.setTicks(sps.scale, perFrame*uint64(sps.units))
	default:
		return nil, ErrNoFrameRate
	}
	s.depth = sps.reorderDepth()
	if !sps.frameMbsOnly {
		s.depth = 2*s.depth + 1 // the depth is stated in frames, and each may come as two pictures
	}
	w, h := sps.width, sps.height
	s.track = mkv.Track{ID: 1, Type: mkv.VideoTrack, Codec: "h264", CodecPrivate: avcC, Width: &w, Height: &h, DefaultDurationNs: s.track.DefaultDurationNs}
	return s, nil
}

// buildAVCC is the AVCDecoderConfigurationRecord of the record's SPS, PPS and SPS extensions, NAL length 4 bytes.
func buildAVCC(rec [][]byte) ([]byte, error) {
	var sps, pps, ext [][]byte
	for _, n := range rec {
		switch n[0] & 0x1F {
		case 7:
			sps = append(sps, n)
		case 8:
			pps = append(pps, n)
		case 13:
			ext = append(ext, n)
		}
	}
	if len(sps) == 0 || len(pps) == 0 || len(sps) > 31 || len(pps) > 255 || len(sps[0]) < 4 {
		return nil, errors.New("H.264 stream does not open on its SPS and PPS, which the track's CodecPrivate is built from; give the stream with its parameter sets ahead of the first picture")
	}
	out := []byte{1, sps[0][1], sps[0][2], sps[0][3], 0xFF, 0xE0 | byte(len(sps))}
	put := func(list [][]byte) error {
		for _, n := range list {
			if len(n) > 0xFFFF {
				return errors.New("H.264 parameter set longer than a decoder record holds (65535 bytes)")
			}
			out = append(out, byte(len(n)>>8), byte(len(n)))
			out = append(out, n...)
		}
		return nil
	}
	if err := put(sps); err != nil {
		return nil, err
	}
	out = append(out, byte(len(pps)))
	if err := put(pps); err != nil {
		return nil, err
	}
	switch sps[0][1] {
	case 100, 110, 122, 144:
		rbsp := h26x.AppendRBSP(nil, sps[0][1:])
		s, err := parseAVCSPS(rbsp)
		if err != nil {
			return nil, err
		}
		out = append(out, 0xFC|byte(s.chroma), 0xF8|byte(s.depthY-8), 0xF8|byte(s.depthC-8), byte(min(len(ext), 255)))
		if err := put(ext[:min(len(ext), 255)]); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// sniffH264: a start code, a first NAL unit that is a delimiter, an SPS or an SEI of nal_ref_idc 0, and an SPS whole in
// head that reads with a known profile. HEVC's first units read as H.264 types 0, 2, 4, 14 or an SEI of nal_ref_idc 2.
func sniffH264(head []byte) bool {
	nals := h26xSplitHead(head)
	if len(nals) == 0 {
		return false
	}
	switch b := nals[0][0]; {
	case b&0x80 != 0:
		return false
	case b&0x1F == 9, b&0x1F == 7, b&0x1F == 6 && b&0x60 == 0:
	default:
		return false
	}
	for _, n := range nals[:len(nals)-1] { // the last may be cut by the head's end
		if n[0]&0x9F == 7 {
			s, err := parseAVCSPS(h26x.AppendRBSP(nil, n[1:]))
			return err == nil && avcKnownProfile(s.profile)
		}
		if t := n[0] & 0x1F; t == 1 || t == 5 {
			return false
		}
	}
	return false
}

func avcKnownProfile(p uint32) bool {
	switch p {
	case 66, 77, 88, 100, 110, 122, 244, 44, 83, 86, 118, 128, 138, 139, 134, 135:
		return true
	}
	return false
}

// h26xSplitHead splits head after its leading zero bytes and first start code into NAL units, the last running to
// head's end; nil when head does not open on a start code.
func h26xSplitHead(head []byte) [][]byte {
	i := 0
	for i < len(head) && head[i] == 0 {
		i++
	}
	if i < 2 || i >= len(head) || head[i] != 1 {
		return nil
	}
	rest := head[i+1:]
	var out [][]byte
	for len(rest) > 0 {
		j := bytes.Index(rest, h26xStartCode)
		if j < 0 {
			out = append(out, rest)
			break
		}
		n := bytes.TrimRight(rest[:j], "\x00")
		if len(n) > 0 {
			out = append(out, n)
		}
		rest = rest[j+3:]
	}
	return out
}
