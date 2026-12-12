package commands_test

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gravity-zero/mkvgo/cmd/mkvgo/commands"
	"github.com/gravity-zero/mkvgo/mp4"
)

// TestTracksOfAnMP4NamesAsOfAMatroska: tracks and probe list an MP4 track that states no language as und, as they
// list a Matroska one, and its timed text as mov_text, the name a prober gives it, not as srt.
func TestTracksOfAnMP4NamesAsOfAMatroska(t *testing.T) {
	plain := filepath.Join("..", "..", "..", "internal", "testdata", "bframes_aac.mp4")
	subs := filepath.Join(t.TempDir(), "subs.mp4")
	if err := mp4.RemuxToMP4(context.Background(), filepath.Join("..", "..", "..", "internal", "testdata", "sample_subs.mkv"), subs); err != nil {
		t.Fatal(err)
	}
	for name, list := range map[string]func(string){"tracks": commands.CmdTracks, "probe": commands.CmdProbe} {
		if out := capture(t, func() { list(plain) }); !strings.Contains(out, "lang=und") || strings.Contains(out, "lang=  ") {
			t.Errorf("%s of an MP4 that states no language: want lang=und on its tracks:\n%s", name, out)
		}
		if out := capture(t, func() { list(subs) }); !strings.Contains(out, "  mov_text ") || strings.Contains(out, "  srt ") {
			t.Errorf("%s of an MP4 holding timed text: want it named mov_text, not srt:\n%s", name, out)
		}
	}
}
