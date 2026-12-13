package mp4

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/gravity-zero/mkvgo/mkv"
)

// TestMuxMatroskaSourcesWithChaptersToMP4: a mux of Matroska sources to an MP4 writes the chapters MuxOptions
// names; the chapter track planned beside the media tracks has no place in Tracks, and looking one up panicked.
func TestMuxMatroskaSourcesWithChaptersToMP4(t *testing.T) {
	ctx := context.Background()
	src := filepath.Join("..", "internal", "testdata", "regfix.mkv")
	for name, fast := range map[string]bool{"moov last": false, "fast start": true} {
		t.Run(name, func(t *testing.T) {
			out := filepath.Join(t.TempDir(), "out.mp4")
			err := Mux(ctx, mkv.MuxOptions{
				OutputPath: out,
				Tracks:     []mkv.TrackInput{{SourcePath: src, TrackID: 2, IsDefault: true}, {SourcePath: src, TrackID: 1}},
				Chapters:   []mkv.Chapter{{ID: 1, Title: "One", StartMs: 0}, {ID: 2, Title: "Two", StartMs: 3000}},
			}, Options{FastStart: fast})
			if err != nil {
				t.Fatal(err)
			}
			c, _, err := OpenMeta(ctx, out)
			if err != nil {
				t.Fatal(err)
			}
			if len(c.Tracks) != 2 || c.Tracks[0].Type != mkv.AudioTrack || c.Tracks[1].Type != mkv.VideoTrack {
				t.Fatalf("tracks %+v, want the audio then the video", c.Tracks)
			}
			if len(c.Chapters) != 2 || c.Chapters[0].Title != "One" || c.Chapters[1].Title != "Two" || c.Chapters[1].StartMs != 3000 {
				t.Fatalf("chapters %+v, want One at 0 and Two at 3000 ms", c.Chapters)
			}
		})
	}
}
