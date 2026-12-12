package commands_test

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/gravity-zero/mkvgo/cmd/mkvgo/commands"
)

// TestTracksNamesMPEGAudioShort: tracks and probe list an MP3 or MP2 track under its short name, as they list AAC,
// not under its Matroska CodecID.
func TestTracksNamesMPEGAudioShort(t *testing.T) {
	for fixture, want := range map[string]string{"mp3.mkv": "mp3", "mp2.mkv": "mp2"} {
		path := filepath.Join("..", "..", "..", "internal", "testdata", fixture)
		for name, out := range map[string]string{
			"tracks": capture(t, func() { commands.CmdTracks(path) }),
			"probe":  capture(t, func() { commands.CmdProbe(path) }),
		} {
			if strings.Contains(out, "A_MPEG") || !strings.Contains(out, "  "+want+" ") {
				t.Errorf("%s of %s: want the track named %q, not by its CodecID:\n%s", name, fixture, want, out)
			}
		}
	}
}
