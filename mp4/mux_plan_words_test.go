package mp4

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/gravity-zero/mkvgo/internal/shown"
	"github.com/gravity-zero/mkvgo/mkv"
)

// TestMuxPlanRefusalWords: the refusals a mux plans by, word for word, whichever way the MP4 output is written.
func TestMuxPlanRefusalWords(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	mkvSrc := filepath.Join("..", "internal", "testdata", "sample.mkv")
	mp4Src := filepath.Join("..", "internal", "testdata", "bframes_aac.mp4")
	srt := filepath.Join(dir, "subs.srt")
	if err := os.WriteFile(srt, []byte("1\n00:00:00,000 --> 00:00:01,000\nHello\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(dir, "out.mp4")
	oneTrack := "mp4: mux: " + shown.Path(srt) + " is a subtitle file, which holds one track: leave its track ID out"
	cases := []struct {
		name string
		err  error
		want string
	}{
		{"taken twice", Mux(ctx, mkv.MuxOptions{OutputPath: out, Tracks: []mkv.TrackInput{{SourcePath: mkvSrc, TrackID: 1}, {SourcePath: mkvSrc, TrackID: 1}}}),
			"mp4: mux: track 1 of " + shown.Path(mkvSrc) + " is taken twice, as tracks 1 and 2 of the output: take it once"},
		{"subtitle track 2 beside a Matroska", Mux(ctx, mkv.MuxOptions{OutputPath: out, Tracks: []mkv.TrackInput{{SourcePath: mkvSrc, TrackID: 1}, {SourcePath: srt, TrackID: 2}}}),
			oneTrack},
		{"subtitle track 2 beside an MP4", Mux(ctx, mkv.MuxOptions{OutputPath: out, Tracks: []mkv.TrackInput{{SourcePath: mp4Src, TrackID: 1}, {SourcePath: srt, TrackID: 2}}}),
			oneTrack},
		{"subtitle track 2 added", AddTrack(ctx, mp4Src, out, mkv.TrackInput{SourcePath: srt, TrackID: 2}),
			"mp4: add-track: " + shown.Path(srt) + " is a subtitle file, which holds one track: leave its track ID out"},
	}
	for _, c := range cases {
		if c.err == nil || c.err.Error() != c.want {
			t.Errorf("%s: %v, want %q", c.name, c.err, c.want)
		}
	}
}
