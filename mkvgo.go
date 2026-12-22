// Package mkvgo is the container-agnostic surface of the toolkit: entry
// points that accept a media file whatever its container and route to the
// right engine, exactly like the CLI does. The per-container packages stay
// the primary API - matroska (MKV/WebM) and mp4 (MP4/MOV) - and everything
// here is a thin sniff-and-dispatch over them: the container is decided from
// the file's FIRST BYTES (EBML magic vs ISO-BMFF box), never from its name,
// so a mislabeled file routes correctly.
package mkvgo

import (
	"context"
	"fmt"
	"io"
	"path/filepath"
	"strings"

	"github.com/gravity-zero/mkvgo/internal/mpegts"
	"github.com/gravity-zero/mkvgo/internal/oneopt"
	"github.com/gravity-zero/mkvgo/internal/shown"
	"github.com/gravity-zero/mkvgo/internal/sniff"
	"github.com/gravity-zero/mkvgo/matroska"
	"github.com/gravity-zero/mkvgo/mkv"
	"github.com/gravity-zero/mkvgo/mp4"
)

// RetimeTracks cancels a constant A/V desync (track number -> shift in
// nanoseconds, negative = earlier) on either container - the library
// counterpart of `mkvgo retime`, which routes the same way:
//
//   - Matroska/WebM -> matroska.RetimeTracks: block timecodes shifted, the
//     cheaper of the in-place patch and the verified rewrite picked
//     automatically;
//   - MP4/MOV -> mp4.RetimeTracks: the moov edit list re-based, samples
//     untouched, a few bytes whatever the file size.
//
// Only the options meaningful to BOTH engines ride through (FS, Progress).
// Matroska-engine-specific options (DeepVerify, StrictVerify, KeepBackup,
// RollbackSink, RollbackRequired) are refused on an MP4 source rather than silently dropped -
// call matroska.RetimeTracks directly when you need them and know the
// container. Sources that are neither container are refused with the sniffed
// reason.
func RetimeTracks(ctx context.Context, path string, shift map[uint64]int64, opts ...matroska.Options) error {
	if err := oneopt.Check(opts); err != nil {
		return err
	}
	o := matroska.Options{}
	if len(opts) > 0 {
		o = opts[0]
	}
	format, err := sniffContainer(path, &o)
	if err != nil {
		return err
	}
	if format == "mkv" {
		return matroska.RetimeTracks(ctx, path, shift, opts...)
	}
	if o.DeepVerify || o.StrictVerify || o.KeepBackup || o.RollbackSink != nil || o.RollbackRequired {
		return fmt.Errorf("mkvgo: retime on an MP4 edits the moov only; DeepVerify/StrictVerify/KeepBackup/RollbackSink/RollbackRequired apply to the Matroska engine alone (call matroska.RetimeTracks for those)")
	}
	return mp4.RetimeTracks(ctx, path, shift, mp4.Options{FS: o.FS, Progress: o.Progress})
}

// EditInPlace edits a file's metadata in place whatever the container: matroska.EditInPlace for Matroska/WebM, mp4.EditInPlace for MP4/MOV.
func EditInPlace(ctx context.Context, path string, edit func(*mkv.Container), opts ...matroska.Options) error {
	if err := oneopt.Check(opts); err != nil {
		return err
	}
	o := matroska.Options{}
	if len(opts) > 0 {
		o = opts[0]
	}
	format, err := sniffContainer(path, &o)
	if err != nil {
		return err
	}
	if format == "mkv" {
		return matroska.EditInPlace(ctx, path, edit, opts...)
	}
	return mp4.EditInPlace(ctx, path, edit, mp4.Options{FS: o.FS})
}

// Diagnose classifies a file in one call and names the remedy for every
// finding, whatever the container - the library counterpart of
// `mkvgo diagnose`, which routes the same way:
//
//   - Matroska/WebM -> the ops triage: seek-index health, per-track audio
//     start delays, declared-size coherence, tolerant walk only when the
//     sizes disagree;
//   - MP4/MOV -> the head-only mp4 triage: box-layout truncation, missing
//     moov, trailing junk, per-track edit-list audio delays.
//
// Both routes return the same mkv.Diagnosis shape (MP4 reports carry no
// CueHealth/Damage sections - the sample table is the index by
// construction), so one scan loop covers a mixed library.
func Diagnose(ctx context.Context, path string, opts ...matroska.Options) (*mkv.Diagnosis, error) {
	if err := oneopt.Check(opts); err != nil {
		return nil, err
	}
	o := matroska.Options{}
	if len(opts) > 0 {
		o = opts[0]
	}
	format, err := sniffContainer(path, &o)
	if err != nil {
		return nil, err
	}
	if format == "mkv" {
		return matroska.Diagnose(ctx, path, opts...)
	}
	return mp4.Diagnose(ctx, path, mp4.Options{FS: o.FS})
}

// AudioStartDelays returns how late each audio track starts against the video, in nanoseconds, whatever the
// container, keyed by the track number retime takes: negated, the shift RetimeTracks takes to cancel it.
//
//   - Matroska/WebM -> matroska.AudioStartDelays: the track's first block against the first video KEYFRAME (the
//     earliest block of any track without video), from the head and the first clusters;
//   - MP4/MOV -> mp4.AudioStartDelays: the track's leading empty edit against the earliest video track's, from
//     the moov alone.
//
// A track absent from the map was not measured (no block within the bounded scan, a fragmented MP4); one present
// at 0 has no delay. The anchor is not a prober's stream start_time: on a Matroska whose video opens on frames
// ahead of its first keyframe, the two differ by that lead.
func AudioStartDelays(ctx context.Context, path string, opts ...matroska.Options) (map[uint64]int64, error) {
	if err := oneopt.Check(opts); err != nil {
		return nil, err
	}
	o := matroska.Options{}
	if len(opts) > 0 {
		o = opts[0]
	}
	format, err := sniffContainer(path, &o)
	if err != nil {
		return nil, err
	}
	if format == "mkv" {
		return matroska.AudioStartDelays(ctx, path, opts...)
	}
	return mp4.AudioStartDelays(ctx, path, mp4.Options{FS: o.FS})
}

// StartTimeMs returns where the file's presentation starts, in milliseconds, whatever the container: what a
// player's timeline calls zero when the first picture or sound does not sit at 0.
//
//   - Matroska/WebM -> matroska.StartTimeMs: the earliest first block among the video and audio tracks, from the
//     head and the first clusters;
//   - MP4/MOV -> mp4.StartTimeMs: the smallest leading empty edit among the video and audio tracks, from the moov
//     alone.
//
// known is false when nothing measures it (no video or audio block within the bounded scan, a fragmented MP4).
func StartTimeMs(ctx context.Context, path string, opts ...matroska.Options) (startMs int64, known bool, err error) {
	if err := oneopt.Check(opts); err != nil {
		return 0, false, err
	}
	o := matroska.Options{}
	if len(opts) > 0 {
		o = opts[0]
	}
	format, err := sniffContainer(path, &o)
	if err != nil {
		return 0, false, err
	}
	if format == "mkv" {
		return matroska.StartTimeMs(ctx, path, opts...)
	}
	return mp4.StartTimeMs(ctx, path, mp4.Options{FS: o.FS})
}

// Options carries each engine's options through an entry point that picks the engine itself: Matroska for the
// Matroska/WebM engine, MP4 for the MP4/MOV one. The engine not picked ignores its half.
type Options struct {
	Matroska matroska.Options
	MP4      mp4.Options
	// FlattenStyledSubs carries an ASS/SSA subtitle as plain text where the output holds no styled one (a WebM, an
	// MP4), whichever engine writes it: the FlattenStyledSubs of both halves, set once.
	FlattenStyledSubs bool
	// SkipUnsupported drops a track the output cannot carry, reported through the engine's OnDrop, where the mux
	// would be refused: mp4.Options.SkipUnsupported, set here beside FlattenStyledSubs. A Matroska output carries
	// every track a source gives it, so the Matroska engine has nothing to drop.
	SkipUnsupported bool
}

// ErrSourceGap reports a raw video source that lost pictures in its middle, a keyframe among them, where a mux
// cannot carry on past the hole; errors.Is finds matroska.ErrSourceTruncated in it. It is matroska.ErrSourceGap,
// which both engines return.
var ErrSourceGap = matroska.ErrSourceGap

// optionsOf is the one Options given, or the zero value, what it sets for both engines carried into each half.
func optionsOf(opts []Options) Options {
	if len(opts) == 0 {
		return Options{}
	}
	o := opts[0]
	o.Matroska.FlattenStyledSubs = o.Matroska.FlattenStyledSubs || o.FlattenStyledSubs
	o.MP4.FlattenStyledSubs = o.MP4.FlattenStyledSubs || o.FlattenStyledSubs
	o.MP4.SkipUnsupported = o.MP4.SkipUnsupported || o.SkipUnsupported
	return o
}

// WritesMP4 reports whether Mux writes an output of this name as an MP4/MOV; any other name is a Matroska/WebM.
func WritesMP4(path string) bool {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".mp4", ".m4v", ".m4a", ".m4b", ".mov":
		return true
	}
	return false
}

// Mux writes opts.OutputPath from tracks of one or more sources, the engine picked by the output's name: mp4.Mux
// for .mp4, .m4v, .m4a, .m4b and .mov, matroska.Mux for any other (a .webm is written as WebM). The library
// counterpart of `mkvgo mux`. Both engines take the same sources (Matroska/WebM, MP4/MOV, elementary streams, text
// subtitle files) and a TrackInput means the same to both; what the output can carry differs: see each.
func Mux(ctx context.Context, opts matroska.MuxOptions, extra ...Options) error {
	if err := oneopt.Check(extra); err != nil {
		return err
	}
	o := optionsOf(extra)
	if !WritesMP4(opts.OutputPath) {
		return matroska.Mux(ctx, opts, o.Matroska)
	}
	return mp4.Mux(ctx, opts, o.MP4)
}

// MuxOptionsFrom fills the options that mux srcPath again as it is, whatever its container, for the caller to edit
// before Mux: matroska.MuxOptionsFrom for a Matroska/WebM, mp4.MuxOptionsFrom for an MP4/MOV, told by the content.
// The source is read through one file system from its first byte on: Matroska.FS when set, MP4.FS otherwise, the
// OS with neither. The engine the content picks reads through its own half's FS when both are set.
func MuxOptionsFrom(ctx context.Context, srcPath string, extra ...Options) (matroska.MuxOptions, error) {
	if err := oneopt.Check(extra); err != nil {
		return matroska.MuxOptions{}, err
	}
	o := optionsOf(extra)
	if o.Matroska.FS == nil {
		o.Matroska.FS = o.MP4.FS
	}
	if o.MP4.FS == nil {
		o.MP4.FS = o.Matroska.FS
	}
	format, err := sniffContainer(srcPath, &o.Matroska)
	if err != nil {
		return matroska.MuxOptions{}, err
	}
	if format == "mkv" {
		return matroska.MuxOptionsFrom(ctx, srcPath, o.Matroska)
	}
	return mp4.MuxOptionsFrom(ctx, srcPath, o.MP4)
}

// sniffContainer classifies path from its first bytes: "mkv" for an EBML
// header (Matroska/WebM), "mp4" for an ISO-BMFF box structure.
func sniffContainer(path string, o *matroska.Options) (string, error) {
	f, err := o.FS.DoOpen(path)
	if err != nil {
		return "", fmt.Errorf("mkvgo: %w", err)
	}
	defer f.Close()
	head := make([]byte, 8)
	if _, err := io.ReadFull(f, head); err != nil {
		return "", fmt.Errorf("mkvgo: %s: read head: %w", shown.Path(path), err)
	}
	if sniff.IsEBML(head) {
		return "mkv", nil
	}
	if mp4.OpensLikeISOBMFF(head) {
		return "mp4", nil
	}
	// A transport stream is a common mislabel and needs remuxing, not repair: named, not lumped into "unrecognised".
	if mpegts.At(f, -1) {
		return "", fmt.Errorf("mkvgo: %s: %w", shown.Path(path), mkv.ErrMPEGTS)
	}
	return "", fmt.Errorf("mkvgo: %s: unrecognised container (neither an EBML/Matroska header nor an ISO-BMFF box)", shown.Path(path))
}
