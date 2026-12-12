package reader

// codec_colour.go - derive colour/HDR metadata from the codec bitstream stored in
// Track.CodecPrivate, as a FALLBACK for when the Matroska container Colour element
// (0x55B0) did not supply a field. The container value always wins per field; this
// only fills gaps. It is pure in-memory parsing of bytes the reader already holds
// (no extra I/O) and is defensive: any malformed/truncated input leaves the colour
// fields untouched (nil) - it never errors or panics, so ReadMeta/Read never fail
// because of bitstream parsing.
//
// Codecs: H.264 (avcC → SPS VUI), HEVC (hvcC header + SPS VUI), AV1 (av1C header +
// sequence-header OBU color_config), VP9 (vpcC fixed fields). Colour values are
// CICP / ITU-T H.273 code points, identical to what the container Colour element
// stores, so they feed the same Track fields and ColorSpaceName()/… mappers.

import (
	"github.com/gravity-zero/mkvgo/internal/codec/av1"
	"github.com/gravity-zero/mkvgo/internal/codec/bits"
	"github.com/gravity-zero/mkvgo/internal/codec/h26x"
	"github.com/gravity-zero/mkvgo/mkv"
)

// bitstreamColour holds the per-field values recovered from a bitstream. Each is
// nil when the bitstream did not carry it.
type bitstreamColour struct {
	primaries *uint16 // CICP colour_primaries
	transfer  *uint16 // CICP transfer_characteristics
	matrix    *uint16 // CICP matrix_coefficients (conventional color_space)
	rng       *uint16 // Matroska Range: 1=limited/tv, 2=full/pc
	bitDepth  *uint16 // luma bit depth (8/10/12)
	spsDepth  bool    // bitDepth comes from the SPS, not a configuration record header
	fpsNum    uint32  // frame rate the SPS VUI timing states, fpsNum/fpsDen; 0 when absent
	fpsDen    uint32
	fpsFixed  bool    // the timing is a frame rate, not a clock that may tick faster (H.264 fixed_frame_rate_flag)
	profile   string  // e.g. "Main 10"
	level     *uint16 // level_idc (conventional level): H.264 10×level, HEVC 30×level, AV1 seq_level_idx
	sarWidth  uint32  // VUI sample aspect ratio width (0 when absent/square)
	sarHeight uint32  // VUI sample aspect ratio height
	width     uint32  // the coded picture after cropping, as the SPS states it; 0 when not read
	height    uint32
	chroma    *uint16    // chroma_format_idc (0 mono, 1 4:2:0, 2 4:2:2, 3 4:4:4); nil unknown
	scanType  string     // "progressive" from H.264 frame_mbs_only_flag=1, "progressive"/"interlaced" from the hvcC source flags; "" unknown
	avc       avcSPSInfo // what H.264 slice headers and SEI need from this SPS
	// HEVC VUI: every picture is a field (field_seq_flag), and picture timing
	// SEI carry pic_struct and source_scan_type (frame_field_info_present_flag).
	hevcFieldSeq, hevcFrameFieldInfo bool
	determined                       bool // the bitstream's colour signalling was read (VUI/color_config),
	// even when it resolves to "unspecified": distinguishes a confirmed-SDR stream
	// from one whose colour could not be read at all. See Track.ColourDetermined.
}

// pixelFormat composes the the conventional pix_fmt string from a chroma_format_idc and a
// luma bit depth, or "" when the chroma is unknown. Covers the planar YUV formats
// real video uses; an unexpected chroma yields "".
func pixelFormat(chroma, bitDepth *uint16) string {
	if chroma == nil {
		return "" // monochrome/unknown handled below for the known cases only
	}
	depth := uint16(8)
	if bitDepth != nil {
		depth = *bitDepth
	}
	suffix := ""
	switch depth {
	case 10:
		suffix = "10le"
	case 12:
		suffix = "12le"
	}
	switch *chroma {
	case 0:
		if suffix == "" {
			return "gray"
		}
		return "gray" + suffix
	case 1:
		return "yuv420p" + suffix
	case 2:
		return "yuv422p" + suffix
	case 3:
		return "yuv444p" + suffix
	}
	return ""
}

// avcSAR is H.264/HEVC Table E-1: aspect_ratio_idc (1-16) → sample aspect ratio
// width:height. Index 0 is unspecified; 255 is Extended_SAR (read inline).
var avcSAR = [17][2]uint16{
	{}, {1, 1}, {12, 11}, {10, 11}, {16, 11}, {40, 33}, {24, 11}, {20, 11},
	{32, 11}, {80, 33}, {18, 11}, {15, 11}, {64, 33}, {160, 99}, {4, 3}, {3, 2}, {2, 1},
}

// gcd64 returns the greatest common divisor of a and b (never 0).
func gcd64(a, b uint64) uint64 {
	for b != 0 {
		a, b = b, a%b
	}
	if a == 0 {
		return 1
	}
	return a
}

func u16p(v uint16) *uint16 { return &v }

// validBitDepth accepts only the bit depths real video uses (8/10/12); a garbage
// value parsed from an adversarial SPS (e.g. a huge Exp-Golomb bit_depth) yields
// nil rather than a nonsense depth.
func validBitDepth(d uint32) *uint16 {
	switch d {
	case 8, 10, 12:
		return u16p(uint16(d))
	}
	return nil
}

// cicpOrNil returns nil for CICP code 2 ("unspecified"), which carries no colour
// information - probers omit the field in that case, and leaving it nil keeps the
// "nil means fall back" contract. Other code points (including 0 = identity/GBR)
// are real and returned as-is.
func cicpOrNil(v uint32) *uint16 {
	if v == 2 {
		return nil
	}
	return u16p(uint16(v))
}

// spsRange converts an SPS/AV1 video_full_range_flag (0=limited, 1=full) to the
// Matroska Range value (1=limited, 2=full) the colour mappers expect.
func spsRange(full bool) *uint16 {
	if full {
		return u16p(2)
	}
	return u16p(1)
}

// FillColourFromCodecPrivate fills any nil colour/HDR field of a video track from
// its codec bitstream (Track.CodecPrivate), the same fallback the Matroska reader
// applies internally. It is exported for probes that assemble tracks outside the
// reader (e.g. the mp4 package, where colour may live only in the SPS VUI and not
// in a colr box). Safe on any input: malformed bitstreams leave the fields nil.
func FillColourFromCodecPrivate(t *mkv.Track) {
	FillFromCodecPrivate(t)
}

// fillColourFromCodecPrivate fills any colour field the container Colour element
// left nil from the codec bitstream. Called for video tracks after the TrackEntry
// is parsed. Safe on any input.
func fillColourFromCodecPrivate(t *mkv.Track) {
	if t.Type == mkv.VideoTrack && (t.Codec == "V_VP8" || t.Codec == "vp8") {
		mergeBitstreamColour(t, &bitstreamColour{chroma: u16p(1), bitDepth: u16p(8)}) // VP8 codes 8-bit 4:2:0 alone
		return
	}
	if t.Type != mkv.VideoTrack || len(t.CodecPrivate) == 0 {
		return
	}
	bc := parseCodecColour(t.Codec, t.CodecPrivate)
	if bc == nil {
		return
	}
	mergeBitstreamColour(t, bc)
}

// mergeBitstreamColour fills any track field the container left nil from a
// bitstream-derived colour - a codec-private SPS, or an in-band SPS read from the
// first sample. Container values always win; the bitstream only fills gaps.
func mergeBitstreamColour(t *mkv.Track, bc *bitstreamColour) {
	if bc.determined {
		t.ColourDetermined = true
	}
	if t.ColorPrimaries == nil && bc.primaries != nil {
		t.ColorPrimaries = bc.primaries
	}
	if t.ColorTransfer == nil && bc.transfer != nil {
		t.ColorTransfer = bc.transfer
	}
	if t.ColorSpace == nil && bc.matrix != nil {
		t.ColorSpace = bc.matrix
	}
	if t.ColorRange == nil && bc.rng != nil {
		t.ColorRange = bc.rng
	}
	if t.VideoBitDepth == nil && bc.bitDepth != nil {
		t.VideoBitDepth = bc.bitDepth
	}
	if t.Profile == "" && bc.profile != "" {
		t.Profile = bc.profile
	}
	if t.Level == nil && bc.level != nil {
		t.Level = bc.level
	}
	if t.PixelFormat == "" {
		if pf := pixelFormat(bc.chroma, t.VideoBitDepth); pf != "" {
			t.PixelFormat = pf
		}
	}
	if t.ScanType == "" && bc.scanType != "" {
		t.ScanType = bc.scanType
	}
	// Progressive video has one possible order; any other keeps an unknown FieldOrder.
	if t.FieldOrder == "" && t.ScanType == "progressive" {
		t.FieldOrder = "progressive"
	}
	// Sample aspect ratio from the SPS VUI → display dimensions, only when the
	// container/pasp did not already supply them (those take precedence) and the
	// pixels are non-square. DisplayWidth:DisplayHeight = (W·sarW):(H·sarH), reduced.
	if t.DisplayWidth == nil && t.DisplayHeight == nil &&
		bc.sarWidth > 0 && bc.sarHeight > 0 && bc.sarWidth != bc.sarHeight &&
		t.Width != nil && t.Height != nil && *t.Width > 0 && *t.Height > 0 {
		dw := uint64(*t.Width) * uint64(bc.sarWidth)
		dh := uint64(*t.Height) * uint64(bc.sarHeight)
		g := gcd64(dw, dh)
		a, b := uint32(dw/g), uint32(dh/g)
		t.DisplayWidth, t.DisplayHeight = &a, &b
	}
}

// parseCodecColour dispatches on the codec and returns the bitstream colour, or
// nil. The deferred recover is a final backstop: the bit reader is bounds-checked,
// but the byte-level header indexing must also never crash the caller.
func parseCodecColour(codec string, cp []byte) (bc *bitstreamColour) {
	defer func() {
		if recover() != nil {
			bc = nil
		}
	}()
	switch codec {
	case "h264", "avc", "V_MPEG4/ISO/AVC":
		return avcColour(cp)
	case "hevc", "h265", "V_MPEGH/ISO/HEVC":
		return hevcColour(cp)
	case "av1", "V_AV1":
		return av1Colour(cp)
	case "vp9", "V_VP9":
		return vp9Colour(cp)
	case "V_MPEG2", "mpeg2":
		return mpeg2Colour(cp)
	default:
		return nil
	}
}

// mpeg2Colour reads the colour_description of the sequence_display_extension (extension id 2) following an MPEG-2 sequence header.
func mpeg2Colour(cp []byte) *bitstreamColour {
	bc := &bitstreamColour{}
	for i := 0; i+5 <= len(cp); i++ {
		if cp[i] != 0 || cp[i+1] != 0 || cp[i+2] != 1 || cp[i+3] != 0xB5 {
			continue
		}
		r := &bits.Reader{Data: cp[i+4:]}
		switch r.U(4) { // extension_start_code_identifier
		case 1: // sequence extension: progressive_sequence 1 makes every frame progressive
			if mpeg2SequenceExtension(r, bc) && bc.scanType == "" {
				bc.scanType = "progressive"
			}
		case 2: // sequence display extension
			if bc.determined {
				continue
			}
			r.U(3) // video_format
			p, t, m := readColourDescription(r)
			if !r.Err {
				bc.primaries, bc.transfer, bc.matrix, bc.determined = p, t, m, true
			}
		}
	}
	if !bc.determined && bc.scanType == "" && bc.profile == "" {
		return nil
	}
	return bc
}

// mpeg2SequenceExtension reads the head of a sequence extension past its id: the
// profile and level, then progressive_sequence, which it returns, then the chroma
// format. The first extension read names the stream; MPEG-2 video is 8 bits.
func mpeg2SequenceExtension(r *bits.Reader, bc *bitstreamColour) (progressive bool) {
	pl := r.U(8) // profile_and_level_indication
	progressive = r.U(1) == 1 && !r.Err
	chroma := r.U(2)
	if r.Err || bc.profile != "" {
		return progressive
	}
	bc.profile, bc.level = mpeg2ProfileLevel(pl)
	if chroma != 0 {
		bc.chroma, bc.bitDepth = u16p(uint16(chroma)), u16p(8)
	}
	return progressive
}

// mpeg2ProfileLevel names profile_and_level_indication (ISO 13818-2 table 8-2,
// and the escape codes of the 4:2:2 profile): the level is its 4-bit code, 8 for Main.
func mpeg2ProfileLevel(pl uint32) (string, *uint16) {
	level := u16p(uint16(pl & 0x0f))
	if pl&0x80 != 0 {
		if pl == 0x85 || pl == 0x82 {
			return "4:2:2", level
		}
		return "", nil
	}
	switch *level {
	case 4, 6, 8, 10:
	default:
		level = nil
	}
	switch (pl >> 4) & 7 {
	case 5:
		return "Simple", level
	case 4:
		return "Main", level
	case 3:
		return "SNR Scalable", level
	case 2:
		return "Spatially Scalable", level
	case 1:
		return "High", level
	}
	return "", nil
}

// nonEmpty reports whether bc carries at least one value worth returning.
func (bc *bitstreamColour) nonEmpty() bool {
	return bc.primaries != nil || bc.transfer != nil || bc.matrix != nil ||
		bc.rng != nil || bc.bitDepth != nil || bc.profile != "" || bc.level != nil ||
		bc.sarWidth != 0 || bc.chroma != nil || bc.scanType != ""
}

// --- H.264 / AVC ---------------------------------------------------------------

func avcColour(cp []byte) *bitstreamColour {
	// AVCDecoderConfigurationRecord: version(1) profile(1) compat(1) level(1)
	// [6 reserved|2 lengthSizeMinusOne](1) [3 reserved|5 numSPS](1) then SPS list.
	if len(cp) < 7 || cp[0] != 1 {
		return nil
	}
	var found *bitstreamColour
	forEachAVCSPS(cp, func(bc *bitstreamColour) bool {
		found = bc
		return true
	})
	return found
}

// forEachAVCSPS parses each readable SPS of an avcC in order, calling fn until it
// returns true; false when the record is malformed, its SPS list cut short.
func forEachAVCSPS(cp []byte, fn func(*bitstreamColour) bool) bool {
	if len(cp) < 7 || cp[0] != 1 {
		return false
	}
	numSPS := int(cp[5] & 0x1f)
	off := 6
	for i := 0; i < numSPS; i++ {
		if off+2 > len(cp) {
			return false
		}
		n := int(cp[off])<<8 | int(cp[off+1])
		off += 2
		if n < 1 || off+n > len(cp) {
			return false
		}
		sps := cp[off : off+n]
		off += n
		if sps[0]&0x1f != 7 { // nal_unit_type 7 = SPS
			continue
		}
		if bc := parseAVCSPS(h26x.RBSP(sps[1:])); bc != nil && fn(bc) {
			return true
		}
	}
	return true
}

// chromaSubsampling is the width and height of a chroma sample in luma samples (SubWidthC, SubHeightC) for a
// chroma_format_idc; 4:2:0 when the SPS states none.
func chromaSubsampling(idc *uint16) (uint32, uint32) {
	if idc == nil {
		return 2, 2
	}
	switch *idc {
	case 1:
		return 2, 2
	case 2:
		return 2, 1
	}
	return 1, 1
}

// PictureSizeFromCodecPrivate returns the coded picture size an H.264 avcC or
// HEVC hvcC states in its SPS, cropping applied; ok is false when the record
// holds no readable SPS or the codec carries none.
// croppedPicture is the picture less its crop, no picture at all when the crop reaches it: a subtraction that
// wrapped gave a width of four billion pixels a sample entry then adopted.
func croppedPicture(width, height, cropW, cropH uint32) (w, h uint32) {
	if cropW >= width || cropH >= height {
		return 0, 0
	}
	return width - cropW, height - cropH
}

// PictureSizeFromCodecPrivate reads the coded picture size, cropping applied, from the SPS of an H.264 or HEVC
// CodecPrivate; ok is false for another codec or a record it cannot parse.
func PictureSizeFromCodecPrivate(codec string, cp []byte) (width, height uint32, ok bool) {
	var bc *bitstreamColour
	switch codec {
	case "h264", "V_MPEG4/ISO/AVC":
		bc = avcColour(cp)
	case "hevc", "V_MPEGH/ISO/HEVC":
		bc = hevcColour(cp)
	}
	if bc == nil || bc.width == 0 || bc.height == 0 {
		return 0, 0, false
	}
	return bc.width, bc.height, true
}

// parseAVCSPS is what the reader keeps of an H.264 SPS, read by the shared parser: nil unless every field through
// the VUI's colour (the whole SPS when it has no VUI) read whole, the colour and bit depth coming from here alone.
func parseAVCSPS(rbsp []byte) *bitstreamColour {
	p := h26x.ParseAVCSPS(rbsp, false)
	if (p.VUI && !p.ColourRead) || (!p.VUI && p.Failed != 0) || len(p.OffsetForRefFrame) > 255 {
		return nil
	}
	bc := &bitstreamColour{level: avcLevel(p.LevelIDC), profile: avcProfileName(p.ProfileIDC, p.Constraints)}
	bc.chroma = u16p(1) // Baseline/Main/Extended are always 4:2:0
	if p.ChromaFormatIDC <= 3 {
		bc.chroma = u16p(uint16(p.ChromaFormatIDC))
	}
	if h26x.AVCHighProfile(p.ProfileIDC) {
		bc.bitDepth = validBitDepth(p.BitDepthLumaMinus8 + 8)
	}
	bc.avc = avcSPSInfo{
		id: p.ID, separatePlanes: p.SeparateColourPlane, mbaff: p.MBAFF, fieldCoding: !p.FrameMbsOnly,
		frameNumBits: int(p.Log2MaxFrameNumMinus4) + 4, pocType: int(p.PicOrderCntType), // the slice side bounds them
		deltaAlwaysZero: p.DeltaPicOrderAlwaysZero, offsetTopBottom: p.OffsetForTopToBottomField,
	}
	if p.PicOrderCntType == 0 {
		bc.avc.pocLsbBits = int(p.Log2MaxPicOrderCntLsbMinus4) + 4
	}
	heightUnits := uint32(2) // a field-coded SPS counts its height in field map units
	if p.FrameMbsOnly {
		bc.scanType, heightUnits = "progressive", 1
	}
	bc.width, bc.height = (p.PicWidthInMbsMinus1+1)*16, heightUnits*(p.PicHeightInMapUnitsMinus1+1)*16
	if p.FrameCropping { // the crop is counted in chroma units
		cropX, cropY := chromaSubsampling(bc.chroma)
		bc.width, bc.height = croppedPicture(bc.width, bc.height, cropX*(p.CropLeft+p.CropRight), cropY*heightUnits*(p.CropTop+p.CropBottom))
	}
	if p.VUI {
		avcVUI(&p, bc)
	}
	if !bc.nonEmpty() {
		return nil
	}
	return bc
}

// avcVUI keeps the VUI of p: the aspect ratio and the colour, read whole, then the timing and what a picture
// timing SEI needs, each kept only when the read reached its end.
func avcVUI(p *h26x.AVCSPS, bc *bitstreamColour) {
	switch {
	case p.AspectRatioIDC == 255: // Extended_SAR
		bc.sarWidth, bc.sarHeight = p.SARWidth, p.SARHeight
	case p.AspectRatioIDC >= 1 && p.AspectRatioIDC <= 16: // Table E-1
		bc.sarWidth, bc.sarHeight = uint32(avcSAR[p.AspectRatioIDC][0]), uint32(avcSAR[p.AspectRatioIDC][1])
	}
	if p.VideoSignalType {
		bc.rng = spsRange(p.FullRange)
		if p.ColourDescription {
			bc.primaries, bc.transfer, bc.matrix = cicpOrNil(p.ColourPrimaries), cicpOrNil(p.TransferCharacteristics), cicpOrNil(p.MatrixCoefficients)
		}
	}
	bc.determined = true // VUI colour signalling parsed (explicit, or confirmed unspecified)
	if p.TimingInfo {    // an H.264 frame lasts 2 ticks
		bc.fpsFixed = p.FixedFrameRate // without it the timing may be a mere clock
		if p.Through(h26x.AVCTiming) && p.NumUnitsInTick > 0 && p.TimeScale > 0 {
			bc.fpsNum, bc.fpsDen = p.TimeScale, 2*p.NumUnitsInTick
		}
	}
	if p.PicStructRead { // a VUI cut short before leaves picStruct false
		bc.avc.cpbDpbDelays, bc.avc.picStruct = p.NalHRD || p.VclHRD, p.PicStruct
		bc.avc.cpbLen, bc.avc.dpbLen = p.CpbRemovalDelayLength, p.DpbOutputDelayLength
	}
}

// readColourDescription reads colour_primaries/transfer/matrix when
// colour_description_present_flag is set, returning nil pointers otherwise.
func readColourDescription(r *bits.Reader) (primaries, transfer, matrix *uint16) {
	if r.U(1) != 1 { // colour_description_present_flag
		return nil, nil, nil
	}
	return cicpOrNil(r.U(8)), cicpOrNil(r.U(8)), cicpOrNil(r.U(8))
}

// avcProfileName is the conventional prober spelling of an H.264 profile.
// The constraint_set flags (Annex A) qualify the profile_idc: set1 on Baseline
// is Constrained Baseline, set4+set5 on High is Constrained High, set3 on the
// High 10 / 4:2:2 / 4:4:4 profiles is the Intra variant - a player's codec
// string and its decoder support key on the qualified name (avc1.4240xx vs
// 4200xx).
func avcProfileName(idc, constraints uint32) string {
	set1 := constraints&0x40 != 0
	set3 := constraints&0x10 != 0
	set4 := constraints&0x08 != 0
	set5 := constraints&0x04 != 0
	switch idc {
	case 66:
		if set1 {
			return "Constrained Baseline"
		}
		return "Baseline"
	case 77:
		return "Main"
	case 88:
		return "Extended"
	case 100:
		if set4 && set5 {
			return "Constrained High"
		}
		return "High"
	case 110:
		if set3 {
			return "High 10 Intra"
		}
		return "High 10"
	case 122:
		if set3 {
			return "High 4:2:2 Intra"
		}
		return "High 4:2:2"
	case 244:
		if set3 {
			return "High 4:4:4 Intra"
		}
		return "High 4:4:4 Predictive"
	case 44:
		return "CAVLC 4:4:4 Intra"
	}
	return ""
}

// --- HEVC ----------------------------------------------------------------------

func hevcColour(cp []byte) *bitstreamColour {
	// HEVCDecoderConfigurationRecord: 23-byte header then NAL arrays. The header
	// already carries general_profile_idc (byte 1, low 5 bits) and
	// bitDepthLumaMinus8 (byte 17, low 3 bits); the SPS VUI carries the colour.
	if len(cp) < 23 || cp[0] != 1 {
		return nil
	}
	bc := &bitstreamColour{}
	bc.bitDepth = validBitDepth(uint32(cp[17]&0x07) + 8)
	bc.profile = hevcProfileName(cp[1] & 0x1f)
	bc.scanType = hevcScanType(cp[6])
	// Main and Main 10 are 4:2:0 by profile definition, so the chroma is known from
	// the hvcC header even when the SPS is in-band (hev1, no NAL arrays here). The
	// SPS, when present, overrides with its exact chroma_format_idc.
	switch cp[1] & 0x1f {
	case 1, 2:
		bc.chroma = u16p(1)
	}

	numArrays := int(cp[22])
	off := 23
	for a := 0; a < numArrays; a++ {
		if off+3 > len(cp) {
			break
		}
		nalType := cp[off] & 0x3f
		count := int(cp[off+1])<<8 | int(cp[off+2])
		off += 3
		for n := 0; n < count; n++ {
			if off+2 > len(cp) {
				return bc
			}
			ln := int(cp[off])<<8 | int(cp[off+1])
			off += 2
			if ln < 2 || off+ln > len(cp) {
				return bc
			}
			nal := cp[off : off+ln]
			off += ln
			if nalType == 33 { // SPS_NUT
				parseHEVCSPS(h26x.RBSP(nal[2:]), bc) // strip 2-byte NAL header
			}
		}
	}
	if bc.scanType == "" && bc.hevcFieldSeq { // the source flags left it open; every picture is a field
		bc.scanType = "interlaced"
	}
	// A Main 10 header saying 8 bits contradicts its profile (seen on real files whose stream is 10-bit): the profile wins.
	if !bc.spsDepth && cp[1]&0x1f == 2 && bc.bitDepth != nil && *bc.bitDepth == 8 {
		bc.bitDepth = u16p(10)
	}
	return bc
}

// hevcScanType reads the two source flags that open the 48-bit
// general_constraint_indicator_flags of the hvcC header (byte 6, bits 7 and 6:
// general_progressive_source_flag, general_interlaced_source_flag). One flag set
// names the scan type; both set means the stream mixes the two and each picture
// says for itself (pic_struct), neither set means unspecified - both "" here.
// Header-only, so it holds for hev1 with an in-band SPS too. Neither flag says
// which field comes first: the scan type never yields a field order.
func hevcScanType(constraint0 byte) string {
	progressive := constraint0&0x80 != 0
	interlaced := constraint0&0x40 != 0
	switch {
	case progressive && !interlaced:
		return "progressive"
	case interlaced && !progressive:
		return "interlaced"
	}
	return ""
}

// parseHEVCSPS completes bc from an HEVC SPS read by the shared parser. It keeps each field the read reached: the
// level, the chroma format and the picture size as read, the bit depth, the VUI's aspect ratio, colour, field
// flags and timing each only when the read had not failed by its end.
func parseHEVCSPS(rbsp []byte, bc *bitstreamColour) {
	p := h26x.ParseHEVCSPS(rbsp, false)
	bc.level = hevcLevel(p.GeneralLevelIDC) // conventional level, 30×level
	if p.ChromaFormatIDC <= 3 {
		bc.chroma = u16p(uint16(p.ChromaFormatIDC))
	}
	bc.width, bc.height = p.PicWidth, p.PicHeight
	if p.ConformanceWindow { // the window is counted in chroma units
		cropX, cropY := chromaSubsampling(bc.chroma)
		bc.width, bc.height = croppedPicture(bc.width, bc.height, cropX*(p.ConfLeft+p.ConfRight), cropY*(p.ConfTop+p.ConfBottom))
	}
	if p.Through(h26x.HEVCBitDepth) { // the stream's own, over the hvcC header's
		bc.bitDepth, bc.spsDepth = validBitDepth(p.BitDepthLumaMinus8+8), true
	}
	if !p.VUI {
		return
	}
	switch {
	case p.AspectRatioIDC == 255: // EXTENDED_SAR
		if p.Through(h26x.HEVCAspect) {
			bc.sarWidth, bc.sarHeight = p.SARWidth, p.SARHeight
		}
	case p.AspectRatioIDC >= 1 && p.AspectRatioIDC <= 16: // Table E-1
		bc.sarWidth, bc.sarHeight = uint32(avcSAR[p.AspectRatioIDC][0]), uint32(avcSAR[p.AspectRatioIDC][1])
	}
	if !p.Through(h26x.HEVCColour) {
		return // do not commit partially-read colour
	}
	if p.VideoSignalType {
		bc.rng = spsRange(p.FullRange)
		if p.ColourDescription {
			bc.primaries, bc.transfer, bc.matrix = cicpOrNil(p.ColourPrimaries), cicpOrNil(p.TransferCharacteristics), cicpOrNil(p.MatrixCoefficients)
		} else {
			bc.primaries, bc.transfer, bc.matrix = nil, nil, nil
		}
	}
	bc.determined = true // VUI colour signalling parsed (explicit, or confirmed unspecified)
	if p.Through(h26x.HEVCFieldInfo) {
		bc.hevcFieldSeq, bc.hevcFrameFieldInfo = p.FieldSeq, p.FrameFieldInfo
	}
	if p.TimingInfo { // an HEVC picture lasts 1 tick, at a fixed rate
		bc.fpsFixed = true
		if p.Through(h26x.HEVCTiming) && p.NumUnitsInTick > 0 && p.TimeScale > 0 {
			bc.fpsNum, bc.fpsDen = p.TimeScale, p.NumUnitsInTick
		}
	}
}

func hevcProfileName(profileIDC byte) string {
	switch profileIDC {
	case 1:
		return "Main"
	case 2:
		return "Main 10"
	case 3:
		return "Main Still Picture"
	case 4:
		return "Range Extensions"
	}
	return ""
}

// --- AV1 -----------------------------------------------------------------------

func av1Colour(cp []byte) *bitstreamColour {
	// AV1CodecConfigurationRecord: 4-byte header then configOBUs.
	if len(cp) < 4 || cp[0]&0x80 == 0 { // marker bit
		return nil
	}
	bc := &bitstreamColour{}
	seqProfile := uint32(cp[1] >> 5)
	highBitDepth := uint32(cp[2]>>6) & 1
	twelveBit := uint32(cp[2]>>5) & 1
	switch {
	case seqProfile == 2 && highBitDepth == 1:
		if twelveBit == 1 {
			bc.bitDepth = u16p(12)
		} else {
			bc.bitDepth = u16p(10)
		}
	case highBitDepth == 1:
		bc.bitDepth = u16p(10)
	default:
		bc.bitDepth = u16p(8)
	}
	bc.profile = av1ProfileName(seqProfile)
	parseAV1OBUs(cp[4:], seqProfile, bc)
	return bc
}

func parseAV1OBUs(b []byte, seqProfile uint32, bc *bitstreamColour) {
	i := 0
	for i < len(b) {
		hdr := b[i]
		i++
		obuType := (hdr >> 3) & 0xf
		ext := (hdr >> 2) & 1
		hasSize := (hdr >> 1) & 1
		if ext == 1 {
			if i >= len(b) {
				return
			}
			i++
		}
		size := len(b) - i
		if hasSize == 1 {
			sz, n := av1.Leb128(b[i:])
			if n == 0 || sz > uint64(len(b)-i-n) { // compared before the int conversion: it wrapped on 32 bits
				return
			}
			i += n
			size = int(sz)
		}
		if size < 0 || i+size > len(b) {
			return
		}
		if obuType == 1 { // OBU_SEQUENCE_HEADER
			parseAV1SeqHeader(b[i:i+size], seqProfile, bc)
			return
		}
		i += size
	}
}

func parseAV1SeqHeader(payload []byte, seqProfile uint32, bc *bitstreamColour) {
	r := &bits.Reader{Data: payload}
	r.U(3) // seq_profile
	r.U(1) // still_picture
	reduced := r.U(1)
	if reduced == 1 {
		bc.level = av1Level(r.U(5)) // seq_level_idx[0]
	} else {
		timing := r.U(1)
		decoderModel := uint32(0)
		bufDelayLen := uint32(0) // buffer_delay_length_minus_1 + 1: sizes each operating point's decoder parameters
		if timing == 1 {
			r.U(32)          // num_units_in_display_tick
			r.U(32)          // time_scale
			if r.U(1) == 1 { // equal_picture_interval
				r.UVLC() // num_ticks_per_picture_minus_1
			}
			decoderModel = r.U(1)
			if decoderModel == 1 {
				bufDelayLen = r.U(5) + 1
				r.U(32) // num_units_in_decoding_tick
				r.U(5)  // buffer_removal_time_length_minus_1
				r.U(5)  // frame_presentation_time_length_minus_1
			}
		}
		initialDisplayDelay := r.U(1)
		opCnt := r.U(5) + 1
		for i := uint32(0); i < opCnt; i++ {
			r.U(12) // operating_point_idc
			levelIdx := r.U(5)
			if i == 0 {
				bc.level = av1Level(levelIdx) // seq_level_idx[0] (conventional level)
			}
			if levelIdx > 7 {
				r.U(1) // seq_tier
			}
			if decoderModel == 1 {
				if r.U(1) == 1 { // decoder_model_present_for_this_op
					// operating_parameters_info: decoder_buffer_delay, encoder_buffer_delay (bufDelayLen bits each),
					// low_delay_mode_flag. The colour config follows the operating points: bailing here lost it.
					r.U(int(bufDelayLen))
					r.U(int(bufDelayLen))
					r.U(1)
				}
			}
			if initialDisplayDelay == 1 {
				if r.U(1) == 1 { // initial_display_delay_present_for_this_op
					r.U(4) // initial_display_delay_minus_1
				}
			}
			if r.Err {
				return
			}
		}
	}
	fwBits := r.U(4) + 1
	fhBits := r.U(4) + 1
	r.U(int(fwBits)) // max_frame_width_minus_1
	r.U(int(fhBits)) // max_frame_height_minus_1
	frameIDs := uint32(0)
	if reduced == 0 {
		frameIDs = r.U(1)
	}
	if frameIDs == 1 {
		r.U(4) // delta_frame_id_length_minus_2
		r.U(3) // additional_frame_id_length_minus_1
	}
	r.U(1) // use_128x128_superblock
	r.U(1) // enable_filter_intra
	r.U(1) // enable_intra_edge_filter
	if reduced == 0 {
		r.U(1) // enable_interintra_compound
		r.U(1) // enable_masked_compound
		r.U(1) // enable_warped_motion
		r.U(1) // enable_dual_filter
		enableOrderHint := r.U(1)
		if enableOrderHint == 1 {
			r.U(1) // enable_jnt_comp
			r.U(1) // enable_ref_frame_mvs
		}
		var forceScreen uint32 = 2 // SELECT_SCREEN_CONTENT_TOOLS
		if r.U(1) == 0 {           // seq_choose_screen_content_tools == 0
			forceScreen = r.U(1)
		}
		if forceScreen > 0 {
			if r.U(1) == 0 { // seq_choose_integer_mv == 0
				r.U(1) // seq_force_integer_mv
			}
		}
		if enableOrderHint == 1 {
			r.U(3) // order_hint_bits_minus_1
		}
	}
	r.U(1) // enable_superres
	r.U(1) // enable_cdef
	r.U(1) // enable_restoration
	parseAV1ColorConfig(r, seqProfile, bc)
}

func parseAV1ColorConfig(r *bits.Reader, seqProfile uint32, bc *bitstreamColour) {
	highBitDepth := r.U(1)
	var bitDepth uint32 = 8
	if seqProfile == 2 && highBitDepth == 1 {
		if r.U(1) == 1 { // twelve_bit
			bitDepth = 12
		} else {
			bitDepth = 10
		}
	} else if highBitDepth == 1 {
		bitDepth = 10
	}
	mono := uint32(0)
	if seqProfile != 1 {
		mono = r.U(1)
	}
	var cp, tc, mc uint32 = 2, 2, 2 // UNSPECIFIED
	if r.U(1) == 1 {                // color_description_present_flag
		cp = r.U(8)
		tc = r.U(8)
		mc = r.U(8)
	}
	if r.Err {
		return
	}
	bc.determined = true // AV1 always carries color_config; it has now been read
	bc.bitDepth = validBitDepth(bitDepth)
	bc.primaries = cicpOrNil(cp)
	bc.transfer = cicpOrNil(tc)
	bc.matrix = cicpOrNil(mc)
	if mono == 1 {
		bc.chroma = u16p(0) // monochrome
		bc.rng = spsRange(r.Flag())
		return
	}
	if cp == 1 && tc == 13 && mc == 0 {
		bc.chroma = u16p(3) // sRGB → 4:4:4
		bc.rng = u16p(2)    // full range implied
		return
	}
	bc.rng = spsRange(r.Flag()) // color_range
	// Chroma subsampling per seq_profile (AV1 spec 5.5.2): profile 0 is always
	// 4:2:0, profile 1 always 4:4:4; profile 2 carries it (4:2:2, or explicit at
	// 12-bit).
	switch seqProfile {
	case 0:
		bc.chroma = u16p(1)
	case 1:
		bc.chroma = u16p(3)
	default: // profile 2
		if bitDepth == 12 {
			sx := r.U(1)
			sy := uint32(0)
			if sx == 1 {
				sy = r.U(1)
			}
			switch {
			case sx == 1 && sy == 1:
				bc.chroma = u16p(1)
			case sx == 1 && sy == 0:
				bc.chroma = u16p(2)
			default:
				bc.chroma = u16p(3)
			}
		} else {
			bc.chroma = u16p(2) // 4:2:2
		}
	}
}

func av1ProfileName(p uint32) string {
	switch p {
	case 0:
		return "Main"
	case 1:
		return "High"
	case 2:
		return "Professional"
	}
	return ""
}

// --- VP9 (vpcC, when present in CodecPrivate) ----------------------------------

func vp9Colour(cp []byte) *bitstreamColour {
	// The Matroska form first: mkvmerge writes the VP9 Codec Feature Metadata
	// records ({id, 1, value}), which read as a vpcC would give a bogus
	// profile and level. The strict walk tells the two apart.
	if m, ok := ParseVP9FeatureMetadata(cp); ok {
		return vp9FeatureColour(m)
	}
	// VPCodecConfigurationRecord (vpcC): version+flags(4) then profile(1) level(1)
	// [bitDepth(4)|chromaSubsampling(3)|videoFullRangeFlag(1)](1) colourPrimaries(1)
	// transferCharacteristics(1) matrixCoefficients(1) ... Some muxers store it
	// without the 4-byte FullBox prefix; accept both lengths defensively.
	var b []byte
	switch {
	case len(cp) >= 12 && cp[0] <= 1: // FullBox: version(1) flags(3)
		b = cp[4:]
	case len(cp) >= 8:
		b = cp
	default:
		return nil
	}
	if len(b) < 6 {
		return nil
	}
	bc := &bitstreamColour{}
	// The VP9 profile is a number (vp09.PP), reported as "0".."3"; the level
	// is the record's own code (10×major + minor), 0 meaning undeclared.
	if b[0] <= 3 {
		bc.profile = vp9ProfileName(b[0])
	}
	if validVP9Level(b[1]) {
		bc.level = u16p(uint16(b[1]))
	}
	bitDepth := b[2] >> 4
	fullRange := (b[2] >> 0) & 1
	if bitDepth == 8 || bitDepth == 10 || bitDepth == 12 {
		bc.bitDepth = u16p(uint16(bitDepth))
	}
	bc.primaries = u16p(uint16(b[3]))
	bc.transfer = u16p(uint16(b[4]))
	bc.matrix = u16p(uint16(b[5]))
	bc.rng = spsRange(fullRange == 1)
	switch (b[2] >> 1) & 0x7 { // chromaSubsampling: 0/1=4:2:0, 2=4:2:2, 3=4:4:4
	case 0, 1:
		bc.chroma = u16p(1)
	case 2:
		bc.chroma = u16p(2)
	case 3:
		bc.chroma = u16p(3)
	}
	// Reject obviously-bogus records (all-zero colour with zero bit depth).
	if bc.bitDepth == nil && b[3] == 0 && b[4] == 0 && b[5] == 0 {
		return nil
	}
	bc.determined = true // vpcC always carries the colour fields
	return bc
}

// A declared level outside the codec's level table is not a level: reporting
// it would hand a consumer a value it can only misuse (a codec string no
// player accepts), so it reads as absent instead. The tables:

// avcLevel: H.264 level_idc (Annex A) - 9 is level 1b, 11 doubles as 1b under
// constraint_set3 and is kept as its face value.
func avcLevel(idc uint32) *uint16 {
	switch idc {
	case 9, 10, 11, 12, 13, 20, 21, 22, 30, 31, 32, 40, 41, 42, 50, 51, 52, 60, 61, 62:
		return u16p(uint16(idc))
	}
	return nil
}

// hevcLevel: HEVC general_level_idc = 30 × level (Annex A).
func hevcLevel(idc uint32) *uint16 {
	switch idc {
	case 30, 60, 63, 90, 93, 120, 123, 150, 153, 156, 180, 183, 186:
		return u16p(uint16(idc))
	}
	return nil
}

// av1Level: AV1 seq_level_idx - 0..23 are levels 2.0..7.3, 24..30 reserved,
// 31 is "maximum parameters" (no level constraint) and is reported as is.
func av1Level(idx uint32) *uint16 {
	if idx <= 23 || idx == 31 {
		return u16p(uint16(idx))
	}
	return nil
}
