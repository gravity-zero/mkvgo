package ops

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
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
	_, sysErr := os.Open(missing)
	var pe *os.PathError
	if !errors.As(sysErr, &pe) {
		t.Fatalf("os.Open of a missing file: %v", sysErr)
	}
	// The system's words differ from one system to the other; the shape does not: the file named once, before them.
	want := "open " + missing + ": " + pe.Err.Error()
	if strings.Count(want, missing) != 1 {
		t.Fatalf("the system's words name the file themselves: %q", want)
	}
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
