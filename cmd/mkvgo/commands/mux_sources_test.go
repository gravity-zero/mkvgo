package commands_test

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/gravity-zero/mkvgo/cmd/mkvgo/commands"
	"github.com/gravity-zero/mkvgo/matroska"
)

// TestCmdMuxMixesSourcesAndTakesABareFile: an MP4 track, a Matroska track and a bare subtitle file go into one
// Matroska, and a track keeps the default flag its source gives it.
func TestCmdMuxMixesSourcesAndTakesABareFile(t *testing.T) {
	ctx := context.Background()
	data := filepath.Join("..", "..", "..", "internal", "testdata")
	dir := t.TempDir()
	srt := filepath.Join(dir, "subs.srt")
	if err := os.WriteFile(srt, []byte("1\n00:00:00,100 --> 00:00:00,300\nHi\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	mkvSrc := filepath.Join(data, "sample.mkv")
	ref, err := matroska.Open(ctx, mkvSrc)
	if err != nil {
		t.Fatal(err)
	}
	dst := filepath.Join(dir, "out.mkv")
	capture(t, func() {
		commands.CmdMux([]string{"-o", dst, filepath.Join(data, "bframes_aac.mp4") + ":1", mkvSrc + ":1", srt})
	})
	c, err := matroska.Open(ctx, dst)
	if err != nil {
		t.Fatal(err)
	}
	if len(c.Tracks) != 3 || c.Tracks[2].Codec != "srt" {
		t.Fatalf("tracks %+v, want an MP4 track, a Matroska track and the SRT track", c.Tracks)
	}
	if c.Tracks[1].IsDefault != ref.Tracks[0].IsDefault {
		t.Fatalf("the Matroska track's default flag is %v, its source says %v", c.Tracks[1].IsDefault, ref.Tracks[0].IsDefault)
	}
}

// TestCmdMuxRefusesABareFileOfSeveralTracks: a bare file that holds several tracks is refused with what to give.
func TestCmdMuxRefusesABareFileOfSeveralTracks(t *testing.T) {
	dst := filepath.Join(t.TempDir(), "out.mkv")
	mustFatal(t, func() {
		commands.CmdMux([]string{"-o", dst, filepath.Join("..", "..", "..", "internal", "testdata", "sample.mkv")})
	})
	if _, err := os.Stat(dst); !os.IsNotExist(err) {
		t.Fatal("a refused mux left an output")
	}
}
