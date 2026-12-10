package ops

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/gravity-zero/mkvgo/mkv"
	"github.com/gravity-zero/mkvgo/mkv/reader"
	"github.com/gravity-zero/mkvgo/mp4"
)

// TestAnMP4TrackOfNoLanguageIsWrittenUndetermined: an MP4 track that states no language is written to Matroska as
// "und", by Mux and by RemuxFromMP4; with no Language element a reader takes the track for English.
func TestAnMP4TrackOfNoLanguageIsWrittenUndetermined(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	src := filepath.Join("..", "..", "internal", "testdata", "bframes_aac.mp4")
	meta, _, err := mp4.OpenMeta(ctx, src)
	mustNil(t, err)
	var inputs []mkv.TrackInput
	for _, tr := range meta.Tracks {
		if tr.Language != "" || tr.LanguagePresent {
			t.Skipf("the fixture states a language for track %d", tr.ID)
		}
		inputs = append(inputs, mkv.TrackInput{SourcePath: src, TrackID: tr.ID})
	}
	muxed, remuxed := filepath.Join(dir, "mux.mkv"), filepath.Join(dir, "remux.mkv")
	mustNil(t, Mux(ctx, mkv.MuxOptions{OutputPath: muxed, Tracks: inputs}))
	mustNil(t, mp4.RemuxFromMP4(ctx, src, remuxed))
	for _, out := range []string{muxed, remuxed} {
		c, err := reader.Open(ctx, out)
		mustNil(t, err)
		for _, tr := range c.Tracks {
			if tr.Language != "und" || !tr.LanguagePresent {
				t.Errorf("%s track %d: language %q, element present %v; want und, written", filepath.Base(out), tr.ID, tr.Language, tr.LanguagePresent)
			}
		}
	}
}
