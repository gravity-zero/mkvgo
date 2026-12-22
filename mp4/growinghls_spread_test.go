package mp4

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"testing"

	"github.com/gravity-zero/mkvgo/mkv"
)

// A laced track whose frame size nothing confirms is spread over its blocks while the file grows, as PlanHLS does.
func TestGrowingHLSSpreadsAnUnconfirmedLacedStride(t *testing.T) {
	src, _ := buildOpusLacedFixture(t, false)
	if grid := assertGrowingMatchesPlanHLS(t, src); grid != gridSpread {
		t.Errorf("gridTS = %d, want gridSpread", grid)
	}
}

// Statistics in the head state the stride before the tail exists, whether DURATION counts the last block or stops where it starts.
func TestGrowingHLSTakesTheStrideTheStatisticsState(t *testing.T) {
	const durMs = 600_000
	blocks := 0
	for lacedAudioBlockPts(blocks+1) < durMs {
		blocks++
	}
	for name, stated := range map[string]int64{"to the last block's end": lacedAudioBlockPts(blocks), "to the last block's start": lacedAudioBlockPts(blocks - 1)} {
		t.Run(name, func(t *testing.T) {
			src, _ := buildOpusLacedFixtureOf(t, durMs, stated)
			if grid := assertGrowingMatchesPlanHLS(t, src); grid != 1024 {
				t.Errorf("gridTS = %d, want 1024", grid)
			}
		})
	}
}

func TestStatedStrideRefusesWhatItCannotTell(t *testing.T) {
	for _, c := range []struct {
		name           string
		durMs, frames  int64
		firstTC, laced int64
		want           int64
	}{
		{"a film", 7_200_000, 337_500, 0, 8, 1024},
		{"a film opening late", 7_200_000, 337_500, 40, 8, 1024},
		{"a minute: the last block weighs more than a tick", 59_900, 2808, 0, 8, 0},
		{"DURATION may count from zero or from the first block", 7_200_000, 337_500, 60_000, 8, 0},
		{"no frame count", 7_200_000, 0, 0, 8, 0},
		{"fewer frames than a block", 100, 4, 0, 8, 0},
	} {
		if got := statedStrideTS(mkv.TrackStatistics{DurationMs: c.durMs, Frames: c.frames}, 48000, c.firstTC, c.laced); got != c.want {
			t.Errorf("%s: %d, want %d", c.name, got, c.want)
		}
	}
}

// assertGrowingMatchesPlanHLS grows src cluster by cluster, holds its audio to PlanHLS's bytes and returns the audio grid it ran on.
func assertGrowingMatchesPlanHLS(t *testing.T, src string) int64 {
	t.Helper()
	ctx := context.Background()
	data, err := os.ReadFile(src)
	if err != nil {
		t.Fatal(err)
	}
	ref, err := PlanHLS(ctx, src, Options{SegmentMs: 2000})
	if err != nil {
		t.Fatal(err)
	}
	clusters := scanAllClusters(t, data)
	m := mkv.NewMemFS()
	m.Put("in.mkv", data[:clusters[0].start])
	plan, err := PlanGrowingHLS(ctx, "in.mkv", Options{FS: m.FS(), SegmentMs: 2000})
	if err != nil {
		t.Fatal(err)
	}
	same := func(when, name string) {
		t.Helper()
		got, _, err := plan.Resource(ctx, name)
		if err != nil {
			t.Fatalf("%s: %s: %v", when, name, err)
		}
		want, _, err := ref.Resource(ctx, name)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(got, want) {
			t.Errorf("%s: %s differs from PlanHLS", when, name)
		}
	}
	for _, cr := range clusters {
		m.Put("in.mkv", data[:cr.end])
		if _, err := plan.Refresh(ctx); err != nil {
			t.Fatal(err)
		}
		if n := plan.NumSegments(); n > 0 {
			same("growing", fmt.Sprintf("seg_a1_%05d.m4s", n))
		}
	}
	m.Put("in.mkv", data)
	if err := plan.Complete(); err != nil {
		t.Fatal(err)
	}
	if plan.NumSegments() != ref.NumSegments() {
		t.Fatalf("%d segments, PlanHLS has %d", plan.NumSegments(), ref.NumSegments())
	}
	same("complete", "init_a1.mp4")
	for n := 1; n <= ref.NumSegments(); n++ {
		same("complete", fmt.Sprintf("seg_a1_%05d.m4s", n))
	}
	return plan.full.tracks[1-plan.full.videoIndex()].gridTS
}
