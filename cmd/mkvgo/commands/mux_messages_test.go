package commands

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The refusals of a mux say what to give instead: the tracks a source does offer, by their IDs, and that any
// audio or video track times an MP4 of subtitles.
func TestMuxRefusalsSayWhatToGive(t *testing.T) {
	data := filepath.Join("..", "..", "..", "internal", "testdata")
	dir := t.TempDir()
	fc := captureFatals(t)
	msg := fc.run(func() {
		CmdMux([]string{"-o", filepath.Join(dir, "z.mkv"), filepath.Join(data, "aac_ulaw.mov") + ":1"})
	})
	if !strings.Contains(msg, "it takes track 2") || strings.Contains(msg, "it takes 1") {
		t.Errorf("mux of a track the source leaves out: %q, want the track it takes named by its ID", msg)
	}
	srt := filepath.Join(dir, "x.srt")
	if err := os.WriteFile(srt, []byte("1\n00:00:01,000 --> 00:00:02,000\nhi\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	msg = fc.run(func() { CmdMux([]string{"-o", filepath.Join(dir, "s.mp4"), srt}) })
	if !strings.Contains(msg, "an audio or video track") || strings.Contains(msg, "of an MP4/MOV source too") {
		t.Errorf("mux of subtitles alone to MP4: %q, want any audio or video track asked for", msg)
	}
	out := filepath.Join(dir, "ok.mp4")
	if msg := fc.run(func() { CmdMux([]string{"-o", out, filepath.Join(data, "sample.mkv") + ":1", srt}) }); msg != "" {
		t.Errorf("mux of a Matroska video track and subtitles to MP4: %s", msg)
	}
}
