package commands

import (
	"context"
	"encoding/binary"
	"os"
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
	ivf, err := os.ReadFile(filepath.Join(dir, "1.ivf"))
	if err != nil {
		t.Fatal(err)
	}
	var units []byte // the IVF's frames end to end: the same stream as a bare .obu, which carries no times
	for pos := 32; pos < len(ivf); {
		n := int(binary.LittleEndian.Uint32(ivf[pos:]))
		units = append(units, ivf[pos+12:pos+12+n]...)
		pos += 12 + n
	}
	obu := filepath.Join(dir, "1.obu")
	if err := os.WriteFile(obu, units, 0o644); err != nil {
		t.Fatal(err)
	}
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

// TestFrameRateFlagTakesAFraction: --frame-rate reads 24000/1001 as it reads 23.976.
func TestFrameRateFlagTakesAFraction(t *testing.T) {
	for in, want := range map[string]float64{"25": 25, "23.976": 23.976, "24000/1001": 24000.0 / 1001, "30000 / 1001": 30000.0 / 1001} {
		if got, ok := parseFrameRate(in); !ok || got != want {
			t.Errorf("%q: %v, %v; want %v", in, got, ok, want)
		}
	}
	for _, in := range []string{"", "abc", "24000/0", "0", "-25", "1/2/3", "NaN", "24000/"} {
		if got, ok := parseFrameRate(in); ok {
			t.Errorf("%q was taken as %v", in, got)
		}
	}
}

// TestTracksShowsTheFilesOwnTrackID: a track whose ID is not the track ID the file gives it shows both.
func TestTracksShowsTheFilesOwnTrackID(t *testing.T) {
	if got := ownTrackID(matroska.Track{ID: 2, FileTrackID: 7}); got != "  [file track 7]" {
		t.Errorf("got %q", got)
	}
	if got := ownTrackID(matroska.Track{ID: 2, FileTrackID: 2}) + ownTrackID(matroska.Track{ID: 2}); got != "" {
		t.Errorf("a track whose IDs agree shows %q", got)
	}
}
