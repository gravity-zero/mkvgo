package commands_test

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/gravity-zero/mkvgo/cmd/mkvgo/commands"
)

// A mux that drops a track under --skip-unsupported counts the tracks it wrote, not the ones it was given.
func TestMuxCountsTheTracksItWrote(t *testing.T) {
	data := filepath.Join("..", "..", "..", "internal", "testdata")
	out := filepath.Join(t.TempDir(), "out.mp4")
	got := capture(t, func() {
		commands.CmdMux([]string{"--skip-unsupported", "-o", out, filepath.Join(data, "sample.mkv") + ":1", filepath.Join(data, "tta.mkv")})
	})
	if !strings.Contains(got, "muxed 1 track ") {
		t.Fatalf("mux of two inputs, one dropped, printed %q, want muxed 1 track", got)
	}
}
