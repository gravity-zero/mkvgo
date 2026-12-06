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

// reorderMeasureFrames is how many frames from the start of the video the depth is measured on when nothing
// declares it.
const reorderMeasureFrames = 64

// VideoReorder is how deep a video track reorders its frames: Depth frames at most precede a frame in the file
// and follow it on screen. Declared says the stream states it (its parameter sets, in the configuration record
// or in its first keyframe); otherwise Depth is what the first MeasuredFrames frames show, a depth the rest of
// the stream may exceed.
type VideoReorder struct {
	TrackID        uint64 `json:"track_id"`
	Depth          int    `json:"depth"`
	Declared       bool   `json:"declared"`
	MeasuredFrames int    `json:"measured_frames,omitempty"`
}

// VideoReorderDepth returns the frame reordering depth of the first video track of a Matroska/WebM or an
// MP4/MOV. The depth the H.264 or HEVC parameter sets declare is returned as it is (mp4.ReorderDepth), from the
// head alone. When the configuration record states none, a Matroska's first keyframe is read for parameter sets
// carried in the stream; when nothing declares a depth, it is measured on the stored order and the presentation
// times of the first reorderMeasureFrames frames, no payload read. It fails with ErrNoVideo on a file without a
// video track.
func VideoReorderDepth(ctx context.Context, path string, opts ...mkv.Options) (*VideoReorder, error) {
	if err := oneopt.Check(opts); err != nil {
		return nil, err
	}
	isMP4, fs, err := opensLikeMP4(ctx, path, mkv.FSFrom(opts))
	if err != nil {
		return nil, err
	}
	if isMP4 {
		return videoReorderMP4(ctx, path, fs)
	}
	c, err := reader.OpenMetaWithFS(ctx, path, fs)
	if err != nil {
		return nil, err
	}
	video := firstVideoTrack(c)
	if video == nil {
		return nil, fmt.Errorf("%s: %w", shown.Path(path), ErrNoVideo)
	}
	if depth, declared := mp4.ReorderDepth(video); declared {
		return &VideoReorder{TrackID: video.ID, Depth: depth, Declared: true}, nil
	}

	src, err := fs.DoOpen(path)
	if err != nil {
		return nil, err
	}
	defer src.Close()
	br, err := reader.NewBlockReader(src, c.Info.TimecodeScale)
	if err != nil {
		return nil, err
	}
	br.SetKnownTracks(c.Tracks)
	br.KeepTracks(video.ID)
	// Payloads are read up to the first keyframe, where a stream that carries its parameter sets holds them.
	inBand := video.Codec == "hevc" || video.Codec == "h264"
	br.SetHeaderOnly(!inBand)
	var pts []int64
	for len(pts) < reorderMeasureFrames {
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
		if inBand && b.Keyframe {
			if depth, declared := mp4.ReorderDepthInBand(video, b.Data); declared {
				return &VideoReorder{TrackID: video.ID, Depth: depth, Declared: true}, nil
			}
			inBand = false
			br.SetHeaderOnly(true)
		}
		pts = append(pts, b.Timecode)
	}
	return &VideoReorder{TrackID: video.ID, Depth: measuredReorderDepth(pts), MeasuredFrames: len(pts)}, nil
}

var errReorderMeasured = errors.New("enough frames")

// videoReorderMP4 is VideoReorderDepth on an MP4/MOV: the declared depth, else the one its sample tables show.
func videoReorderMP4(ctx context.Context, path string, fs *mkv.FS) (*VideoReorder, error) {
	var video *mkv.Track
	var pts []int64
	_, _, err := mp4.ForEachSample(ctx, path, func(t *mkv.Track, s mp4.Sample) error {
		if t.Type != mkv.VideoTrack || (video != nil && t.ID != video.ID) {
			return nil
		}
		if video == nil {
			video = t
			if _, declared := mp4.ReorderDepth(t); declared {
				return errReorderMeasured
			}
		}
		pts = append(pts, s.PtsMs)
		if len(pts) >= reorderMeasureFrames {
			return errReorderMeasured
		}
		return nil
	}, mp4.Options{FS: fs})
	if err != nil && !errors.Is(err, errReorderMeasured) {
		return nil, err
	}
	if video == nil {
		return nil, fmt.Errorf("%s: %w", shown.Path(path), ErrNoVideo)
	}
	if depth, declared := mp4.ReorderDepth(video); declared {
		return &VideoReorder{TrackID: video.ID, Depth: depth, Declared: true}, nil
	}
	return &VideoReorder{TrackID: video.ID, Depth: measuredReorderDepth(pts), MeasuredFrames: len(pts)}, nil
}

// measuredReorderDepth is the most frames that precede a frame in pts, which is in stored order, and are
// presented after it.
func measuredReorderDepth(pts []int64) int {
	depth := 0
	for i, at := range pts {
		later := 0
		for _, before := range pts[:i] {
			if before > at {
				later++
			}
		}
		depth = max(depth, later)
	}
	return depth
}
