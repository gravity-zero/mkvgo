package ops

import (
	"context"
	"errors"
	"fmt"
	"io"

	"github.com/gravity-zero/mkvgo/internal/oneopt"
	"github.com/gravity-zero/mkvgo/internal/shown"
	"github.com/gravity-zero/mkvgo/mkv"
	"github.com/gravity-zero/mkvgo/mkv/reader"
	"github.com/gravity-zero/mkvgo/mp4"
)

// bitrateWindowMs is the sliding-window width for TrackStats.PeakBitrateBps:
// the densest 1-second span of frame bytes seen.
const bitrateWindowMs = 1000

// durationMismatchWarnMs is the reconciliation threshold between the Info
// element's declared duration and the true (walked) duration.
const durationMismatchWarnMs = 1000

// backwardTimecodeWarnMs bounds a harmless B-frame-reordering dip (flagged
// instead by TrackStats.Reordered) from a real backward jump worth a Warning.
const backwardTimecodeWarnMs = 1000

// frameDurationToleranceMs is the +-1ms slack allowed between a consecutive
// video frame-timecode delta and the track's modal (most common) delta before
// that delta counts as an outlier for TrackStats.FrameRateMode: Matroska
// timecodes are millisecond-scale, so a constant 23.976fps track legitimately
// alternates 41ms and 42ms deltas - exact-equal deltas would be too strict a
// test for a genuinely constant frame rate.
const frameDurationToleranceMs = 1

// vfrOutlierPercent is the share of out-of-tolerance deltas a video track must
// exceed before FrameRateMode reports "vfr". The raw max-min spread is
// dominated by a single anomalous frame (a dropped-frame hole, a splice): one
// outlier among 150000 constant-rate frames is a glitch, not a variable frame
// rate. A lone outlier never flips the verdict regardless of frame count.
const vfrOutlierPercent = 1

// frameDeltaHistogramCap bounds the per-track distinct-delta histogram behind
// the modal-delta computation, keeping Analyze's memory bounded. A constant-
// rate track needs 2 buckets (ms quantisation alternates floor/ceil of the
// true frame duration); deltas past the cap are counted as outliers - a track
// with over 64 distinct frame durations is variable by any reading.
const frameDeltaHistogramCap = 64

// frameSizeHistogramCap bounds the distinct audio frame sizes Analyze tells apart: a constant-bitrate track holds
// one or two, and a track past the cap is variable by any reading.
const frameSizeHistogramCap = 256

// frameReorderWindow is the sliding-window depth used to restore presentation
// order over video frame timecodes before frame-duration deltas are measured:
// Matroska stores blocks in decode order carrying presentation timecodes, so
// on B-frame content the stored-order deltas measure reordering jitter, not
// frame durations - a perfectly constant-rate track would read as wildly
// variable. H.264/HEVC cap the decoded-picture buffer (the maximum reorder
// depth) at 16 frames; 64 leaves a wide margin while keeping memory bounded
// (64 timecodes per video track).
const frameReorderWindow = 64

// TrackStats summarises one track's block-header walk: exact frame/keyframe
// counts, byte totals and derived rates, computed from (Simple)Block headers
// alone, never a decoded sample. See Analyze.
type TrackStats struct {
	TrackID uint64 `json:"track_id"`
	// Type is "video"/"audio"/"subtitle" (mkv.TrackType, as a plain string for JSON).
	Type  string `json:"type"`
	Codec string `json:"codec"`
	// Frames is the exact frame count, lacing expanded: a laced (audio) block
	// stores several frames under one stored (Simple)Block, and each is
	// counted individually here.
	Frames int64 `json:"frames"`
	// Packets is the count of STORED (Simple)Block/BlockGroup elements - what a
	// laced track's Frames divides among. Packets == Frames for an unlaced
	// track (real-world video is never laced).
	Packets   int64 `json:"packets"`
	Keyframes int64 `json:"keyframes"`
	// Bytes is the sum of frame payload sizes seen (Block.Size, populated even
	// in the header-only walk Analyze uses).
	Bytes int64 `json:"bytes"`
	// DurationMs is this track's last frame's end time (timecode + duration),
	// the maximum seen over every frame of the track.
	DurationMs     int64 `json:"duration_ms"`
	AvgBitrateBps  int64 `json:"avg_bitrate_bps"`
	PeakBitrateBps int64 `json:"peak_bitrate_bps"`
	// MinGopFrames/MaxGopFrames/AvgGopFrames are frame-count spans between
	// consecutive VIDEO keyframes. Zero for non-video tracks - audio has no
	// GOP structure, every frame is independently decodable.
	MinGopFrames       int     `json:"min_gop_frames,omitempty"`
	MaxGopFrames       int     `json:"max_gop_frames,omitempty"`
	AvgGopFrames       float64 `json:"avg_gop_frames,omitempty"`
	KeyframeEveryMsAvg int64   `json:"keyframe_every_ms_avg,omitempty"`
	// MaxKeyframeGapMs is the widest TIME span between consecutive video
	// keyframes, and MaxKeyframeGapAtMs the keyframe it opens at. The
	// frame-count GOP above cannot see a stretch the frames are missing from -
	// measured on a real episode, 61 s without a video packet read as "GOP max
	// 253" because only 253 frames stood between those keyframes - so a
	// seek-sized hole is only visible in time. Zero for non-video tracks.
	MaxKeyframeGapMs   int64 `json:"max_keyframe_gap_ms,omitempty"`
	MaxKeyframeGapAtMs int64 `json:"max_keyframe_gap_at_ms,omitempty"`
	// Reordered is a decode-free HEURISTIC (video only): a presentation
	// timecode (Block.Timecode) that goes backwards in decode order (the
	// order Next delivers blocks) is consistent with B-frame reordering, but
	// is not a certainty - treat it as a hint, not a decoded fact.
	Reordered    bool    `json:"reordered,omitempty"`
	FrameRateAvg float64 `json:"frame_rate_avg,omitempty"`
	// FrameRateMode classifies a VIDEO track as "cfr" (constant frame rate) or
	// "vfr" (variable), derived decode-free from the deltas between
	// consecutively PRESENTED frame timecodes - a bounded window restores
	// presentation order first (see frameReorderWindow), since stored order is
	// decode order and B-frame reordering would otherwise read as variance.
	// The verdict is outlier-robust: "vfr" only when more than
	// vfrOutlierPercent of the deltas (and at least 2) sit farther than
	// frameDurationToleranceMs from the modal delta - isolated dropped-frame
	// holes or splices on an otherwise constant-rate track stay "cfr". "" when
	// unknown: fewer than 2 frames, or a non-video track (CFR/VFR is a video
	// concept here).
	FrameRateMode string `json:"frame_rate_mode,omitempty"`
	// FrameDurationVarianceNs is the spread (max delta - min delta) between
	// consecutive presentation-ordered video frame timecodes, in nanoseconds:
	// 0 for a perfect CFR track. A diagnostic magnitude only - a single
	// anomalous frame widens it arbitrarily, so it does not decide
	// FrameRateMode (see FrameDurationOutlierFrac). 0 alongside
	// FrameRateMode == "" simply means no measurement was possible.
	FrameDurationVarianceNs int64 `json:"frame_duration_variance_ns,omitempty"`
	// FrameDurationOutlierFrac is the fraction (0..1) of presentation-ordered
	// video frame-timecode deltas farther than frameDurationToleranceMs from
	// the modal delta - the fine-grained signal FrameRateMode thresholds on,
	// exposed so a consumer can apply its own cutoff. 0 for a clean CFR track
	// or when no measurement was possible.
	FrameDurationOutlierFrac float64 `json:"frame_duration_outlier_frac,omitempty"`
	// MinFrameBytes and MaxFrameBytes are the smallest and largest frame payload of an AUDIO track, lacing
	// expanded as Frames is; zero for the other tracks. An average hides a splice: on a constant-bitrate codec, a
	// track whose frames change size at a join decodes without an error and plays silent.
	MinFrameBytes int64 `json:"min_frame_bytes,omitempty"`
	MaxFrameBytes int64 `json:"max_frame_bytes,omitempty"`
	// DistinctFrameSizes is how many different frame sizes the audio track holds, counted up to
	// frameSizeHistogramCap: one more than the cap means "more than the cap".
	DistinctFrameSizes int `json:"distinct_frame_sizes,omitempty"`
	// FrameSizeChanges counts the audio frames whose size differs from the frame before, in stored order, and
	// FirstFrameSizeChangeMs is the time of the first one (meaningful when FrameSizeChanges is not 0).
	FrameSizeChanges       int64 `json:"frame_size_changes,omitempty"`
	FirstFrameSizeChangeMs int64 `json:"first_frame_size_change_ms,omitempty"`
}

// AnalyzeReport is the result of a structural, no-decode stream-statistics
// pass over a Matroska/WebM file. See Analyze.
type AnalyzeReport struct {
	// DurationMs is the container's TRUE duration: the latest track end seen
	// during the walk (max over Tracks[i].DurationMs).
	DurationMs int64 `json:"duration_ms"`
	// StartMs is where the timeline starts: the earliest frame timecode seen.
	// 0 on an ordinary file. DurationMs and every track's DurationMs are end
	// POSITIONS on that timeline; the content spans DurationMs - StartMs, and
	// that span is what the bitrates and frame rates are measured over.
	StartMs int64 `json:"start_ms,omitempty"`
	// DeclaredDurationMs is the Segment Info Duration element - see Warnings
	// for a mismatch against the walked DurationMs.
	DeclaredDurationMs int64 `json:"declared_duration_ms"`
	OverallBitrateBps  int64 `json:"overall_bitrate_bps"`
	ClusterCount       int64 `json:"cluster_count"`
	BlockCount         int64 `json:"block_count"`
	// ClusterTimecodeBackstepMs is the largest drop of the Cluster Timestamp
	// between two consecutive clusters in FILE order, in ms; 0 when the
	// clusters run forward, as every interleaving muxer writes them. A large
	// value says the file stores its tracks in single-track BLOCKS (a
	// two-input remux with a large interleave delta writes minutes of video,
	// then the same minutes of audio, whose first cluster jumps back by the
	// block length): a layout a direct-play client stalls on and an on-demand
	// packager reads several times over. Header-only, from the walk Analyze
	// already does - no sampling, no payload read.
	ClusterTimecodeBackstepMs int64        `json:"cluster_timecode_backstep_ms"`
	Tracks                    []TrackStats `json:"tracks"`
	// Warnings flags timing sanity issues found during the walk: a declared
	// vs. true duration mismatch, a backward timecode jump, a track with zero
	// frames, or a track whose frame durations could not be determined.
	Warnings []string `json:"warnings,omitempty"`
}

// winEntry is one frame kept in a track's trailing-1-second bitrate window.
type winEntry struct {
	tsMs int64
	size int64
}

// trackAcc accumulates one track's stats across the block walk. Its memory is
// bounded: the bitrate window only ever holds the frames within the trailing
// second, never the whole track.
type trackAcc struct {
	track mkv.Track

	frames, packets, keyframes, bytes int64

	lastBlockTC int64
	haveBlockTC bool

	durationMs   int64
	haveDuration bool  // a non-zero frame duration was derived at least once
	firstMs      int64 // earliest frame timecode seen (valid when frames > 0)

	win      []winEntry
	winBytes int64
	peakBps  int64

	// GOP tracking (video only): the frame count since the last keyframe, and
	// running min/max/sum/count over completed GOPs - never the GOPs
	// themselves.
	framesInGOP int
	haveGOP     bool
	gopMin      int
	gopMax      int
	gopSum      int64
	gopCount    int64

	lastKfTC   int64
	haveKf     bool
	kfGapSum   int64
	kfGapCount int64
	kfGapMax   int64
	kfGapMaxAt int64

	lastTimecode   int64
	haveTimecode   bool
	reordered      bool
	backwardWarned bool

	// Frame-duration variance tracking (video only): a bounded reorder window
	// restoring presentation order, then per-delta min/max plus a capped
	// distinct-delta histogram - never the deltas themselves, keeping memory
	// bounded (see frameReorderWindow, frameDeltaHistogramCap).
	fdWindow     []int64
	fdPrevTC     int64
	fdHavePrev   bool
	fdMinDelta   int64
	fdMaxDelta   int64
	fdHaveDelta  bool
	fdDeltas     int64           // total consecutive deltas observed
	fdDeltaCount map[int64]int64 // distinct delta -> occurrences, capped
	fdDeltaOther int64           // deltas past the histogram cap (outliers)

	// Frame sizes (audio only): the extremes, the distinct sizes up to frameSizeHistogramCap (fsOver once past
	// it), and the frames that differ from the one before - never the sizes themselves.
	fsMin, fsMax, fsPrev int64
	fsSizes              map[int64]struct{}
	fsOver               bool
	fsChanges, fsFirstAt int64
}

// observeFrameSize feeds one audio frame's size, in stored order, into the frame-size summary.
func (a *trackAcc) observeFrameSize(tc, size int64) {
	if a.frames == 1 {
		a.fsMin, a.fsMax, a.fsSizes = size, size, map[int64]struct{}{}
	} else if size != a.fsPrev {
		if a.fsChanges == 0 {
			a.fsFirstAt = tc
		}
		a.fsChanges++
	}
	a.fsMin, a.fsMax, a.fsPrev = min(a.fsMin, size), max(a.fsMax, size), size
	if _, seen := a.fsSizes[size]; !seen {
		if len(a.fsSizes) < frameSizeHistogramCap {
			a.fsSizes[size] = struct{}{}
		} else {
			a.fsOver = true
		}
	}
}

// pushFrameTime feeds one video frame's presentation timecode (in stored,
// i.e. decode, order) into the reorder window; once the window is full the
// earliest pending timecode flows on to delta tracking, so deltas are
// measured between consecutively PRESENTED frames even on B-frame content.
func (a *trackAcc) pushFrameTime(tc int64) {
	a.fdWindow = append(a.fdWindow, tc)
	if len(a.fdWindow) >= frameReorderWindow {
		a.emitEarliestFrameTime()
	}
}

// emitEarliestFrameTime removes the smallest pending timecode from the
// reorder window and records its delta against the previous emitted one.
func (a *trackAcc) emitEarliestFrameTime() {
	mi := 0
	for i, tc := range a.fdWindow {
		if tc < a.fdWindow[mi] {
			mi = i
		}
	}
	tc := a.fdWindow[mi]
	a.fdWindow[mi] = a.fdWindow[len(a.fdWindow)-1]
	a.fdWindow = a.fdWindow[:len(a.fdWindow)-1]
	a.recordFrameDelta(tc)
}

// drainFrameTimes flushes the reorder window at end of walk, releasing the
// tail frames (in presentation order) into delta tracking.
func (a *trackAcc) drainFrameTimes() {
	for len(a.fdWindow) > 0 {
		a.emitEarliestFrameTime()
	}
}

// recordFrameDelta tracks one consecutive presentation-order delta: min/max
// spread plus the capped histogram behind the modal-delta computation.
func (a *trackAcc) recordFrameDelta(tc int64) {
	if !a.fdHavePrev {
		a.fdPrevTC, a.fdHavePrev = tc, true
		return
	}
	delta := tc - a.fdPrevTC
	a.fdPrevTC = tc
	if !a.fdHaveDelta {
		a.fdMinDelta, a.fdMaxDelta = delta, delta
		a.fdHaveDelta = true
	} else {
		if delta < a.fdMinDelta {
			a.fdMinDelta = delta
		}
		if delta > a.fdMaxDelta {
			a.fdMaxDelta = delta
		}
	}
	a.fdDeltas++
	if a.fdDeltaCount == nil {
		a.fdDeltaCount = make(map[int64]int64, 4)
	}
	if _, seen := a.fdDeltaCount[delta]; seen || len(a.fdDeltaCount) < frameDeltaHistogramCap {
		a.fdDeltaCount[delta]++
		return
	}
	a.fdDeltaOther++
}

// frameDeltaOutliers counts the deltas farther than frameDurationToleranceMs
// from the modal (most common) delta, histogram-overflow deltas included.
// Ties on the modal count break toward the smallest delta so the result is
// deterministic across map iteration orders.
func (a *trackAcc) frameDeltaOutliers() int64 {
	var modal, modalCount int64
	first := true
	for d, n := range a.fdDeltaCount {
		if first || n > modalCount || (n == modalCount && d < modal) {
			modal, modalCount = d, n
			first = false
		}
	}
	out := a.fdDeltaOther
	for d, n := range a.fdDeltaCount {
		diff := d - modal
		if diff < 0 {
			diff = -diff
		}
		if diff > frameDurationToleranceMs {
			out += n
		}
	}
	return out
}

// closeGOP records the just-finished GOP's frame count (the frames from the
// previous keyframe up to, but excluding, the new one).
func (a *trackAcc) closeGOP() {
	if !a.haveGOP {
		return
	}
	n := a.framesInGOP
	if a.gopCount == 0 || n < a.gopMin {
		a.gopMin = n
	}
	if n > a.gopMax {
		a.gopMax = n
	}
	a.gopSum += int64(n)
	a.gopCount++
}

// addToWindow slides the trailing-1-second bitrate window forward, dropping
// frames that fell out of it, and reports the resulting bits/s.
func (a *trackAcc) addToWindow(tsMs, size int64) int64 {
	a.win = append(a.win, winEntry{tsMs, size})
	a.winBytes += size
	for len(a.win) > 0 && a.win[0].tsMs <= tsMs-bitrateWindowMs {
		a.winBytes -= a.win[0].size
		a.win = a.win[1:]
	}
	bps := a.winBytes * 8
	if bps > a.peakBps {
		a.peakBps = bps
	}
	return bps
}

// observe feeds one frame, in stored (decode) order, into the track's stats:
// tc is its presentation time and durMs its duration (0 when unknown), in ms.
func (a *trackAcc) observe(tc, durMs, size int64, keyframe, newPacket bool) {
	a.frames++
	if newPacket {
		a.packets++
	}
	if keyframe {
		a.keyframes++
	}
	a.bytes += size
	if a.track.Type == mkv.AudioTrack {
		a.observeFrameSize(tc, size)
	}

	if durMs > 0 {
		a.haveDuration = true
	}
	if end := tc + durMs; end > a.durationMs {
		a.durationMs = end
	}
	if a.frames == 1 || tc < a.firstMs {
		a.firstMs = tc
	}

	a.addToWindow(tc, size)

	if a.haveTimecode && tc < a.lastTimecode {
		if a.track.Type == mkv.VideoTrack {
			a.reordered = true
		}
		if a.lastTimecode-tc > backwardTimecodeWarnMs {
			a.backwardWarned = true
		}
	}
	a.lastTimecode = tc
	a.haveTimecode = true

	if a.track.Type == mkv.VideoTrack {
		a.pushFrameTime(tc)

		if keyframe {
			a.closeGOP()
			a.haveGOP = true
			a.framesInGOP = 0
			if a.haveKf {
				gap := tc - a.lastKfTC
				a.kfGapSum += gap
				a.kfGapCount++
				// Keyframes present in order even under B-frame reordering
				// (nothing crosses a keyframe), so a positive delta is a
				// real span; a negative one is a broken stream, not a gap.
				if gap > a.kfGapMax {
					a.kfGapMax, a.kfGapMaxAt = gap, a.lastKfTC
				}
			}
			a.lastKfTC = tc
			a.haveKf = true
		}
		a.framesInGOP++
	}
}

// Analyze walks path's block headers (never a decoded sample) to compute
// per-track and container-wide stream statistics: exact frame/keyframe
// counts, byte totals, average/peak bitrate, GOP spans and a duration
// reconciliation - the mkvgo equivalent of a frame-accurate stream-stats probe.
//
// BlockReader.SetHeaderOnly discards each unlaced block's payload instead of
// handing it out (Block.Size is still reported), so the CPU cost is
// proportional to the block-HEADER count, never the media volume. The I/O is
// not: the payloads between the headers are mostly read through, about the
// whole file. A laced block's lacing header still has to be decoded to size its
// frames, but its payload is dropped right after, never held. Memory is
// bounded: only small per-track counters and a trailing-1-second bitrate
// window are kept, never the blocks themselves.
func Analyze(ctx context.Context, path string, opts ...mkv.Options) (*AnalyzeReport, error) {
	if err := oneopt.Check(opts); err != nil {
		return nil, err
	}
	r, err := analyze(ctx, path, mkv.FSFrom(opts))
	if err != nil {
		return nil, err
	}
	// The stats cover what arrived: a file cut short says so, or its totals read as the whole file's.
	if cut, cerr := SourceCutShort(ctx, path, opts...); cerr == nil && cut != nil {
		r.Warnings = append(r.Warnings, fmt.Sprintf("the source stops before its declared end (%d of %d bytes): these stats cover what arrived",
			cut.FileSize, cut.DeclaredSize))
	}
	return r, nil
}

func analyze(ctx context.Context, path string, fs *mkv.FS) (*AnalyzeReport, error) {
	isMP4, fs, err := opensLikeMP4(ctx, path, fs)
	if err != nil {
		return nil, fmt.Errorf("cannot parse: %w", err)
	}
	if isMP4 {
		return analyzeMP4(ctx, path, fs)
	}

	c, err := reader.OpenWithFS(ctx, path, fs, reader.WithoutAttachmentData())
	if err != nil {
		return nil, fmt.Errorf("cannot parse: %w", err)
	}

	f, err := fs.DoOpen(path)
	if err != nil {
		return nil, fmt.Errorf("open %s: %w", shown.Path(path), err)
	}
	defer f.Close()

	br, err := reader.NewBlockReader(f, c.Info.TimecodeScale)
	if err != nil {
		return nil, fmt.Errorf("cannot read clusters: %w", err)
	}
	br.SetHeaderOnly(true)
	defaultDurNs := reader.TrackDefaultDurations(c.Tracks)
	br.SetTrackDefaultDurations(defaultDurNs)

	accs := make(map[uint64]*trackAcc, len(c.Tracks))
	for _, t := range c.Tracks {
		accs[t.ID] = &trackAcc{track: t}
	}

	// Cluster order: the Timestamp of each cluster entered, compared with the
	// previous one's, for ClusterTimecodeBackstepMs.
	var (
		lastClusterStart int64 = -1
		lastClusterTS    int64
		maxBackstepTicks int64
	)

	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		blk, err := br.Next()
		if err == io.EOF {
			break
		}
		if errors.Is(err, io.ErrUnexpectedEOF) {
			return nil, fmt.Errorf("read blocks: %w: it stops inside its media: analyze it once the file is complete", ErrSourceTruncated)
		}
		if err != nil {
			return nil, fmt.Errorf("read blocks: %w", err)
		}
		if pos := br.Pos(); pos.ClusterStart != lastClusterStart {
			if lastClusterStart >= 0 && pos.ClusterTS < lastClusterTS {
				if d := lastClusterTS - pos.ClusterTS; d > maxBackstepTicks {
					maxBackstepTicks = d
				}
			}
			lastClusterStart, lastClusterTS = pos.ClusterStart, pos.ClusterTS
		}
		acc, ok := accs[blk.TrackNumber]
		if !ok {
			continue // block for a track absent from Tracks (malformed source)
		}

		durMs := blk.Duration
		if durMs == 0 {
			if ns, ok := defaultDurNs[blk.TrackNumber]; ok {
				durMs = (ns + 500_000) / 1_000_000
			}
		}
		newPacket := !acc.haveBlockTC || blk.BlockTimecode != acc.lastBlockTC
		acc.lastBlockTC, acc.haveBlockTC = blk.BlockTimecode, true
		acc.observe(blk.Timecode, durMs, blk.Size, blk.Keyframe, newPacket)
	}

	report := finishAnalyzeReport(&AnalyzeReport{
		DeclaredDurationMs:        c.DurationMs,
		ClusterCount:              br.ClusterCount(),
		ClusterTimecodeBackstepMs: maxBackstepTicks * c.Info.TimecodeScale / 1_000_000,
	}, c.Tracks, accs)
	if c.ResyncedBytes > 0 {
		// The stats are whole, the file is not sound: a reader that does not resynchronize stops on those bytes.
		report.Warnings = append(report.Warnings, fmt.Sprintf("%d undecodable byte(s) between elements were passed over to read the file: `mkvgo reindex --resync` rewrites it without them", c.ResyncedBytes))
	}
	return report, nil
}

// finishAnalyzeReport derives report's per-track stats, totals and Warnings
// from the accumulated walk, whichever engine fed it.
func finishAnalyzeReport(report *AnalyzeReport, tracks []mkv.Track, accs map[uint64]*trackAcc) *AnalyzeReport {

	// Where the timeline starts: rates are bytes and frames over the time the
	// content spans, not over its end position - the two differ on a file that
	// does not start at 0 (a live recording, a stream cut from a longer one).
	started := false
	for _, t := range tracks {
		if acc := accs[t.ID]; acc.frames > 0 && (!started || acc.firstMs < report.StartMs) {
			report.StartMs, started = acc.firstMs, true
		}
	}

	var totalBytes int64
	for _, t := range tracks {
		acc := accs[t.ID]
		ts := TrackStats{
			TrackID: t.ID, Type: string(t.Type), Codec: t.Codec,
			Frames: acc.frames, Packets: acc.packets, Keyframes: acc.keyframes,
			Bytes: acc.bytes, DurationMs: acc.durationMs, PeakBitrateBps: acc.peakBps,
		}
		if span := acc.durationMs - report.StartMs; span > 0 {
			ts.AvgBitrateBps = acc.bytes * 8 * 1000 / span
			ts.FrameRateAvg = float64(acc.frames) * 1000 / float64(span)
		}
		if t.Type == mkv.AudioTrack && acc.frames > 0 {
			ts.MinFrameBytes, ts.MaxFrameBytes = acc.fsMin, acc.fsMax
			ts.DistinctFrameSizes = len(acc.fsSizes)
			if acc.fsOver {
				ts.DistinctFrameSizes++
			}
			ts.FrameSizeChanges, ts.FirstFrameSizeChangeMs = acc.fsChanges, acc.fsFirstAt
		}
		if t.Type == mkv.VideoTrack {
			acc.drainFrameTimes()
			if acc.gopCount > 0 {
				ts.MinGopFrames = acc.gopMin
				ts.MaxGopFrames = acc.gopMax
				ts.AvgGopFrames = float64(acc.gopSum) / float64(acc.gopCount)
			}
			if acc.kfGapCount > 0 {
				ts.KeyframeEveryMsAvg = acc.kfGapSum / acc.kfGapCount
				ts.MaxKeyframeGapMs, ts.MaxKeyframeGapAtMs = acc.kfGapMax, acc.kfGapMaxAt
			}
			ts.Reordered = acc.reordered

			if acc.fdHaveDelta {
				spreadMs := acc.fdMaxDelta - acc.fdMinDelta
				ts.FrameDurationVarianceNs = spreadMs * 1_000_000
				outliers := acc.frameDeltaOutliers()
				ts.FrameDurationOutlierFrac = float64(outliers) / float64(acc.fdDeltas)
				if outliers < 2 || outliers*100 <= acc.fdDeltas*vfrOutlierPercent {
					ts.FrameRateMode = "cfr"
				} else {
					ts.FrameRateMode = "vfr"
					report.Warnings = append(report.Warnings,
						fmt.Sprintf("track %d (video): variable frame rate (vfr) detected, some pipelines assume constant frame rate", t.ID))
				}
			}
		}
		report.Tracks = append(report.Tracks, ts)
		report.BlockCount += acc.packets
		totalBytes += acc.bytes
		if acc.durationMs > report.DurationMs {
			report.DurationMs = acc.durationMs
		}

		switch {
		case acc.frames == 0:
			report.Warnings = append(report.Warnings,
				fmt.Sprintf("track %d (%s): no frames found", t.ID, t.Type))
		case !acc.haveDuration:
			report.Warnings = append(report.Warnings,
				fmt.Sprintf("track %d (%s): no frame duration available - the last frame's true end time is a guess", t.ID, t.Type))
		}
		if acc.backwardWarned {
			report.Warnings = append(report.Warnings,
				fmt.Sprintf("track %d (%s): timecode jumped backwards by more than %dms", t.ID, t.Type, backwardTimecodeWarnMs))
		}
	}

	if span := report.DurationMs - report.StartMs; span > 0 {
		report.OverallBitrateBps = totalBytes * 8 * 1000 / span
	}
	if report.ClusterTimecodeBackstepMs >= backwardTimecodeWarnMs {
		report.Warnings = append(report.Warnings,
			fmt.Sprintf("clusters are not in time order: the timestamp steps back by up to %dms in file order - the tracks are stored in single-track blocks (a remux with a large interleave delta); direct play stalls on it and on-demand packaging reads it several times over, re-interleave the file to fix", report.ClusterTimecodeBackstepMs))
	}
	if report.DeclaredDurationMs > 0 && report.DurationMs > 0 {
		diff := report.DeclaredDurationMs - report.DurationMs
		if diff < 0 {
			diff = -diff
		}
		if diff > durationMismatchWarnMs {
			report.Warnings = append(report.Warnings, fmt.Sprintf(
				"declared duration %dms differs from the walked true duration %dms by more than %dms",
				report.DeclaredDurationMs, report.DurationMs, durationMismatchWarnMs))
		}
	}

	return report
}

// analyzeMP4 is Analyze on an MP4/MOV: the same stats from the movie's sample
// tables (sizes, durations, composition offsets, sync samples), no media read.
// Every sample is one packet; ClusterCount and ClusterTimecodeBackstepMs are
// Matroska measures and stay 0.
func analyzeMP4(ctx context.Context, path string, fs *mkv.FS) (*AnalyzeReport, error) {
	accs := map[uint64]*trackAcc{}
	c, headerMs, err := mp4.ForEachSample(ctx, path, func(t *mkv.Track, s mp4.Sample) error {
		acc := accs[t.ID]
		if acc == nil {
			acc = &trackAcc{track: *t}
			accs[t.ID] = acc
		}
		acc.observe(s.PtsMs, s.DurMs, s.Size, s.Sync, true)
		return nil
	}, mp4.Options{FS: fs})
	if err != nil {
		return nil, fmt.Errorf("cannot parse: %w", err)
	}
	for _, t := range c.Tracks {
		if accs[t.ID] == nil {
			accs[t.ID] = &trackAcc{track: t}
		}
	}
	return finishAnalyzeReport(&AnalyzeReport{DeclaredDurationMs: headerMs}, c.Tracks, accs), nil
}
