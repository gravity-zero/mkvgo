package ops

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/gravity-zero/mkvgo/internal/shown"
	"github.com/gravity-zero/mkvgo/mkv"
)

// TestMuxTakenTwiceWords: a track named twice is refused word for word.
func TestMuxTakenTwiceWords(t *testing.T) {
	dir := t.TempDir()
	src := buildTestMKV(t, dir)
	err := Mux(context.Background(), mkv.MuxOptions{OutputPath: filepath.Join(dir, "out.mkv"), Tracks: []mkv.TrackInput{
		{SourcePath: src, TrackID: 1}, {SourcePath: src, TrackID: 1},
	}})
	want := "track 1 of " + shown.Path(src) + " is taken twice, as tracks 1 and 2 of the output: take it once"
	if err == nil || err.Error() != want {
		t.Fatalf("got %v, want %q", err, want)
	}
}
