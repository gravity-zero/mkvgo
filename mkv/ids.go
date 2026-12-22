package mkv

// IDVoid is the EBML ID of a Void element: padding a reader skips, where a writer reserves room to grow an element in place.
const IDVoid = 0xEC

// EBML IDs of the Segment and its top-level children.
const (
	IDSegment     = 0x18538067
	IDSeekHead    = 0x114D9B74
	IDInfo        = 0x1549A966
	IDTracks      = 0x1654AE6B
	IDCues        = 0x1C53BB6B
	IDAttachments = 0x1941A469
	IDChapters    = 0x1043A770
	IDTags        = 0x1254C367
	IDCluster     = 0x1F43B675
)

// EBML IDs of the Info children that link a Segment to the ones before and after it.
const (
	IDSegmentUID = 0x73A4
	IDPrevUID    = 0x3CB923
	IDNextUID    = 0x3EB923
)

// EBML IDs of the Info children: the timebase, the duration, the writing applications, the date and the title.
const (
	IDTimecodeScale = 0x2AD7B1
	IDDuration      = 0x4489
	IDMuxingApp     = 0x4D80
	IDWritingApp    = 0x5741
	IDDateUTC       = 0x4461
	IDTitle         = 0x7BA9
)

// EBML IDs of a TrackEntry (Tracks > TrackEntry) and its children: identity, flags, codec, language and timing.
const (
	IDTrackEntry           = 0xAE
	IDTrackNumber          = 0xD7
	IDTrackUID             = 0x73C5
	IDTrackType            = 0x83
	IDFlagDefault          = 0x88
	IDFlagForced           = 0x55AA
	IDFlagHearingImpaired  = 0x55AB // the conventional disposition field hearing_impaired
	IDFlagVisualImpaired   = 0x55AC // the conventional disposition field visual_impaired
	IDFlagTextDescriptions = 0x55AD // the conventional disposition field descriptions
	IDFlagOriginal         = 0x55AE // the conventional disposition field original
	IDFlagCommentary       = 0x55AF // the conventional disposition field comment
	IDCodecID              = 0x86
	IDLanguage             = 0x22B59C // legacy ISO 639-2 language element
	IDLanguageBCP47        = 0x22B59D // IETF BCP-47 language element (takes precedence)
	IDName                 = 0x536E
	IDCodecPrivate         = 0x63A2
	IDDefaultDuration      = 0x23E383 // nominal frame duration in ns (fps = 1e9/value)
	IDCodecDelay           = 0x56AA   // codec built-in delay in ns (gapless/encoder priming)
	IDSeekPreRoll          = 0x56BB   // pre-roll to decode before a seek point, in ns
	IDTrackTimestampScale  = 0x23314F // factor on the track's times, 1 by default; not applied (Validate reports it)
	IDMaxBlockAdditionID   = 0x55EE   // highest BlockAddID of the track's blocks; 0, the default, says they have none
)

// EBML IDs of a TrackEntry's ContentEncodings: the compression or encryption applied to its blocks.
const (
	IDContentEncodings      = 0x6D80
	IDContentEncoding       = 0x6240
	IDContentCompression    = 0x5034
	IDContentEncodingOrder  = 0x5031 // the highest is decoded first
	IDContentCompAlgo       = 0x4254
	IDContentCompSettings   = 0x4255
	IDContentEncodingType   = 0x5033 // 0 compression, 1 encryption
	IDContentEncodingScope  = 0x5032 // 1 the blocks, 2 the CodecPrivate, 4 the next encoding
	IDContentEncryption     = 0x5035
	IDContentEncAlgo        = 0x47E1 // 0 none, 1 DES, 2 3DES, 3 Twofish, 4 Blowfish, 5 AES
	IDContentEncAESSettings = 0x47E7
	IDAESSettingsCipherMode = 0x47E8 // 1 CTR, 2 CBC
)

// EBML IDs of a TrackEntry's Video element and its children: picture size, interlacing, stereo mode and projection.
const (
	IDVideo          = 0xE0
	IDPixelWidth     = 0xB0
	IDPixelHeight    = 0xBA
	IDDisplayWidth   = 0x54B0
	IDDisplayHeight  = 0x54BA
	IDFlagInterlaced = 0x9A   // 0 undetermined, 1 interlaced, 2 progressive
	IDFieldOrder     = 0x9D   // only meaningful when FlagInterlaced is 1; see FieldOrderName
	IDStereoMode     = 0x53B8 // 3D stereo arrangement (0 = mono)
	IDProjection     = 0x7670 // video projection (360/spherical) container
	IDProjectionType = 0x7671 // 0 rectangular, 1 equirectangular, 2 cubemap, 3 mesh

	IDProjectionPoseYaw   = 0x7673 // float degrees; 180 with roll 0 flips horizontally
	IDProjectionPosePitch = 0x7674 // float degrees
	IDProjectionPoseRoll  = 0x7675 // float degrees counterclockwise; a flat video's display rotation
)

// BlockAdditionMapping (TrackEntry sub-element) and its children. It carries
// codec-private supplemental data keyed by a four-character BlockAddIDType; for
// Dolby Vision the type is dvcC/dvvC and the ExtraData is the
// DOVIDecoderConfigurationRecord. See mkv/dolbyvision.go.
const (
	IDBlockAdditionMapping = 0x41E4
	IDBlockAddIDValue      = 0x41F0
	IDBlockAddIDName       = 0x41A4
	IDBlockAddIDType       = 0x41E7
	IDBlockAddIDExtraData  = 0x41ED

	// BlockAddIDType values for Dolby Vision (the four-character codes as uint32).
	BlockAddIDTypeDVCC = 0x64766343 // "dvcC"
	BlockAddIDTypeDVVC = 0x64767643 // "dvvC"
	// BlockAddIDTypeITUT35 is the BlockAddIDType of ITU-T T.35 metadata (HDR10+ dynamic metadata among it), its
	// blocks' additions under BlockAddID 4.
	BlockAddIDTypeITUT35 = 4
)

// EBML IDs of a BlockGroup's BlockAdditions: data a block carries beside its frame, each BlockMore keyed by its
// BlockAddID (1 when absent).
const (
	IDBlockAdditions  = 0x75A1
	IDBlockMore       = 0xA6
	IDBlockAddID      = 0xEE
	IDBlockAdditional = 0xA5
)

// Colour element (0x55B0) and its sub-elements. Values are CICP / ITU-T H.273
// code points - the integers mainstream probers expose as color_space,
// color_transfer, color_primaries and color_range. See mkv/colour.go for the
// code-point → conventional-name mapping.
const (
	IDColour                = 0x55B0
	IDColourMatrix          = 0x55B1 // MatrixCoefficients  → conventional color_space
	IDColourBitsPerChannel  = 0x55B2 // BitsPerChannel      → video bit depth
	IDChromaSubsamplingHorz = 0x55B3
	IDChromaSubsamplingVert = 0x55B4
	IDCbSubsamplingHorz     = 0x55B5
	IDCbSubsamplingVert     = 0x55B6
	IDChromaSitingHorz      = 0x55B7
	IDChromaSitingVert      = 0x55B8
	IDColourRange           = 0x55B9 // Range               → conventional color_range
	IDColourTransfer        = 0x55BA // TransferCharacter.  → conventional color_transfer
	IDColourPrimaries       = 0x55BB // Primaries           → conventional color_primaries
	IDColourMaxCLL          = 0x55BC // MaxCLL (cd/m²)      → HDR10 content light level
	IDColourMaxFALL         = 0x55BD // MaxFALL (cd/m²)     → HDR10 frame-average light
)

// MasteringMetadata (0x55D0) and its sub-elements (SMPTE ST 2086 mastering display
// colour volume), nested inside the Colour element. Chromaticities are EBML floats
// in CIE 1931 (x,y) 0..1; luminances are EBML floats in cd/m².
const (
	IDMasteringMetadata = 0x55D0
	IDPrimaryRChromaX   = 0x55D1
	IDPrimaryRChromaY   = 0x55D2
	IDPrimaryGChromaX   = 0x55D3
	IDPrimaryGChromaY   = 0x55D4
	IDPrimaryBChromaX   = 0x55D5
	IDPrimaryBChromaY   = 0x55D6
	IDWhitePointChromaX = 0x55D7
	IDWhitePointChromaY = 0x55D8
	IDLuminanceMax      = 0x55D9
	IDLuminanceMin      = 0x55DA
)

// EBML IDs of a TrackEntry's Audio element and its children.
const (
	IDAudio              = 0xE1
	IDSamplingFreq       = 0xB5
	IDOutputSamplingFreq = 0x78B5
	IDChannels           = 0x9F
	IDBitDepth           = 0x6264
)

// EBML IDs of the Chapters elements: an edition, its chapter atoms and their display strings.
const (
	IDEditionEntry       = 0x45B9
	IDChapterAtom        = 0xB6
	IDChapterUID         = 0x73C4
	IDChapterTimeStart   = 0x91
	IDChapterTimeEnd     = 0x92
	IDChapterDisplay     = 0x80
	IDChapString         = 0x85
	IDChapterSegmentUID  = 0x6E67
	IDEditionFlagOrdered = 0x45DD
)

// EBML IDs of an AttachedFile (Attachments > AttachedFile) and its children.
const (
	IDAttachedFile    = 0x61A7
	IDFileDescription = 0x467E
	IDFileName        = 0x466E
	IDFileMimeType    = 0x4660
	IDFileData        = 0x465C
	IDFileUID         = 0x46AE
)

// EBML IDs of a Tag (Tags > Tag), its Targets and its SimpleTags.
const (
	IDTag              = 0x7373
	IDTargets          = 0x63C0
	IDTargetTypeValue  = 0x68CA
	IDTargetType       = 0x63CA
	IDTagTrackUID      = 0x63C5
	IDTagEditionUID    = 0x63C9
	IDTagChapterUID    = 0x63C4
	IDTagAttachmentUID = 0x63C6
	IDSimpleTag        = 0x67C8
	IDTagName          = 0x45A3
	IDTagString        = 0x4487
	IDTagLanguage      = 0x447A
	IDTagLanguageBCP47 = 0x447B
	IDTagDefault       = 0x4484
	IDTagBinary        = 0x4485
)

// EBML IDs of a Cluster's children: its timestamp and the blocks it holds.
const (
	IDTimestamp      = 0xE7
	IDSimpleBlock    = 0xA3
	IDBlockGroup     = 0xA0
	IDBlock          = 0xA1
	IDBlockDuration  = 0x9B
	IDReferenceBlock = 0xFB
	IDDiscardPadding = 0x75A2

	IDReferencePriority = 0xFA // how much other frames need this one, 0 for not referenced
	IDCodecState        = 0xA4 // the codec's new private data, in effect from this block on
)

// EBML IDs of the edition and chapter flags and the chapter display language.
const (
	IDEditionUID         = 0x45BC
	IDEditionFlagHidden  = 0x45BD
	IDEditionFlagDefault = 0x45DB
	IDChapterFlagHidden  = 0x98
	IDChapterFlagEnabled = 0x4598
	IDChapLanguage       = 0x437C
)

// EBML IDs of a CuePoint (Cues > CuePoint) and its children.
const (
	IDCuePoint          = 0xBB
	IDCueTime           = 0xB3
	IDCueTrackPositions = 0xB7
	IDCueTrack          = 0xF7
	IDCueClusterPos     = 0xF1
	IDCueRelativePos    = 0xF0
)

// EBML IDs of a Seek (SeekHead > Seek) and its children.
const (
	IDSeek         = 0x4DBB
	IDSeekID       = 0x53AB
	IDSeekPosition = 0x53AC
)

// TrackType values a TrackEntry states (the Matroska TrackType element).
const (
	TrackTypeVideo    = 1
	TrackTypeAudio    = 2
	TrackTypeComplex  = 3
	TrackTypeLogo     = 16
	TrackTypeSubtitle = 17
	TrackTypeButtons  = 18
	TrackTypeControl  = 32
	TrackTypeMetadata = 33
)

// CodecShortName maps a Matroska CodecID to the short codec name mkvgo gives Track.Codec ("V_MPEG4/ISO/AVC" to "h264").
var CodecShortName = map[string]string{
	"V_MPEG4/ISO/AVC":  "h264",
	"V_MPEGH/ISO/HEVC": "hevc",
	"V_VP8":            "vp8",
	"V_VP9":            "vp9",
	"V_AV1":            "av1",
	"V_MS/VFW/FOURCC":  "vfw",
	"A_AAC":            "aac",
	"A_AC3":            "ac3",
	"A_EAC3":           "eac3",
	"A_DTS":            "dts",
	"A_FLAC":           "flac",
	"A_VORBIS":         "vorbis",
	"A_OPUS":           "opus",
	"A_TRUEHD":         "truehd",
	"A_PCM/INT/LIT":    "pcm",
	"S_TEXT/UTF8":      "srt",
	"S_TEXT/WEBVTT":    "webvtt",
	"S_TEXT/ASS":       "ass",
	"S_TEXT/SSA":       "ssa",
	"S_VOBSUB":         "vobsub",
	"S_HDMV/PGS":       "pgs",
	"S_DVBSUB":         "dvbsub",
}

// ffprobeCodecName maps the (intentionally kept) mkvgo short codec names to the
// codec_name external probers report for the same stream, for the cases where
// the two diverge. mkvgo does NOT rename its own values (existing consumers rely
// on them); this lookup lets a consumer normalize to that vocabulary when it
// wants probe equivalence. Only divergent names are listed - anything absent is
// identical in both tools (e.g. h264, hevc, aac, opus, ass).
//
// A codec mkvgo has no short name for keeps its raw Matroska CodecID as
// Track.Codec ("V_THEORA"); those with a single-word ID are listed here too, or
// a consumer normalizing through this lookup would store the raw ID as if it
// were the prober's name. IDs carrying a "/" are deliberately left out for now:
// several of them name a family whose codec_name depends on the track's
// parameters (V_MS/VFW/FOURCC on its FourCC, the PCM IDs on the bit depth), and
// the "/" is what tells a consumer the name was not resolved.
var ffprobeCodecName = map[string]string{
	"srt":    "subrip",            // S_TEXT/UTF8
	"ssa":    "ass",               // S_TEXT/SSA
	"vobsub": "dvd_subtitle",      // S_VOBSUB
	"pgs":    "hdmv_pgs_subtitle", // S_HDMV/PGS
	"dvbsub": "dvb_subtitle",      // S_DVBSUB

	"V_THEORA":       "theora",
	"V_MPEG1":        "mpeg1video",
	"V_MPEG2":        "mpeg2video",
	"V_MJPEG":        "mjpeg",
	"V_PRORES":       "prores",
	"V_FFV1":         "ffv1",
	"V_DIRAC":        "dirac",
	"V_SNOW":         "snow",
	"V_AVS2":         "avs2",
	"V_AVS3":         "avs3",
	"V_UNCOMPRESSED": "rawvideo",
	"A_MLP":          "mlp",
	"A_ALAC":         "alac",
	"A_TTA1":         "tta",
	"A_WAVPACK4":     "wavpack",
	"S_ASS":          "ass",
	"S_SSA":          "ass",
	"S_ARIBSUB":      "arib_caption",

	// MP4 sample entries a probe describes by their raw fourcc (mkvgo carries none of them).
	"s263": "h263",
	"mp4v": "mpeg4",
	"vvc1": "vvc",
	"vvi1": "vvc",
	"samr": "amr_nb",
	"sawb": "amr_wb",
	"mhm1": "mpegh_3d_audio",
	"mha1": "mpegh_3d_audio",
	"ac-4": "ac4",
	"alac": "alac",
	"ulaw": "pcm_mulaw",
	"alaw": "pcm_alaw",
	"stpp": "ttml",
}

// FFprobeCodecName returns the codec_name an external prober reports for a track whose
// mkvgo Codec is shortName (as found in Track.Codec / CodecShortName). For codecs
// that share the same name in both tools it returns shortName unchanged, so it is
// always safe to call. It does not mutate Track.Codec.
func FFprobeCodecName(shortName string) string {
	if n, ok := ffprobeCodecName[shortName]; ok {
		return n
	}
	return shortName
}
