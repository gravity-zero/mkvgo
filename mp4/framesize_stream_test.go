package mp4

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/gravity-zero/mkvgo/internal/codec/flac"
	"github.com/gravity-zero/mkvgo/mkv"
)

// flacFrame4096 opens on a frame header stating blocks of 4096 samples, each its own size when variable.
func flacFrame4096(number int, variable bool) []byte {
	h := []byte{0xFF, 0xF8, 0xC0, 0x18, byte(number % 128)}
	if variable {
		h[1] = 0xF9
	}
	return append(h, flac.CRC8(h), 1, 2, 3)
}

// flacOpenConfig is a STREAMINFO whose block sizes differ: the configuration states no frame size.
var flacOpenConfig = append([]byte("fLaC"), append([]byte{0x80, 0, 0, 34, 0x00, 0x10, 0x10, 0x00, 0, 0, 0, 0, 0, 0, 0x0B, 0xB8, 0x02, 0xF0, 0, 0, 0, 0}, make([]byte, 16)...)...)

// An Opus packet and a FLAC frame of a fixed-size stream state their own length: the full pass, PlanHLS and a growing
// plan time them on it, where two millisecond timecodes measure another.
func TestOpusAndFLACFramesStateTheirSize(t *testing.T) {
	opusHead := []byte{'O', 'p', 'u', 's', 'H', 'e', 'a', 'd', 1, 2, 0, 0, 0x80, 0xBB, 0, 0, 0, 0, 0}
	at := func(samples int) func(int) int64 {
		return func(block int) int64 { return (int64(block)*int64(samples)*1000 + 24000) / 48000 }
	}
	for _, tc := range []struct {
		name  string
		audio lacedAudio
		want  int64
	}{
		{"opus 2.5 ms", lacedAudio{codec: "opus", private: opusHead, perLace: 3, blockPts: at(3 * 120),
			frame: func(b, i int) []byte { return []byte{0xE4, byte(b), byte(i)} }}, 120},
		{"flac 4096", lacedAudio{codec: "flac", private: flacOpenConfig, perLace: 2, blockPts: at(2 * 4096),
			frame: func(b, i int) []byte { return flacFrame4096(2*b+i, false) }}, 4096},
		{"flac variable", lacedAudio{codec: "flac", private: flacOpenConfig, perLace: 2, blockPts: at(2 * 4096),
			frame: func(b, i int) []byte { return flacFrame4096(2*b+i, true) }}, gridSpread},
	} {
		t.Run(tc.name, func(t *testing.T) {
			src, frames := buildLacedAudioFixture(t, tc.audio, 20_000, 0)
			if grid := assertGrowingMatchesPlanHLS(t, src); grid != tc.want {
				t.Errorf("gridTS = %d, want %d", grid, tc.want)
			}
			if tc.want <= 0 {
				return
			}
			out := filepath.Join(t.TempDir(), "hls")
			if err := RemuxToHLS(context.Background(), src, out, Options{SegmentMs: 2000}); err != nil {
				t.Fatal(err)
			}
			full, err := os.ReadFile(filepath.Join(out, "init_a1.mp4"))
			if err != nil {
				t.Fatal(err)
			}
			plan, err := PlanHLS(context.Background(), src, Options{SegmentMs: 2000})
			if err != nil {
				t.Fatal(err)
			}
			init, _, err := plan.Resource(context.Background(), "init_a1.mp4")
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(init, full) {
				t.Error("the plan's init differs from the full pass's")
			}
			if got, want := mdhdDuration(t, full), int64(frames)*tc.want; got != want {
				t.Errorf("duration %d ticks, want %d (%d frames of %d)", got, want, frames, tc.want)
			}
			assertNoDriftBothModes(t, src, 2000)
		})
	}
}

// An Opus packet's length may change from one to the next: a first packet the blocks contradict is not believed.
func TestOpusSizeIsHeldToTheMeasure(t *testing.T) {
	rate := 48000.0
	tr := &outTrack{mkv: mkv.Track{Type: mkv.AudioTrack, Codec: "opus", SampleRate: &rate}}
	tr.learnFrame([]byte{0xFC, 1, 2}) // 20 ms
	for _, tc := range []struct{ measured, want int64 }{
		{960, 960}, {976, 960}, {1920, gridSpread}, {1026, gridSpread},
	} {
		if got := settleStride(snapGridTS(tc.measured, tr, 48000), nil, tr, 48000, 0, 0, 0); got != tc.want {
			t.Errorf("measured %d: %d, want %d", tc.measured, got, tc.want)
		}
	}
}
