// Package matroska is the MKV/WebM facade of mkvgo: a small, curated set of
// functions over the building blocks in mkv and its subpackages, whose types it
// re-exports as aliases. Prefer it for application code.
//
// The mkv, mkv/reader, mkv/writer, mkv/ops and mkv/subtitle packages hold the
// capabilities this facade does not expose yet (e.g. streaming readers/writers,
// NewWebMStreamWriter).
package matroska

import (
	"context"
	"io"

	"github.com/gravity-zero/mkvgo/internal/oneopt"
	"github.com/gravity-zero/mkvgo/mkv"
	"github.com/gravity-zero/mkvgo/mkv/ops"
	"github.com/gravity-zero/mkvgo/mkv/reader"
	"github.com/gravity-zero/mkvgo/mkv/subtitle"
	"github.com/gravity-zero/mkvgo/mkv/writer"
)

// DefaultTimecodeScale is the Matroska default TimecodeScale: one timecode unit
// is one millisecond (1000000 ns). A file that declares none is read with it,
// and every writer here falls back to it. Re-exported so a caller on this
// facade can name the value instead of spelling out the constant.
const DefaultTimecodeScale = mkv.DefaultTimecodeScale

// --- Type aliases ---

// TrackType is mkv.TrackType: a track's kind, "video", "audio", "subtitle" or a rarer Matroska kind.
type TrackType = mkv.TrackType

// Container is mkv.Container: a Matroska or WebM file as read.
type Container = mkv.Container

// SegmentInfo is mkv.SegmentInfo: the Segment's Info element.
type SegmentInfo = mkv.SegmentInfo

// Track is mkv.Track: one TrackEntry with what the reader derived from its stream.
type Track = mkv.Track

// Chapter is mkv.Chapter: one chapter atom, times in milliseconds.
type Chapter = mkv.Chapter

// Attachment is mkv.Attachment: one attached file (a font, a cover).
type Attachment = mkv.Attachment

// Tag is mkv.Tag: one Tag element, its target and its SimpleTags.
type Tag = mkv.Tag

// SimpleTag is mkv.SimpleTag: one name/value pair of a Tag.
type SimpleTag = mkv.SimpleTag

// Block is mkv.Block: one frame of a track as a BlockReader delivers it.
type Block = mkv.Block

// CuePoint is mkv.CuePoint: one seek index entry, its time in milliseconds.
type CuePoint = mkv.CuePoint

// MuxOptions is mkv.MuxOptions, what Mux writes.
type MuxOptions = mkv.MuxOptions

// DemuxOptions is mkv.DemuxOptions, what Demux extracts.
type DemuxOptions = mkv.DemuxOptions

// DroppedTrack is mkv.DroppedTrack: a track Demux left out of an MP4, with its reason (DemuxOptions.OnDrop).
type DroppedTrack = mkv.DroppedTrack

// TrackInput is mkv.TrackInput: one track Mux or AddTrack takes from a source.
type TrackInput = mkv.TrackInput

// MergeInput is mkv.MergeInput: one source of Merge and the tracks taken from it.
type MergeInput = mkv.MergeInput

// MergeOptions is mkv.MergeOptions, what Merge writes.
type MergeOptions = mkv.MergeOptions

// SplitOptions is mkv.SplitOptions, how Split cuts a file.
type SplitOptions = mkv.SplitOptions

// TimeRange is mkv.TimeRange: a span of the timeline in milliseconds.
type TimeRange = mkv.TimeRange

// Severity is mkv.Severity: an Issue's severity.
type Severity = mkv.Severity

// ErrNotMatroska is returned by Open/Read/OpenMeta/ReadMeta when the input is not
// Matroska/WebM but looks like an MP4-family (ISO base media) file. Catch it with
// errors.Is to re-route to the mp4 reader.
var ErrNotMatroska = reader.ErrNotMatroska

// ErrMPEGTS is returned for an MPEG transport stream (or a Blu-ray M2TS) handed to the reader, whatever its name
// says: mkvgo does not read MPEG-TS. It is mp4.ErrMPEGTS too.
var ErrMPEGTS = mkv.ErrMPEGTS

// ErrDamagedRegion is what a block walk returns (errors.Is) when an element
// cannot be read (it runs past the end of the file, or its header does not
// decode) while a valid Cluster follows further on:
// damage inside the file, as opposed to a truncated tail. A whole-file remux
// stops on it rather than deliver the head of the file as if it were all of
// it; the file is repaired with Reindex and Options.Resync (or Salvage).
var ErrDamagedRegion = reader.ErrDamagedRegion

// Issue is mkv.Issue: one finding of Validate.
type Issue = mkv.Issue

// DiffType is mkv.DiffType: how a section differs between two compared files.
type DiffType = mkv.DiffType

// Diff is mkv.Diff: one difference Compare found.
type Diff = mkv.Diff

// ProgressFunc is mkv.ProgressFunc: called with the bytes processed and the total (-1 when unknown).
type ProgressFunc = mkv.ProgressFunc

// Options is mkv.Options: the options every operation takes (progress, FS, verification, repair).
type Options = mkv.Options

// FS is mkv.FS: the file system operations go through; nil is the local disk.
type FS = mkv.FS

// BlockReader is reader.BlockReader: a forward walk of a file's blocks, cluster by cluster.
type BlockReader = reader.BlockReader

// SRTEntry is subtitle.SRTEntry: one SubRip cue.
type SRTEntry = subtitle.SRTEntry

// ASSFile is subtitle.ASSFile: a parsed ASS/SSA file.
type ASSFile = subtitle.ASSFile

// ASSEvent is subtitle.ASSEvent: one ASS Dialogue line.
type ASSEvent = subtitle.ASSEvent

// WebVTTFile is subtitle.WebVTTFile: a parsed WebVTT file, its header and its cues.
type WebVTTFile = subtitle.WebVTTFile

// WebVTTCue is subtitle.WebVTTCue: one cue of a WebVTT file.
type WebVTTCue = subtitle.WebVTTCue

// --- Constants ---

// The track kinds, the severities of an Issue and the kinds of a Diff, as in package mkv.
const (
	VideoTrack      = mkv.VideoTrack
	AudioTrack      = mkv.AudioTrack
	SubtitleTrack   = mkv.SubtitleTrack
	SeverityError   = mkv.SeverityError
	SeverityWarning = mkv.SeverityWarning
	DiffAdded       = mkv.DiffAdded
	DiffRemoved     = mkv.DiffRemoved
	DiffChanged     = mkv.DiffChanged
)

// CodecShortName is mkv.CodecShortName: Matroska CodecID to the short codec name of Track.Codec.
var CodecShortName = mkv.CodecShortName

// FFprobeCodecName maps an mkvgo short codec name to the conventional codec_name
// probers report, for consumers normalizing track metadata to that vocabulary.
var FFprobeCodecName = mkv.FFprobeCodecName

// --- Reader ---

// Open reads the FULL metadata of the Matroska/WebM file at path: Info, Tracks,
// Chapters, Attachments (with data), Tags and the Cues seek index, walking the
// whole Segment (Clusters are skipped by seeking, block payloads are not read).
// For a cheap head-only read (streaming indexers, probes), use OpenMeta instead.
// opts are the same read options OpenMeta takes (WithInBandColourFallback...).
// Returns ErrNotMatroska when the file is not an EBML/Matroska container.
func Open(ctx context.Context, path string, opts ...ReadOption) (*Container, error) {
	return reader.Open(ctx, path, opts...)
}

// Read is Open over a caller-provided io.ReadSeeker (a seekable source is
// required: the parser follows SeekHead and skips Clusters by seeking; for a
// pure forward-only io.Reader use reader.ReadStream). path is informational
// (Container.Path, error messages).
func Read(ctx context.Context, r io.ReadSeeker, path string, opts ...ReadOption) (*Container, error) {
	return reader.Read(ctx, r, path, opts...)
}

// ReadStream reads a Matroska stream from a forward-only io.Reader (a pipe, a socket, stdin): the Container filled
// from the metadata ahead of the first Cluster (Chapters, Attachments and Tags included when they sit there; SeekHead
// and Cues are of no use without seeking) and a BlockReader on what follows, which ends at once when the Segment holds
// no Cluster. See reader.ReadStream.
func ReadStream(ctx context.Context, r io.Reader) (*Container, *BlockReader, error) {
	return reader.ReadStream(ctx, r)
}

// OpenMeta is the fast metadata-only counterpart of Open: it returns Tracks,
// Info, DurationMs and Keyframes (from the Cues the SeekHead points at) without
// traversing Clusters. Cues, Chapters, Attachments and Tags stay nil unless a
// ReadOption asks for them (WithCues, WithChapters...). Use it for library indexing.
func OpenMeta(ctx context.Context, path string, opts ...ReadOption) (*Container, error) {
	return reader.OpenMeta(ctx, path, opts...)
}

// OpenMetaWithFS is OpenMeta against a caller-provided FS.
func OpenMetaWithFS(ctx context.Context, path string, fs *FS, opts ...ReadOption) (*Container, error) {
	return reader.OpenMetaWithFS(ctx, path, fs, opts...)
}

// ReadMeta is the fast metadata-only counterpart of Read: Tracks + Info (and
// DurationMs) only, with Chapters/Attachments/Tags/Cues left nil. See OpenMeta.
func ReadMeta(ctx context.Context, r io.ReadSeeker, path string, opts ...ReadOption) (*Container, error) {
	return reader.ReadMeta(ctx, r, path, opts...)
}

// KeyframeSample is one extracted video keyframe, decoder-ready. See
// ExtractKeyframeSample.
type KeyframeSample = ops.KeyframeSample

// ExtractKeyframeSample returns the video keyframe nearest atMs, seeked
// through the Cues (a few bounded reads) and packed for a decoder: Annex-B
// with parameter sets for H.264/HEVC, an IVF wrapper for VP8/VP9/AV1. The
// building block of thumbnail/storyboard pipelines - decoding the image is
// the consumer's job (any decoder takes it as-is).
func ExtractKeyframeSample(ctx context.Context, srcPath string, atMs int64, opts ...Options) (*KeyframeSample, error) {
	if err := oneopt.Check(opts); err != nil {
		return nil, err
	}
	return ops.ExtractKeyframeSample(ctx, srcPath, atMs, opts...)
}

// VideoReorder is a video track's frame reordering depth and whether the stream declares it. See VideoReorderDepth.
type VideoReorder = ops.VideoReorder

// VideoReorderDepth returns the frame reordering depth of the first video track of a Matroska/WebM or an MP4/MOV:
// the one its parameter sets declare, else the one the first frames show. It fails with ErrNoVideo on a file
// without a video track. See ops.VideoReorderDepth.
func VideoReorderDepth(ctx context.Context, path string, opts ...Options) (*VideoReorder, error) {
	if err := oneopt.Check(opts); err != nil {
		return nil, err
	}
	return ops.VideoReorderDepth(ctx, path, opts...)
}

// VideoFrameTime is a video frame's stored presentation time, its track and that track's declared frame rate.
// See FirstVideoFrameAtOrAfter.
type VideoFrameTime = ops.VideoFrameTime

// ErrNoFrameAtOrAfter is returned (errors.Is) by FirstVideoFrameAtOrAfter when the instant is past the last frame.
var ErrNoFrameAtOrAfter = ops.ErrNoFrameAtOrAfter

// FirstVideoFrameAtOrAfter returns the earliest frame of the first video track presented at or after atMs, the
// frame an accurate seek to atMs keeps, on a Matroska/WebM or an MP4/MOV: a bounded read of block headers from
// the Cues on the first, the sample tables on the second. It fails with ErrNoKeyframeIndex, ErrNoVideo or
// ErrNoFrameAtOrAfter when it cannot answer. See ops.FirstVideoFrameAtOrAfter.
func FirstVideoFrameAtOrAfter(ctx context.Context, path string, atMs int64, opts ...Options) (*VideoFrameTime, error) {
	if err := oneopt.Check(opts); err != nil {
		return nil, err
	}
	return ops.FirstVideoFrameAtOrAfter(ctx, path, atMs, opts...)
}

// KeyframeSelect, KeyframeBatchSample and KeyframeStats describe a batch
// keyframe extraction. See ExtractKeyframes.
type KeyframeSelect = ops.KeyframeSelect

// KeyframeBatchSample is ops.KeyframeBatchSample: one keyframe ExtractKeyframes hands to its callback.
type KeyframeBatchSample = ops.KeyframeBatchSample

// KeyframeStats is ops.KeyframeStats: what a batch keyframe extraction did.
type KeyframeStats = ops.KeyframeStats

// Access point kinds of KeyframeBatchSample.Access.
const (
	AccessIDR   = ops.AccessIDR
	AccessCRA   = ops.AccessCRA
	AccessBLA   = ops.AccessBLA
	AccessIntra = ops.AccessIntra
	AccessKey   = ops.AccessKey
)

// Batch keyframe extraction errors, for errors.Is.
var (
	ErrNoKeyframeIndex  = ops.ErrNoKeyframeIndex
	ErrNoVideo          = ops.ErrNoVideo
	ErrUnsupportedCodec = ops.ErrUnsupportedCodec
)

// ExtractKeyframes is the batch form of ExtractKeyframeSample, for trickplay
// strips: the selected cued keyframes of the first video track, read with one
// metadata + Cues read and one source handle, in ascending order, each checked
// on its bitstream to be a picture a decoder can start on. fn gets each sample;
// its buffers are reused after fn returns.
func ExtractKeyframes(ctx context.Context, srcPath string, sel KeyframeSelect, fn func(*KeyframeBatchSample) error, opts ...Options) (KeyframeStats, error) {
	if err := oneopt.Check(opts); err != nil {
		return KeyframeStats{}, err
	}
	return ops.ExtractKeyframes(ctx, srcPath, sel, fn, opts...)
}

// WriteKeyframeStream writes the selected keyframes as a keyframe-only
// Matroska stream (the video track alone, real timestamps, colour and Dolby
// Vision configuration kept) to w, one Cluster per keyframe as it is read: a
// decoder reading w outputs exactly KeyframeStats.Samples pictures.
func WriteKeyframeStream(ctx context.Context, srcPath string, sel KeyframeSelect, w io.Writer, opts ...Options) (KeyframeStats, error) {
	if err := oneopt.Check(opts); err != nil {
		return KeyframeStats{}, err
	}
	return ops.WriteKeyframeStream(ctx, srcPath, sel, w, opts...)
}

// --- Playability / ABR ladder ---

// Target, TrackVerdict and PlayabilityReport are the playability decision
// model - see ops.Target for the capability fields and TargetByName for the
// built-in profiles.
type Target = ops.Target

// TrackVerdict is ops.TrackVerdict: one track's playability against a Target.
type TrackVerdict = ops.TrackVerdict

// PlayabilityReport is ops.PlayabilityReport: the per-track verdicts of Playability and the file's verdict.
type PlayabilityReport = ops.PlayabilityReport

// Playability evaluates every track of the file at path against target
// (head-only metadata only - no decode) and returns the per-track and
// overall direct-play/remux/transcode verdicts. See ops.Playability.
func Playability(ctx context.Context, path string, target Target, opts ...Options) (*PlayabilityReport, error) {
	if err := oneopt.Check(opts); err != nil {
		return nil, err
	}
	return ops.Playability(ctx, path, target, opts...)
}

// TargetByName returns one of the built-in playability capability profiles
// ("safari", "chrome", "firefox", "chromecast-gen3", "mse-generic",
// "chromium-generic", "brave", "opera", "vivaldi", "samsung-internet",
// "edge"), or (Target{}, false) for an unknown name.
func TargetByName(name string) (Target, bool) {
	return ops.TargetByName(name)
}

// Rung and LadderInput are the ABR ladder recommendation model - see
// ops.RecommendLadder.
type Rung = ops.Rung

// LadderInput is ops.LadderInput: the source properties RecommendLadder caps its ladder at.
type LadderInput = ops.LadderInput

// RecommendLadder returns a sensible ABR ladder capped at the source
// resolution/bitrate: guidance, not a guarantee - mkvgo never transcodes.
// See ops.RecommendLadder.
func RecommendLadder(in LadderInput) []Rung {
	return ops.RecommendLadder(in)
}

// RecommendLadderFor derives a LadderInput from a file's video track
// (head-only metadata) and returns RecommendLadder's result.
func RecommendLadderFor(ctx context.Context, path string, opts ...Options) ([]Rung, error) {
	if err := oneopt.Check(opts); err != nil {
		return nil, err
	}
	return ops.RecommendLadderFor(ctx, path, opts...)
}

// --- Ingest ---

// ServingStrategy is Ingest's top-level serving recommendation. See
// ops.ServingStrategy.
type ServingStrategy = ops.ServingStrategy

// The serving strategies Ingest recommends: play the file as it is, remux it to HLS, or transcode it.
const (
	StrategyDirectPlay = ops.StrategyDirectPlay
	StrategyRemuxHLS   = ops.StrategyRemuxHLS
	StrategyTranscode  = ops.StrategyTranscode
)

// ServingPlan is Ingest's result. See ops.ServingPlan.
type ServingPlan = ops.ServingPlan

// IngestOptions configures Ingest. See ops.IngestOptions.
type IngestOptions = ops.IngestOptions

// Ingest composes Playability, RecommendLadderFor and (optionally)
// ReindexInPlace into a single per-file "serving plan" decision for a media
// server's onboarding: whether to direct-play the source, remux it to
// on-demand HLS (patching in a seek index first when opts.Reindex is set and
// none exists), or recommend an ABR ladder for an external transcode. Ingest
// itself never decodes or transcodes anything. See ops.Ingest.
func Ingest(ctx context.Context, path string, opts IngestOptions) (*ServingPlan, error) {
	return ops.Ingest(ctx, path, opts)
}

// ReadOption configures an optional metadata-read behaviour (see
// WithInBandColourFallback).
type ReadOption = reader.ReadOption

// WithInBandColourFallback recovers a video track's colour from the first
// sample's in-band SPS when it is absent from both the container and the codec-
// private record (a bare hvcC). Off by default; the read stays head-only unless
// passed. See reader.WithInBandColourFallback.
func WithInBandColourFallback() ReadOption { return reader.WithInBandColourFallback() }

// WithDolbyVisionLayer reads what a Dolby Vision profile 7 track's enhancement layer holds (MEL or FEL) from its
// first sample into Track.DolbyVision.EnhancementLayer. See reader.WithDolbyVisionLayer.
func WithDolbyVisionLayer() ReadOption { return reader.WithDolbyVisionLayer() }

// WithFrameRateReads lets the frame-rate estimate of a video track without
// DefaultDuration read the block headers it needs within the first 512 KiB, one
// exact read each; off by default. See reader.WithFrameRateReads.
func WithFrameRateReads() ReadOption { return reader.WithFrameRateReads() }

// WithInBandChannels reads the channel count each AC-3, E-AC-3 and AAC stream
// states into Track.StreamChannels and flags a contradicted container count
// (Track.ChannelsMismatch), from the track's first block only: a stream whose
// configuration changes mid-file can state fewer channels than the container.
// See reader.WithInBandChannels.
func WithInBandChannels() ReadOption { return reader.WithInBandChannels() }

// WithSampledKeyframes enables a bounded, coarse keyframe index for a Matroska
// that carries no Cues: it samples Cluster timestamps at n evenly-spaced byte
// offsets (n ≤ 0 uses a default), so a Cues-less file still reports Keyframes
// instead of leaving the caller to an external probe. Files with Cues never
// sample. See reader.WithSampledKeyframes.
func WithSampledKeyframes(n int) ReadOption { return reader.WithSampledKeyframes(n) }

// WithKeyframeIndex builds a COMPLETE video keyframe index (every keyframe, equal
// keyframe, from the block headers) for a Cues-less Matroska, via one sequential
// header-only pass over the Segment - no demux, no decode. Use it for the "no
// external fallback" path; prefer WithSampledKeyframes for a cheaper coarse
// index. Files with Cues are never scanned. See reader.WithKeyframeIndex.
func WithKeyframeIndex() ReadOption { return reader.WithKeyframeIndex() }

// WithKeyframeWalk is WithKeyframeIndex on a file with Cues too, which may index only some keyframes: the whole
// Segment is read. See reader.WithKeyframeWalk.
func WithKeyframeWalk() ReadOption { return reader.WithKeyframeWalk() }

// WithBitrate fills each track's Bitrate from the Matroska "BPS" tag (the per-track
// bitrate probers show as TAG:BPS; their own bit_rate field stays N/A for
// Matroska) on the metadata-only path, which otherwise leaves Bitrate nil for
// Matroska. It follows the head SeekHead straight to the Tags element (one seek, no
// Cluster scan); the raw Tags stay nil. No effect on MP4. See reader.WithBitrate.
func WithBitrate() ReadOption { return reader.WithBitrate() }

// WithTags keeps Container.Tags populated on the metadata-only path (normally
// left nil): through the SeekHead entry, or the same bounded read back from EOF
// that recovers the Cues. Head-only either way. See reader.WithTags.
func WithTags() ReadOption { return reader.WithTags() }

// WithChapters keeps Container.Chapters populated on the metadata-only path,
// head-only. See reader.WithChapters.
func WithChapters() ReadOption { return reader.WithChapters() }

// WithAttachments keeps Container.Attachments populated on the metadata-only
// path, head-only; the payloads are read whole unless WithoutAttachmentData is
// passed too. See reader.WithAttachments.
func WithAttachments() ReadOption { return reader.WithAttachments() }

// WithoutAttachmentData leaves attachment payloads on disk: Data stays nil while
// Size, DataPath and DataOffset say where each one lives - what every op that
// merely carries attachments uses, so a font set never becomes resident. See
// reader.WithoutAttachmentData.
func WithoutAttachmentData() ReadOption { return reader.WithoutAttachmentData() }

// WithCues keeps the raw CuePoints (time, track, cluster position) on the
// metadata-only path, head-only: what a cue-driven reader needs to seek straight
// to the cluster holding a time. See reader.WithCues.
func WithCues() ReadOption { return reader.WithCues() }

// WithoutTailScan turns off the bounded read back from EOF, so the metadata
// path resolves only what the head gives it - for a caller that must PROVE an
// element is head-discoverable rather than merely obtain it. See
// reader.WithoutTailScan.
func WithoutTailScan() ReadOption { return reader.WithoutTailScan() }

// WithWholeHead walks the head to the first Cluster even once the read has
// what it was asked for, so Container.ResyncedBytes counts every byte passed
// over ahead of the media. See reader.WithWholeHead.
func WithWholeHead() ReadOption { return reader.WithWholeHead() }

// NewBlockReader walks the blocks of the Matroska file r from its start, timed in milliseconds; timecodeScale is the
// Segment's TimecodeScale (0: the default 1 ms). See reader.NewBlockReader.
func NewBlockReader(r io.ReadSeeker, timecodeScale int64) (*BlockReader, error) {
	return reader.NewBlockReader(r, timecodeScale)
}

// TrackDefaultDurations builds the BlockReader.SetTrackDefaultDurations
// argument (track number → DefaultDuration ns) from parsed track metadata. A
// laced block stores one timecode for its N frames; with the stride set the
// reader delivers frame i at blockTS + i×duration. A sequential BlockReader
// picks the durations up on its own when it walks over the Tracks element;
// set them explicitly when reading from a mid-file offset.
func TrackDefaultDurations(tracks []mkv.Track) map[uint64]int64 {
	return reader.TrackDefaultDurations(tracks)
}

// --- Writer ---

// Write serialises c's METADATA ONLY - EBML header, Info, Tracks, Chapters,
// Attachments and Tags. It writes NO Clusters (a Container holds no block
// data) and no Cues/SeekHead, so the result is not a playable media file.
// To produce a complete file, remux from a source (RemuxToWebM, mp4.RemuxToMP4,
// Mux/Merge) or write blocks yourself via writer.MKVWriter / writer.NewStreamWriter.
func Write(w io.Writer, c *Container) error {
	return writer.Write(w, c)
}

// WriteWebM writes c as a WebM file (validates WebM codec compatibility, then
// writes with the "webm" DocType). See mkv.ValidateWebM.
func WriteWebM(w io.Writer, c *Container) error {
	return writer.WriteWebM(w, c)
}

// ValidateWebM reports whether c can be written as WebM, naming any track whose
// codec falls outside the WebM subset (VP8/VP9/AV1, Vorbis/Opus, WebVTT).
func ValidateWebM(c *Container) error {
	return mkv.ValidateWebM(c)
}

// IsWebMCodec reports whether a codec (short name "vp9" or Matroska id "V_VP9")
// is permitted in WebM.
func IsWebMCodec(codec string) bool {
	return mkv.IsWebMCodec(codec)
}

// WebMDocTypeVersion returns the EBML DocTypeVersion needed for c as WebM
// (4 when an AV1 track is present, else 2).
func WebMDocTypeVersion(c *Container) uint64 {
	return mkv.WebMDocTypeVersion(c)
}

// RemuxToWebM reads srcPath and writes a complete, playable WebM file to
// dstPath, copying the media verbatim. Rejects sources with non-WebM codecs.
// Non-subset elements (Chapters/Attachments/Tags) are dropped - see
// WebMNonSubsetElements to detect that loss beforehand.
func RemuxToWebM(ctx context.Context, srcPath, dstPath string, opts ...Options) error {
	if err := oneopt.Check(opts); err != nil {
		return err
	}
	return ops.RemuxToWebM(ctx, srcPath, dstPath, opts...)
}

// WebMNonSubsetElements lists the elements in c (Chapters/Attachments/Tags) that
// a WebM remux will drop; empty means nothing is lost.
func WebMNonSubsetElements(c *Container) []string {
	return mkv.WebMNonSubsetElements(c)
}

// --- Operations ---

// Mux writes a new file from tracks taken from one or more sources. See ops.Mux.
func Mux(ctx context.Context, opts MuxOptions, extra ...Options) error {
	if err := oneopt.Check(extra); err != nil {
		return err
	}
	return ops.Mux(ctx, opts, extra...)
}

// MuxOptionsFrom fills the options that mux srcPath again as it is, for the caller to edit before Mux. See
// ops.MuxOptionsFrom.
func MuxOptionsFrom(ctx context.Context, srcPath string, opts ...Options) (MuxOptions, error) {
	if err := oneopt.Check(opts); err != nil {
		return MuxOptions{}, err
	}
	return ops.MuxOptionsFrom(ctx, srcPath, opts...)
}

// Demux writes each requested track of a file to its own file. See ops.Demux.
func Demux(ctx context.Context, opts DemuxOptions, extra ...Options) error {
	if err := oneopt.Check(extra); err != nil {
		return err
	}
	return ops.Demux(ctx, opts, extra...)
}

// Split cuts a file into parts at keyframes and returns their paths. See ops.Split.
func Split(ctx context.Context, opts SplitOptions, extra ...Options) ([]string, error) {
	if err := oneopt.Check(extra); err != nil {
		return nil, err
	}
	return ops.Split(ctx, opts, extra...)
}

// Join writes the sources one after the other on one timeline. See ops.Join.
func Join(ctx context.Context, sources []string, dstPath string, opts ...Options) error {
	if err := oneopt.Check(opts); err != nil {
		return err
	}
	return ops.Join(ctx, sources, dstPath, opts...)
}

// Merge writes one file holding the tracks of several sources, the metadata of the first. See ops.Merge.
func Merge(ctx context.Context, opts MergeOptions, extra ...Options) error {
	if err := oneopt.Check(extra); err != nil {
		return err
	}
	return ops.Merge(ctx, opts, extra...)
}

// Validate lists what in a file breaks playback or seeking, each issue with a severity and a code. See ops.Validate.
func Validate(ctx context.Context, path string, opts ...Options) ([]Issue, error) {
	if err := oneopt.Check(opts); err != nil {
		return nil, err
	}
	return ops.Validate(ctx, path, opts...)
}

// Compare lists what differs between two files' metadata. See ops.Compare.
func Compare(ctx context.Context, pathA, pathB string, opts ...Options) ([]Diff, error) {
	if err := oneopt.Check(opts); err != nil {
		return nil, err
	}
	return ops.Compare(ctx, pathA, pathB, opts...)
}

// TrackStats is one track's result from Analyze. See ops.TrackStats.
type TrackStats = ops.TrackStats

// AnalyzeReport is the result of Analyze. See ops.AnalyzeReport.
type AnalyzeReport = ops.AnalyzeReport

// Analyze walks path's block headers - never a decoded sample - to compute
// per-track and container-wide stream statistics: exact frame/keyframe
// counts (lacing expanded), byte totals, average/peak bitrate, GOP spans and
// a declared-vs-true duration reconciliation. No sample is decoded, but every
// block header is visited and the payloads between them are mostly read
// through: plan on a full read of the file. See ops.Analyze.
func Analyze(ctx context.Context, path string, opts ...Options) (*AnalyzeReport, error) {
	if err := oneopt.Check(opts); err != nil {
		return nil, err
	}
	return ops.Analyze(ctx, path, opts...)
}

// FingerprintReport is the result of Fingerprint. See ops.FingerprintReport.
type FingerprintReport = ops.FingerprintReport

// TrackFingerprint is one track's content identity within a FingerprintReport.
// See ops.TrackFingerprint.
type TrackFingerprint = ops.TrackFingerprint

// Fingerprint computes a container-independent content identity for path: a
// per-track payload SHA-256 (decode order, the same digest CompareBlocks
// proves round-trips with) plus a Presentation hash over all of them, stable
// across container metadata, track-order changes, and container format
// (Matroska/WebM/MP4/MOV) - so a media library can dedup re-muxes of
// identical content regardless of container. Unlike Analyze, this is a full
// read of every track's frame payload. See ops.Fingerprint.
func Fingerprint(ctx context.Context, path string, opts ...Options) (*FingerprintReport, error) {
	if err := oneopt.Check(opts); err != nil {
		return nil, err
	}
	return ops.Fingerprint(ctx, path, opts...)
}

// AttachmentFromFile describes the file at path as an attachment: its base name, the MIME type its bytes show, and
// its size, the payload left on disk for AddAttachment or Mux to copy. See ops.AttachmentFromFile.
func AttachmentFromFile(ctx context.Context, path string, opts ...Options) (Attachment, error) {
	if err := oneopt.Check(opts); err != nil {
		return Attachment{}, err
	}
	return ops.AttachmentFromFile(ctx, path, opts...)
}

// AddAttachment rewrites srcPath to dstPath with att appended to the
// attachments (ID auto-assigned when 0). See ops.AddAttachment.
func AddAttachment(ctx context.Context, srcPath, dstPath string, att Attachment, opts ...Options) error {
	if err := oneopt.Check(opts); err != nil {
		return err
	}
	return ops.AddAttachment(ctx, srcPath, dstPath, att, opts...)
}

// RemoveAttachment rewrites srcPath to dstPath without the attachment matching
// target (a decimal ID or an exact name); it errors before writing anything
// when no attachment matches. See ops.RemoveAttachment.
func RemoveAttachment(ctx context.Context, srcPath, dstPath, target string, opts ...Options) error {
	if err := oneopt.Check(opts); err != nil {
		return err
	}
	return ops.RemoveAttachment(ctx, srcPath, dstPath, target, opts...)
}

// SetChapters rewrites srcPath to dstPath with its chapters replaced (e.g.
// from ParseOGMChapters). See ops.SetChapters.
func SetChapters(ctx context.Context, srcPath, dstPath string, chapters []Chapter, opts ...Options) error {
	if err := oneopt.Check(opts); err != nil {
		return err
	}
	return ops.SetChapters(ctx, srcPath, dstPath, chapters, opts...)
}

// ParseOGMChapters parses the OGM simple chapter text format
// (CHAPTER01=00:00:00.000 / CHAPTER01NAME=Intro). See mkv.ParseOGMChapters.
func ParseOGMChapters(r io.Reader) ([]Chapter, error) { return mkv.ParseOGMChapters(r) }

// FormatOGMChapters renders chapters in the OGM simple chapter text format.
// See mkv.FormatOGMChapters.
func FormatOGMChapters(w io.Writer, chapters []Chapter) error {
	return mkv.FormatOGMChapters(w, chapters)
}

// HashMismatch describes one track whose recomputed content digest does not
// match its stored CONTENT_SHA256 tag. See ops.HashMismatch.
type HashMismatch = ops.HashMismatch

// WriteContentHashes stores each track's content SHA-256 as a CONTENT_SHA256
// tag, making the file self-verifying (dstPath == "" edits in place). See
// ops.WriteContentHashes.
func WriteContentHashes(ctx context.Context, srcPath, dstPath string, opts ...Options) error {
	if err := oneopt.Check(opts); err != nil {
		return err
	}
	return ops.WriteContentHashes(ctx, srcPath, dstPath, opts...)
}

// VerifyContentHashes recomputes the per-track content digests and compares
// them with the stored CONTENT_SHA256 tags. See ops.VerifyContentHashes.
func VerifyContentHashes(ctx context.Context, path string, opts ...Options) ([]HashMismatch, error) {
	if err := oneopt.Check(opts); err != nil {
		return nil, err
	}
	return ops.VerifyContentHashes(ctx, path, opts...)
}

// CompareBlocks diffs the media CONTENT of two Matroska/WebM files: per-track
// block count, payload byte total and payload SHA-256 in stream order. An
// empty result proves a lossless round-trip. See ops.CompareBlocks.
func CompareBlocks(ctx context.Context, pathA, pathB string, opts ...Options) ([]Diff, error) {
	if err := oneopt.Check(opts); err != nil {
		return nil, err
	}
	return ops.CompareBlocks(ctx, pathA, pathB, opts...)
}

// CompareBlocksConcat diffs one file's content against the CONCATENATION of
// several others, in order: the question a split asks - "do these parts, end to
// end, still hold everything the source did?" - answered without building the
// joined file. Tracks are matched by position. See ops.CompareBlocksConcat.
func CompareBlocksConcat(ctx context.Context, path string, parts []string, opts ...Options) ([]Diff, error) {
	if err := oneopt.Check(opts); err != nil {
		return nil, err
	}
	return ops.CompareBlocksConcat(ctx, path, parts, opts...)
}

// CompareContainers diffs the metadata of two already-parsed containers  -
// format-agnostic, so an MKV can be compared against an mp4.OpenMeta result to
// verify a remux round-trip. See ops.CompareContainers.
func CompareContainers(a, b *Container) []Diff {
	return ops.CompareContainers(a, b)
}

// Reindex rebuilds the seek index (Cues) of a file. Options.Resync makes it
// tolerate corrupted regions (bounded skip-and-resume, each dropped span
// reported via Options.OnSkip) instead of refusing the file. See ops.Reindex.
func Reindex(ctx context.Context, srcPath, dstPath string, opts ...Options) error {
	if err := oneopt.Check(opts); err != nil {
		return err
	}
	return ops.Reindex(ctx, srcPath, dstPath, opts...)
}

// ReindexReplace rebuilds path's seek index through a verified temporary copy,
// then atomically replaces the original (optionally keeping it as path+".bak"
// via Options.KeepBackup). Needs write permission on the directory; see
// ReindexInPlace for the file-only-permission variant. See ops.ReindexReplace.
func ReindexReplace(ctx context.Context, path string, opts ...Options) error {
	if err := oneopt.Check(opts); err != nil {
		return err
	}
	return ops.ReindexReplace(ctx, path, opts...)
}

// ErrIndexNotHeadDiscoverable is wrapped into a ReindexInPlace error when the
// file's layout cannot hold a head-discoverable SeekHead, so the patched index
// would not be reachable head-only. The file is rolled back byte-identical.
// errors.Is this to fall back to a full reindex (copy). See ops.ReindexInPlace.
var ErrIndexNotHeadDiscoverable = ops.ErrIndexNotHeadDiscoverable

// ReindexInPlace rebuilds path's seek index by patching the file itself: the
// new Cues element is appended inside the Segment, the head SeekHead repointed
// and any stale Cues voided. Cluster bytes are never moved and no copy of the
// file is created, so it only needs write access to the file (not the
// directory). Crash-safe: every byte about to be overwritten is journaled
// inside the file first, the result is verified (head-only always, full-read
// with Options.DeepVerify) while the journal still allows a rollback, and the
// journal is truncated away only after the checks pass. Any failure restores
// the original bytes. See ops.ReindexInPlace.
func ReindexInPlace(ctx context.Context, path string, opts ...Options) error {
	if err := oneopt.Check(opts); err != nil {
		return err
	}
	return ops.ReindexInPlace(ctx, path, opts...)
}

// RecoverInPlace rolls back an interrupted ReindexInPlace: if path still
// carries the in-file journal (the process died mid-operation), the original
// bytes are restored and the journal removed. Returns false when the file
// carries no journal (nothing to do). See ops.RecoverInPlace.
func RecoverInPlace(ctx context.Context, path string, opts ...Options) (bool, error) {
	if err := oneopt.Check(opts); err != nil {
		return false, err
	}
	return ops.RecoverInPlace(ctx, path, opts...)
}

// DamagedRange is one span of a source a rewrite dropped or a subtitle read
// passed over (Options.OnSkip). See ops.DamagedRange.
type DamagedRange = ops.DamagedRange

// RepairedRange is one region a tolerant walk reconstructed instead of
// copying verbatim (corrected sizes, continuation headers around a gap),
// with the media inside kept verbatim. See ops.RepairedRange.
type RepairedRange = ops.RepairedRange

// SalvageReport summarises one Salvage run. See ops.SalvageReport.
type SalvageReport = ops.SalvageReport

// Salvage produces a best-effort copy of a damaged Matroska/WebM file:
// metadata and cluster payloads are carried over verbatim and the Cues index
// is rebuilt, exactly like Reindex, but a structural failure inside the
// cluster stream is NOT fatal - Salvage scans forward for the next valid
// Cluster and resumes, recording the skipped span in the returned report
// instead of aborting. Prefer Reindex (which refuses mid-file corruption by
// design) whenever the source is expected to be intact; reach for Salvage
// only once Reindex/Validate have confirmed damage. See ops.Salvage.
func Salvage(ctx context.Context, srcPath, dstPath string, opts ...Options) (*SalvageReport, error) {
	if err := oneopt.Check(opts); err != nil {
		return nil, err
	}
	return ops.Salvage(ctx, srcPath, dstPath, opts...)
}

// MapDamage runs the exact walk Salvage runs but writes nothing: a dry-run
// that reports what a repair would keep, reconstruct, and lose, so the
// decision to repair can be made with the numbers in hand. See ops.MapDamage.
func MapDamage(ctx context.Context, srcPath string, opts ...Options) (*SalvageReport, error) {
	if err := oneopt.Check(opts); err != nil {
		return nil, err
	}
	return ops.MapDamage(ctx, srcPath, opts...)
}

// RollbackInfo summarises the delta entry a repair wrote to
// Options.RollbackSink. See mkv.RollbackInfo.
type RollbackInfo = mkv.RollbackInfo

// CueHealthReport classifies a file's CuePoints by referenced track and reports
// the video cues' coverage: the worst hole and where it opens (MaxVideoGapMs/
// MaxVideoGapAtMs), the tail measured to the picture's own end rather than the
// declared duration (VideoEndMs/VideoEndExact/TailGapMs), and picture the
// track's statistics say is missing from the stream (VideoShortfallMs). See
// ops.CueHealthReport.
type CueHealthReport = ops.CueHealthReport

// CueHealth judges the seek index head-only (no cluster walk): can it seek
// video? It spots an index that exists yet keys on no video track at all -
// present, non-empty, useless for seeking - and one whose video cues are too
// far apart to land near a target. Cues on other tracks are counted, never held
// against a file: seeking never uses them. The scan-time complement of Validate.
// See ops.CueHealth.
func CueHealth(ctx context.Context, path string, opts ...Options) (*CueHealthReport, error) {
	if err := oneopt.Check(opts); err != nil {
		return nil, err
	}
	return ops.CueHealth(ctx, path, opts...)
}

// TrackEndsReport is the result of TrackEnds. See ops.TrackEndsReport.
type TrackEndsReport = ops.TrackEndsReport

// TrackEnds reports where each track's content REALLY ends - the declared
// duration is only the longest track's end - from the statistics DURATION tags
// when they describe this file, else a bounded, header-only walk of the tail
// (a cue a window before the end, widened once for a deep gap): the picture's
// end, and how far any audio track stops before it. Diagnose draws its
// "audio-short" finding from it. See ops.TrackEnds.
func TrackEnds(ctx context.Context, path string, opts ...Options) (*TrackEndsReport, error) {
	if err := oneopt.Check(opts); err != nil {
		return nil, err
	}
	return ops.TrackEnds(ctx, path, opts...)
}

// ProbeCueHoles fills the Content of every hole CueHealth reported (the
// report's Holes) with what the hole's own clusters hold - uncued keyframes a
// reindex would cue, video without a keyframe, or no video at all - in one
// bounded, header-only walk per hole, and nowhere else in the file. A hole the
// probe cannot conclude on keeps Content "". Diagnose runs it on its own for an
// index-sparse finding. See ops.ProbeCueHoles.
func ProbeCueHoles(ctx context.Context, path string, r *CueHealthReport, opts ...Options) error {
	if err := oneopt.Check(opts); err != nil {
		return err
	}
	return ops.ProbeCueHoles(ctx, path, r, opts...)
}

// CutShort is a source that stops before the end it declares. See ops.CutShort.
type CutShort = ops.CutShort

// SourceCutShort reports whether the Matroska/WebM or MP4/MOV source at path
// stops before the end it declares (its Segment, its top-level boxes), from the
// head only: nil for a whole file, trailing junk, or a source that declares no
// end. Diagnose says "truncated" on the same sizes. See ops.SourceCutShort.
func SourceCutShort(ctx context.Context, path string, opts ...Options) (*CutShort, error) {
	if err := oneopt.Check(opts); err != nil {
		return nil, err
	}
	return ops.SourceCutShort(ctx, path, opts...)
}

// CutShortOf is SourceCutShort over an open source, read from its start.
// See ops.CutShortOf.
func CutShortOf(ctx context.Context, r io.ReadSeeker) (*CutShort, error) {
	return ops.CutShortOf(ctx, r)
}

// Finding is one diagnosed defect with its remedy. See ops.Finding.
type Finding = ops.Finding

// The values of Finding.Kind and Finding.Scope. See mkv.FindingKinds.
const (
	FindingNoIndex               = mkv.FindingNoIndex
	FindingIndexMisskeyed        = mkv.FindingIndexMisskeyed
	FindingIndexSparse           = mkv.FindingIndexSparse
	FindingIndexStaleTracks      = mkv.FindingIndexStaleTracks
	FindingAudioDelay            = mkv.FindingAudioDelay
	FindingAudioShort            = mkv.FindingAudioShort
	FindingPictureMissing        = mkv.FindingPictureMissing
	FindingTruncated             = mkv.FindingTruncated
	FindingDamaged               = mkv.FindingDamaged
	FindingTrailingJunk          = mkv.FindingTrailingJunk
	FindingStreamedSize          = mkv.FindingStreamedSize
	FindingWrongContainer        = mkv.FindingWrongContainer
	FindingNoMoov                = mkv.FindingNoMoov
	FindingSampleTable           = mkv.FindingSampleTable
	FindingUndeclaredCompression = mkv.FindingUndeclaredCompression
	FindingUnsizedLacedAudio     = mkv.FindingUnsizedLacedAudio

	ScopeHead = mkv.ScopeHead
	ScopeBody = mkv.ScopeBody
	ScopeTail = mkv.ScopeTail
)

// FindingKinds returns every value Finding.Kind takes. See mkv.FindingKinds.
func FindingKinds() []string { return mkv.FindingKinds() }

// Diagnosis is Diagnose's full triage verdict for one file. See ops.Diagnosis.
type Diagnosis = ops.Diagnosis

// Diagnose classifies a file in one call - seek-index health, per-track
// audio start delays, declared-size coherence, and (only when the size check
// suggests damage) the full tolerant walk - and names the remedy for every
// finding (reindex / retime / resync / re-download). Head-mostly. A .mkv
// whose content is really ISO base media (MP4/MOV) is classified rather than
// failed: one "wrong-container" finding (remedy: rename/remux), so a scan
// settles the file instead of erroring on it every pass. See ops.Diagnose.
func Diagnose(ctx context.Context, path string, opts ...Options) (*Diagnosis, error) {
	if err := oneopt.Check(opts); err != nil {
		return nil, err
	}
	return ops.Diagnose(ctx, path, opts...)
}

// StartTimeMs returns where the file's content starts, in milliseconds: the
// earliest first block among its video and audio tracks. known is false when
// none produced a block within the bounded scan. See ops.StartTimeMs.
func StartTimeMs(ctx context.Context, path string, opts ...Options) (startMs int64, known bool, err error) {
	if err := oneopt.Check(opts); err != nil {
		return 0, false, err
	}
	return ops.StartTimeMs(ctx, path, opts...)
}

// AudioStartDelays returns, per audio track number, how late the track's
// content starts relative to the first video keyframe, in nanoseconds
// (positive = audio late; hand the negated values to RetimeTracks to cancel
// the delay). Track numbers and delays come from the same parse.
// See ops.AudioStartDelays.
func AudioStartDelays(ctx context.Context, path string, opts ...Options) (map[uint64]int64, error) {
	if err := oneopt.Check(opts); err != nil {
		return nil, err
	}
	return ops.AudioStartDelays(ctx, path, opts...)
}

// RetimeTracks shifts the block timecodes of the given tracks (track number
// -> shift in nanoseconds, negative = earlier) - the fix for a constant A/V
// desync (audio content starting late). It picks the cheaper engine
// automatically: the in-place 2-bytes-per-block patch when patches are few,
// the sequential rewrite when they are dense (multi-track movies).
// See ops.RetimeTracks.
func RetimeTracks(ctx context.Context, path string, shift map[uint64]int64, opts ...Options) error {
	if err := oneopt.Check(opts); err != nil {
		return err
	}
	return ops.RetimeTracks(ctx, path, shift, opts...)
}

// The subtitle text refusals, re-exported for errors.Is.
var (
	// ErrNoCues: a subtitle file with content in it yielded no cue
	// (SubtitleFileToWebVTT, ParseWebVTTReader) - another encoding, or not subtitles at all.
	ErrNoCues = subtitle.ErrNoCues
	// ErrNotWebVTT: ParseWebVTTReader read content that does not start with the WEBVTT signature line.
	ErrNotWebVTT = subtitle.ErrNotWebVTT
)

// The retime refusal classes, re-exported so a caller routes on errors.Is
// instead of parsing message text. Each is PERMANENT for the same (file,
// shift) call - retrying it cannot succeed - unlike I/O failures or a
// leftover temporary file, which are never wrapped in these. Two more typed
// causes complete the set: ErrCorruptSource (the file needs a repair first)
// and ErrNotMatroska (the file is not Matroska at all). See ops for the
// per-sentinel contracts.
var (
	// ErrUnknownSizeSegment: streamed/unsealed Segment, in-place engines
	// only; RetimeTracks routes to the rewrite on it automatically.
	ErrUnknownSizeSegment = ops.ErrUnknownSizeSegment
	// ErrUnknownTrack: the shift map names a track the file does not have.
	ErrUnknownTrack = ops.ErrUnknownTrack
	// ErrTrackHasNoBlocks: the named track exists but has nothing to shift.
	ErrTrackHasNoBlocks = ops.ErrTrackHasNoBlocks
	// ErrShiftNotRepresentable: the shift is smaller than one timecode unit at
	// the file's TimecodeScale, so it rounds to no shift at all. A shift that
	// is merely not an exact multiple of a unit is applied to the nearest one,
	// not refused.
	ErrShiftNotRepresentable = ops.ErrShiftNotRepresentable
	// ErrShiftOutOfRange: the shift would push a block past the int16
	// cluster-relative window or to a negative absolute timestamp.
	ErrShiftOutOfRange = ops.ErrShiftOutOfRange
	// ErrCorruptSource: the source itself does not parse; repair it first
	// (Reindex with Options.Resync, or Salvage), then retry.
	ErrCorruptSource = ops.ErrCorruptSource
)

// RetimeTracksInPlace forces the in-place engine: 2 bytes patched per block
// under the crash-safe journal, no rewrite, file-only permission.
// See ops.RetimeTracksInPlace.
func RetimeTracksInPlace(ctx context.Context, path string, shift map[uint64]int64, opts ...Options) error {
	if err := oneopt.Check(opts); err != nil {
		return err
	}
	return ops.RetimeTracksInPlace(ctx, path, shift, opts...)
}

// RetimeTracksReplace forces the sequential rewrite: timecodes patched on
// the fly, the seek index rebuilt healthy, verified then atomically swapped
// (KeepBackup keeps the original). Trailing junk past the declared Segment
// end is dropped and reported through Options.OnSkip instead of blocking the
// repair. See ops.RetimeTracksReplace.
func RetimeTracksReplace(ctx context.Context, path string, shift map[uint64]int64, opts ...Options) error {
	if err := oneopt.Check(opts); err != nil {
		return err
	}
	return ops.RetimeTracksReplace(ctx, path, shift, opts...)
}

// ApplyRollback reconstructs the pre-repair original from a repaired file
// and the delta entry the repair wrote to Options.RollbackSink. It refuses
// to reconstruct when the repaired file changed since the repair, and never
// delivers a reconstruction that does not hash back to the original.
// See ops.ApplyRollback.
func ApplyRollback(ctx context.Context, repairedPath string, delta io.Reader, dstPath string, opts ...Options) error {
	if err := oneopt.Check(opts); err != nil {
		return err
	}
	return ops.ApplyRollback(ctx, repairedPath, delta, dstPath, opts...)
}

// DolbyVisionConversion is mkv.DolbyVisionConversion: what ConvertDolbyVision, or mp4.Options.DolbyVision, does to the
// layers of an HEVC Dolby Vision track.
type DolbyVisionConversion = mkv.DolbyVisionConversion

// The Dolby Vision conversions. See mkv.DolbyVisionConversion.
const (
	DolbyVisionKeep        = mkv.DolbyVisionKeep
	DolbyVisionToProfile81 = mkv.DolbyVisionToProfile81
	DolbyVisionToBaseLayer = mkv.DolbyVisionToBaseLayer
)

// DolbyVisionEL is mkv.DolbyVisionEL: what a profile 7 enhancement layer holds, as WithDolbyVisionLayer reads it.
type DolbyVisionEL = mkv.DolbyVisionEL

// The enhancement layer contents. See mkv.DolbyVisionEL.
const (
	DolbyVisionELUnknown = mkv.DolbyVisionELUnknown
	DolbyVisionMEL       = mkv.DolbyVisionMEL
	DolbyVisionFEL       = mkv.DolbyVisionFEL
)

// DolbyVisionError is mkv.DolbyVisionError: the track or sample a Dolby Vision conversion could not rewrite.
type DolbyVisionError = mkv.DolbyVisionError

// ConvertDolbyVision writes dstPath: srcPath with its HEVC Dolby Vision tracks converted, no picture re-encoded. See
// ops.ConvertDolbyVision.
func ConvertDolbyVision(ctx context.Context, srcPath, dstPath string, conv DolbyVisionConversion, opts ...Options) error {
	if err := oneopt.Check(opts); err != nil {
		return err
	}
	return ops.ConvertDolbyVision(ctx, srcPath, dstPath, conv, opts...)
}

// RemoveTrack writes dstPath: srcPath without the tracks removeIDs names. See ops.RemoveTrack.
func RemoveTrack(ctx context.Context, srcPath, dstPath string, removeIDs []uint64, opts ...Options) error {
	if err := oneopt.Check(opts); err != nil {
		return err
	}
	return ops.RemoveTrack(ctx, srcPath, dstPath, removeIDs, opts...)
}

// Reinterleave writes dstPath: srcPath with its blocks in the order of time across the tracks, the repair of a
// file stored one track after the other. See ops.Reinterleave.
func Reinterleave(ctx context.Context, srcPath, dstPath string, opts ...Options) error {
	if err := oneopt.Check(opts); err != nil {
		return err
	}
	return ops.Reinterleave(ctx, srcPath, dstPath, opts...)
}

// AddTrack writes dstPath: srcPath with one track of another file added. See ops.AddTrack.
func AddTrack(ctx context.Context, srcPath, dstPath string, input TrackInput, opts ...Options) error {
	if err := oneopt.Check(opts); err != nil {
		return err
	}
	return ops.AddTrack(ctx, srcPath, dstPath, input, opts...)
}

// EditMetadata writes dstPath: srcPath with its metadata as edit leaves it. See ops.EditMetadata.
func EditMetadata(ctx context.Context, srcPath, dstPath string, edit func(*Container), opts ...Options) error {
	if err := oneopt.Check(opts); err != nil {
		return err
	}
	return ops.EditMetadata(ctx, srcPath, dstPath, edit, opts...)
}

// ErrNoRoomInPlace is returned (errors.Is) by EditInPlace when the edited metadata fits neither the head nor, moved,
// the end of the Segment; the file is left as it was, and EditMetadata rewrites it instead.
var ErrNoRoomInPlace = ops.ErrNoRoomInPlace

// EditInPlace applies edit to the metadata of the file at path without rewriting its media; ErrNoRoomInPlace when
// the edit does not fit. See ops.EditInPlace.
func EditInPlace(ctx context.Context, path string, edit func(*Container), opts ...Options) error {
	if err := oneopt.Check(opts); err != nil {
		return err
	}
	return ops.EditInPlace(ctx, path, edit, opts...)
}

// ExtractAttachment writes the payload of attachment attachID to outPath. See ops.ExtractAttachment.
func ExtractAttachment(ctx context.Context, srcPath string, attachID uint64, outPath string, opts ...Options) error {
	if err := oneopt.Check(opts); err != nil {
		return err
	}
	return ops.ExtractAttachment(ctx, srcPath, attachID, outPath, opts...)
}

// LoadAttachmentData fills an attachment's Data from the payload left on disk
// (Data nil, DataPath/DataOffset/Size set - what an EditMetadata callback sees
// on the attachments it inherits, and what OpenMeta with WithoutAttachmentData
// returns). The one way a caller that needs the bytes gets them; forwarding an
// attachment never requires it. See ops.LoadAttachmentData.
func LoadAttachmentData(ctx context.Context, a *Attachment, opts ...Options) error {
	if err := oneopt.Check(opts); err != nil {
		return err
	}
	return ops.LoadAttachmentData(ctx, a, opts...)
}

// ExtractSubtitle writes a text subtitle track to outPath as SRT. See ops.ExtractSubtitle.
func ExtractSubtitle(ctx context.Context, srcPath string, trackID uint64, outPath string, opts ...Options) error {
	if err := oneopt.Check(opts); err != nil {
		return err
	}
	return ops.ExtractSubtitle(ctx, srcPath, trackID, outPath, opts...)
}

// ExtractASS writes an ASS/SSA subtitle track to outPath as an .ass file. See ops.ExtractASS.
func ExtractASS(ctx context.Context, srcPath string, trackID uint64, outPath string, opts ...Options) error {
	if err := oneopt.Check(opts); err != nil {
		return err
	}
	return ops.ExtractASS(ctx, srcPath, trackID, outPath, opts...)
}

// ExtractSubtitleWebVTT writes an embedded Matroska/WebM text subtitle track as
// WebVTT to w. See ops.ExtractSubtitleWebVTT.
func ExtractSubtitleWebVTT(ctx context.Context, srcPath string, trackID uint64, w io.Writer, opts ...Options) error {
	if err := oneopt.Check(opts); err != nil {
		return err
	}
	return ops.ExtractSubtitleWebVTT(ctx, srcPath, trackID, w, opts...)
}

// SubtitleIndex records where every block of a subtitle track sits, so a later
// extraction seeks straight to them instead of walking the file. See
// ops.SubtitleIndex.
type SubtitleIndex = ops.SubtitleIndex

// Returned when an index does not describe the file it is used against, and
// when the requested track was not indexed. See ops.ErrIndexStale.
var (
	ErrIndexStale      = ops.ErrIndexStale
	ErrTrackNotIndexed = ops.ErrTrackNotIndexed
)

// ErrSourceTruncated reports a source that stops before its declared end (a download not finished): a WebVTT
// extraction returns it after writing the cues it holds, Split before writing any part, Fingerprint instead of a
// digest over what arrived. See ops.ErrSourceTruncated.
var ErrSourceTruncated = ops.ErrSourceTruncated

// ErrSourceGap reports a raw video source that lost pictures in its middle, a keyframe among them, muxed beside
// another track: the pictures after the hole would play early. errors.Is finds ErrSourceTruncated in it. See
// ops.ErrSourceGap.
var ErrSourceGap = ops.ErrSourceGap

// BuildSubtitleIndex walks a source once and records the block positions of the
// given subtitle tracks (all of them when none are named). mkvgo does not store
// the result: marshal it and keep it wherever suits. See ops.BuildSubtitleIndex.
func BuildSubtitleIndex(ctx context.Context, srcPath string, trackIDs []uint64, opts ...Options) (*SubtitleIndex, error) {
	if err := oneopt.Check(opts); err != nil {
		return nil, err
	}
	return ops.BuildSubtitleIndex(ctx, srcPath, trackIDs, opts...)
}

// SubtitleIndexFromCues derives the subtitle index from the source's own Cues,
// reading its metadata only: no walk. Muxers cue every block of a subtitle
// track, so the index names the same blocks a walk finds - when the Cues are
// complete. verified marks the tracks whose cue count matches a trusted
// NUMBER_OF_FRAMES statistic; for the others the caller chooses between the
// index and BuildSubtitleIndex. The index must be Resolve'd (one cluster header
// read per cued cluster) before it serves or marshals. See ops.SubtitleIndexFromCues.
func SubtitleIndexFromCues(ctx context.Context, srcPath string, trackIDs []uint64, opts ...Options) (ix *SubtitleIndex, verified map[uint64]bool, err error) {
	if err := oneopt.Check(opts); err != nil {
		return nil, nil, err
	}
	fs := mkv.FSFrom(opts)
	c, err := reader.OpenMetaWithFS(ctx, srcPath, fs, reader.WithCues(), reader.WithTags())
	if err != nil {
		return nil, nil, err
	}
	st, err := fs.DoStat(srcPath)
	if err != nil {
		return nil, nil, err
	}
	return ops.SubtitleIndexFromCues(c, st.Size(), trackIDs)
}

// ExtractSubtitleWebVTTFrom is ExtractSubtitleWebVTT served from a prebuilt
// index. See ops.ExtractSubtitleWebVTTFrom.
func ExtractSubtitleWebVTTFrom(ctx context.Context, srcPath string, trackID uint64, ix *SubtitleIndex, w io.Writer, opts ...Options) error {
	if err := oneopt.Check(opts); err != nil {
		return err
	}
	return ops.ExtractSubtitleWebVTTFrom(ctx, srcPath, trackID, ix, w, opts...)
}

// PGSCue is one decoded HDMV PGS bitmap subtitle: when it is shown, where on
// the subtitle plane, and the picture with its palette applied. See ops.PGSCue.
type PGSCue = ops.PGSCue

// ExtractSubtitlePGS decodes a PGS (S_HDMV/PGS) bitmap subtitle track by walking
// the source once. The whole track's pictures are held at once - prefer
// ForEachSubtitlePGS on a feature-length track. See ops.ExtractSubtitlePGS.
func ExtractSubtitlePGS(ctx context.Context, srcPath string, trackID uint64, opts ...Options) ([]PGSCue, error) {
	if err := oneopt.Check(opts); err != nil {
		return nil, err
	}
	return ops.ExtractSubtitlePGS(ctx, srcPath, trackID, opts...)
}

// ForEachSubtitlePGS is ExtractSubtitlePGS in bounded memory: one cue's picture
// is alive at a time. See ops.ForEachSubtitlePGS.
func ForEachSubtitlePGS(ctx context.Context, srcPath string, trackID uint64, fn func(PGSCue) error, opts ...Options) error {
	if err := oneopt.Check(opts); err != nil {
		return err
	}
	return ops.ForEachSubtitlePGS(ctx, srcPath, trackID, fn, opts...)
}

// ExtractSubtitlePGSFrom is ExtractSubtitlePGS served from a prebuilt index. The
// index needs nothing new: it covers subtitle tracks by type, never by codec, so
// one built by an earlier release already holds the PGS track's blocks. See
// ops.ExtractSubtitlePGSFrom.
func ExtractSubtitlePGSFrom(ctx context.Context, srcPath string, trackID uint64, ix *SubtitleIndex, opts ...Options) ([]PGSCue, error) {
	if err := oneopt.Check(opts); err != nil {
		return nil, err
	}
	return ops.ExtractSubtitlePGSFrom(ctx, srcPath, trackID, ix, opts...)
}

// ForEachSubtitlePGSFrom is ExtractSubtitlePGSFrom in bounded memory. See
// ops.ForEachSubtitlePGSFrom.
func ForEachSubtitlePGSFrom(ctx context.Context, srcPath string, trackID uint64, ix *SubtitleIndex, fn func(PGSCue) error, opts ...Options) error {
	if err := oneopt.Check(opts); err != nil {
		return err
	}
	return ops.ForEachSubtitlePGSFrom(ctx, srcPath, trackID, ix, fn, opts...)
}

// BitmapCue is one decoded bitmap subtitle of any codec: the type PGSCue names. See ops.BitmapCue.
type BitmapCue = ops.BitmapCue

// ForEachSubtitleBitmap calls fn with each cue of a bitmap subtitle track - PGS, VobSub or DVB, decoded by its
// codec - walking the source once, one cue's picture alive at a time. See ops.ForEachSubtitleBitmap.
func ForEachSubtitleBitmap(ctx context.Context, srcPath string, trackID uint64, fn func(BitmapCue) error, opts ...Options) error {
	if err := oneopt.Check(opts); err != nil {
		return err
	}
	return ops.ForEachSubtitleBitmap(ctx, srcPath, trackID, fn, opts...)
}

// ForEachSubtitleBitmapFrom is ForEachSubtitleBitmap served from a prebuilt index. See ops.ForEachSubtitleBitmapFrom.
func ForEachSubtitleBitmapFrom(ctx context.Context, srcPath string, trackID uint64, ix *SubtitleIndex, fn func(BitmapCue) error, opts ...Options) error {
	if err := oneopt.Check(opts); err != nil {
		return err
	}
	return ops.ForEachSubtitleBitmapFrom(ctx, srcPath, trackID, ix, fn, opts...)
}

// ForEachSubtitleBitmapFile calls fn with each cue of a bitmap subtitle file beside a video - a PGS .sup, or a
// VobSub .idx/.sub pair, stream picking the .idx's language from 0 - timed as ForEachSubtitleBitmap times a track's.
// See ops.ForEachSubtitleBitmapFile.
func ForEachSubtitleBitmapFile(ctx context.Context, path string, stream int, fn func(BitmapCue) error, opts ...Options) error {
	if err := oneopt.Check(opts); err != nil {
		return err
	}
	return ops.ForEachSubtitleBitmapFile(ctx, path, stream, fn, opts...)
}

// SubtitleBlock is one block of a subtitle track, its payload as the codec reads it. See ops.SubtitleBlock.
type SubtitleBlock = ops.SubtitleBlock

// ForEachSubtitleBlock calls fn with each block of a subtitle track, whatever its codec, walking the source once.
// See ops.ForEachSubtitleBlock.
func ForEachSubtitleBlock(ctx context.Context, srcPath string, trackID uint64, fn func(SubtitleBlock) error, opts ...Options) error {
	if err := oneopt.Check(opts); err != nil {
		return err
	}
	return ops.ForEachSubtitleBlock(ctx, srcPath, trackID, fn, opts...)
}

// ForEachSubtitleBlockFrom is ForEachSubtitleBlock served from a prebuilt index. See ops.ForEachSubtitleBlockFrom.
func ForEachSubtitleBlockFrom(ctx context.Context, srcPath string, trackID uint64, ix *SubtitleIndex, fn func(SubtitleBlock) error, opts ...Options) error {
	if err := oneopt.Check(opts); err != nil {
		return err
	}
	return ops.ForEachSubtitleBlockFrom(ctx, srcPath, trackID, ix, fn, opts...)
}

// SubtitleFileToWebVTT converts an external subtitle sidecar (.srt/.ass/.ssa/.vtt)
// to WebVTT, written to w. See subtitle.FileToWebVTT.
func SubtitleFileToWebVTT(srcPath string, w io.Writer) error {
	return subtitle.FileToWebVTT(srcPath, w)
}

// SubtitleReaderToWebVTT is SubtitleFileToWebVTT for a reader the caller opened, ext being the file's extension.
// See subtitle.ReaderToWebVTT.
func SubtitleReaderToWebVTT(r io.Reader, ext string, w io.Writer) error {
	return subtitle.ReaderToWebVTT(r, ext, w)
}

// MergeSubtitle writes dstPath: srcPath with an SRT file added as a subtitle track. See ops.MergeSubtitle.
func MergeSubtitle(ctx context.Context, srcPath, srtPath, dstPath string, lang, name string, opts ...Options) error {
	if err := oneopt.Check(opts); err != nil {
		return err
	}
	return ops.MergeSubtitle(ctx, srcPath, srtPath, dstPath, lang, name, opts...)
}

// MergeASS writes dstPath: srcPath with an ASS/SSA file added as a subtitle track. See ops.MergeASS.
func MergeASS(ctx context.Context, srcPath, assPath, dstPath string, lang, name string, opts ...Options) error {
	if err := oneopt.Check(opts); err != nil {
		return err
	}
	return ops.MergeASS(ctx, srcPath, assPath, dstPath, lang, name, opts...)
}

// MergeWithSubtitles writes dstPath: basePath with other sources' tracks and an SRT file added. See
// ops.MergeWithSubtitles.
func MergeWithSubtitles(ctx context.Context, basePath, srtPath, dstPath string, srtLang, srtName string, extraSources []MergeInput, opts ...Options) error {
	if err := oneopt.Check(opts); err != nil {
		return err
	}
	return ops.MergeWithSubtitles(ctx, basePath, srtPath, dstPath, srtLang, srtName, extraSources, opts...)
}

// --- Subtitle parsers ---

// The subtitle file parsers and the ASS time formatter of package subtitle: ParseSRT and ParseSRTReader read
// SubRip, ParseASS and ParseASSReader read ASS/SSA, ParseWebVTT and ParseWebVTTReader read WebVTT,
// FormatASSTimestamp formats milliseconds as an ASS time.
var (
	ParseSRT           = subtitle.ParseSRT
	ParseSRTReader     = subtitle.ParseSRTReader
	ParseASS           = subtitle.ParseASS
	ParseASSReader     = subtitle.ParseASSReader
	ParseWebVTT        = subtitle.ParseWebVTT
	ParseWebVTTReader  = subtitle.ParseWebVTTReader
	FormatASSTimestamp = subtitle.FormatASSTimestamp
)
