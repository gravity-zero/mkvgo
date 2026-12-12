package ops

import (
	"bytes"
	"context"
	"encoding/binary"
	"os"
	"path/filepath"
	"testing"

	"github.com/gravity-zero/mkvgo/mkv"
	"github.com/gravity-zero/mkvgo/mkv/reader"
	"github.com/gravity-zero/mkvgo/mp4"
)

// firstTrackTiming is the media timescale, the media duration and the stts runs (count, delta) of an MP4's first track.
func firstTrackTiming(t *testing.T, path string) (timescale, duration uint32, runs [][2]uint32) {
	t.Helper()
	data, err := os.ReadFile(path)
	mustNil(t, err)
	m := bytes.Index(data, []byte("mdhd"))
	s := bytes.Index(data, []byte("stts"))
	if m < 0 || s < 0 || data[m+4] != 0 {
		t.Fatal("no version 0 mdhd and stts found")
	}
	timescale, duration = binary.BigEndian.Uint32(data[m+16:]), binary.BigEndian.Uint32(data[m+20:])
	n := int(binary.BigEndian.Uint32(data[s+8:]))
	for i := 0; i < n; i++ {
		runs = append(runs, [2]uint32{binary.BigEndian.Uint32(data[s+12+8*i:]), binary.BigEndian.Uint32(data[s+16+8*i:])})
	}
	return timescale, duration, runs
}

// TestMuxMP4TimesARawVideoAtItsExactRate: a raw video stream is timed by its frame rate alone, so the MP4 it is muxed
// to states that rate exactly - at 24000/1001, a timescale of 24000 and every frame 1001 long - instead of frame
// durations rounded to the millisecond, which read as another rate and a shorter track.
func TestMuxMP4TimesARawVideoAtItsExactRate(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	src := filepath.Join("..", "..", "internal", "testdata", "gop2s_aac.mkv")
	mustNil(t, Demux(ctx, mkv.DemuxOptions{SourcePath: src, OutputDir: dir, TrackIDs: []uint64{1}}))
	frames := uint32(len(framesOfTrack(t, src, 1)))
	raw := filepath.Join(dir, "1.h264")
	for _, tc := range []struct {
		name             string
		rate             float64
		timescale, delta uint32
	}{
		{"24000/1001", 24000.0 / 1001, 24000, 1001},
		{"23.976", 23.976, 24000, 1001},
		{"29.97", 29.97, 30000, 1001},
		{"24", 24, 24000, 1000},
		{"23.98", 23.98, 24000, 1001}, // the two-decimal name of 24000/1001
		{"59.94", 59.94, 60000, 1001},
		{"23.5", 23.5, 47000, 2000},
		{"25", 25, 1000, 40}, // whole milliseconds a frame: the movie's timescale states it already
	} {
		out := filepath.Join(dir, "out.mp4")
		mustNil(t, mp4.Mux(ctx, mkv.MuxOptions{OutputPath: out, Tracks: []mkv.TrackInput{{SourcePath: raw, FrameRate: tc.rate}}}))
		timescale, duration, runs := firstTrackTiming(t, out)
		if timescale != tc.timescale || len(runs) != 1 || runs[0] != [2]uint32{frames, tc.delta} || duration != frames*tc.delta {
			t.Errorf("%s: timescale %d, duration %d, stts %v; want %d, %d and one run of %d frames of %d",
				tc.name, timescale, duration, runs, tc.timescale, frames*tc.delta, frames, tc.delta)
		}
		mustNil(t, os.Remove(out))
	}
}

// TestMuxMP4ExactRateKeepsReorderedFrames: with frames stored out of display order the exact timing keeps every
// frame at its time, on the block path as beside a track copied from an MP4.
func TestMuxMP4ExactRateKeepsReorderedFrames(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	src := filepath.Join("..", "..", "internal", "testdata", "bframes_aac.mp4")
	mustNil(t, Demux(ctx, mkv.DemuxOptions{SourcePath: src, OutputDir: dir, TrackIDs: []uint64{1}}))
	video := mkv.TrackInput{SourcePath: filepath.Join(dir, "1.h264"), FrameRate: 24000.0 / 1001}
	asMKV := filepath.Join(dir, "ref.mkv")
	mustNil(t, Mux(ctx, mkv.MuxOptions{OutputPath: asMKV, Tracks: []mkv.TrackInput{video}}))
	want := framesOfTrack(t, asMKV, 1)
	reordered := false
	for i := 1; i < len(want); i++ {
		reordered = reordered || want[i].Timecode < want[i-1].Timecode
	}
	if !reordered {
		t.Fatal("the fixture stores its frames in display order")
	}
	for name, tracks := range map[string][]mkv.TrackInput{
		"alone":            {video},
		"beside MP4 audio": {video, {SourcePath: src, TrackID: 2}},
	} {
		out, back := filepath.Join(dir, "out.mp4"), filepath.Join(dir, "back.mkv")
		mustNil(t, mp4.Mux(ctx, mkv.MuxOptions{OutputPath: out, Tracks: tracks}))
		timescale, duration, runs := firstTrackTiming(t, out)
		var frames, total uint32
		for _, r := range runs {
			frames, total = frames+r[0], total+r[0]*r[1]
		}
		if timescale != 24000 || int(frames) != len(want) || total != frames*1001 || duration != total {
			t.Errorf("%s: timescale %d, duration %d, %d frames over %d; want 24000 and %d frames of 1001", name, timescale, duration, frames, total, len(want))
		}
		mustNil(t, mp4.RemuxFromMP4(ctx, out, back))
		got := framesOfTrack(t, back, 1)
		if len(got) != len(want) {
			t.Fatalf("%s: %d frames back, want %d", name, len(got), len(want))
		}
		for i := range want {
			if d := got[i].Timecode - want[i].Timecode; d < -1 || d > 1 || got[i].Keyframe != want[i].Keyframe || !bytes.Equal(got[i].Data, want[i].Data) {
				t.Fatalf("%s: frame %d at %d ms, want the frame at %d ms", name, i, got[i].Timecode, want[i].Timecode)
			}
		}
		mustNil(t, os.Remove(out))
		mustNil(t, os.Remove(back))
	}
}

// TestMuxTakesAGivenRateAsTheFractionItNames: a frame rate given as a number is the fraction it abbreviates in every
// output, so a Matroska and an MP4 muxed from the same raw stream play at the same rate.
func TestMuxTakesAGivenRateAsTheFractionItNames(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	src := filepath.Join("..", "..", "internal", "testdata", "gop2s_aac.mkv")
	mustNil(t, Demux(ctx, mkv.DemuxOptions{SourcePath: src, OutputDir: dir, TrackIDs: []uint64{1}}))
	for _, rate := range []float64{23.98, 23.976, 24000.0 / 1001} {
		out := filepath.Join(dir, "out.mkv")
		mustNil(t, Mux(ctx, mkv.MuxOptions{OutputPath: out, Tracks: []mkv.TrackInput{{SourcePath: filepath.Join(dir, "1.h264"), FrameRate: rate}}}))
		c, err := reader.Open(ctx, out)
		mustNil(t, err)
		if got := c.Tracks[0].DefaultDurationNs; got != 41708333 {
			t.Errorf("rate %v: a frame lasts %d ns, want 41708333 (1001/24000 s)", rate, got)
		}
		mustNil(t, os.Remove(out))
	}
}
