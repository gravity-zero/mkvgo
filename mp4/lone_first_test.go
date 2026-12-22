package mp4

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

// A first block of one frame gives no stride to measure; the laced blocks after it are timed alike in every mode.
func TestLoneFirstFrameBeforeLaces(t *testing.T) {
	ctx := context.Background()
	opusHead := []byte{'O', 'p', 'u', 's', 'H', 'e', 'a', 'd', 1, 2, 0, 0, 0x80, 0xBB, 0, 0, 0, 0, 0}
	for name, toc := range map[string][]byte{"stated": {0xE4}, "unknown": {0xFF, 0}} {
		t.Run(name, func(t *testing.T) {
			src, _ := buildLacedAudioFixture(t, lacedAudio{codec: "opus", private: opusHead, perLace: 3, loneFirst: true,
				blockPts: func(b int) int64 { return (int64(max(3*b-2, 0))*120*1000 + 24000) / 48000 },
				frame:    func(b, i int) []byte { return append(append([]byte(nil), toc...), byte(b), byte(i)) }}, 20_000, 0)
			assertGrowingMatchesPlanHLS(t, src)
			out := filepath.Join(t.TempDir(), "hls")
			if err := RemuxToHLS(ctx, src, out, Options{SegmentMs: 2000}); err != nil {
				t.Fatal(err)
			}
			plan, err := PlanHLS(ctx, src, Options{SegmentMs: 2000})
			if err != nil {
				t.Fatal(err)
			}
			files := []string{"init_a1.mp4"}
			for n := 1; n <= plan.NumSegments(); n++ {
				files = append(files, fmt.Sprintf("seg_a1_%05d.m4s", n))
			}
			for _, file := range files {
				want, err := os.ReadFile(filepath.Join(out, file))
				if err != nil {
					t.Fatal(err)
				}
				if got, _, err := plan.Resource(ctx, file); err != nil || !bytes.Equal(got, want) {
					t.Errorf("%s differs between PlanHLS and the full pass (%v)", file, err)
				}
			}
		})
	}
}
