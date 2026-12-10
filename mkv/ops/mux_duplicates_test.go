package ops

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gravity-zero/mkvgo/mkv"
	"github.com/gravity-zero/mkvgo/mkv/reader"
)

// TestMuxRefusesASourceTrackTakenTwice: the same track of the same file named twice is refused before the output is
// created; it gave a track declared with no block.
func TestMuxRefusesASourceTrackTakenTwice(t *testing.T) {
	dir := t.TempDir()
	src := buildTestMKV(t, dir)
	out := filepath.Join(dir, "out.mkv")
	err := Mux(context.Background(), mkv.MuxOptions{OutputPath: out, Tracks: []mkv.TrackInput{
		{SourcePath: src, TrackID: 1}, {SourcePath: src, TrackID: 1, Name: "again"},
	}})
	if err == nil || !strings.Contains(err.Error(), "twice") {
		t.Fatalf("got %v, want a refusal that says the track is taken twice", err)
	}
	if _, serr := os.Stat(out); !os.IsNotExist(serr) {
		t.Fatal("the refused mux left an output")
	}
}

// TestMuxKeepsTrackUIDsDistinct: two sources whose tracks carry the same UID give tracks of different UIDs, as
// AddTrack gives.
func TestMuxKeepsTrackUIDsDistinct(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	src := buildTestMKV(t, dir)
	twin := filepath.Join(dir, "twin.mkv")
	data, err := os.ReadFile(src)
	mustNil(t, err)
	mustNil(t, os.WriteFile(twin, data, 0o644))
	out := filepath.Join(dir, "out.mkv")
	mustNil(t, Mux(ctx, mkv.MuxOptions{OutputPath: out, Tracks: []mkv.TrackInput{{SourcePath: src, TrackID: 1}, {SourcePath: twin, TrackID: 1}}}))
	c, err := reader.Open(ctx, out)
	mustNil(t, err)
	if len(c.Tracks) != 2 || c.Tracks[0].UID == c.Tracks[1].UID {
		t.Fatalf("tracks with UIDs %d and %d, want two different ones", c.Tracks[0].UID, c.Tracks[1].UID)
	}
}
