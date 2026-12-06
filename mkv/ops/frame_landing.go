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

// ErrNoFrameAtOrAfter is returned (errors.Is) by FirstVideoFrameAtOrAfter when the video holds no frame at or
// after the instant asked for: the instant is past its last frame.
var ErrNoFrameAtOrAfter = errors.New("no video frame at or after that time")

// landingReorderFrames is how many video frames past the first one found at or after the instant are read for an
// earlier one: a frame shown before another but stored after it sits within the decoder's picture buffer, 16
// frames at most in H.264 and HEVC.
const landingReorderFrames = 16

// VideoFrameTime is a video frame's presentation time as the file stores it, with the track it belongs to and
// the frame rate that track declares (0 when it declares none).
type VideoFrameTime struct {
	TrackID   uint64  `json:"track_id"`
	PtsMs     int64   `json:"pts_ms"`
	FrameRate float64 `json:"frame_rate,omitempty"`
}

// FirstVideoFrameAtOrAfter returns the earliest frame of the first video track presented at or after atMs: the
// frame an accurate seek to atMs keeps. The minimum is taken in presentation order, so with B-frames it is not
// the first block the file stores at or after atMs.
//
// On a Matroska/WebM the read is bounded: the head and the Cues, then the block headers from the cued video
// keyframe at or before atMs to landingReorderFrames video frames past the first one at or after it; no payload
// is read. On an MP4/MOV the answer comes from the sample tables. The time is the stored one, milliseconds on
// both.
//
// It fails with ErrNoKeyframeIndex on a Matroska without Cues, ErrNoVideo on a file without a video track and
// ErrNoFrameAtOrAfter when atMs is past the last frame.
func FirstVideoFrameAtOrAfter(ctx context.Context, path string, atMs int64, opts ...mkv.Options) (*VideoFrameTime, error) {
	if err := oneopt.Check(opts); err != nil {
		return nil, err
	}
	isMP4, fs, err := opensLikeMP4(ctx, path, mkv.FSFrom(opts))
	if err != nil {
		return nil, err
	}
	if isMP4 {
		return firstVideoFrameMP4(ctx, path, atMs, fs)
	}
	c, err := reader.OpenMetaWithFS(ctx, path, fs, reader.WithCues())
	if err != nil {
		return nil, err
	}
	video := firstVideoTrack(c)
	if video == nil {
		return nil, fmt.Errorf("%s: %w", shown.Path(path), ErrNoVideo)
	}
	cues := videoCues(c, video.ID)
	if len(cues) == 0 {
		return nil, fmt.Errorf("%s: %w (the frame is looked for from the Cues)", shown.Path(path), ErrNoKeyframeIndex)
	}
	cue := cues[0]
	for _, cu := range cues {
		if cu.TimeMs > atMs {
			break
		}
		cue = cu
	}

	src, err := fs.DoOpen(path)
	if err != nil {
		return nil, err
	}
	defer src.Close()
	br, err := reader.NewBlockReaderAt(src, c.Info.TimecodeScale, c.SegmentStart+cue.ClusterPos)
	if err != nil {
		return nil, err
	}
	br.SetKnownTracks(c.Tracks)
	br.KeepTracks(video.ID)
	br.SetHeaderOnly(true)

	best, found, past := int64(0), false, 0
	for past < landingReorderFrames {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		b, err := br.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("read block: %w", err)
		}
		if found {
			past++
		}
		if b.Timecode >= atMs && (!found || b.Timecode < best) {
			best, found = b.Timecode, true
		}
	}
	if !found {
		return nil, fmt.Errorf("%s: %w (%d ms)", shown.Path(path), ErrNoFrameAtOrAfter, atMs)
	}
	return videoFrameTime(video, best), nil
}

// firstVideoFrameMP4 is FirstVideoFrameAtOrAfter on an MP4/MOV, from the sample tables.
func firstVideoFrameMP4(ctx context.Context, path string, atMs int64, fs *mkv.FS) (*VideoFrameTime, error) {
	var video *mkv.Track
	best, found := int64(0), false
	_, _, err := mp4.ForEachSample(ctx, path, func(t *mkv.Track, s mp4.Sample) error {
		if t.Type != mkv.VideoTrack || (video != nil && t.ID != video.ID) {
			return nil
		}
		video = t
		if s.PtsMs >= atMs && (!found || s.PtsMs < best) {
			best, found = s.PtsMs, true
		}
		return nil
	}, mp4.Options{FS: fs})
	if err != nil {
		return nil, err
	}
	if video == nil {
		return nil, fmt.Errorf("%s: %w", shown.Path(path), ErrNoVideo)
	}
	if !found {
		return nil, fmt.Errorf("%s: %w (%d ms)", shown.Path(path), ErrNoFrameAtOrAfter, atMs)
	}
	return videoFrameTime(video, best), nil
}

func videoFrameTime(t *mkv.Track, ptsMs int64) *VideoFrameTime {
	ft := &VideoFrameTime{TrackID: t.ID, PtsMs: ptsMs}
	if t.FrameRate != nil {
		ft.FrameRate = *t.FrameRate
	}
	return ft
}
