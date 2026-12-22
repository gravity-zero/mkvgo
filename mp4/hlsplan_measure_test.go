package mp4

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"testing"
)

// With Options.MeasureBandwidth nothing a plan serves differs from what the full pass writes, the manifests included.
func TestMeasuredPlanServesTheFullPassManifests(t *testing.T) {
	ctx := context.Background()
	at := func(samples int64) func(int) int64 {
		return func(b int) int64 { return (int64(b)*samples*1000 + 24000) / 48000 }
	}
	sources := map[string]lacedAudio{
		"laced opus":  {codec: "opus", private: opusTestHead, perLace: 4, blockPts: at(4 * 960), frame: func(b, i int) []byte { return append([]byte{0xFC, byte(b)}, make([]byte, b%90+2)...) }},
		"unlaced aac": {codec: "aac", private: []byte{0x11, 0x90}, perLace: 1, blockPts: at(1024), frame: func(b, i int) []byte { return make([]byte, 20+b%300) }},
	}
	modes := map[string]Options{
		"plain":       {},
		"no I-frames": {NoIFrames: true},
		"network":     {SourceAccess: SourceNetwork},
		"aes-128":     {Encrypt: &HLSEncryption{Key: bytes.Repeat([]byte{7}, 16), KeyURI: "key"}},
	}
	for name, a := range sources {
		src, _ := buildLacedAudioFixture(t, a, 20_000, 0)
		for mode, o := range modes {
			t.Run(name+" "+mode, func(t *testing.T) {
				o.SegmentMs, o.MeasureBandwidth = 4000, true
				dir := filepath.Join(t.TempDir(), "hls")
				if err := RemuxToHLS(ctx, src, dir, o); err != nil {
					t.Fatal(err)
				}
				plan, err := PlanHLS(ctx, src, o)
				if err != nil {
					t.Fatal(err)
				}
				entries, err := os.ReadDir(dir)
				if err != nil {
					t.Fatal(err)
				}
				for _, e := range entries {
					want, err := os.ReadFile(filepath.Join(dir, e.Name()))
					if err != nil {
						t.Fatal(err)
					}
					if got, _, err := plan.Resource(ctx, e.Name()); err != nil || !bytes.Equal(got, want) {
						t.Errorf("%s differs from the full pass (%v)\n%s\nwant\n%s", e.Name(), err, printable(got), printable(want))
					}
				}
			})
		}
	}
}

func printable(b []byte) []byte {
	if bytes.HasPrefix(b, []byte("#EXTM3U")) || bytes.HasPrefix(b, []byte("<?xml")) {
		return b
	}
	return nil
}

// An ABR master over measured plans is the one the full pass writes.
func TestMeasuredABRPlanServesTheFullPassMaster(t *testing.T) {
	ctx := context.Background()
	src, _ := buildLacedAudioFixture(t, lacedAudio{codec: "aac", private: []byte{0x11, 0x90}, perLace: 1,
		blockPts: func(b int) int64 { return (int64(b)*1024*1000 + 24000) / 48000 },
		frame:    func(b, i int) []byte { return make([]byte, 20+b%300) }}, 20_000, 0)
	o := Options{SegmentMs: 4000, MeasureBandwidth: true}
	dir := filepath.Join(t.TempDir(), "abr")
	if err := RemuxToABR(ctx, []string{src, src}, dir, o); err != nil {
		t.Fatal(err)
	}
	plan, err := PlanABR(ctx, []string{src, src}, o)
	if err != nil {
		t.Fatal(err)
	}
	want, err := os.ReadFile(filepath.Join(dir, "master.m3u8"))
	if err != nil {
		t.Fatal(err)
	}
	if got := plan.MasterPlaylist(); !bytes.Equal(got, want) {
		t.Errorf("master:\n%s\nwant\n%s", got, want)
	}
}

// A FLAC frame states its place: windows opening on a timecode rounded to the millisecond keep every frame whole.
func TestFLACWindowsKeepTheSampleClock(t *testing.T) {
	sizes := []int{4096, 1152, 1000, 2304, 4096, 4000}
	fixed := append([]byte(nil), flacOpenConfig...)
	fixed[8], fixed[9] = fixed[10], fixed[11]
	first := func(b int) (at int) {
		for i := range b {
			at += sizes[i%len(sizes)]
		}
		return at
	}
	variable := lacedAudio{codec: "flac", private: flacOpenConfig, perLace: 1, rate: 44100,
		blockPts: func(b int) int64 { return (int64(first(b))*1000 + 22050) / 44100 },
		frame:    func(b, i int) []byte { return flacFrameOf(first(b), sizes[b%len(sizes)]) }}
	numbered := lacedAudio{codec: "flac", private: fixed, perLace: 1, rate: 44100,
		blockPts: func(b int) int64 { return (int64(b)*4096*1000 + 22050) / 44100 },
		frame:    func(b, i int) []byte { return flacFrame4096(b, false) }}
	for name, a := range map[string]lacedAudio{"variable": variable, "fixed": numbered} {
		t.Run(name, func(t *testing.T) {
			src, _ := buildLacedAudioFixture(t, a, 30_000, 0)
			assertGrowingMatchesPlanHLS(t, src)
			for mode, got := range lacedOutputs(t, src) {
				at := int64(0)
				for i, f := range got {
					want := int64(4096)
					if name == "variable" {
						want = int64(sizes[i%len(sizes)])
					}
					if f != [2]int64{at, want} {
						t.Fatalf("%s: frame %d is %v, want [%d %d]", mode, i, f, at, want)
					}
					at += want
				}
			}
		})
	}
}
