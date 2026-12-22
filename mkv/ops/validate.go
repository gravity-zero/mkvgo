package ops

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"maps"
	"slices"

	"github.com/gravity-zero/mkvgo/ebml"
	"github.com/gravity-zero/mkvgo/internal/oneopt"
	"github.com/gravity-zero/mkvgo/mkv"
	"github.com/gravity-zero/mkvgo/mkv/reader"
)

// Validate checks the file at path against what players rely on - header, tracks, index, timestamps - and lists
// the issues found, each with a severity and a stable code.
func Validate(ctx context.Context, path string, opts ...mkv.Options) ([]mkv.Issue, error) {
	if err := oneopt.Check(opts); err != nil {
		return nil, err
	}
	fs := mkv.FSFrom(opts)
	var issues []mkv.Issue

	stat, err := fs.DoStat(path)
	if err != nil {
		return nil, err
	}

	c, err := reader.OpenWithFS(ctx, path, fs, reader.WithoutAttachmentData())
	if err != nil {
		return nil, fmt.Errorf("cannot parse: %w", err)
	}

	if c.Info.TimecodeScale == 0 {
		issues = append(issues, mkv.Issue{Severity: mkv.SeverityError, Code: "no-timecodescale", Message: "missing TimecodeScale"})
	}
	if c.Info.Duration == 0 && c.DurationMs == 0 {
		issues = append(issues, mkv.Issue{Severity: mkv.SeverityWarning, Code: "no-duration", Message: "no duration set"})
	}
	if c.Info.MuxingApp == "" {
		issues = append(issues, mkv.Issue{Severity: mkv.SeverityWarning, Code: "no-muxing-app", Message: "missing MuxingApp"})
	}
	if c.Info.WritingApp == "" {
		issues = append(issues, mkv.Issue{Severity: mkv.SeverityWarning, Code: "no-writing-app", Message: "missing WritingApp"})
	}

	if len(c.Tracks) == 0 {
		issues = append(issues, mkv.Issue{Severity: mkv.SeverityError, Code: "no-tracks", Message: "no tracks"})
	}
	if c.ResyncedBytes > 0 {
		issues = append(issues, mkv.Issue{Severity: mkv.SeverityWarning, Code: "undecodable-bytes",
			Message: fmt.Sprintf("%d undecodable byte(s) between elements were skipped to read the file (padding or damage; a reader that does not resynchronize stops there - `mkvgo reindex --resync` rewrites the file without them)", c.ResyncedBytes)})
	}

	if c.PaddingBytes > 0 {
		issues = append(issues, mkv.Issue{Severity: mkv.SeverityWarning, Code: "null-padding",
			Message: fmt.Sprintf("%d null byte(s) between elements, left by an element that declares fewer bytes than it holds: no media is lost, but a reader that resynchronizes there can misread the file (`mkvgo reindex-inplace` grows the Void they follow over them, `mkvgo reindex` rewrites the file without them)", c.PaddingBytes)})
	}

	if c.DocTypeReadVersion > 4 {
		issues = append(issues, mkv.Issue{Severity: mkv.SeverityWarning, Code: "doctype-read-version",
			Message: fmt.Sprintf("the file asks for a reader of DocType version %d, and mkvgo knows Matroska up to version 4: what it reads may be incomplete", c.DocTypeReadVersion)})
	}

	hasVideo := false
	trackIDs := map[uint64]bool{}
	for _, t := range c.Tracks {
		if trackIDs[t.ID] {
			issues = append(issues, mkv.Issue{Severity: mkv.SeverityError, Code: "duplicate-track-id", Track: t.ID, Message: fmt.Sprintf("duplicate track ID %d", t.ID)})
		}
		trackIDs[t.ID] = true

		if t.Type == mkv.VideoTrack {
			hasVideo = true
		}
		if t.Codec == "" {
			issues = append(issues, mkv.Issue{Severity: mkv.SeverityError, Code: "track-no-codec", Track: t.ID, Message: fmt.Sprintf("track %d: no codec", t.ID)})
		}
		// The declaration is what a player trusts: a file that says webm and
		// carries a codec outside the WebM profile is one such a player may
		// refuse, and a prober reporting the demuxer family will not see it.
		if t.Codec != "" && c.IsWebM() && !mkv.IsWebMCodec(t.Codec) {
			issues = append(issues, mkv.Issue{Severity: mkv.SeverityWarning, Code: "webm-codec-off-profile", Track: t.ID, Message: fmt.Sprintf("track %d: codec %s is outside the WebM profile the file declares (DocType webm)", t.ID, t.Codec)})
		}
		if t.Type == mkv.VideoTrack && (t.Width == nil || t.Height == nil) {
			issues = append(issues, mkv.Issue{Severity: mkv.SeverityWarning, Code: "video-no-dimensions", Track: t.ID, Message: fmt.Sprintf("track %d: video without dimensions", t.ID)})
		}
		if t.Type == mkv.VideoTrack && len(t.CodecPrivate) == 0 {
			issues = append(issues, mkv.Issue{Severity: mkv.SeverityWarning, Code: "video-no-codecprivate", Track: t.ID, Message: fmt.Sprintf("track %d: video without CodecPrivate", t.ID)})
		}
		if t.Type == mkv.AudioTrack && t.SampleRate == nil {
			issues = append(issues, mkv.Issue{Severity: mkv.SeverityWarning, Code: "audio-no-samplerate", Track: t.ID, Message: fmt.Sprintf("track %d: audio without a usable sample rate", t.ID)})
		}
		if s := timestampScale(&t); s != 1 {
			issues = append(issues, mkv.Issue{Severity: mkv.SeverityWarning, Code: "track-timestamp-scale", Track: t.ID,
				Message: fmt.Sprintf("track %d: its TrackTimestampScale of %g is not applied to its times (few players do): it may play out of step with the other tracks", t.ID, s)})
		}
		if t.Language == "" {
			issues = append(issues, mkv.Issue{Severity: mkv.SeverityWarning, Code: "track-no-language", Track: t.ID, Message: fmt.Sprintf("track %d: no language set", t.ID)})
		}
	}
	if !hasVideo {
		issues = append(issues, mkv.Issue{Severity: mkv.SeverityWarning, Code: "no-video-track", Message: "no video track"})
	}

	f, err := fs.DoOpen(path)
	if err != nil {
		return issues, nil
	}
	defer f.Close()

	br, err := reader.NewBlockReader(f, c.Info.TimecodeScale)
	if err != nil {
		issues = append(issues, mkv.Issue{Severity: mkv.SeverityError, Code: "clusters-unreadable", Message: fmt.Sprintf("cannot read clusters: %v", err)})
		return issues, nil
	}

	videoIDs := map[uint64]bool{}
	textIDs := map[uint64]bool{}
	for _, t := range c.Tracks {
		if t.Type == mkv.VideoTrack {
			videoIDs[t.ID] = true
		}
		if t.Type == mkv.SubtitleTrack {
			textIDs[t.ID] = true
		}
	}

	blockCounts := map[uint64]int{}
	videoKfPts := map[int64]bool{} // video keyframe times, to audit the Cues against
	var lastTC int64
	var blockTotal, subNoDuration int
	var hasKeyframe bool
	walked := true    // the walk reached the end of the clusters
	var brokeAt int64 // where it stopped otherwise: the cluster holding the break
	for {
		if ctx.Err() != nil {
			return issues, ctx.Err()
		}
		blk, err := br.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			issues = append(issues, mkv.Issue{Severity: mkv.SeverityError, Code: "cluster-read-error", Message: fmt.Sprintf("cluster read error at block %d: %v", blockTotal, err)})
			walked, brokeAt = false, br.ClusterOffset()-c.SegmentStart
			break
		}
		blockCounts[blk.TrackNumber]++
		blockTotal++
		if blk.Keyframe {
			hasKeyframe = true
			if videoIDs[blk.TrackNumber] {
				videoKfPts[blk.Timecode] = true
				// The same keyframe as a cue time that has been through the
				// millisecond API. Identical to the line above under the 1 ms
				// default; under any other timebase it is what a rebuilt index
				// legitimately holds. Both are fresh, neither is stale.
				videoKfPts[cueTimeRoundTripMs(blk.Timecode, c.Info.TimecodeScale)] = true
			}
		}
		if textIDs[blk.TrackNumber] && blk.Duration == 0 {
			subNoDuration++
		}
		if blk.Timecode < lastTC-1000 {
			issues = append(issues, mkv.Issue{Severity: mkv.SeverityWarning, Code: "timecode-backwards", Message: fmt.Sprintf("timecode went backwards: %dms → %dms at block %d", lastTC, blk.Timecode, blockTotal)})
		}
		lastTC = blk.Timecode
	}

	if blockTotal == 0 && stat.Size() > 1024 {
		issues = append(issues, mkv.Issue{Severity: mkv.SeverityWarning, Code: "no-blocks", Message: "no blocks found (metadata-only file?)"})
	}
	if !hasKeyframe && blockTotal > 0 {
		issues = append(issues, mkv.Issue{Severity: mkv.SeverityWarning, Code: "no-keyframes", Message: "no keyframes found"})
	}

	undeclared := br.UndeclaredBlocks()
	for _, id := range slices.Sorted(maps.Keys(undeclared)) {
		issues = append(issues, mkv.Issue{Severity: mkv.SeverityWarning, Code: "blocks-undeclared-track", Track: id,
			Message: fmt.Sprintf("%d block(s) name track %d, which the file does not declare - no reader delivers them", undeclared[id], id)})
	}

	for _, t := range c.Tracks {
		if blockCounts[t.ID] == 0 && blockTotal > 0 {
			issues = append(issues, mkv.Issue{Severity: mkv.SeverityWarning, Code: "track-no-blocks", Track: t.ID, Message: fmt.Sprintf("track %d (%s): no blocks", t.ID, t.Type)})
		}
	}

	// Streaming readiness - what seeking, `hls-segment` and `extract-frame`
	// rely on: a Cues index keyed on real video keyframes.
	switch {
	case blockTotal == 0:
	case len(c.Cues) == 0:
		issues = append(issues, mkv.Issue{Severity: mkv.SeverityWarning, Code: "no-cues",
			Message: "no Cues index - seeking, on-demand HLS and keyframe extraction need one (run `mkvgo reindex`)"})
	case len(videoIDs) > 0:
		misKeyed, videoKeyed, videoCues, stale, pastEnd, corrupt := 0, 0, 0, 0, 0, 0
		cut := c.SegmentEnd > stat.Size() // the Segment declares more than the file holds
		for _, cue := range c.Cues {
			if videoIDs[cue.Track] {
				videoKeyed++
			}
			switch {
			case !videoIDs[cue.Track]:
				misKeyed++
			case c.SegmentStart+cue.ClusterPos >= stat.Size() && cut:
				pastEnd++ // a cluster the file does not hold: it was cut, the index is not stale
			case c.SegmentStart+cue.ClusterPos >= stat.Size():
				corrupt++ // past the end of a file that holds its whole Segment: the index is wrong, not the file
			default:
				videoCues++
				// A cue at or behind the point a broken walk stopped at is
				// unjudged, not stale: the keyframes there were never seen. The
				// read error above already names the break.
				unseen := !walked && (cue.ClusterPos >= brokeAt || cue.TimeMs > lastTC)
				if !videoKfPts[cue.TimeMs] && !unseen {
					stale++
				}
			}
		}
		// A cue on a non-video track is INERT: the keyframe index is built from
		// the video-keyed cues and drops the rest, so seeking never lands on it.
		// It only breaks the file when it is all there is - an index with no
		// video cue cannot seek video at all. Plenty of real muxers cue every
		// track, which leaves an index that is mostly non-video and seeks fine:
		// that is bloat (a reindex slims it), not a defect.
		switch {
		case misKeyed > 0 && videoKeyed == 0:
			issues = append(issues, mkv.Issue{Severity: mkv.SeverityError, Code: "cues-non-video",
				Message: fmt.Sprintf("all %d cue points reference a non-video track - no video cue to seek to, every seek lands mid-GOP (rewrite with `mkvgo reindex`)", misKeyed)})
		case misKeyed > 0:
			issues = append(issues, mkv.Issue{Severity: mkv.SeverityWarning, Code: "cues-non-video",
				Message: fmt.Sprintf("%d/%d cue points reference a non-video track - inert for seeking (the %d video cues serve it), index bloat only (slim it with `mkvgo reindex`)", misKeyed, len(c.Cues), videoCues)})
		}
		if pastEnd > 0 {
			issues = append(issues, mkv.Issue{Severity: mkv.SeverityWarning, Code: "cues-past-end",
				Message: fmt.Sprintf("%d/%d cue points name clusters past the end of the file - the file is cut short (re-download the source; `mkvgo salvage` keeps the playable prefix meanwhile)", pastEnd, len(c.Cues))})
		}
		if corrupt > 0 {
			issues = append(issues, mkv.Issue{Severity: mkv.SeverityWarning, Code: "cues-stale",
				Message: fmt.Sprintf("%d/%d cue points name positions past the end of a file that holds its whole Segment - a corrupt cue index (rewrite with `mkvgo reindex`)", corrupt, len(c.Cues))})
		}
		if stale > 0 {
			issues = append(issues, mkv.Issue{Severity: mkv.SeverityWarning, Code: "cues-stale",
				Message: fmt.Sprintf("%d/%d cue times match no video keyframe - stale or rounded cue index (rewrite with `mkvgo reindex`)", stale, len(c.Cues))})
		}
	}
	if subNoDuration > 0 {
		issues = append(issues, mkv.Issue{Severity: mkv.SeverityWarning, Code: "subs-no-blockduration",
			Message: fmt.Sprintf("%d subtitle blocks carry no BlockDuration - cue end times are lost (readers fall back to guesses)", subNoDuration)})
	}
	for _, t := range c.Tracks {
		if t.Type == mkv.VideoTrack && t.FrameRate == nil && blockCounts[t.ID] > 0 {
			issues = append(issues, mkv.Issue{Severity: mkv.SeverityWarning, Code: "video-no-defaultduration", Track: t.ID,
				Message: fmt.Sprintf("track %d: video without DefaultDuration - frame rate and last-sample durations must be guessed downstream", t.ID)})
		}
		if t.Type == mkv.AudioTrack && t.Codec == "aac" && len(t.CodecPrivate) == 0 {
			issues = append(issues, mkv.Issue{Severity: mkv.SeverityWarning, Code: "aac-no-asc", Track: t.ID,
				Message: fmt.Sprintf("track %d: AAC without an AudioSpecificConfig (CodecPrivate) - remuxing to MP4/HLS needs it", t.ID)})
		}
	}
	for _, a := range c.Attachments {
		if a.MIMEType == "" {
			issues = append(issues, mkv.Issue{Severity: mkv.SeverityWarning, Code: "attachment-no-mime",
				Message: fmt.Sprintf("attachment %d (%s): no MIME type", a.ID, a.Name)})
		}
	}
	for i := range issues {
		issues[i].Message = adviseResync(c, issues[i].Message)
	}

	return issues, nil
}

// timestampScale is the TrackTimestampScale t states, 1 (the default) when it states none or an unreadable one.
func timestampScale(t *mkv.Track) float64 {
	for _, el := range t.Unmodeled {
		if el.Parent == mkv.IDTrackEntry && el.ID == mkv.IDTrackTimestampScale {
			if s, err := ebml.ReadFloat(bytes.NewReader(el.Data), int64(len(el.Data))); err == nil && s > 0 {
				return s
			}
		}
	}
	return 1
}
