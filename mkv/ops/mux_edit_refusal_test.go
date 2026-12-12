package ops

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gravity-zero/mkvgo/mkv"
)

// TestMuxEditRefusalNamesTheTrack: an Edit that leaves a track out is refused by that track's ID.
func TestMuxEditRefusalNamesTheTrack(t *testing.T) {
	src := filepath.Join("..", "..", "internal", "testdata", "gop2s_aac.mkv")
	err := Mux(context.Background(), mkv.MuxOptions{OutputPath: filepath.Join(t.TempDir(), "o.mkv"),
		Tracks: []mkv.TrackInput{{SourcePath: src, TrackID: 1}, {SourcePath: src, TrackID: 2}},
		Edit:   func(c *mkv.Container) { c.Tracks = c.Tracks[:1] }})
	if err == nil || !strings.Contains(err.Error(), "track 2 is left out") || !strings.Contains(err.Error(), "through Tracks (TrackInput)") {
		t.Fatalf("err = %v, want track 2 named and the way to choose tracks in a mux", err)
	}
}
