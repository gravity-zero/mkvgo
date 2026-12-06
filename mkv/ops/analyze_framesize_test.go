package ops

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/gravity-zero/mkvgo/mkv"
	"github.com/gravity-zero/mkvgo/mp4"
)

// audioSizedMKV is a video track and an audio track whose frames have the sizes given, 32 ms apart.
func audioSizedMKV(t *testing.T, dir, name string, sizes []int) string {
	t.Helper()
	video := videoTrack(1)
	video.CodecPrivate = []byte{1, 100, 0, 31, 0xFF, 0xE1, 0, 4, 0x67, 100, 0, 31, 1, 0, 2, 0x68, 0xEF}
	audio := audioTrack(2)
	audio.CodecPrivate = []byte{0x11, 0x90}
	blocks := []mkv.Block{{TrackNumber: 1, Timecode: 0, Keyframe: true, Data: []byte{0, 0, 0, 2, 0x65, 0x88}}}
	for i, n := range sizes {
		blocks = append(blocks, mkv.Block{TrackNumber: 2, Timecode: int64(i) * 32, Keyframe: true, Data: make([]byte, n)})
	}
	return buildMinimalMKV(t, dir, name, []mkv.Track{video, audio}, blocks, int64(len(sizes))*32)
}

func statsOf(t *testing.T, path string, track uint64) TrackStats {
	t.Helper()
	r, err := Analyze(context.Background(), path)
	mustNil(t, err)
	for _, ts := range r.Tracks {
		if ts.TrackID == track {
			return ts
		}
	}
	t.Fatalf("no stats for track %d", track)
	return TrackStats{}
}

// TestAnalyzeAudioFrameSizes: an audio track's frame sizes are summarised - the smallest, the largest, how many
// distinct, how many frames differ from the one before and where the first does - on Matroska and on MP4; a
// constant-size track reads as one size with no change, and a video track carries none of it.
func TestAnalyzeAudioFrameSizes(t *testing.T) {
	dir := t.TempDir()
	constant := audioSizedMKV(t, dir, "constant.mkv", []int{768, 768, 768, 768, 768, 768})
	spliced := audioSizedMKV(t, dir, "spliced.mkv", []int{768, 768, 768, 640, 640, 768})

	for _, form := range []string{"mkv", "mp4"} {
		t.Run(form, func(t *testing.T) {
			c, s := constant, spliced
			if form == "mp4" {
				c, s = filepath.Join(dir, "constant.mp4"), filepath.Join(dir, "spliced.mp4")
				mustNil(t, mp4.RemuxToMP4(context.Background(), constant, c))
				mustNil(t, mp4.RemuxToMP4(context.Background(), spliced, s))
			}
			got := statsOf(t, c, 2)
			if got.MinFrameBytes != 768 || got.MaxFrameBytes != 768 || got.DistinctFrameSizes != 1 || got.FrameSizeChanges != 0 || got.FirstFrameSizeChangeMs != 0 {
				t.Fatalf("constant: %+v", got)
			}
			got = statsOf(t, s, 2)
			if got.MinFrameBytes != 640 || got.MaxFrameBytes != 768 || got.DistinctFrameSizes != 2 || got.FrameSizeChanges != 2 || got.FirstFrameSizeChangeMs != 96 {
				t.Fatalf("spliced: min %d max %d distinct %d changes %d first at %d ms, want 640 768 2 2 96",
					got.MinFrameBytes, got.MaxFrameBytes, got.DistinctFrameSizes, got.FrameSizeChanges, got.FirstFrameSizeChangeMs)
			}
			if v := statsOf(t, s, 1); v.MinFrameBytes != 0 || v.MaxFrameBytes != 0 || v.DistinctFrameSizes != 0 || v.FrameSizeChanges != 0 {
				t.Fatalf("video track carries audio frame sizes: %+v", v)
			}
		})
	}
}

// TestAnalyzeAudioFrameSizesCountLacedFrames: the sizes are those of the frames, lacing expanded, as Frames is.
func TestAnalyzeAudioFrameSizesCountLacedFrames(t *testing.T) {
	got := statsOf(t, buildLacedAudioMKV(t, t.TempDir(), "laced.mkv"), 1)
	if got.Frames != 8 || got.MinFrameBytes != 2 || got.MaxFrameBytes != 2 || got.DistinctFrameSizes != 1 || got.FrameSizeChanges != 0 {
		t.Fatalf("laced: %+v", got)
	}
}

// TestAnalyzeAudioFrameSizesDistinctIsCapped: past the cap the count says "more than the cap", it does not grow
// with the track.
func TestAnalyzeAudioFrameSizesDistinctIsCapped(t *testing.T) {
	sizes := make([]int, frameSizeHistogramCap+40)
	for i := range sizes {
		sizes[i] = 100 + i
	}
	got := statsOf(t, audioSizedMKV(t, t.TempDir(), "vbr.mkv", sizes), 2)
	if got.DistinctFrameSizes != frameSizeHistogramCap+1 || got.MinFrameBytes != 100 || got.MaxFrameBytes != int64(100+len(sizes)-1) {
		t.Fatalf("distinct %d min %d max %d", got.DistinctFrameSizes, got.MinFrameBytes, got.MaxFrameBytes)
	}
}
