package commands

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gravity-zero/mkvgo/matroska"
	"github.com/gravity-zero/mkvgo/mp4"
)

// TestCmdMuxTimesARawVideoByFrameRate: a raw AV1 stream that states no frame rate is refused with the flag to pass,
// and muxed with it; a raw H.264 stream goes into an MP4.
func TestCmdMuxTimesARawVideoByFrameRate(t *testing.T) {
	ctx := context.Background()
	data := filepath.Join("..", "..", "..", "internal", "testdata")
	dir := t.TempDir()
	fc := captureFatals(t)
	fc.run(func() { CmdDemux([]string{filepath.Join(data, "av1.mkv"), "-o", dir, "-t", "1"}) })
	obu := filepath.Join(dir, "1.obu")
	dst := filepath.Join(dir, "out.mkv")
	if msg := fc.run(func() { CmdMux([]string{"-o", dst, obu}) }); !strings.Contains(msg, "--frame-rate") {
		t.Fatalf("refusal %q does not name --frame-rate", msg)
	}
	fc.run(func() { CmdMux([]string{"--frame-rate", "25", "-o", dst, obu}) })
	c, err := matroska.Open(ctx, dst)
	if err != nil {
		t.Fatal(err)
	}
	if len(c.Tracks) != 1 || c.Tracks[0].Codec != "av1" || c.DurationMs <= 0 {
		t.Fatalf("tracks %+v lasting %d ms, want one timed AV1 track", c.Tracks, c.DurationMs)
	}

	h264dir := filepath.Join(dir, "h264")
	fc.run(func() { CmdDemux([]string{filepath.Join(data, "gop2s_aac.mkv"), "-o", h264dir, "-t", "1"}) })
	mp4Out := filepath.Join(dir, "out.mp4")
	fc.run(func() { CmdMux([]string{"-o", mp4Out, filepath.Join(h264dir, "1.h264")}) })
	m, _, err := mp4.OpenMeta(ctx, mp4Out)
	if err != nil {
		t.Fatal(err)
	}
	if len(m.Tracks) != 1 || m.Tracks[0].Codec != "h264" {
		t.Fatalf("MP4 tracks %+v, want the H.264 track", m.Tracks)
	}
}

// TestMuxedLineCountsItsTracks: one track is "1 track".
func TestMuxedLineCountsItsTracks(t *testing.T) {
	if one, two := muxedLine(1, "o.mkv"), muxedLine(2, "o.mkv"); one != "muxed 1 track → o.mkv\n" || two != "muxed 2 tracks → o.mkv\n" {
		t.Errorf("got %q and %q", one, two)
	}
}
