package ops

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/gravity-zero/mkvgo/mkv"
	"github.com/gravity-zero/mkvgo/mkv/reader"
)

func videoBlockTimes(t *testing.T, path string, scale int64) []int64 {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	br, err := reader.NewBlockReader(f, scale)
	if err != nil {
		t.Fatal(err)
	}
	var times []int64
	for {
		blk, err := br.Next()
		if errors.Is(err, io.EOF) {
			return times
		}
		if err != nil {
			t.Fatal(err)
		}
		if blk.TrackNumber == 1 {
			times = append(times, blk.Timecode)
		}
	}
}

// A rewrite of the blocks keeps their timestamps on a timebase finer than the millisecond, pass after pass: each one
// used to move every timestamp back by one millisecond.
func TestBlockRewritesKeepTimestampsOnAFineTimebase(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	src := buildScaledFixture(t, dir, "src.mkv", nonDefaultScale, 6)
	want := videoBlockTimes(t, src, nonDefaultScale)
	if len(want) != 6 {
		t.Fatalf("fixture holds %d video blocks, want 6", len(want))
	}

	first := filepath.Join(dir, "first.mkv")
	if err := RemoveTrack(ctx, src, first, []uint64{2}); err != nil {
		t.Fatalf("remove track: %v", err)
	}
	if got := videoBlockTimes(t, first, nonDefaultScale); !slices.Equal(got, want) {
		t.Errorf("after one rewrite the video blocks sit at %v, the source has them at %v", got, want)
	}

	second := filepath.Join(dir, "second.mkv")
	if err := Mux(ctx, mkv.MuxOptions{OutputPath: second, Tracks: []mkv.TrackInput{{SourcePath: first, TrackID: 1}}}); err != nil {
		t.Fatalf("mux: %v", err)
	}
	if got := videoBlockTimes(t, second, nonDefaultScale); !slices.Equal(got, want) {
		t.Errorf("after two rewrites the video blocks sit at %v, the source has them at %v", got, want)
	}

	// The index names each keyframe at the time the keyframe reads back at.
	c, err := reader.Open(ctx, first)
	if err != nil {
		t.Fatal(err)
	}
	var cued []int64
	for _, cp := range c.Cues {
		if cp.Track == 1 {
			cued = append(cued, cp.TimeMs)
		}
	}
	if !slices.Equal(cued, want) {
		t.Errorf("the Cues name the keyframes at %v, they read back at %v", cued, want)
	}
}
