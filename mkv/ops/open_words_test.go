package ops

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/gravity-zero/mkvgo/mkv"
	"github.com/gravity-zero/mkvgo/mkv/reader"
)

// TestAMissingSourceIsNamedOnce: a source that is not there is refused with the system's words, the file named
// once, by the reader, a mux and a merge alike.
func TestAMissingSourceIsNamedOnce(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	missing := filepath.Join(dir, "missing.mkv")
	want := "open " + missing + ": no such file or directory"
	_, openErr := reader.Open(ctx, missing)
	_, metaErr := reader.OpenMeta(ctx, missing)
	for name, err := range map[string]error{
		"Open":     openErr,
		"OpenMeta": metaErr,
		"Mux":      Mux(ctx, mkv.MuxOptions{OutputPath: filepath.Join(dir, "o.mkv"), Tracks: []mkv.TrackInput{{SourcePath: missing, TrackID: 1}}}),
		"Merge":    Merge(ctx, mkv.MergeOptions{OutputPath: filepath.Join(dir, "o.mkv"), Inputs: []mkv.MergeInput{{SourcePath: missing}}}),
	} {
		if err == nil || err.Error() != want {
			t.Errorf("%s: %v, want %q", name, err, want)
		}
	}
}
