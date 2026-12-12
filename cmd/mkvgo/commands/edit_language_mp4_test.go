package commands

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/gravity-zero/mkvgo/mp4"
)

// TestEditAndEditTrackWriteTheSameLanguageToAnMP4: a 2-letter language set through edit's JSON patch and through
// edit-track lands in the MP4 as the same 3-letter code.
func TestEditAndEditTrackWriteTheSameLanguageToAnMP4(t *testing.T) {
	ctx := context.Background()
	src := filepath.Join("..", "..", "..", "internal", "testdata", "bframes_aac.mp4")
	dir := t.TempDir()
	fc := captureFatals(t)
	byEdit, byTrack := filepath.Join(dir, "edit.mp4"), filepath.Join(dir, "track.mp4")
	if msg := fc.run(func() { CmdEdit([]string{src, "-o", byEdit, `{"tracks":[{"id":1,"language":"fr"}]}`}) }); msg != "" {
		t.Fatal(msg)
	}
	if msg := fc.run(func() { CmdEditTrack([]string{src, "-o", byTrack, "-t", "1", "-lang", "fr"}) }); msg != "" {
		t.Fatal(msg)
	}
	a, _, err := mp4.OpenMeta(ctx, byEdit)
	if err != nil {
		t.Fatal(err)
	}
	b, _, err := mp4.OpenMeta(ctx, byTrack)
	if err != nil {
		t.Fatal(err)
	}
	if a.Tracks[0].Language != b.Tracks[0].Language || a.Tracks[0].LanguageBCP47 != b.Tracks[0].LanguageBCP47 {
		t.Fatalf("edit wrote %q (%q), edit-track %q (%q)", a.Tracks[0].Language, a.Tracks[0].LanguageBCP47, b.Tracks[0].Language, b.Tracks[0].LanguageBCP47)
	}
}
