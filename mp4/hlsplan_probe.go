package mp4

import (
	"context"
	"math"
	"slices"
	"sort"

	"github.com/gravity-zero/mkvgo/mkv"
	"github.com/gravity-zero/mkvgo/mkv/reader"
)

// peekHead reads from the first cued cluster until every track has its first
// sample: the first PTS anchors the DTS timeline, and the sample entry is
// built for codecs that derive it from the first frame.
func (p *HLSPlan) peekHead(ctx context.Context) error {
	// Grid probe for laced audio with no DefaultDuration: the reader collapses a
	// lace onto its block timecode, so the plan recovers the stride the same way
	// the full pass does - from the first two distinct block timecodes and the
	// first block's frame count - and the init's total duration matches.
	type gridProbe struct {
		firstTC, frames, secondTC int64
		haveFirst, haveSecond     bool
		single                    bool // the first block held one frame: nothing to derive
	}
	probes := map[*planTrack]*gridProbe{}
	// Leading PTS in decode order, per track: the composition shift is measured
	// over the same bounded prefix the full pass measures it over, so the plan's
	// init carries the same edit list - byte-identical, without ever seeing more
	// than the head of the file.
	needFirst := len(p.tracks)
	needGrid := 0
	for _, pt := range p.tracks {
		mk := &pt.ft.outTrack.mkv
		if mk.Type == mkv.AudioTrack && mk.DefaultDurationNs <= 0 {
			probes[pt] = &gridProbe{}
			needGrid++
		}
	}
	err := p.walkBlocks(ctx, p.offsets[0], -1, false, func(b mkv.Block, pt *planTrack) (bool, error) {
		if pt.firstPtsMs < 0 {
			data, err := pt.ft.outTrack.mkv.DecodePayload(b.Data)
			if err != nil {
				return false, err
			}
			pt.ft.outTrack.learnFrame(data)
			if pt.ft.outTrack.sampleEntry == nil {
				entry, err := pt.ft.outTrack.spec.sampleEntry(&pt.ft.outTrack.mkv, data)
				if err != nil {
					return false, err
				}
				pt.ft.outTrack.sampleEntry = entry
			}
			pt.firstPtsMs = b.Timecode
			needFirst--
		}
		if pr := probes[pt]; pr != nil && !pr.haveSecond && !pr.single {
			switch {
			case !pr.haveFirst:
				pr.firstTC, pr.frames, pr.haveFirst = b.BlockTimecode, 1, true
			case b.BlockTimecode == pr.firstTC:
				pr.frames++
			default:
				pr.secondTC, pr.haveSecond = b.BlockTimecode, true
				needGrid--
			}
		}
		// A lace hands out all its frames in a row: once another track's
		// block follows a probed track's first block, that block is complete.
		// Holding a single frame, it has no collapsed lace to recover a stride
		// from (deriveGridTS needs two or more frames on one timecode, and
		// returns 0 otherwise, in the full pass too): the probe is settled
		// there, instead of waiting for the track's NEXT block - which a
		// source storing that track far from the video keeps hundreds of
		// megabytes on (480 MB on a real 4 GB file).
		for opt, pr := range probes {
			if opt != pt && pr.haveFirst && !pr.haveSecond && !pr.single && pr.frames == 1 {
				pr.single = true
				needGrid--
			}
		}
		return needFirst > 0 || needGrid > 0, nil
	})
	if err != nil {
		return err
	}
	for pt, pr := range probes {
		if !pr.haveSecond {
			if pr.single {
				pt.laceSecondMs, pt.laceFirstFrames = -1, 1
			}
			continue
		}
		pt.gridTS = laceGridTS(pt.ft.outTrack, int(pr.frames)+1, func(i int) int64 {
			if int64(i) < pr.frames {
				return pr.firstTC
			}
			return pr.secondTC
		}, pt.ft.timescale)
		pt.laceSecondMs, pt.laceFirstFrames = pr.secondTC, pr.frames
	}
	return nil
}

// endsOnLateLace reports a track opening on a block of one frame and ending on a lace (lateLace).
func (pt *planTrack) endsOnLateLace(lastFrames int64) bool {
	return pt.gridTS == 0 && pt.laceFirstFrames == 1 && lastFrames > 1
}

// findSecondBlock reads on from the head to pt's second block, which peekHead does not wait for: only a track ending on a late lace needs it.
func (p *HLSPlan) findSecondBlock(ctx context.Context, pt *planTrack) error {
	return p.walkBlocks(ctx, p.offsets[0], -1, true, func(b mkv.Block, of *planTrack) (bool, error) {
		if of == pt && b.BlockTimecode > pt.firstPtsMs {
			pt.laceSecondMs = b.BlockTimecode
			return false, nil
		}
		return true, nil
	})
}

// settleDuration derives a track's last sample duration and total durations from its tail, exactly as fillFragTimingTS does.
func (pt *planTrack) settleDuration(lastPts, prevPts, lastFrames int64) {
	ft := pt.ft
	scale := tsScale(ft.timescale)
	switch {
	case pt.gridTS > 0:
		// Grid-timed audio: the final frame's index recovers its exact
		// slot from the ms timecode (fillFragTimingTS's grid rule).
		pt.lastDurTS = pt.gridTS - shortTail(pt.gridTS, pt.tailLast)
	case pt.gridTS == gridOwn:
		pt.lastDurTS = pt.tailOwn + pt.tailBare*ft.outTrack.ownFirst
	case pt.gridTS == gridSpread:
		pt.lastDurTS = lastBlockSpan(scale(pt.laceSecondMs)-scale(pt.firstPtsMs), pt.laceFirstFrames, lastFrames) // spreadLaced's final lace
	case ft.outTrack.frameDurMs > 0:
		pt.lastDurTS = scale(ft.outTrack.frameDurMs)
	case pt.endsOnLateLace(lastFrames):
		pt.lastDurTS = lastBlockSpan(scale(pt.laceSecondMs)-scale(pt.firstPtsMs), pt.laceFirstFrames, lastFrames)
	case prevPts >= 0 && lastPts > prevPts:
		pt.lastDurTS = scale(lastPts) - scale(prevPts)
	default:
		pt.lastDurTS = 1
	}
	ft.offsetMs = pt.firstPtsMs
	if pt.gridTS > 0 {
		kLast := gridIndex(scale(lastPts)-scale(pt.firstPtsMs), pt.gridTS)
		// A collapsed no-DefaultDuration lace reports the final block's
		// timecode for every frame it holds, so lastPts lands on the block,
		// not its last frame: advance kLast across the block's frames, as
		// the full pass counts them.
		if ft.outTrack.mkv.DefaultDurationNs <= 0 && lastFrames > 1 {
			kLast += lastFrames - 1
		}
		ft.durMediaTS = kLast*pt.gridTS + pt.lastDurTS
	} else if pt.gridTS == gridOwn {
		ft.durMediaTS = ft.outTrack.ownClock(ft.timescale, pt.firstPtsMs).pos(lastPts, pt.tailFirst) + pt.lastDurTS
	} else {
		ft.durMediaTS = scale(lastPts) - scale(pt.firstPtsMs) + pt.lastDurTS
	}
	ft.durMovieMs = ft.durMediaTS
	if ft.timescale != movieTimescale {
		ft.durMovieMs = ft.durMediaTS * int64(movieTimescale) / int64(ft.timescale)
	}
	ft.presentMs = ft.offsetMs + ft.durMovieMs
}

// trackTail is the end of a track as far as its blocks were met: its two largest PTS (-1 when unseen), its last block's
// timecode and frames, the lengths those state (own), how many state none (bare),
// and what its first and last frames state.
type trackTail struct {
	lastPts, prevPts, blockTC, frames, own, bare int64
	first, last                                  ownFrame
}

func newTrackTail() trackTail { return trackTail{lastPts: -1, prevPts: -1, blockTC: -1} }

// meet folds one more block of track t in.
func (e *trackTail) meet(t *mkv.Track, b mkv.Block) {
	switch {
	case b.Timecode > e.lastPts:
		e.prevPts, e.lastPts = e.lastPts, b.Timecode
	case b.Timecode > e.prevPts:
		e.prevPts = b.Timecode
	}
	switch {
	case b.BlockTimecode > e.blockTC:
		e.blockTC, e.frames, e.own, e.bare, e.first = b.BlockTimecode, 1, 0, 0, blockOwn(t, b)
	case b.BlockTimecode == e.blockTC:
		e.frames++
	default:
		return
	}
	if e.last = blockOwn(t, b); e.last.size > 0 {
		e.own += int64(e.last.size)
	} else {
		e.bare++
	}
}

// settleMet derives where the track ends as far as a growing source shows it, for the windows past it (endTS, finalTS).
func (pt *planTrack) settleMet(e trackTail) {
	at, ft := *pt, *pt.ft
	at.ft, at.tailOwn, at.tailBare, at.tailLast, at.tailFirst = &ft, e.own, e.bare, e.last, e.first
	at.settleDuration(e.lastPts, e.prevPts, e.frames)
	pt.metEndTS, pt.metFinalTS = ft.durMediaTS, at.lastDurTS
}

// endTS is the track's end, as far as it is known.
func (pt *planTrack) endTS() int64 {
	if pt.ft.durMediaTS > 0 {
		return pt.ft.durMediaTS
	}
	return pt.metEndTS
}

// finalTS is the duration of the track's final sample, as far as it is known.
func (pt *planTrack) finalTS() int64 {
	if pt.lastDurTS > 0 {
		return pt.lastDurTS
	}
	return pt.metFinalTS
}

// peekTail reads from the last cued cluster to EOF and returns each track's
// two largest PTS (the final sample and its predecessor), -1 when unseen, plus
// the frame count of the final Block (frames sharing the largest block
// timecode). lastFrames lets the grid duration correct a collapsed no-
// DefaultDuration lace, whose frames all report the block timecode as their PTS.
//
// A track absent from that tail ended earlier: it is looked for one segment
// back at a time, header-only, so its final pair is its own, not invented.
func (p *HLSPlan) peekTail(ctx context.Context, off int64) (lastPts, prevPts, lastFrames []int64, err error) {
	tails := make([]trackTail, len(p.tracks))
	missing := make([]bool, len(p.tracks))
	idx := map[*planTrack]int{}
	for i, pt := range p.tracks {
		idx[pt], tails[i], missing[i] = i, newTrackTail(), true
	}
	fold := func(b mkv.Block, pt *planTrack) (bool, error) {
		if i := idx[pt]; missing[i] {
			tails[i].meet(&pt.ft.outTrack.mkv, b)
		}
		return true, nil
	}
	if err = p.walkBlocks(ctx, off, -1, true, fold); err != nil {
		return nil, nil, nil, err
	}
	starts := append([]int64(nil), p.offsets...)
	if n := len(starts); n == 0 || starts[n-1] < off {
		starts = append(starts, off)
	}
	pairSteps := 4 // how many segments further back a track's last sample but one is looked for
	for k := len(starts) - 2; k >= 0; k-- {
		absent := false
		for i := range missing {
			missing[i] = tails[i].lastPts < 0 || tails[i].prevPts < 0 && pairSteps > 0
			absent = absent || missing[i]
		}
		if !absent {
			break
		}
		if !slices.ContainsFunc(tails, func(t trackTail) bool { return t.lastPts < 0 }) {
			pairSteps--
		}
		if err = p.walkBlocks(ctx, starts[k], starts[k+1], true, fold); err != nil {
			return nil, nil, nil, err
		}
	}
	for i, t := range tails {
		lastPts, prevPts, lastFrames = append(lastPts, t.lastPts), append(prevPts, t.prevPts), append(lastFrames, t.frames)
		p.tracks[i].tailOwn, p.tracks[i].tailBare, p.tracks[i].tailLast, p.tracks[i].tailFirst = t.own, t.bare, t.last, t.first
	}
	return lastPts, prevPts, lastFrames, nil
}

// walkBlocks runs fn over the media-track blocks from the cluster at off until fn returns false,
// a block at or past end (when end > 0) or the stream ends; headerOnly hands fn timecodes and sizes, never payloads.
func (p *HLSPlan) walkBlocks(ctx context.Context, off, end int64, headerOnly bool, fn func(mkv.Block, *planTrack) (bool, error)) error {
	return p.walkBlocksPos(ctx, off, end, headerOnly, func(b mkv.Block, pt *planTrack, _ reader.BlockPos) (bool, error) { return fn(b, pt) })
}

// walkBlocksPos is walkBlocks handing fn each block's position as well.
func (p *HLSPlan) walkBlocksPos(ctx context.Context, off, end int64, headerOnly bool, fn func(mkv.Block, *planTrack, reader.BlockPos) (bool, error)) error {
	src, err := p.openSource(ctx)
	if err != nil {
		return err
	}
	defer src.Close()
	// Unbounded, the walk runs until fn has seen enough: up to the next window's cluster, or the end past the last.
	to := end
	if to < 0 {
		to = math.MaxInt64
		if i := sort.Search(len(p.offsets), func(k int) bool { return p.offsets[k] > off }); i < len(p.offsets) {
			to = p.offsets[i] + windowPeekBytes
		}
	}
	p.hintRemote(src, off, to)
	br, err := p.blockReaderAt(src, off)
	if err != nil {
		return err
	}
	defer p.countWalk(&br)()
	br.SetTrackDefaultDurations(p.trackDurs)
	br.SetHeaderOnly(headerOnly)
	routing := make(map[uint64]*planTrack, len(p.tracks))
	for _, pt := range p.tracks {
		routing[pt.ft.outTrack.mkv.ID] = pt
	}
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		b, err := br.Next()
		if p.walkEnd(err) { // clean end, incl. a truncated/over-declared tail
			return nil
		}
		if err != nil {
			return errf("read block: %w", err)
		}
		if end > 0 && br.Pos().Off >= end {
			return nil
		}
		pt, ok := routing[b.TrackNumber]
		if !ok {
			continue
		}
		more, err := fn(b, pt, br.Pos())
		if err != nil {
			return err
		}
		if !more {
			return nil
		}
	}
}

// walkVideoHeadersOnly walks the video track's blocks from the presentation
// start to EOF, structure only: SetHeaderOnly skips the payload of every
// (real-world universal) unlaced block instead of reading it, and KeepTracks
// seek-skips every other track's blocks entirely - so the cost is bounded by
// the video track's block-header count, never by any payload bytes.
func (p *HLSPlan) walkVideoHeadersOnly(ctx context.Context, fn func(mkv.Block) (bool, error)) error {
	vid := p.tracks[p.videoIndex()].ft.outTrack.mkv.ID
	src, err := p.openSource(ctx)
	if err != nil {
		return err
	}
	defer src.Close()
	br, err := p.blockReaderAt(src, p.offsets[0])
	if err != nil {
		return err
	}
	defer p.countWalk(&br)()
	br.SetTrackDefaultDurations(p.trackDurs)
	br.KeepTracks(vid)
	br.SetHeaderOnly(p.tracks[p.videoIndex()].ft.outTrack.mkv.Compression.Verbatim()) // a compressed frame's size is its inflated one
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		b, err := br.Next()
		if p.walkEnd(err) { // clean end, incl. a truncated/over-declared tail
			return nil
		}
		if err != nil {
			return errf("read block: %w", err)
		}
		more, err := fn(b)
		if err != nil {
			return err
		}
		if !more {
			return nil
		}
	}
}

// synthesizeVideoCues is Options.SynthesizeIndex's one-time walk: the cue
// points a healthy index would carry - one per cluster holding a video
// keyframe, at the keyframe's stored timecode - built in memory from a
// structure-only pass (KeepTracks + SetHeaderOnly: block headers, never
// payload bytes). The cost is the walk a persistent repair would pay anyway,
// but nothing is written: the only road to seekable on-demand playback for a
// source on a read-only mount. A structurally broken cluster stream still
// refuses (repair or salvage first). A damaged region is passed over as the window walks pass over it
// (Options.DamageBytes): the cue points go on past it, where the synthesis stopped at the first one and left the
// last window to run over the rest of the file.
func (p *HLSPlan) synthesizeVideoCues(ctx context.Context, srcPath string, fs *mkv.FS, c *mkv.Container, vidID uint64, trackDurs map[uint64]int64) ([]mkv.CuePoint, error) {
	src, err := fs.DoOpen(srcPath)
	if err != nil {
		return nil, err
	}
	defer src.Close()
	br, err := reader.NewBlockReader(src, c.Info.TimecodeScale)
	if err != nil {
		return nil, errf("synthesize index: %w", err)
	}
	br.SetTrackDefaultDurations(trackDurs)
	br.KeepTracks(vidID)
	br.SetHeaderOnly(true)
	p.tolerateDamage(br)
	defer p.noteSkipped(br)
	var cues []mkv.CuePoint
	lastCluster := int64(-1)
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		b, err := br.Next()
		if p.walkEnd(err) {
			return cues, nil
		}
		if err != nil {
			return nil, errf("synthesize index: %w (repair the source first with a resyncing reindex)", err)
		}
		if !b.Keyframe {
			continue
		}
		off := br.ClusterOffset()
		if off == lastCluster {
			continue // one cue per cluster, like real muxers write
		}
		lastCluster = off
		cues = append(cues, mkv.CuePoint{
			TimeMs:     b.BlockTimecode,
			Track:      vidID,
			ClusterPos: off - c.SegmentStart,
		})
	}
}

// probeCompositionShift measures the video track's composition shift - what the
// trun's offsets are pushed up by, and the init's edit list takes back out - from
// the opening frames alone, HEADER-ONLY: block headers carry the timecodes and the
// keyframe flag, and no sample byte is read. The full pass measures the same shift
// over the same prefix of the same track (compositionShiftTS), so the two inits
// stay byte-identical while this one costs compositionPrefix headers, not a GOP
// of video.
func (p *HLSPlan) probeCompositionShift(ctx context.Context) error {
	pt := p.tracks[p.videoIndex()]
	var (
		pts  []int64
		sync []bool
	)
	err := p.walkVideoHeadersOnly(ctx, func(b mkv.Block) (bool, error) {
		pts = append(pts, b.Timecode)
		sync = append(sync, b.Keyframe)
		return len(pts) < compositionPrefix, nil
	})
	if err != nil {
		return err
	}
	scale := tsScale(pt.ft.timescale)
	ts := make([]int64, len(pts))
	for i, ms := range pts {
		ts[i] = scale(ms)
	}
	if !p.opts.SignedCompositionOffsets {
		pt.ft.ctsShiftTS = compositionShiftTS(ts, sync, declaredReorderDepth(&pt.ft.outTrack.mkv))
	}
	p.opensOnKeyframe = len(sync) > 0 && sync[0]
	return nil
}
