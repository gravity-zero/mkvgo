package mp4

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/gravity-zero/mkvgo/mkv"
)

// TestNoSamplesRefusalWords: each way of reading an MP4 as Matroska blocks refuses a movie with no sample in its own words.
func TestNoSamplesRefusalWords(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "init.mp4")
	if err := os.WriteFile(src, fragmentedAAC(0), 0o600); err != nil {
		t.Fatal(err)
	}
	const remux = "mp4: the source holds no samples (an initialisation segment?): nothing to remux"
	const read = "mp4: the source holds no samples (an initialisation segment?): nothing to read"
	ctx := context.Background()
	if err := RemuxFromMP4(ctx, src, filepath.Join(dir, "out.mkv")); err == nil || err.Error() != remux {
		t.Errorf("RemuxFromMP4: %v, want %q", err, remux)
	}
	if bs, err := OpenBlocks(ctx, src); err == nil || err.Error() != read {
		if bs != nil {
			bs.Close()
		}
		t.Errorf("OpenBlocks: %v, want %q", err, read)
	}
	err := WalkBlocks(ctx, src, func(*mkv.Container) error { return nil }, func(mkv.Block) error { return nil })
	if err == nil || err.Error() != read {
		t.Errorf("WalkBlocks: %v, want %q", err, read)
	}
}
