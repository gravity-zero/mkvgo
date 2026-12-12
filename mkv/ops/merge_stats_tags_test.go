package ops

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gravity-zero/mkvgo/mkv"
	"github.com/gravity-zero/mkvgo/mkv/reader"
)

// TestMergeMeasuresItsStatisticsOnce: a first input that already carries per-track statistics (any muxed file does)
// gives a merge that states each of them once per track, measured on the output.
func TestMergeMeasuresItsStatisticsOnce(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	src := buildTestMKV(t, dir)
	muxed, merged := filepath.Join(dir, "muxed.mkv"), filepath.Join(dir, "merged.mkv")
	opts, err := MuxOptionsFrom(ctx, src)
	mustNil(t, err)
	opts.OutputPath = muxed
	mustNil(t, Mux(ctx, opts))
	mustNil(t, Merge(ctx, mkv.MergeOptions{OutputPath: merged, Inputs: []mkv.MergeInput{{SourcePath: muxed}}}))

	c, err := reader.Open(ctx, merged)
	mustNil(t, err)
	seen := map[uint64]int{}
	for _, tag := range c.Tags {
		for _, st := range tag.SimpleTags {
			if strings.EqualFold(st.Name, "BPS") {
				seen[tag.TargetID]++
			}
		}
	}
	if len(seen) == 0 {
		t.Fatal("the merge states no BPS at all")
	}
	for target, n := range seen {
		if n != 1 {
			t.Fatalf("BPS is stated %d times for the track target %d, want once", n, target)
		}
	}
}
