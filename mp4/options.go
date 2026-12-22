package mp4

import (
	"fmt"

	"github.com/gravity-zero/mkvgo/mkv"
	"github.com/gravity-zero/mkvgo/mkv/reader"
)

// options.go - the option type shared by RemuxToMP4 and RemuxFromMP4.

// DroppedTrack is mkv.DroppedTrack: a source track the operation did not carry into its output, with a
// human-readable reason, reported through Options.OnDrop (the ID is the source file's own, an MP4 tkhd track_ID).
type DroppedTrack = mkv.DroppedTrack

// Truncation describes a source cut short: an MP4 whose sample tables place media past the
// end of the file (its moov at the head), a Matroska that stops before the end its Segment declares. A remux or an
// HLS packaging carries what arrived and reports it through Options.OnTruncated.
type Truncation struct {
	FileSize   int64 `json:"file_size"`   // where the file ends
	ReachedMs  int64 `json:"reached_ms"`  // where the first audio or video track the cut stops runs out
	DurationMs int64 `json:"duration_ms"` // the duration the source declares; 0 when it states none
}

// Reach says how far the media that arrived plays, against the declared duration when there is one: "2.7 s of 4.0 s".
func (t Truncation) Reach() string {
	s := fmt.Sprintf("%.1f s", float64(t.ReachedMs)/1000)
	if t.DurationMs > 0 {
		s += fmt.Sprintf(" of %.1f s", float64(t.DurationMs)/1000)
	}
	return s
}

// SubtitleBlockIndex is what an on-demand plan needs from a subtitle index;
// *matroska.SubtitleIndex implements it. See Options.SubtitleIndex.
type SubtitleBlockIndex interface {
	// Matches reports whether the index was built from a file of this size,
	// Segment UID and timecode scale.
	Matches(size int64, segmentUID []byte, timecodeScale int64) bool
	// TrackBlocks returns the track's indexed blocks in file order, nil when
	// the index does not cover the track.
	TrackBlocks(trackID uint64) []reader.IndexedBlock
}

// Options configures a remux. The zero value is valid: the real OS filesystem,
// no progress reporting, and a strict policy that fails on any track whose codec
// cannot be carried (so the output never silently omits content).
type Options struct {
	// FS, when non-nil, replaces direct OS filesystem access.
	FS *mkv.FS
	// Progress, when non-nil, receives processed/total byte counts. Only the
	// remux entry points report progress; OpenMeta/ReadMeta ignore it (the
	// metadata probe is a single bounded read).
	Progress mkv.ProgressFunc
	// WindowCacheBytes bounds, per plan, the media an on-demand HLS/DASH plan
	// holds for renditions nobody has asked for. A window's renditions are all
	// built by the single walk that reads it (their bytes are interleaved: the
	// source cannot yield one without yielding the others), so a viewer's audio
	// segment is already built when its video segment's walk returns - and costs
	// no read at all. Each rendition's bytes are freed the moment they are
	// delivered, so what this bounds is only what nobody comes for: a viewer
	// takes its video and ONE audio track, never the other languages.
	//
	// Zero DERIVES the budget from the source: twice the largest window, never
	// below 32 MiB. A fixed ceiling is wrong for somebody by construction - a
	// 1080p window runs ~2 MiB, a high-bitrate 2160p one ~22 MiB - and a budget
	// smaller than one window evicts it before the player has collected its audio,
	// so the second request re-walks and the saving evaporates on exactly the
	// biggest files. Deriving it keeps a 1080p plan light (~4 MiB held per viewer),
	// covers 2160p, and does not trip over a bitrate nobody has shipped yet.
	//
	// A negative value turns the sharing off entirely: every rendition then
	// re-walks its own window, and a viewer's video and audio read the source
	// twice over.
	//
	// Only the on-demand plans (PlanHLS, PlanABR, PlanGrowingHLS) honour this; a
	// full pass writes every rendition from one walk by construction.
	WindowCacheBytes int64
	// StreamFromFS lets HLSPlan.Open write segments straight from a source
	// opened through Options.FS. Off, a plan over a custom FS serves Open the
	// buffered way: streaming reads a window twice (its structure, then its
	// bytes), and over a remote source that is two network reads. A local
	// file (no Options.FS) always streams.
	StreamFromFS bool
	// SourceAccess says how the source is reached, which sets how a streamed
	// segment reads it. SourceAuto (the default) decides from the source: a
	// network mount (NFS, SMB, 9p, Ceph, AFS, or a FUSE mount of a network
	// kind - rclone, sshfs, s3fs, gcsfuse, davfs... - read off mountinfo; a
	// mergerfs pool is local) or a source that is no local file is a network
	// one. SourceLocal and SourceNetwork impose the answer, for a caller that
	// knows its library. Local: read-ahead is asked for, audio copied from the
	// file; network: no read-ahead, audio reads sent together, a Matroska
	// window's light audio kept with the walk that reads it.
	SourceAccess SourceAccess
	// SubtitleIndex, when set, is a prebuilt index of the source's subtitle
	// blocks (a *matroska.SubtitleIndex, built once by
	// matroska.BuildSubtitleIndex and stored by the caller). An on-demand plan
	// then serves a text subtitle rendition by seeking straight to that
	// track's blocks. Without it, a Matroska file gives no way to reach a
	// subtitle track but to walk the clusters, and the video with them: the
	// first subtitle segment after a start or a seek reads two to four minutes
	// of the file - tens to hundreds of megabytes - for a few bytes of cues.
	// The WebVTT served is the same either way.
	//
	// The index must describe the source. One built from another file (a
	// different size, Segment UID or timecode scale), one that does not cover
	// a track, or one whose recorded positions do not hold the blocks it says,
	// is set aside and that track is served by the walk: a stale index costs
	// its saving, never a wrong cue. HLSPlan.Stats tells which path served.
	//
	// Only the on-demand plans honour this, on a Matroska source.
	SubtitleIndex SubtitleBlockIndex
	// SkipUnsupported drops audio/video tracks whose codec cannot be carried in
	// the output instead of failing the whole remux. The remux still fails if no
	// supported track remains. Every dropped track is reported via OnDrop.
	SkipUnsupported bool
	// Strict fails the operation by name on any track it would drop, whatever SkipUnsupported says, so nothing is
	// left out silently: towards Matroska (RemuxFromMP4, ForEachBlock, WalkBlocks) a subtitle Matroska has no form
	// for, a still picture, a non-media track; towards MP4 and HLS (RemuxToMP4, RemuxToHLS and its variants,
	// PlanHLS, the growing plan) a subtitle the output has no form for, a secondary video track, an encrypted or
	// unsupported codec; Mux, Split and the concatenations the non-media tracks and the subtitles they leave out,
	// and Mux a tag an MP4 cannot store.
	// TracksCarriage says ahead of time what each target would drop.
	Strict bool
	// OnDrop, when non-nil, is called once per dropped track (unsupported codecs,
	// and subtitle/other tracks the format cannot carry). It never receives a
	// track that was successfully included.
	OnDrop func(DroppedTrack)
	// OnTruncated, when non-nil, is called once by RemuxFromMP4, RemuxToMP4 and
	// RemuxToHLS, after they succeed, for a source cut short (see Truncation):
	// the output holds what arrived, not the whole file. A track the cut left
	// without any sample fails the remux with mkv.ErrSourceTruncated instead,
	// unless SkipUnsupported drops it.
	OnTruncated func(Truncation)
	// OnSkip, when non-nil, is called by Mux, after it succeeds, for a raw video source (.h264, .hevc) that does not
	// open on a keyframe: the bytes from StartOffset to EndOffset, ahead of its first keyframe, are left out.
	OnSkip func(mkv.DamagedRange)
	// FastStart writes the moov box before the mdat box ("fast start"), so a
	// player can begin without first reading to the end of the file - useful for
	// progressive HTTP streaming. From a local source the output is written in
	// one pass with no temporary file, the source read twice (a sizing pass
	// computes the moov first); a remote source (its reader takes range hints)
	// is read once, its media through a temporary file next to the output.
	// Only RemuxToMP4 honours this.
	FastStart bool
	// FlattenStyledSubs carries styled text subtitles that have no plain-text-safe
	// default - ASS/SSA - as tx3g timed text instead of dropping them. Flattening
	// is lossy: all styling, positioning and karaoke is discarded, only the text
	// remains. (SRT and WebVTT are already carried as tx3g by default.)
	// RemuxToMP4, Mux and MergeSubtitle honour this.
	FlattenStyledSubs bool
	// Keyframes, on the metadata probe (OpenMeta/ReadMeta), builds the MP4 sample
	// table so Container.Keyframes is populated. It is off by default because
	// expanding the sample table is the dominant cost of parsing a long movie's
	// moov; leave it off when only stream metadata is needed. Ignored by the remux
	// entry points, which always build the sample table.
	Keyframes bool
	// NativeWebVTT carries WebVTT tracks as native wvtt (ISO/IEC 14496-30) instead
	// of the default tx3g. wvtt is lossless (cue settings and inline markup are
	// preserved) and is read by Apple/Safari/CMAF, but many mainstream demuxers do
	// not recognise it. Leave it off for the widest playback compatibility. Only
	// RemuxToMP4 honours this.
	NativeWebVTT bool
	// InBandColour, on the metadata probe (OpenMeta/ReadMeta), recovers a video
	// track's colour from the first sample's in-band SPS (and Alternative Transfer
	// Characteristics SEI) when it is absent from both the colr box and a bare
	// hvcC, and the HDR10 static metadata (SEI / AV1 metadata OBUs) when the
	// sample entry carries no mdcv/clli - the MP4 counterpart of
	// reader.WithInBandColourFallback. Off by default on the probe; only a track
	// that needs it reads one bounded sample. The remux and plan entry points
	// always apply it, so the colr/mdcv/clli they write describe the stream
	// whichever copy the source muxer kept.
	InBandColour bool
	// DolbyVisionLayer, on the metadata probe (OpenMeta/ReadMeta), reads what the enhancement layer of a Dolby Vision
	// profile 7 track holds (MEL or FEL) into Track.DolbyVision.EnhancementLayer - the MP4 counterpart of
	// reader.WithDolbyVisionLayer. Only a track the sample entry states as profile 7 is read: the last 8 KiB of its
	// first sample, where the RPU sits.
	DolbyVisionLayer bool
	// SegmentMs is the target media-segment duration for RemuxToHLS, in
	// milliseconds. Segments are cut on video keyframes, so the actual duration
	// is the first keyframe at/after each multiple. 0 selects the default (6 s).
	SegmentMs int64

	// Encrypt, when set, AES-128-encrypts every HLS media segment and writes
	// the EXT-X-KEY line in the media playlists (RemuxToHLS and PlanHLS). The
	// DASH manifest is not emitted for an encrypted presentation. See
	// HLSEncryption.
	Encrypt *HLSEncryption

	// CENC, when set, packages every media segment under Common Encryption
	// (ISO/IEC 23001-7): sample-level AES-CTR ("cenc") or AES-CBC pattern
	// ("cbcs"), with caller-supplied key/IV - packaging only, no license
	// server. HLS media playlists advertise it via EXT-X-KEY (SAMPLE-AES-CTR
	// / SAMPLE-AES); the DASH manifest carries a ContentProtection element
	// (unlike Options.Encrypt, a CENC presentation still gets a DASH
	// manifest). See CENCOptions. Mutually exclusive with Encrypt and (in
	// this version) SingleFile.
	CENC *CENCOptions

	// SingleFile packs each rendition into ONE progressive file (init + sidx
	// + all fragments) served by byte ranges: the HLS playlists use
	// EXT-X-BYTERANGE and the DASH manifest SegmentBase (on-demand profile).
	// Friendlier to object storage - the server only needs Range support.
	// RemuxToHLS/RemuxToABR only (an on-demand plan has no file to range
	// into); incompatible with Encrypt.
	SingleFile bool

	// VideoOnly carries only the (first) video track - no audio, no subtitle
	// renditions. RemuxToABR packages its non-reference variants with it; it
	// is also useful for a video-only preview rendition.
	VideoOnly bool

	// KeepTracks, when non-empty, restricts the presentation to these tracks,
	// by Track.ID (the Matroska TrackNumber; an MP4's place among the tracks OpenMeta lists) (a Virtual Edit Layer): one source file serves many virtual
	// versions - "VF only", "VO + English subs", "clean" (drop a logo/forced
	// track), a specific camera angle - with no copy and no re-mux, just a
	// different track subset per plan. At least one video track must be kept
	// (HLS needs video); other IDs are ignored. Composes with VideoOnly (which
	// then narrows the kept set to its video). nil = every track, as before.
	KeepTracks []uint64

	// RewriteURL, when set, rewrites every URI the HLS playlists and the DASH
	// manifest reference (segments, inits, playlists, subtitles) - the hook
	// for URL templating: prepending a CDN base, appending a signed token
	// (?token=…), or mapping names to a route. Resource names stay canonical;
	// the server strips its decoration before calling Resource.
	RewriteURL func(name string) string
	// ContentHashes, on RemuxToMP4, computes each track's content SHA-256 while
	// the samples stream (no extra I/O) and stores them as freeform ilst atoms
	// (mean "org.mkvgo", name "CONTENT_SHA256_<track_ID>"), making the output
	// self-verifying via VerifyContentHashes / `mkvgo verify`.
	ContentHashes bool
	// MP3ContainerDelay carries an MP3 track's encoder delay through the container
	// (the MP4 edit list <-> Matroska CodecDelay), like AAC. Off by default because
	// MP3's delay is already in its in-band Xing/LAME header, which decoders apply on
	// decode; a derived edit list then over-trims and desyncs native MKV/WebM MP3.
	// Opt in only to round-trip an MP3 that originated in an MP4 (rare) back to MP4.
	// Both RemuxFromMP4 and RemuxToMP4 must enable it for a full round trip.
	MP3ContainerDelay bool

	// SubtitleOffsetMs shifts every text-subtitle cue's timing by this many
	// milliseconds (negative allowed) in every WebVTT output RemuxToHLS/
	// PlanHLS emit (subN_%05d.vtt / subN.vtt, full pass and on-demand alike)
	// - a virtual per-session resync served with no file rewritten: re-plan
	// with a new offset and the same source serves a different sync
	// instantly. A cue whose shifted end lands at or before 0 is dropped; a
	// cue straddling 0 is clamped to start at 0. Segment/window boundaries
	// for the windowed subN_%05d.vtt playlists are evaluated AFTER the
	// shift, so full-pass and on-demand plan stay byte-identical for the
	// same offset. 0 (the default) reproduces today's output exactly. Only
	// RemuxToHLS/PlanHLS honour it: it has no effect on RemuxToMP4/
	// RemuxFromMP4's native tx3g/wvtt subtitle tracks (a separate, muxed-
	// into-the-container path this option does not touch), and HLS itself
	// never muxes subtitles into the fMP4 segments - they always ride as
	// their own WebVTT rendition.
	SubtitleOffsetMs int64

	// SynthesizeIndex lets PlanHLS serve a Matroska source whose Cues index is
	// missing or references no video keyframes: instead of refusing, the plan
	// walks the clusters once (structure only, video block headers - no
	// payload bytes) and synthesizes the cue points in memory. The walk is the
	// one-time cost a repair would pay anyway, but nothing is written - the
	// only road to seekable playback for a file on a read-only mount. A caller
	// can cache the plan to pay the walk once. The source itself keeps its
	// defect: run `mkvgo reindex` to repair it persistently. PlanHLS only;
	// corrupt sources still refuse (repair first).
	SynthesizeIndex bool

	// MeasureBandwidth makes PlanHLS, PlanABR and PlanConcat of a Matroska source declare the bit rates of the segments
	// they serve - BANDWIDTH, AVERAGE-BANDWIDTH and the I-frame stream in the master, every bandwidth in the DASH
	// manifest - instead of an estimate from the Cues: both manifests are then the ones RemuxToHLS writes (but
	// for the I-frame stream under Options.DolbyVision, which a converting plan does not serve). The price is
	// paid once, when the plan is built: about the whole file is read (seconds on a local film, where the estimate takes
	// a fraction of one). Cache the plan to pay it once. An MP4 source needs none: its sample table holds
	// every size. PlanGrowingHLS, whose file is not whole yet, ignores it.
	MeasureBandwidth bool

	// AudioPresentationShift re-bases audio tracks in presentation at
	// packaging time (Track.ID -> shift in nanoseconds, positive
	// = the track's content starts late and is presented earlier - hand it
	// AudioStartDelays' values directly). The samples are still copied
	// verbatim and the fragment decode times never move: only the init
	// segment's edit list shifts, so an A/V desync is cancelled in the served
	// segments without touching the source file. A shift that would place a
	// track before the presentation start clamps to 0. RemuxToHLS and PlanHLS
	// honour it (full pass and plan stay byte-identical for the same shift);
	// video tracks and unknown numbers are ignored. Persistent repair remains
	// `mkvgo retime`.
	AudioPresentationShift map[uint64]int64

	// FrameConverter, when set, re-encodes audio frames from one codec to
	// another as segments are packaged - the seam that serves an AC-3 or
	// E-AC-3 track as FLAC (which every browser decodes) with no separate
	// transcode and no change to the source file. nil (the default) carries
	// every frame verbatim and keeps the output byte-for-byte the unconverted
	// presentation. The converter is a caller-supplied implementation (this
	// module stays dependency-free); it is offered every audio track and
	// converts only the ones it claims. The full pass honours it - RemuxToHLS
	// and RemuxToABR, from a Matroska or an MP4 source - converting a track's
	// frames in decode order. The on-demand plans (PlanHLS, PlanABR,
	// PlanGrowingHLS) refuse it for now (a shared converter cannot serve
	// windows built out of order and in parallel); the progressive
	// RemuxToMP4/RemuxFromMP4 ignore it. See FrameConverter.
	FrameConverter FrameConverter

	// DolbyVision converts the layers of an HEVC Dolby Vision track while it is packaged, with no re-encode and
	// the base layer byte for byte (see mkv.DolbyVisionConversion): the samples, their sizes and the track's
	// configuration and manifest signalling all follow the conversion. Honoured by RemuxToMP4, RemuxFromMP4,
	// RemuxToHLS, RemuxToABR and the on-demand plans of a Matroska source, whose master keeps the source's BANDWIDTH.
	// An on-demand plan of an MP4 source, a growing plan and every other function that writes a file or a manifest, or
	// hands out sample bytes (ForEachBlock, WalkBlocks), refuse a conversion before writing or calling back, with an
	// error matching ErrDolbyVisionUnsupported. The functions that only describe a file (OpenMeta, ReadMeta, Diagnose,
	// DeclaredSize, ForEachSample, VerifyContentHashes) describe the source as stored whatever the value. A sample that cannot be converted fails with a *mkv.DolbyVisionError.
	DolbyVision mkv.DolbyVisionConversion

	// ChapterMarkers exposes the source's chapters as navigable markers in the
	// HLS/DASH manifests (RemuxToHLS/PlanHLS): one EXT-X-DATERANGE per chapter
	// in the video media playlist, and one Event per chapter in a DASH
	// EventStream - the standard mechanism players use for chapter navigation
	// and ad-insertion cue points. Opt-in and additive: off by default, the
	// media segments are never touched (no re-cut, no decode) whether it is on
	// or off, and full-pass/on-demand-plan output stays byte-identical for the
	// same setting. A source with no chapters emits nothing extra either way.
	ChapterMarkers bool

	// NoIFrames drops the trick-play I-frame stream from HLS packaging
	// (RemuxToHLS, RemuxToABR, PlanHLS, PlanABR): no EXT-X-I-FRAME-STREAM-INF in
	// the master, no iframe.m3u8 written, listed or served (Resource refuses
	// it), no DASH trick-mode set in manifest.mpd, and no I-frame collection
	// or Matroska keyframe walk behind it. For a
	// server whose players scrub with their own trickplay images and must not
	// trigger the keyframe walk an I-frame request costs. Off by default (the
	// stream is offered whenever the presentation has keyframes and is not
	// encrypted); the media segments and the other playlists are the same
	// either way.
	NoIFrames bool

	// SignedCompositionOffsets writes a reordered video's composition offsets
	// signed, around a first frame that presents when it decodes, with no
	// composition shift and no edit list to take one back (RemuxToHLS,
	// PlanHLS, PlanGrowingHLS and their MP4-source counterparts) - the CMAF
	// 'cmf2' form. A player that ignores the video edit list then presents
	// the picture on time, where the default form (non-negative offsets
	// pushed up by the reordering depth, an edit list taking it back) shows
	// it late by that depth; a reader that pulls its decode clock back for a
	// negative offset shows it late with this one instead. Off by default.
	// Init and segments both change with it: one setting per presentation.
	SignedCompositionOffsets bool

	// DamageBytes is how far past an unreadable element an on-demand window
	// walk (PlanHLS, PlanABR) looks for the next Cluster before refusing the
	// window: a damaged region shorter than this is passed over, a longer one
	// is refused with reader.ErrDamagedRegion. 0 is DefaultDamageBytes (64
	// MiB); a negative value refuses any damage, as in mkv.Options. The full
	// passes never pass over damage.
	DamageBytes int64

	// MaxMoovBytes caps the moov box an MP4 source may declare: a larger one
	// is refused before any of it is read, so neither a size a server or a
	// sparse file announces nor bytes a server streams can exhaust memory. 0 is
	// DefaultMaxMoovBytes (256 MiB); a long movie's moov runs to tens of MB.
	MaxMoovBytes int64
}

// DefaultMaxMoovBytes is the moov cap when Options.MaxMoovBytes is 0.
const DefaultMaxMoovBytes = 256 << 20

// moovLimit is the moov cap the options set.
func (o *Options) moovLimit() int64 {
	if o == nil || o.MaxMoovBytes <= 0 {
		return DefaultMaxMoovBytes
	}
	return o.MaxMoovBytes
}

// wantsEditList reports whether a codec's container delay should be carried as an
// MP4 edit list / Matroska CodecDelay: always for hasContainerPriming codecs, and
// for MP3 only under the MP3ContainerDelay opt-in.
func wantsEditList(codec string, mp3Delay bool) bool {
	return hasContainerPriming(codec) || (mp3Delay && codec == "A_MPEG/L3")
}

func optionsFrom(opts []Options) Options {
	if len(opts) > 0 {
		return opts[0]
	}
	return Options{}
}

// report invokes OnDrop if set.
func (o Options) report(d DroppedTrack) {
	if o.OnDrop != nil {
		o.OnDrop(d)
	}
}

// drop reports d, or refuses it by name under Options.Strict.
func (o Options) drop(d DroppedTrack) error {
	if o.Strict {
		return errf("track %d (%s): %s (dropped, which Options.Strict refuses)", d.ID, d.Codec, d.Reason)
	}
	o.report(d)
	return nil
}

// SourceAccess is how a source is reached (Options.SourceAccess).
type SourceAccess int

const (
	SourceAuto    SourceAccess = iota // decided from the source
	SourceLocal                       // a local disk
	SourceNetwork                     // across a network
)
