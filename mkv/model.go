package mkv

import (
	"bytes"
	"compress/bzip2"
	"compress/zlib"
	"fmt"
	"io"
	"time"

	"github.com/gravity-zero/mkvgo/internal/arith"
)

// TrackType is a track's kind, named: "video", "audio", "subtitle", and the rarer Matroska kinds.
type TrackType string

// The track kinds, one per Matroska TrackType value.
const (
	VideoTrack    TrackType = "video"
	AudioTrack    TrackType = "audio"
	SubtitleTrack TrackType = "subtitle"
	// The other Matroska track types, carried through a rewrite as they are.
	ComplexTrack  TrackType = "complex"
	LogoTrack     TrackType = "logo"
	ButtonsTrack  TrackType = "buttons"
	ControlTrack  TrackType = "control"
	MetadataTrack TrackType = "metadata"
)

var trackTypeNumbers = map[TrackType]uint64{
	VideoTrack: TrackTypeVideo, AudioTrack: TrackTypeAudio, SubtitleTrack: TrackTypeSubtitle, ComplexTrack: TrackTypeComplex,
	LogoTrack: TrackTypeLogo, ButtonsTrack: TrackTypeButtons, ControlTrack: TrackTypeControl, MetadataTrack: TrackTypeMetadata,
}

// Number is the Matroska TrackType value of t, 0 for a type Matroska does not define.
func (t TrackType) Number() uint64 { return trackTypeNumbers[t] }

// TrackTypeOf is the TrackType of a Matroska TrackType value, "" for one Matroska does not define.
func TrackTypeOf(v uint64) TrackType {
	for t, n := range trackTypeNumbers {
		if n == v {
			return t
		}
	}
	return ""
}

// Compression is a track's ContentCompression scheme. The values are NOT the
// Matroska ContentCompAlgo numbers: they are shifted by one so that the zero
// value means "no compression", which is what a Track built in code must be.
// CompressionFromAlgo converts from the wire.
type Compression uint8

const (
	CompressionNone        Compression = iota // the track declares no ContentCompression
	CompressionZlib                           // ContentCompAlgo 0
	CompressionBzlib                          // ContentCompAlgo 1
	CompressionLZO1X                          // ContentCompAlgo 2
	CompressionHeaderStrip                    // ContentCompAlgo 3 - see Track.HeaderStripping
	CompressionUnknown                        // a ContentCompAlgo Matroska does not define, or several compressions of the same blocks: nothing here can decode or rewrite it
)

// Verbatim reports whether a block's bytes on disk are the payload, a stripped header aside: what a copy from the source may serve.
func (c Compression) Verbatim() bool { return c == CompressionNone || c == CompressionHeaderStrip }

// CompressionFromAlgo maps a Matroska ContentCompAlgo value to a Compression.
// An algorithm Matroska does not define maps to CompressionUnknown: the blocks are compressed with something, never
// read as plain.
func CompressionFromAlgo(algo uint64) Compression {
	switch algo {
	case 0:
		return CompressionZlib
	case 1:
		return CompressionBzlib
	case 2:
		return CompressionLZO1X
	case 3:
		return CompressionHeaderStrip
	}
	return CompressionUnknown
}

// Algo is the Matroska ContentCompAlgo value to write for c. Only meaningful
// when c is not CompressionNone.
func (c Compression) Algo() uint64 { return uint64(c) - 1 }

// String names the scheme for an error message an operator will read.
func (c Compression) String() string {
	switch c {
	case CompressionZlib:
		return "zlib"
	case CompressionBzlib:
		return "bzlib"
	case CompressionLZO1X:
		return "lzo1x"
	case CompressionHeaderStrip:
		return "header stripping"
	case CompressionUnknown:
		return "an algorithm Matroska does not define, or several one over the other"
	}
	return "none"
}

// Milliseconds per hour, minute and second, for formatting the millisecond times the API returns.
const (
	MsPerHour   = 3600000
	MsPerMinute = 60000
	MsPerSecond = 1000
)

// Container is a Matroska or WebM file as read: its Segment Info, tracks, chapters, attachments, tags, and what the
// reader measured about it (duration, index, damage skipped).
type Container struct {
	Path     string      `json:"path"`
	Info     SegmentInfo `json:"info"`
	Tracks   []Track     `json:"tracks"`
	Chapters []Chapter   `json:"chapters"`
	// OtherEditions are the chapter editions besides the one Chapters holds (EditionFlagDefault, else the first), in file order.
	OtherEditions []Edition `json:"other_editions,omitempty"`
	// ChaptersEdition is the edition Chapters comes from, its own Chapters nil: the UID and flags a rewrite gives it back.
	ChaptersEdition Edition      `json:"-"`
	Attachments     []Attachment `json:"attachments"`
	Tags            []Tag        `json:"tags"`
	Cues            []CuePoint   `json:"cues,omitempty"`
	DurationMs      int64        `json:"duration_ms"`

	// ResyncedBytes counts the undecodable bytes the reader skipped to resume
	// on the next valid element - junk between the Segment header and the
	// metadata, a zeroed region between clusters. 0 on a sound file. The read
	// succeeded either way; a non-zero count says the file is padded or damaged
	// where the reader went through, which a strict rewrite will refuse. A read
	// counts only what it walked: a head-only read stops as soon as it has what
	// it was asked for, so junk sitting between the Tracks and the first Cluster
	// is counted by a read that goes that far (WithCues, the full reader, or
	// Diagnose, which does) and not by a plain ReadMeta.
	ResyncedBytes int64 `json:"resynced_bytes,omitempty"`

	// PaddingBytes counts the null bytes the reader stepped over between two
	// elements, at most ebml.MaxNullPad in a row: an element that declares
	// fewer bytes than it holds (a Void, on real files) leaves them. No media is
	// lost and every mkvgo command reads the file; a reader that resynchronizes
	// there can misread it, so Diagnose reports a "null-padding" finding when
	// they lie ahead of the first Cluster. They are not in ResyncedBytes.
	PaddingBytes int64 `json:"padding_bytes,omitempty"`

	// SegmentStart is the absolute file offset of the Segment body - the origin
	// CuePoint.ClusterPos values are relative to. Filled by the seekable readers
	// (Read/ReadMeta); 0 is a valid value only for a file with no EBML header,
	// so treat it together with Cues presence.
	SegmentStart int64 `json:"-"`

	// SegmentEnd is the absolute file offset where the Segment's declared size ends, 0 when it is unknown (a Segment
	// of unknown size, a reader that cannot tell). Filled by Read and ReadMeta; a BlockReader opened at an offset takes
	// it through SetSegmentEnd, so its walk stops there as one opened at the file's head does.
	SegmentEnd int64 `json:"-"`

	// Keyframes holds the video track's keyframe presentation timestamps in
	// milliseconds (ascending, de-duplicated) - the points an "-c copy" segmenter
	// must cut on. It is filled in the same pass as the rest of the metadata: from
	// the MP4 sync-sample table, or the Matroska Cues seek index. nil when the
	// source carries no usable keyframe index.
	Keyframes []int64 `json:"keyframes,omitempty"`

	// Fragmented is true for a fragmented MP4 (an mvex box in the moov), whose
	// per-sample metadata lives in the moof fragments rather than the moov. The
	// probe still recovers the frame rate from the fragment defaults (mvex>trex)
	// and the keyframe index from a random-access index - the mfra/tfra at the
	// file tail, or the sidx Segment Index at the head that streaming fMP4 carries
	// - both bounded and head-only, so a fragmented file usually still reports
	// FrameRate and Keyframes. They stay unset only when no such index is present;
	// a caller should fall back to a full demux when a Fragmented file leaves them
	// empty. Always false for Matroska.
	Fragmented bool `json:"fragmented,omitempty"`

	// DocType is the EBML header's DocType exactly as the file stores it:
	// "matroska", "webm", or "" when the header declares none. It is what tells
	// a WebM file from a Matroska one - the two share every other structure, and
	// a prober that reports the demuxer family cannot separate them. Every
	// Matroska reader fills it (Read, ReadMeta, ReadStream): the EBML header is
	// a few dozen bytes at the start of the file, read in the same pass. Always
	// "" for MP4. The value is the declaration, not a codec audit: a file may
	// declare "webm" and carry a codec outside the WebM profile (see IsWebM).
	DocType string `json:"doc_type,omitempty"`
	// DocTypeVersion and DocTypeReadVersion are the EBML header's DocTypeVersion
	// (the version of the DocType the file was written against - mkvgo writes 4) and DocTypeReadVersion (the minimum a reader must support).
	// 0 when the header does not declare them.
	DocTypeVersion     uint64 `json:"doc_type_version,omitempty"`
	DocTypeReadVersion uint64 `json:"doc_type_read_version,omitempty"`
}

// IsWebM reports whether the file declares itself WebM: its EBML header's
// DocType is "webm". It reads the declaration only - it does not check the
// tracks against the WebM codec profile, because a file can declare webm and
// still carry a codec outside it, and that is the player's call, not the
// container's (use ValidateWebM for the codec audit).
func (c *Container) IsWebM() bool {
	return c.DocType == "webm"
}

// SegmentInfo is the Segment's Info element: title, writing applications, duration, timebase, date and Segment UIDs.
type SegmentInfo struct {
	Title string `json:"title"`
	// MuxingApp/WritingApp default to "mkvgo" at write time when empty.
	MuxingApp  string `json:"muxing_app"`
	WritingApp string `json:"writing_app"`
	// Duration is in TimecodeScale units (the raw stored value). At write time
	// a Duration > 0 is authoritative and written verbatim - it wins over the
	// Container.DurationMs-derived value, which keeps its sub-millisecond
	// precision through a metadata rewrite and lets an explicit edit of this
	// field change the declared length. The flip side: an op whose output is
	// NOT as long as the source it copied this from MUST clear it, or the
	// output declares a length it does not have.
	Duration float64 `json:"duration"`
	// TimecodeScale is in nanoseconds per timecode unit (Matroska default
	// 1_000_000 = 1 ms). 0 means "unset": writers fall back to 1_000_000.
	TimecodeScale int64      `json:"timecode_scale"`
	DateUTC       *time.Time `json:"date_utc,omitempty"`
	SegmentUID    []byte     `json:"segment_uid,omitempty"`
	PrevUID       []byte     `json:"prev_uid,omitempty"`
	NextUID       []byte     `json:"next_uid,omitempty"`
}

// Track is one TrackEntry: its identity, codec, flags and language, and its Video or Audio properties, with what the
// reader derived from the stream where the header leaves it short.
type Track struct {
	ID uint64 `json:"id"`
	// UID is the Matroska TrackUID (64-bit); distinct from TrackNumber (ID).
	// At write time a zero UID defaults to the track's ID.
	UID   uint64    `json:"uid,omitempty"`
	Type  TrackType `json:"type"`
	Codec string    `json:"codec"`
	// Language is the legacy ISO 639-2 code (0x22B59C); "" when absent - see
	// LanguagePresent. NOTE: at write time an empty Language writes no element,
	// and the Matroska spec default is "eng" - other tools will report such a
	// track as English. Write "und" explicitly for "undetermined".
	Language string `json:"language"`
	Name     string `json:"name"`
	// HandlerName is an MP4 track's hdlr name, often a muxer's default ("SoundHandler", "srt@GPAC..."), which Name then leaves out; "" for Matroska.
	HandlerName string `json:"handler_name,omitempty"`
	// IsDefault false is written as an explicit FlagDefault=0 (the spec default
	// is 1, so omitting the element would mean "default"). DefaultPresent/
	// ForcedPresent are read-side only; they are not consulted at write time.
	IsDefault bool `json:"is_default"`
	IsForced  bool `json:"is_forced"`
	// Extended disposition flags (Matroska FlagHearingImpaired/…/FlagCommentary),
	// mapping to the conventional stream dispositions of the same name. All false when
	// absent. Matroska-only; MP4 has no equivalent boxes so they stay false there.
	// At write time the field is what counts: a true one is written, a false one is left out.
	HearingImpaired  bool   `json:"hearing_impaired,omitempty"`
	VisualImpaired   bool   `json:"visual_impaired,omitempty"`
	TextDescriptions bool   `json:"text_descriptions,omitempty"` // the conventional "descriptions" field
	Original         bool   `json:"original,omitempty"`
	Commentary       bool   `json:"commentary,omitempty"` // the conventional "comment" field
	CodecPrivate     []byte `json:"-"`
	HeaderStripping  []byte `json:"-"` // bytes stripped from each block (ContentCompression, algo 3)
	// Compression is how the track's block payloads are encoded, from its
	// ContentCompression element. CompressionNone is the zero value, so a Track
	// built in code is uncompressed unless it says otherwise.
	Compression Compression `json:"-"`
	// Encryption names the scheme the track's payloads are encrypted with, as the source states it: a Matroska
	// ContentEncryption ("AES-CTR", "AES-CBC", "AES", "DES", "3DES", "Twofish", "Blowfish", "unspecified") or an
	// MP4 protected sample entry's schm ("cenc", "cbcs", "cbc1", "cens"). "" when the track is clear.
	Encryption string `json:"encryption,omitempty"`
	// Unsupported is why a remux to Matroska would not carry this MP4 track, the reason it drops or refuses it by
	// (a sample entry Matroska has no form for, an encrypted track mkvgo does not decrypt); "" for a track it
	// carries, and for every Matroska track. Read by a probe, never written.
	Unsupported      string   `json:"unsupported,omitempty"`
	Width            *uint32  `json:"width,omitempty"`
	Height           *uint32  `json:"height,omitempty"`
	Channels         *uint8   `json:"channels,omitempty"`
	SampleRate       *float64 `json:"sample_rate,omitempty"`        // base/core rate (Matroska SamplingFrequency 0xB5, MP4 AudioSampleEntry)
	OutputSampleRate *float64 `json:"output_sample_rate,omitempty"` // SBR-doubled output rate (Matroska OutputSamplingFrequency 0x78B5, MP4 AAC SBR ext) - see EffectiveSampleRate
	// StreamChannels is the channel count the stream itself states (first AC-3/E-AC-3 frame header, AAC AudioSpecificConfig), read under reader.WithInBandChannels from the first block only; ChannelsMismatch says it contradicts Channels, the caller choosing which to trust.
	StreamChannels   *uint8 `json:"stream_channels,omitempty"`
	ChannelsMismatch bool   `json:"channels_mismatch,omitempty"`
	BitDepth         *uint8 `json:"bit_depth,omitempty"` // audio bits/sample (0x6264); video uses VideoBitDepth
	// CodecDelay is the codec's built-in delay in NANOSECONDS (Matroska 0x56AA)  -
	// the gapless/encoder priming a decoder must discard from the start. It is the
	// portable home for an MP4 audio track's edit-list priming (AAC/AC-3), so the
	// MP4↔MKV round-trip preserves it instead of silently shifting the audio. 0 when
	// absent. SeekPreRoll (0x56BB) is the matching pre-roll for seeking (Opus).
	CodecDelay  int64 `json:"codec_delay,omitempty"`
	SeekPreRoll int64 `json:"seek_pre_roll,omitempty"`

	// Probe metadata (added v0.4.0). The *Present flags let a consumer tell a
	// value that was explicitly written in the file from a spec default that the
	// reader applied. See ResolvedLanguage for language precedence.
	LanguageBCP47   string `json:"language_bcp47,omitempty"` // raw 0x22B59D, "" if absent
	LanguagePresent bool   `json:"language_present"`         // a Language or LanguageBCP47 element was read
	DefaultPresent  bool   `json:"default_present"`          // a FlagDefault element was read (else IsDefault is the spec default)
	ForcedPresent   bool   `json:"forced_present"`           // a FlagForced element was read

	// Video metadata (added v0.4.0). All nil when the source omits the element.
	// As of v0.6.0 the colour fields and VideoBitDepth are also filled from the
	// codec bitstream (H.264/HEVC SPS VUI, AV1 color_config, VP9 vpcC) when the
	// container Colour element is absent - the container value still wins per field.
	FrameRate *float64 `json:"frame_rate,omitempty"` // from DefaultDuration (0x23E383): 1e9/ns
	// EstimatedFrameRate is the standard rate the first block timestamps fit when DefaultDuration is absent, from the bytes the head read already holds; nil when they fit none or more than one.
	EstimatedFrameRate *float64 `json:"estimated_frame_rate,omitempty"`
	// DefaultDurationNs is the raw DefaultDuration (0x23E383) in nanoseconds, kept
	// for every track type: video derives FrameRate from it, and audio needs it to
	// time the frames of a laced block (which share a single stored timecode -
	// frame i plays at blockTS + i*DefaultDuration). 0 when absent.
	DefaultDurationNs int64   `json:"default_duration_ns,omitempty"`
	VideoBitDepth     *uint16 `json:"video_bit_depth,omitempty"` // Colour>BitsPerChannel (0x55B2) or SPS bit_depth
	// Rotation is how many degrees CLOCKWISE (0/90/180/270) the decoded picture
	// turns to display upright, from the MP4 tkhd display matrix or the Matroska
	// ProjectionPoseRoll (stored counterclockwise); 0 when none. Display Matrix
	// side data counts counterclockwise: -Rotation folded into [-180, 180).
	Rotation int `json:"rotation,omitempty"`
	// HFlip says the picture is also mirrored horizontally: the display matrix is the rotation's with its first column negated, as ffmpeg's -display_hflip writes it (a vertical mirror is a horizontal one turned 180).
	HFlip bool `json:"hflip,omitempty"`
	// Display dimensions for anamorphic video, nil when pixels are square. Their
	// ratio is the display aspect: literal pixels from the Matroska
	// DisplayWidth/DisplayHeight (0x54B0/0x54BA), or the reduced (codedW·hSpacing):
	// (codedH·vSpacing) fraction derived from the MP4 pasp box. Read the aspect via
	// DisplayAspectRatio / SampleAspectRatio rather than these raw values.
	DisplayWidth  *uint32 `json:"display_width,omitempty"`
	DisplayHeight *uint32 `json:"display_height,omitempty"`
	// Colour code points (CICP / ITU-T H.273), nil when absent. Map to the strings
	// probers report with ColorSpaceName/ColorTransferName/ColorPrimariesName/ColorRangeName.
	ColorSpace     *uint16 `json:"color_space,omitempty"`     // MatrixCoefficients (0x55B1) - conventional color_space
	ColorTransfer  *uint16 `json:"color_transfer,omitempty"`  // TransferCharacteristics (0x55BA)
	ColorPrimaries *uint16 `json:"color_primaries,omitempty"` // Primaries (0x55BB)
	ColorRange     *uint16 `json:"color_range,omitempty"`     // Range (0x55B9): 1=tv/limited, 2=pc/full
	// ColourLayout is the sample layout the container's Colour element states (nil when it states none), carried
	// over as read by every rewrite.
	ColourLayout *ColourLayout `json:"colour_layout,omitempty"`
	// Derived holds what the Matroska reader took from the codec bitstream where the container stated nothing: a
	// rewrite leaves out a field that still holds that value, so it adds nothing the container did not say.
	Derived *DerivedFields `json:"-"`
	// Unmodeled holds the TrackEntry, Video and Audio children the writer has no field for, as read, so a rewrite
	// carries them over (FlagLacing, StereoMode, DisplayUnit...).
	Unmodeled []RawElement `json:"-"`
	// ColourDetermined reports that the colour was actually read from a source - the
	// container Colour element, an MP4 colr box, or the codec bitstream's colour
	// signalling (H.264/HEVC VUI, AV1 color_config, VP9 vpcC or keyframe header) - even when it resolves
	// to "unspecified" (all Color* nil). It distinguishes a confirmed-SDR/unspecified
	// stream (true, Color* nil) from one whose colour could not be read at all
	// (false): a caller should treat the latter, not the former, as "fall back".
	ColourDetermined bool    `json:"colour_determined,omitempty"`
	Profile          string  `json:"profile,omitempty"`      // codec profile, conventional prober spelling: SPS "Main 10", AV1 "Main", VP9 "Profile 0".."Profile 3" (CodecPrivate, or the keyframe header with WithInBandColourFallback), AAC "LC"/"HE-AAC"/"HE-AACv2" (AudioSpecificConfig)
	Level            *uint16 `json:"level,omitempty"`        // codec level: H.264 10×level, HEVC 30×level (SPS level_idc), AV1 seq_level_idx; VP9 level code 10×major+minor (40 = 4.0) from the vpcC, else derived from the picture size (VP9 carries no level in the bitstream; VP9Level) - the value mkvgo's MP4 remux declares
	PixelFormat      string  `json:"pixel_format,omitempty"` // the conventional pix_fmt (e.g. "yuv420p", "yuv420p10le") from chroma subsampling + bit depth
	// ScanType is how the pictures are coded - "progressive" or "interlaced" - from
	// the Matroska FlagInterlaced element (0x9A), the H.264 frame_mbs_only_flag (1
	// only: 0 allows field coding without proving it; with WithInBandColourFallback
	// the first samples may then prove "interlaced") or the hvcC source flags; ""
	// when unknown. It says nothing about which field comes first: that is
	// FieldOrder, which is known far less often.
	ScanType string `json:"scan_type,omitempty"`
	// FieldOrder is the conventional field_order - "progressive", or for interlaced
	// video "tt"/"bb"/"tb"/"bt" - only when the source states it: the Matroska
	// FieldOrder element (0x9D), the first samples of an H.264 track under
	// WithInBandColourFallback, or a progressive ScanType (progressive video has no
	// order to know). "" when unknown. No order is invented when the source
	// does not state one. JSON written before the two fields were
	// separate carried "interlaced" here; UnmarshalJSON moves it to ScanType.
	FieldOrder string  `json:"field_order,omitempty"`
	FrameCount int64   `json:"frame_count,omitempty"` // number of frames (the conventional nb_frames field), from the MP4 stsz count; 0 unknown (not head-only for Matroska)
	DurationMs int64   `json:"duration_ms,omitempty"` // per-track duration in ms (the conventional per-stream duration), from the MP4 mdhd; 0 unknown (Matroska has no per-track duration in the header)
	Bitrate    *uint32 `json:"bitrate,omitempty"`     // average stream bitrate in bits/s (MP4 btrt/esds avgBitrate = the conventional bit_rate; or the Matroska BPS tag, shown by probers as TAG:BPS); nil when unknown
	// StereoMode is the 3D stereo arrangement (Matroska StereoMode, or the MP4 st3d
	// box mapped to the same values); nil for ordinary 2D video. See StereoModeName.
	StereoMode *uint16 `json:"stereo_mode,omitempty"`
	// Projection names a 360/spherical video projection - "equirectangular",
	// "cubemap", "mesh" or "rectangular" - from the Matroska Projection element or
	// the MP4 sv3d box; "" for ordinary flat video.
	Projection string `json:"projection,omitempty"`

	// DolbyVision holds the decoded dvcC/dvvC configuration when the track signals
	// Dolby Vision (MP4 dvcC/dvvC box, or Matroska dvcC/dvvC BlockAdditionMapping);
	// nil otherwise. See ParseDolbyVisionConfig.
	DolbyVision *DolbyVision `json:"dolby_vision,omitempty"`
	// FileTrackID is the identifier the source file itself gives the track - the Matroska TrackNumber, the MP4
	// tkhd track_ID - read, never assigned: unlike ID (an MP4 track's position among the tracks mp4.OpenMeta lists), it
	// does not depend on what mkvgo keeps or drops, nor on its version. 0 for a track built in code.
	FileTrackID uint64 `json:"file_track_id,omitempty"`
	// BlockAdditionMappings are the track's BlockAdditionMapping elements other than Dolby Vision's (DolbyVision
	// holds that one): what its blocks' additions are. A rewrite writes them back.
	BlockAdditionMappings []BlockAdditionMapping `json:"block_addition_mappings,omitempty"`
	// HDR10Plus says the track carries HDR10+ dynamic metadata (SMPTE ST 2094-40) in its block additions: an ITU-T
	// T.35 BlockAdditionMapping, or, under reader.WithInBandColourFallback, a block whose additions hold it.
	HDR10Plus bool `json:"hdr10_plus,omitempty"`

	// HDR holds the HDR10 static metadata (Content Light Level + Mastering Display)
	// when the stream carries it; nil otherwise. probers report it as frame side
	// data. Read head-only from the Matroska Colour element (MaxCLL/MaxFALL +
	// MasteringMetadata) or the MP4 clli/mdcv boxes. See HDRStaticMetadata.
	HDR *HDRStaticMetadata `json:"hdr,omitempty"`
}

// HDRStaticMetadata is the HDR10 static metadata: the Content Light Level
// (MaxCLL/MaxFALL, in cd/m²) and the SMPTE ST 2086 Mastering Display colour
// volume. Either part may be absent (MaxCLL/MaxFALL 0, MasteringDisplay nil);
// values are normalised to the same units regardless of the source container.
type HDRStaticMetadata struct {
	MaxCLL           uint32            `json:"max_cll,omitempty"`  // Maximum Content Light Level (cd/m²); 0 when absent
	MaxFALL          uint32            `json:"max_fall,omitempty"` // Maximum Frame-Average Light Level (cd/m²); 0 when absent
	MasteringDisplay *MasteringDisplay `json:"mastering_display,omitempty"`
}

// HasContentLightLevel reports a non-zero MaxCLL or MaxFALL; nil-safe.
func (h *HDRStaticMetadata) HasContentLightLevel() bool {
	return h != nil && (h.MaxCLL != 0 || h.MaxFALL != 0)
}

// HasMasteringDisplay reports a complete MasteringDisplay: every chromaticity and
// LuminanceMax non-zero (0 is never a valid value for them, so a partial source
// element reads as incomplete); LuminanceMin may legitimately be 0. Nil-safe.
func (h *HDRStaticMetadata) HasMasteringDisplay() bool {
	if h == nil || h.MasteringDisplay == nil {
		return false
	}
	md := h.MasteringDisplay
	for _, v := range [...]float64{md.RedX, md.RedY, md.GreenX, md.GreenY, md.BlueX, md.BlueY, md.WhiteX, md.WhiteY, md.LuminanceMax} {
		if v <= 0 {
			return false
		}
	}
	return true
}

// MasteringDisplay is the SMPTE ST 2086 mastering display colour volume: the
// display's R/G/B primaries and white point as CIE 1931 (x,y) chromaticities
// (0..1), and the display luminance range in cd/m². It mirrors the Matroska
// MasteringMetadata element and the MP4 mdcv box (whose fixed-point values are
// converted to these units).
type MasteringDisplay struct {
	RedX         float64 `json:"red_x"`
	RedY         float64 `json:"red_y"`
	GreenX       float64 `json:"green_x"`
	GreenY       float64 `json:"green_y"`
	BlueX        float64 `json:"blue_x"`
	BlueY        float64 `json:"blue_y"`
	WhiteX       float64 `json:"white_x"`
	WhiteY       float64 `json:"white_y"`
	LuminanceMax float64 `json:"luminance_max"`
	LuminanceMin float64 `json:"luminance_min"`
}

// ResolvedLanguage returns the track's effective language per the Matroska spec:
// LanguageBCP47 (0x22B59D) takes precedence over the legacy Language (0x22B59C)
// element when both are present. It returns "" when neither was in the file  -
// check LanguagePresent to tell that apart from an explicit empty value.
//
// The two elements use different vocabularies: BCP47 is e.g. "fr" / "pt-BR",
// the legacy element is ISO 639-2 e.g. "fre" / "por". mkvgo returns the raw
// stored value; a consumer normalizing to one scheme must convert. It does not
// apply the Matroska "eng" default (Container.TrackLanguage does): the HLS and
// DASH manifests use it, so a track that states no language gets none.
func (t *Track) ResolvedLanguage() string {
	if t.LanguageBCP47 != "" {
		return t.LanguageBCP47
	}
	return t.Language
}

// TrackCodecName is t's FFprobeCodecName in this container: an MP4 timed-text track, read as "srt", is "mov_text".
func (c *Container) TrackCodecName(t *Track) string {
	if c.DocType == "" && t.Type == SubtitleTrack && t.Codec == "srt" {
		return "mov_text"
	}
	return t.FFprobeCodecName()
}

// TrackLanguage is t's ResolvedLanguage with the Matroska default applied: "eng" for a Matroska or WebM track that stores neither Language nor LanguageBCP47 (RFC 9559), "" for an MP4 one.
func (c *Container) TrackLanguage(t *Track) string {
	if l := t.ResolvedLanguage(); l != "" || c.DocType == "" {
		return l
	}
	return "eng"
}

// EffectiveSampleRate returns the audio sample rate a decoder produces - the
// value probers report as sample_rate. For SBR streams (HE-AAC / HE-AACv2) the
// coded core runs at half rate and the decoder doubles it, so OutputSampleRate
// (the Matroska OutputSamplingFrequency, or the AAC AudioSpecificConfig SBR
// extension rate) wins when present; otherwise the base SampleRate. Returns 0
// when neither is known.
func (t *Track) EffectiveSampleRate() float64 {
	if t.OutputSampleRate != nil && *t.OutputSampleRate > 0 {
		return *t.OutputSampleRate
	}
	if t.SampleRate != nil {
		return *t.SampleRate
	}
	return 0
}

// AvgFrameRate returns the average frame rate (the conventional avg_frame_rate): the total
// frame count over the track's duration. It is non-zero only when both FrameCount
// and DurationMs are known - MP4 video, head-only - and differs from FrameRate
// (the nominal rate) for variable-frame-rate content. It returns 0 for Matroska,
// whose header carries no frame count, so a caller falls back to FrameRate.
func (t *Track) AvgFrameRate() float64 {
	if t.FrameCount > 0 && t.DurationMs > 0 {
		return float64(t.FrameCount) * 1000 / float64(t.DurationMs)
	}
	return 0
}

// displayDims returns the track's intended display dimensions: the explicit
// DisplayWidth/DisplayHeight when set (anamorphic), else the coded Width/Height
// (square pixels). Both zero when no video dimensions are known.
func (t *Track) displayDims() (uint32, uint32) {
	if t.DisplayWidth != nil && t.DisplayHeight != nil && *t.DisplayWidth > 0 && *t.DisplayHeight > 0 {
		return *t.DisplayWidth, *t.DisplayHeight
	}
	if t.Width != nil && t.Height != nil {
		return *t.Width, *t.Height
	}
	return 0, 0
}

// DisplayAspectRatio returns the picture aspect ratio probers report as
// display_aspect_ratio ("16:9"), from the display dimensions when the stream is
// anamorphic or the coded dimensions otherwise. "" when no video dimensions are
// known. The fraction is reduced with the same bounded rational reduction mainstream probers use, so
// a pathological near-square ratio collapses to a sane approximation rather than
// an absurd one (matching mainstream probers).
func (t *Track) DisplayAspectRatio() string {
	w, h := t.displayDims()
	if w == 0 || h == 0 {
		return ""
	}
	num, den := avReduce(uint64(w), uint64(h), aspectReduceMax)
	return fmt.Sprintf("%d:%d", num, den)
}

// SampleAspectRatio returns the pixel aspect ratio probers report as
// sample_aspect_ratio ("1:1" for square pixels, "32:27" for anamorphic). "" when
// the coded dimensions are unknown. Reduced with the same bounded av_reduce as
// DisplayAspectRatio.
//
// On pathological near-square ratios this can differ from other probers, which
// re-derives the SAR from the dimension-reduced DAR (so the same VUI SAR prints
// differently at different resolutions). mkvgo reports the exact ratio instead  -
// display-only and imperceptible. See CHANGELOG 0.9.0 Notes.
func (t *Track) SampleAspectRatio() string {
	if t.Width == nil || t.Height == nil || *t.Width == 0 || *t.Height == 0 {
		return ""
	}
	dw, dh := t.displayDims()
	// SAR = (DisplayWidth · Height) : (DisplayHeight · Width).
	num := uint64(dw) * uint64(*t.Height)
	den := uint64(dh) * uint64(*t.Width)
	if num == 0 || den == 0 {
		return "1:1"
	}
	rn, rd := avReduce(num, den, aspectReduceMax)
	return fmt.Sprintf("%d:%d", rn, rd)
}

// aspectReduceMax bounds the numerator and denominator of a reduced aspect ratio.
// It is the constant mainstream probers use for display aspect ratios (1024*1024).
const aspectReduceMax = 1024 * 1024

// avReduce reduces num/den to lowest terms, then - if either part still exceeds
// max - to the best rational approximation whose numerator and denominator are
// both ≤ max. It ports the bounded reduction mainstream probers use (non-negative
// inputs), so the SAR/DAR strings match theirs, including how absurd near-square
// ratios are tamed.
func avReduce(num, den, max uint64) (uint64, uint64) {
	if g := arith.GCD(num, den); g != 0 {
		num, den = num/g, den/g
	}
	a0n, a0d := uint64(0), uint64(1)
	a1n, a1d := uint64(1), uint64(0)
	if num <= max && den <= max {
		a1n, a1d = num, den
		den = 0
	}
	for den != 0 {
		x := num / den
		nextDen := num - den*x
		a2n := x*a1n + a0n
		a2d := x*a1d + a0d
		if a2n > max || a2d > max {
			if a1n != 0 {
				x = (max - a0n) / a1n
			}
			if a1d != 0 {
				if t := (max - a0d) / a1d; t < x {
					x = t
				}
			}
			if den*(2*x*a1d+a0d) > num*a1d {
				a1n, a1d = x*a1n+a0n, x*a1d+a0d
			}
			break
		}
		a0n, a0d = a1n, a1d
		a1n, a1d = a2n, a2d
		num, den = den, nextDen
	}
	if a1d == 0 {
		return a1n, 1
	}
	return a1n, a1d
}

// Chapter is one chapter atom: its title, start and end in milliseconds, and its nested chapters.
type Chapter struct {
	ID          uint64    `json:"id"`
	Title       string    `json:"title"`
	StartMs     int64     `json:"start_ms"`
	EndMs       int64     `json:"end_ms"`
	SegmentUID  []byte    `json:"segment_uid,omitempty"`
	SubChapters []Chapter `json:"sub_chapters,omitempty"`
	// StartSubNs and EndSubNs are the nanoseconds the file's times hold past StartMs and EndMs, under a millisecond.
	StartSubNs int64 `json:"-"`
	EndSubNs   int64 `json:"-"`
	// Unmodeled holds the rest of the ChapterAtom, and of the ChapterDisplay Title comes from, as read, so a rewrite
	// carries it over: the title's languages, the titles in other languages, the hidden and enabled flags...
	Unmodeled []RawElement `json:"-"`
}

// Edition is one EditionEntry: a list of chapters with its default, hidden and ordered flags.
type Edition struct {
	UID      uint64    `json:"uid,omitempty"`
	Default  bool      `json:"default,omitempty"`
	Hidden   bool      `json:"hidden,omitempty"`
	Ordered  bool      `json:"ordered"`
	Chapters []Chapter `json:"chapters"`
	// Unmodeled holds the EditionEntry's other children as read, so a rewrite carries them over.
	Unmodeled []RawElement `json:"-"`
}

// Attachment is one AttachedFile (a font, a cover): its name, MIME type, description and payload.
type Attachment struct {
	ID       uint64 `json:"id"`
	Name     string `json:"name"`
	MIMEType string `json:"mime_type"`
	// Description is the attachment's FileDescription, "" when it has none; written when not empty.
	Description string `json:"description,omitempty"`
	Size        int64  `json:"size"`
	Data        []byte `json:"-"`
	// DataPath and DataOffset say where the payload lives when Data is nil,
	// which is what reader.WithoutAttachmentData leaves behind: the file it was
	// read from and the offset of the FileData payload inside it, Size holding
	// its length. An op that only has to COPY an attachment - a join, a split -
	// then never holds a font in memory at all. Zero DataPath means "the bytes
	// are in Data or there are none".
	DataPath   string `json:"-"`
	DataOffset int64  `json:"-"`
}

// Tag is one Tag element: the target it describes (TargetTypeValue, TargetType and the UIDs targeted) and its SimpleTags.
// TargetTypeValue is the target level, for example 70 collection, 60 season, 50 episode or movie.
// Zero means the element is absent, which readers take as 50.
// TargetID is the UID of the track targeted, the first when there are several: OtherTrackUIDs holds the others.
// EditionUIDs, ChapterUIDs and AttachmentUIDs are the editions, chapters and attachments targeted.
type Tag struct {
	TargetTypeValue uint64      `json:"target_type_value,omitempty"`
	TargetType      string      `json:"target_type"`
	TargetID        uint64      `json:"target_id"`
	OtherTrackUIDs  []uint64    `json:"other_track_uids,omitempty"`
	EditionUIDs     []uint64    `json:"edition_uids,omitempty"`
	ChapterUIDs     []uint64    `json:"chapter_uids,omitempty"`
	AttachmentUIDs  []uint64    `json:"attachment_uids,omitempty"`
	SimpleTags      []SimpleTag `json:"simple_tags"`
}

// FileLevel reports whether the tag describes the whole file: it targets no track, edition, chapter or attachment.
func (t *Tag) FileLevel() bool {
	return t.TargetID == 0 && len(t.OtherTrackUIDs)+len(t.EditionUIDs)+len(t.ChapterUIDs)+len(t.AttachmentUIDs) == 0
}

// TrackUIDs is the UIDs of the tracks the tag targets, in the file's order; none for a tag on no track.
func (t *Tag) TrackUIDs() []uint64 {
	if t.TargetID == 0 {
		return t.OtherTrackUIDs
	}
	return append([]uint64{t.TargetID}, t.OtherTrackUIDs...)
}

// SimpleTag is one name/value pair of a Tag, with its language and nested SimpleTags.
// LanguageBCP47 is the language as a BCP-47 tag, which readers prefer to Language when both are given.
// Default is the default flag as the file states it, nil when it states none, which readers take as true.
type SimpleTag struct {
	Name          string      `json:"name"`
	Value         string      `json:"value,omitempty"`
	Binary        []byte      `json:"binary,omitempty"`
	Language      string      `json:"language,omitempty"`
	LanguageBCP47 string      `json:"language_bcp47,omitempty"`
	Default       *bool       `json:"default,omitempty"`
	SubTags       []SimpleTag `json:"sub_tags,omitempty"`
}

// Block is one frame (or laced group of frames) of a track: its timecode in milliseconds, keyframe flag and payload.
type Block struct {
	TrackNumber uint64
	Timecode    int64
	Keyframe    bool
	Data        []byte
	// Duration is the block's duration in milliseconds, read from a BlockGroup's
	// BlockDuration element. It is 0 when absent (e.g. SimpleBlocks, which never
	// carry one). Subtitle cues store their on-screen time here.
	Duration int64
	// DiscardPaddingNs is the BlockGroup's DiscardPadding: the nanoseconds of audio a decoder drops from the end of
	// the block (the encoder's padding of a stream's last frame). 0 when absent.
	DiscardPaddingNs int64
	// DataOffset is the absolute file offset of Data's first byte (a laced
	// frame's own), set by the BlockReader in header-only mode too: what lets a
	// consumer come back for the payload without holding it.
	DataOffset int64
	// BlockTimecode is the STORED timecode of the enclosing (Simple)Block. For
	// a frame of a laced block Timecode is the frame's own play time (blockTS +
	// i×DefaultDuration) while BlockTimecode stays the lace's shared value -
	// consumers that partition frames (segment windows) key on it so a lace is
	// never split. Equal to Timecode for unlaced blocks; set by the BlockReader.
	BlockTimecode int64
	// Laced marks a frame that was stored in a laced block with other frames
	// (set by the BlockReader). When the track states no frame duration those
	// frames all carry the block's timecode - nothing in the file says where
	// each one plays - and the writer keeps them in one laced block rather than
	// spreading them into blocks that would all claim the same instant.
	Laced bool
	// Invisible marks a frame to decode and not display, Discardable one a player may drop when short of time: the
	// block's own flags (a BlockGroup's Block has only the first). A rewrite keeps them.
	Invisible   bool
	Discardable bool
	// Additions are the block's BlockAdditions (a BlockGroup's), in file order: an alpha channel (VP8/VP9, ID 1),
	// ITU-T T.35 metadata such as HDR10+ (ID 4), a WebVTT cue's settings, identifier and comments (ID 1). nil for
	// none; a rewrite writes them back, the block becoming a BlockGroup. A laced block's sit on its first frame.
	Additions []BlockAddition
	// Unmodeled are the CodecState and the non-zero ReferencePriority of the block's BlockGroup, as read; a rewrite
	// writes them back, the block becoming a BlockGroup. A laced block's sit on its first frame.
	Unmodeled []RawElement
	// Size is the frame's payload byte length. It always equals len(Data) when
	// Data was read; a structure-only walk (BlockReader.SetHeaderOnly) leaves
	// Data nil and reports the size here alone, so a caller that only needs
	// sample sizes (not bytes) never pays for the payload read.
	Size int64
	// Head is the first bytes of the frame such a walk was asked for
	// (BlockReader.SetFrameHeads), nil otherwise.
	Head []byte
}

// BlockAddition is one BlockMore of a BlockGroup: data a block carries beside its frame, keyed by ID (its
// BlockAddID), which the track's BlockAdditionMapping or the codec defines.
type BlockAddition struct {
	ID   uint64
	Data []byte
}

// BlockAdditionMapping is one BlockAdditionMapping of a track: the BlockAddID its blocks' additions use (Value), an
// optional Name, what they hold (Type: a four-character code, or BlockAddIDTypeITUT35) and the configuration it
// needs (ExtraData).
type BlockAdditionMapping struct {
	Value     uint64 `json:"value"`
	Name      string `json:"name,omitempty"`
	Type      uint64 `json:"type"`
	ExtraData []byte `json:"-"`
}

// IsHDR10Plus reports whether data is HDR10+ dynamic metadata as ITU-T T.35 carries it: country code 0xB5,
// terminal provider code 0x003C, provider oriented code 0x0001 (CTA-861).
func IsHDR10Plus(data []byte) bool {
	return len(data) >= 5 && data[0] == 0xB5 && data[1] == 0x00 && data[2] == 0x3C && data[3] == 0x00 && data[4] == 0x01
}

// DecodePayload returns a block's payload as content: inflated when the track
// declares zlib or bzlib compression, its stripped header put back, untouched
// otherwise. An MKV-to-MKV copy must NOT call it (it copies compressed blocks
// with their declaration); a consumer that interprets the bytes must.
func (t *Track) DecodePayload(data []byte) ([]byte, error) {
	out, _, err := t.DecodePayloadRecovered(data)
	return out, err
}

// DecodePayloadRecovered is DecodePayload that also reports a subtitle block
// inflated without a declaration (an undeclared zlib stream, see below).
func (t *Track) DecodePayloadRecovered(data []byte) (out []byte, recovered bool, err error) {
	switch t.Compression {
	case CompressionZlib:
		out, err = inflatePayload(data, func(r io.Reader) (io.Reader, error) {
			zr, err := zlib.NewReader(r)
			if err != nil {
				return nil, fmt.Errorf("track %d: the block is declared zlib-compressed but does not start a zlib stream: %w", t.ID, err)
			}
			return zr, nil
		})
		return out, false, err
	case CompressionBzlib:
		out, err = inflatePayload(data, func(r io.Reader) (io.Reader, error) { return bzip2.NewReader(r), nil })
		return out, false, err
	case CompressionNone:
		// A subtitle block that opens with a zlib header where no PGS segment
		// type nor cue text can: a muxer compressed the track and lost the
		// declaration (seen on several UHD remuxes). Only a stream that inflates
		// to its end with a valid checksum counts; anything else stays as is.
		if t.Type == SubtitleTrack && looksZlib(data) {
			if out, err := inflatePayload(data, func(r io.Reader) (io.Reader, error) { return zlib.NewReader(r) }); err == nil {
				return out, true, nil
			}
		}
		return data, false, nil
	case CompressionHeaderStrip:
		return t.RestoreHeader(data), false, nil
	default:
		return nil, false, fmt.Errorf("track %d is compressed with %s, which mkvgo cannot decode (zlib and bzlib are supported)", t.ID, t.Compression)
	}
}

// looksZlib reports a zlib stream header: deflate method, window, and the CMF/FLG check that no PGS segment type (0x14-0x17, 0x80) ever passes.
func looksZlib(b []byte) bool {
	return len(b) >= 2 && b[0]&0x0F == 8 && b[0]>>4 <= 7 && (int(b[0])<<8|int(b[1]))%31 == 0
}

// MaxDecodedPayload bounds one inflated block: a PGS display set runs to a few hundred KiB, and a stream may claim any expansion ratio.
const MaxDecodedPayload = 8 << 20

// inflatePayload decompresses one block through the reader open builds, bounded.
func inflatePayload(data []byte, open func(io.Reader) (io.Reader, error)) ([]byte, error) {
	zr, err := open(bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	if c, ok := zr.(io.Closer); ok {
		defer c.Close()
	}
	out, err := io.ReadAll(io.LimitReader(zr, MaxDecodedPayload+1)) // one byte past the ceiling tells "at" from "over" it
	if err != nil {
		return nil, fmt.Errorf("inflating the block: %w", err)
	}
	if len(out) > MaxDecodedPayload {
		return nil, fmt.Errorf("a block inflates past %d bytes, which no frame or cue does", MaxDecodedPayload)
	}
	return out, nil
}

// RestoreHeader prepends the stripped header bytes to block data.
func (t *Track) RestoreHeader(data []byte) []byte {
	if len(t.HeaderStripping) == 0 {
		return data
	}
	restored := make([]byte, len(t.HeaderStripping)+len(data))
	copy(restored, t.HeaderStripping)
	copy(restored[len(t.HeaderStripping):], data)
	return restored
}

// DefaultTimecodeScale is the Matroska default TimecodeScale: one timecode unit
// is one millisecond. A file that declares no TimecodeScale is read with this
// value, which is also what every writer here falls back to.
const DefaultTimecodeScale = 1_000_000

// CuePoint is one entry of the Cues seek index.
//
// TimeMs is MILLISECONDS, not the raw CueTime element (which the file stores in
// TimecodeScale units). The reader converts on the way out and the writer
// converts back on the way in, so every consumer - cue health, validation, HLS
// segment planning, thumbnails - compares it against other milliseconds without
// knowing the file's scale.
//
// The reader used to hand back the raw units here. Callers that compensated for
// that by scaling the value themselves must drop the compensation: the field's
// type is unchanged, so nothing catches it.
type CuePoint struct {
	TimeMs     int64  `json:"time_ms"`
	Track      uint64 `json:"track"`
	ClusterPos int64  `json:"cluster_pos"` // relative to the Segment body (Container.SegmentStart)
	// RelativePos is the block's offset inside the cluster's data, counted
	// from its first element (CueRelativePosition); 0 when the file does not
	// say - a block never sits there, the Timestamp does.
	RelativePos int64 `json:"relative_pos"`
}

// MuxOptions says what ops.Mux writes: the output path, the tracks taken from each source, and the metadata.
type MuxOptions struct {
	OutputPath string
	Tracks     []TrackInput
	// Title, Chapters, Tags and Attachments are written to the output as-is; Mux does not read them from the
	// sources, but for the cover of an MP4/MOV source, kept when Attachments is nil. Leave empty to write none: for
	// Attachments an empty list, not nil.
	Title       string
	Chapters    []Chapter
	Tags        []Tag
	Attachments []Attachment
	// Edit, when set, runs over the output's metadata before it is written, with EditMetadata's rules: it may not
	// add, remove or renumber a track. It sees the tracks in output numbering, after the TrackInput overrides.
	Edit func(*Container)
}

// DemuxOptions says what ops.Demux extracts: the source, the output directory and the tracks (all when empty).
type DemuxOptions struct {
	// SourcePath is a Matroska/WebM, or an MP4: its tracks and blocks are then those its remux to Matroska would write.
	SourcePath string
	OutputDir  string
	TrackIDs   []uint64
	// NoOverwrite refuses the demux, before anything is written, when a file is already at one of its output names.
	NoOverwrite bool
	// Raw writes each track's payloads as the file stores them, one after the other, named after the codec. By
	// default a track goes out as the file its codec's tools read: AAC as ADTS (.aac), H.264 and HEVC as Annex-B
	// with their parameter sets ahead of every keyframe (.h264, .hevc), VP8, VP9 and AV1 in IVF (.ivf), MPEG-4 Part 2 behind its headers (.m4v), Opus and Vorbis in Ogg (.opus, .ogg), FLAC
	// with its STREAMINFO (.flac), ALAC in CAF (.caf), PCM in WAV (.wav), PGS as a .sup; a codec whose frames end to
	// end are its file (MPEG audio, AC-3, DTS, TrueHD, MPEG-1/2 video, Motion JPEG) is written so (an MP3 behind an
	// Info frame that states its CodecDelay and DiscardPadding), WavPack as a .wv; any other codec, or a track
	// lacking what its format needs, goes out as a Matroska file of that one track (.mkv).
	Raw bool
	// SkipUnsupported drops an MP4 audio or video track its remux to Matroska cannot carry (an encrypted track, a
	// sample entry Matroska has no form for) instead of refusing the demux by its name, the rule of from-mp4; a
	// subtitle track it cannot carry is dropped either way. TrackIDs naming other tracks leaves such a track out
	// of the question; naming it fails the demux whatever this says.
	SkipUnsupported bool
	// Strict fails the demux of an MP4 by name on any track it would drop, a subtitle included, whatever
	// SkipUnsupported says: nothing is left out silently.
	Strict bool
	// OnDrop reports an MP4 track the demux leaves out, when TrackIDs is empty: every track from-mp4 would drop,
	// subtitles included.
	OnDrop func(DroppedTrack)
}

// DroppedTrack is a source track an operation did not carry into its output, with the reason, in words: the ID
// is the one the source file gives the track (a Matroska TrackNumber, an MP4 tkhd track_ID), but in the HLS and
// on-demand plan paths, which report a track of an MP4 by its Track.ID, its place among the tracks listed.
type DroppedTrack struct {
	ID     uint64    `json:"id"`
	Type   TrackType `json:"type"`
	Codec  string    `json:"codec"`
	Reason string    `json:"reason"`
}

// TrackInput is one track ops.Mux takes from a source file, with the language, name, default and forced flags it gets.
type TrackInput struct {
	SourcePath string
	// TrackID is the track taken from the source; 0 is the only track of a source that holds one (a subtitle file).
	// For an MP4/MOV it is the ID mp4.OpenMeta lists the track under (`mkvgo tracks`), for a Matroska or an MP4 output.
	TrackID   uint64
	Language  string
	Name      string
	IsDefault bool
	// IsForced replaces the track's forced flag; nil keeps the source's.
	IsForced *bool
	// FrameRate, in frames per second, times a raw video file (.h264, .hevc, .obu, .m4v) that states no frame rate
	// of its own, which is refused without it; a stream that states one keeps its own. 0 is none.
	FrameRate float64
}

// MergeInput is one source of ops.Merge and the tracks taken from it (all when empty).
type MergeInput struct {
	SourcePath string
	TrackIDs   []uint64
}

// MergeOptions says what ops.Merge writes: the output path and its inputs.
type MergeOptions struct {
	OutputPath string
	Inputs     []MergeInput
	// Progress reports merge progress (bytes processed across all inputs).
	// Options.Progress, when passed, takes precedence.
	Progress ProgressFunc
}

// SplitOptions says how ops.Split cuts a file: by time ranges, by chapters or every EveryMs, and how parts are named.
type SplitOptions struct {
	SourcePath string
	OutputDir  string
	Ranges     []TimeRange
	ByChapters bool
	// EveryMs splits into keyframe-aligned segments of roughly this duration:
	// each boundary is the first video keyframe at/after the previous boundary
	// plus EveryMs (from the Cues index - a file without one must be reindexed
	// first). ByChapters takes precedence over it, and it over Ranges (the CLI
	// refuses more than one).
	EveryMs int64
	// Pattern names the output parts (default "part_%03d.mkv"; %d gets the
	// 1-based part number). When splitting by chapters, the literal token
	// "{title}" is replaced by the sanitized chapter title.
	Pattern string
}

// TimeRange is a span of the timeline in milliseconds; an EndMs of 0 runs to the end of the file.
type TimeRange struct {
	StartMs int64
	EndMs   int64
}

// Severity of a validation issue.
type Severity string

// The severities of a validation issue: an error breaks playback or seeking, a warning does not.
const (
	SeverityError   Severity = "error"
	SeverityWarning Severity = "warning"
)

// Issue is one finding of ops.Validate: its severity, message, stable code and track.
type Issue struct {
	Severity Severity `json:"severity"`
	Message  string   `json:"message"`
	// Code is the issue's stable kebab-case identity (e.g. "cues-non-video"),
	// independent of the message's specifics (counts, offsets, timecodes).
	// Together with Track it lets a caller diff two validation runs: the
	// deep-verify of the repair operations refuses only when an operation
	// ADDED an issue, and message text alone cannot tell "the same defect,
	// its numbers shifted" from "a new defect".
	Code string `json:"code,omitempty"`
	// Track is the track number the issue is about, 0 when not track-scoped.
	Track uint64 `json:"track,omitempty"`
}

// Key is the identity used to compare issues across validation runs.
func (i Issue) Key() string {
	return fmt.Sprintf("%s/%d", i.Code, i.Track)
}

// String formats the issue as "[severity] message".
func (i Issue) String() string {
	return fmt.Sprintf("[%s] %s", i.Severity, i.Message)
}

// DiffType says how a section differs between two files compared by ops.Compare.
type DiffType string

// The kinds of difference: present only in the second file, only in the first, or in both with other values.
const (
	DiffAdded   DiffType = "added"
	DiffRemoved DiffType = "removed"
	DiffChanged DiffType = "changed"
)

// Diff is one difference ops.Compare found: its kind, the section it is in and what differs.
type Diff struct {
	Type    DiffType `json:"type"`
	Section string   `json:"section"`
	Detail  string   `json:"detail"`
}

// String formats the difference as "[type] section: detail".
func (d Diff) String() string {
	return fmt.Sprintf("[%s] %s: %s", d.Type, d.Section, d.Detail)
}

// ColourLayout is the Colour element's sample layout: bits per channel, chroma and Cb subsampling, chroma siting, each
// nil when absent.
type ColourLayout struct {
	BitsPerChannel        *uint16 `json:"bits_per_channel,omitempty"`        // 0x55B2
	ChromaSubsamplingHorz *uint16 `json:"chroma_subsampling_horz,omitempty"` // 0x55B3
	ChromaSubsamplingVert *uint16 `json:"chroma_subsampling_vert,omitempty"` // 0x55B4
	CbSubsamplingHorz     *uint16 `json:"cb_subsampling_horz,omitempty"`     // 0x55B5
	CbSubsamplingVert     *uint16 `json:"cb_subsampling_vert,omitempty"`     // 0x55B6
	ChromaSitingHorz      *uint16 `json:"chroma_siting_horz,omitempty"`      // 0x55B7
	ChromaSitingVert      *uint16 `json:"chroma_siting_vert,omitempty"`      // 0x55B8
}

// DerivedFields are the written Track fields the reader filled from the codec bitstream, each nil when the container
// stated it (or nothing filled it).
type DerivedFields struct {
	ColorPrimaries, ColorTransfer, ColorSpace, ColorRange *uint16
	DisplayWidth, DisplayHeight                           *uint32
}
