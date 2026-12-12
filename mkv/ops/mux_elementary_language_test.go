package ops

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/gravity-zero/mkvgo/mkv"
	"github.com/gravity-zero/mkvgo/mkv/reader"
)

// TestMuxGivesAnElementaryStreamNoLanguage: a raw audio or video file states no language, and its track says so
// ("und"), as a subtitle file's does, rather than fall to the Matroska default of English.
func TestMuxGivesAnElementaryStreamNoLanguage(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	src := filepath.Join("..", "..", "internal", "testdata", "gop2s_aac.mkv")
	mustNil(t, Demux(ctx, mkv.DemuxOptions{SourcePath: src, OutputDir: dir}))
	out := filepath.Join(dir, "out.mkv")
	mustNil(t, Mux(ctx, mkv.MuxOptions{OutputPath: out, Tracks: []mkv.TrackInput{
		{SourcePath: filepath.Join(dir, "1.h264")}, {SourcePath: filepath.Join(dir, "2.aac")}}}))
	c, err := reader.Open(ctx, out)
	mustNil(t, err)
	if len(c.Tracks) != 2 || c.Tracks[0].Language != "und" || c.Tracks[1].Language != "und" {
		t.Fatalf("languages %q and %q, want und for both", c.Tracks[0].Language, c.Tracks[1].Language)
	}
	named := filepath.Join(dir, "fre.mkv")
	mustNil(t, Mux(ctx, mkv.MuxOptions{OutputPath: named, Tracks: []mkv.TrackInput{{SourcePath: filepath.Join(dir, "2.aac"), Language: "fre"}}}))
	c, err = reader.Open(ctx, named)
	mustNil(t, err)
	if c.Tracks[0].Language != "fre" {
		t.Errorf("language %q, want the one the input gives", c.Tracks[0].Language)
	}
}
