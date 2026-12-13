package ops

import (
	"context"
	"path/filepath"
	"testing"
)

// TestIngestOfAnAudioOnlyFileToTranscode: a file with no video whose audio the target cannot play gets its plan,
// transcode with no ladder (a ladder is rungs of picture sizes). Ingest failed on the ladder it could not build.
func TestIngestOfAnAudioOnlyFileToTranscode(t *testing.T) {
	for _, name := range []string{"dts.mkv", "aac_ulaw.mov"} {
		plan, err := Ingest(context.Background(), filepath.Join("..", "..", "internal", "testdata", name), IngestOptions{})
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if plan.Strategy != StrategyTranscode || len(plan.Ladder) != 0 {
			t.Fatalf("%s: strategy %q with %d rung(s), want transcode and no ladder", name, plan.Strategy, len(plan.Ladder))
		}
	}
}
