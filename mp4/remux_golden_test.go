package mp4

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"testing"

	"github.com/gravity-zero/mkvgo/mkv"
)

// remuxGolden pins the bytes the remuxes and the MP4 mux write: a change to what feeds them blocks leaves these alone.
var remuxGolden = map[string]string{
	"to-mp4-synth":                 "ef670ea482bde675b29dae6c6aeac6167ecf09fb2bc72fbde148fa5b378c4b6d",
	"to-mp4-synth-faststart":       "3888187054eac25463981fbc54d109ad92a77a37194332971929f86471203036",
	"to-mp4-synth-faststart-temp":  "3888187054eac25463981fbc54d109ad92a77a37194332971929f86471203036",
	"to-mp4-synth-hashes":          "2dbb770b139e21d5ea5aa14c80263212c6f75d0e95869ec7c2cba4ca27d9896c",
	"to-mp4-sample":                "222c032170bb79bdbd048435f8fac5f0898e8f34a21da073d0a580157e05ae6c",
	"to-mp4-sample-faststart":      "8950c7afe078b6865af48fd050677f4b342a3f0a7b0a44e0f0af133a8ee1334f",
	"to-mp4-sample-faststart-temp": "8950c7afe078b6865af48fd050677f4b342a3f0a7b0a44e0f0af133a8ee1334f",
	"to-mp4-sample-subs":           "9f7100a3ab566851417ebf72276bc0799017ecf982a438840cf78297e1126052",
	"to-mp4-gop2s-aac":             "d04253a767a2bb407352325f1af409b4bbcfb50aece323b5174af89f98b5cad2",
	"to-mp4-two-video-ass-flat":    "e3bd567f0d6e267d31f192d4e7a8c255c217e57a0c573bba1a01328de50336a9",
	"to-mp4-av1":                   "99bdcbf75175f7fbc40f21b3190e2ae03310d817be22e00e9bda1e9b65ae6e1f",
	"to-mp4-vp9":                   "93c2f415bfa603b81f022c843414e5a2aa80eb096971fe6dcdc38070282af0b2",
	"from-mp4-bframes-aac":         "ea0c0084988a48db16e120082fd45bcc7b9d493db92759aa8e9ddaabcbd42f4f",
	"from-mp4-negative-cts":        "be08b80de99ddfa688c434e93fd4c1b7c4599516b5fe18f66ae45ed6bda9b72e",
	"from-mp4-interleaved":         "01cde7c39191de2d43d7a78c7fcdd3d33b9bd266cb22acabc58d0f18df807cbf",
	"from-mp4-hevc-opengop":        "6ee1a1d5e3edc74db6729a86c058b9c2459088a9e104a957e0ee765342267e01",
	"from-mp4-offset-ts48k":        "6a93668bd1b7b07a64985bdff9e1b5664945d1081344050572a5c22fb7b40e4e",
	"from-mov-quicktime":           "480ebabaf4b2bef165dedd0db28897a2152e51b1d2469dc11af03828993eee1d",
	"merge-mp4":                    "6add47b448058e6a3bc1334161514d4733b5ed259129cfecd97c771950faad57",
	"mux-mp4":                      "cc2d25045706a4424845cd62b1ae71d2739972d5eae7b0a5f7ccd69f74e40b7d",
	"merge-subtitle-mp4":           "e50ff96aaba33f16be67e30b918e85be444cd2dea5cd6cd4297803eb9ccfde7d",
}

// hintedFile is a local file that takes range hints, as a remote reader does: it sends a fast start through its
// temporary file.
type hintedFile struct{ *os.File }

func (hintedFile) HintRange(off, end int64) {}

func hintedFS() *mkv.FS {
	return &mkv.FS{Open: func(p string) (mkv.ReadSeekCloser, error) {
		f, err := os.Open(p)
		if err != nil {
			return nil, err
		}
		return hintedFile{f}, nil
	}}
}

type remuxGoldenCase struct {
	name string
	run  func(t *testing.T, dst string) error
}

func goldenToMP4(src func(t *testing.T) string, o Options) func(t *testing.T, dst string) error {
	return func(t *testing.T, dst string) error {
		return RemuxToMP4(context.Background(), src(t), dst, o)
	}
}

func goldenFromMP4(name string) func(t *testing.T, dst string) error {
	return func(t *testing.T, dst string) error {
		return RemuxFromMP4(context.Background(), realFixture(name), dst)
	}
}

func goldenSynth(t *testing.T) string {
	return buildMKV(t, synthFixtureTracks(), synthFixtureBlocks(0))
}

func goldenReal(name string) func(t *testing.T) string {
	return func(*testing.T) string { return realFixture(name) }
}

var remuxGoldenCases = []remuxGoldenCase{
	{"to-mp4-synth", goldenToMP4(goldenSynth, Options{})},
	{"to-mp4-synth-faststart", goldenToMP4(goldenSynth, Options{FastStart: true})},
	{"to-mp4-synth-faststart-temp", goldenToMP4(goldenSynth, Options{FastStart: true, FS: hintedFS()})},
	{"to-mp4-synth-hashes", goldenToMP4(goldenSynth, Options{ContentHashes: true})},
	{"to-mp4-sample", goldenToMP4(goldenReal("sample.mkv"), Options{})},
	{"to-mp4-sample-faststart", goldenToMP4(goldenReal("sample.mkv"), Options{FastStart: true})},
	{"to-mp4-sample-faststart-temp", goldenToMP4(goldenReal("sample.mkv"), Options{FastStart: true, FS: hintedFS()})},
	{"to-mp4-sample-subs", goldenToMP4(goldenReal("sample_subs.mkv"), Options{FastStart: true})},
	{"to-mp4-gop2s-aac", goldenToMP4(goldenReal("gop2s_aac.mkv"), Options{FastStart: true, ContentHashes: true})},
	{"to-mp4-two-video-ass-flat", goldenToMP4(goldenReal("two_video_ass.mkv"), Options{FlattenStyledSubs: true})},
	{"to-mp4-av1", goldenToMP4(goldenReal("av1.mkv"), Options{})},
	{"to-mp4-vp9", goldenToMP4(goldenReal("vp9.webm"), Options{})},
	{"from-mp4-bframes-aac", goldenFromMP4("bframes_aac.mp4")},
	{"from-mp4-negative-cts", goldenFromMP4("negative_cts.mp4")},
	{"from-mp4-interleaved", goldenFromMP4("interleaved.mp4")},
	{"from-mp4-hevc-opengop", goldenFromMP4("hevc_opengop.mp4")},
	{"from-mp4-offset-ts48k", goldenFromMP4("offset_ts48k.mp4")},
	{"from-mov-quicktime", goldenFromMP4("quicktime.mov")},
	{"merge-mp4", func(t *testing.T, dst string) error {
		return Merge(context.Background(), mkv.MergeOptions{OutputPath: dst, Inputs: []mkv.MergeInput{
			{SourcePath: realFixture("bframes_aac.mp4")}, {SourcePath: realFixture("offset_ts48k.mp4")},
		}})
	}},
	{"mux-mp4", func(t *testing.T, dst string) error {
		return Mux(context.Background(), mkv.MuxOptions{OutputPath: dst, Title: "Muxed", Tracks: []mkv.TrackInput{
			{SourcePath: realFixture("offset_ts48k.mp4"), TrackID: 1, Language: "fre", Name: "First"},
			{SourcePath: realFixture("bframes_aac.mp4"), TrackID: 1, IsDefault: true},
		}})
	}},
	{"merge-subtitle-mp4", func(t *testing.T, dst string) error {
		srt := filepath.Join(filepath.Dir(dst), "subs.srt")
		if err := os.WriteFile(srt, []byte("1\n00:00:00,050 --> 00:00:00,150\nHello\n\n2\n00:00:00,150 --> 00:00:00,400\nTwo\nlines\n"), 0o644); err != nil {
			return err
		}
		return MergeSubtitle(context.Background(), realFixture("bframes_aac.mp4"), srt, dst, "eng", "Signs")
	}},
}

// TestRemuxedOutputsKeepTheirBytes: each remux and each MP4 mux writes the bytes pinned for it, twice over.
func TestRemuxedOutputsKeepTheirBytes(t *testing.T) {
	for _, tc := range remuxGoldenCases {
		t.Run(tc.name, func(t *testing.T) {
			var got [2]string
			for i := range got {
				dst := filepath.Join(t.TempDir(), "out")
				if err := tc.run(t, dst); err != nil {
					t.Fatal(err)
				}
				data, err := os.ReadFile(dst)
				if err != nil {
					t.Fatal(err)
				}
				sum := sha256.Sum256(data)
				got[i] = hex.EncodeToString(sum[:])
			}
			if got[0] != got[1] {
				t.Fatalf("the output is not the same twice: %s then %s", got[0], got[1])
			}
			if got[0] != remuxGolden[tc.name] {
				t.Errorf("%q: %q,", tc.name, got[0])
			}
		})
	}
}
