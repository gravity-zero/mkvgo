package ops

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"testing"

	"github.com/gravity-zero/mkvgo/mkv"
)

// assembleGolden pins the bytes the assembling operations write: a change to what feeds them blocks leaves these alone.
var assembleGolden = map[string]string{
	"mux-one-source":          "8bdf725d28531e4974ae0d28aea9748e9cc11f1cbfaf2b482e3497c94322dc86",
	"mux-options-from":        "8bdf725d28531e4974ae0d28aea9748e9cc11f1cbfaf2b482e3497c94322dc86",
	"mux-two-sources":         "f14003aab9a863351513686c9516af5c6ae2e81ee8fed8399595e719f09bf96f",
	"mux-same-file-reordered": "7a79d5d3c503e11150c8df6a323d434e2a2bebc2cf73f833efdd6c2ef6547a9d",
	"add-track":               "66c9c585b9fc1d11009976befcaa3fb131cf885356f64db5373b0262cfac62d8",
	"reinterleave":            "4b735201523b242118ee0157471f6b142e90cc0cda74e58089bc7d0428f5d662",
	"merge":                   "63fa3c3be8222033901530db319abb31c8389cd2c5b3c4df34a6f946eda03f4e",
	"merge-subtitle":          "0654a00b50ede6d87c3e3f43178856e493e0749cc1b778d5dc807c799752d51f",
	"merge-ass":               "0b2344b98e947e5e1a457c1be1231951a6a77518b458e6a47dea616b3160776c",
	"real-sample":             "28eed8a571e88c410f69e555cc5259e17a57f86b5323459ada36e269d63aba05",
	"real-sample-subs":        "6a1ffbb2e197ee5cc8749d4a8f03744d0b3e794dbb29474b7bb2936d88a0c66a",
	"real-two-video-ass":      "d689f501d38e8ed2cf1b8df8fe9e3bd0a30d8276a3bdfcd3184a67cb432a7e60",
	"real-gop2s-aac":          "1bdd74120050789cf8845dde7fdb8bef44d35c69b6161ca508dd4fc243813214",
	"real-av1":                "c2e89ad87ece4a4680e160c0036924584dfb18468388ec8e67868c0b69a8f997",
	"real-vp9-webm":           "3455e5747474b4aff5c51ff6e624803450ad0077b2519c17413888a58240f25a",
	"real-add-track":          "3cbffb5bd90186cfbc93d27603afdda73a481644f4567ac844085cac2a5e8332",
	"real-merge-subtitle":     "547fb6b89ca3892bbdcf309ecee975721d5e96110f035f12e3520e14d78bf026",
	"real-merge-ass":          "7cf664812c1ce1b4d75a87a4e2bb45372f1b0b3c1aea24af66428e2d0487cc30",
	"real-reinterleave":       "91daaf011cf9da496900fadfb13ba842986022e1feff2a12f8e56bd27a6adce7",
}

const goldenSRT = "1\n00:00:00,050 --> 00:00:00,150\nHello\n\n2\n00:00:00,150 --> 00:00:00,400\nLonger than\nthe source\n"

const goldenASS = "[Script Info]\nScriptType: v4.00+\n\n[V4+ Styles]\nFormat: Name, Fontname, Fontsize\nStyle: Default,Arial,20\n\n" +
	"[Events]\nFormat: Layer, Start, End, Style, Name, MarginL, MarginR, MarginV, Effect, Text\n" +
	"Dialogue: 0,0:00:00.15,0:00:00.40,Default,,0,0,0,,Second in time\n" +
	"Dialogue: 1,0:00:00.05,0:00:00.15,Default,,0,0,0,,{\\i1}First{\\i0} in time\n"

// goldenCase writes its output in the working directory, from sources it builds there or takes from real: paths stay
// relative, so the bytes do not depend on where the test runs.
type goldenCase struct {
	name string
	run  func(t *testing.T, real func(name string) string) string
}

func goldenStep(n int, step int64) []int64 {
	tcs := make([]int64, n)
	for i := range tcs {
		tcs[i] = int64(i) * step
	}
	return tcs
}

func goldenMuxFrom(src string) func(t *testing.T, real func(string) string) string {
	return func(t *testing.T, real func(string) string) string {
		opts, err := MuxOptionsFrom(context.Background(), real(src))
		mustNil(t, err)
		opts.OutputPath = "out.mkv"
		mustNil(t, Mux(context.Background(), opts))
		return opts.OutputPath
	}
}

var goldenCases = []goldenCase{
	{"mux-one-source", func(t *testing.T, _ func(string) string) string {
		return buildDescribedMKV(t, ".")
	}},
	{"mux-options-from", func(t *testing.T, _ func(string) string) string {
		opts, err := MuxOptionsFrom(context.Background(), buildDescribedMKV(t, "."))
		mustNil(t, err)
		opts.OutputPath = "out.mkv"
		mustNil(t, Mux(context.Background(), opts))
		return opts.OutputPath
	}},
	{"mux-two-sources", func(t *testing.T, _ func(string) string) string {
		writeTrackMKV(t, "a.mkv", "h264", goldenStep(75, 40))
		writeTrackMKV(t, "b.mkv", "vp9", goldenStep(130, 23))
		mustNil(t, Mux(context.Background(), mkv.MuxOptions{
			OutputPath: "out.mkv",
			Title:      "Two sources",
			Tracks: []mkv.TrackInput{
				{SourcePath: "a.mkv", TrackID: 1, Language: "eng", IsDefault: true},
				{SourcePath: "b.mkv", TrackID: 1, Language: "fre", Name: "Second"},
			},
		}))
		return "out.mkv"
	}},
	{"mux-same-file-reordered", func(t *testing.T, _ func(string) string) string {
		src := buildStoredInBlocks(t, ".", "stored.mkv", 4, 4)
		mustNil(t, Mux(context.Background(), mkv.MuxOptions{
			OutputPath: "out.mkv",
			Tracks: []mkv.TrackInput{
				{SourcePath: src, TrackID: 3, Name: "Subs first"},
				{SourcePath: src, TrackID: 1, IsDefault: true},
			},
		}))
		return "out.mkv"
	}},
	{"add-track", func(t *testing.T, _ func(string) string) string {
		writeTrackMKV(t, "a.mkv", "vp9", goldenStep(60, 33))
		mustNil(t, AddTrack(context.Background(), buildTestMKV(t, "."), "out.mkv",
			mkv.TrackInput{SourcePath: "a.mkv", TrackID: 1, Language: "ger", Name: "Added"}))
		return "out.mkv"
	}},
	{"reinterleave", func(t *testing.T, _ func(string) string) string {
		mustNil(t, Reinterleave(context.Background(), buildStoredInBlocks(t, ".", "stored.mkv", 12, 6), "out.mkv"))
		return "out.mkv"
	}},
	{"merge", func(t *testing.T, _ func(string) string) string {
		writeTrackMKV(t, "a.mkv", "vp9", goldenStep(60, 33))
		mustNil(t, Merge(context.Background(), mkv.MergeOptions{
			OutputPath: "out.mkv",
			Inputs:     []mkv.MergeInput{{SourcePath: buildTestMKV(t, ".")}, {SourcePath: "a.mkv"}},
		}))
		return "out.mkv"
	}},
	{"merge-subtitle", func(t *testing.T, _ func(string) string) string {
		mustNil(t, os.WriteFile("subs.srt", []byte(goldenSRT), 0o644))
		mustNil(t, MergeSubtitle(context.Background(), buildTestMKV(t, "."), "subs.srt", "out.mkv", "fre", "Signs"))
		return "out.mkv"
	}},
	{"merge-ass", func(t *testing.T, _ func(string) string) string {
		mustNil(t, os.WriteFile("subs.ass", []byte(goldenASS), 0o644))
		mustNil(t, MergeASS(context.Background(), buildTestMKV(t, "."), "subs.ass", "out.mkv", "eng", "Styled"))
		return "out.mkv"
	}},
	{"real-sample", goldenMuxFrom("sample.mkv")},
	{"real-sample-subs", goldenMuxFrom("sample_subs.mkv")},
	{"real-two-video-ass", goldenMuxFrom("two_video_ass.mkv")},
	{"real-gop2s-aac", goldenMuxFrom("gop2s_aac.mkv")},
	{"real-av1", goldenMuxFrom("av1.mkv")},
	{"real-vp9-webm", goldenMuxFrom("vp9.webm")},
	{"real-add-track", func(t *testing.T, real func(string) string) string {
		mustNil(t, AddTrack(context.Background(), real("sample.mkv"), "out.mkv",
			mkv.TrackInput{SourcePath: real("av1.mkv"), TrackID: 1, Name: "Second video"}))
		return "out.mkv"
	}},
	{"real-merge-subtitle", func(t *testing.T, real func(string) string) string {
		mustNil(t, os.WriteFile("subs.srt", []byte(goldenSRT), 0o644))
		mustNil(t, MergeSubtitle(context.Background(), real("sample.mkv"), "subs.srt", "out.mkv", "eng", ""))
		return "out.mkv"
	}},
	{"real-merge-ass", func(t *testing.T, real func(string) string) string {
		mustNil(t, os.WriteFile("subs.ass", []byte(goldenASS), 0o644))
		mustNil(t, MergeASS(context.Background(), real("sample_subs.mkv"), "subs.ass", "out.mkv", "eng", ""))
		return "out.mkv"
	}},
	{"real-reinterleave", func(t *testing.T, real func(string) string) string {
		mustNil(t, Reinterleave(context.Background(), real("sample_subs.mkv"), "out.mkv"))
		return "out.mkv"
	}},
}

// TestAssembledOutputsKeepTheirBytes: each assembling operation writes the bytes pinned for it, twice over, from two
// different directories.
func TestAssembledOutputsKeepTheirBytes(t *testing.T) {
	fixtures, err := filepath.Abs("../../internal/testdata")
	mustNil(t, err)
	for _, tc := range goldenCases {
		t.Run(tc.name, func(t *testing.T) {
			var got [2]string
			for i := range got {
				t.Run([]string{"first", "second"}[i], func(t *testing.T) {
					t.Chdir(t.TempDir())
					out := tc.run(t, func(name string) string {
						mustNil(t, os.WriteFile(name, readAll(t, filepath.Join(fixtures, name)), 0o644))
						return name
					})
					sum := sha256.Sum256(readAll(t, out))
					got[i] = hex.EncodeToString(sum[:])
				})
			}
			if got[0] != got[1] {
				t.Fatalf("the output is not the same twice: %s then %s", got[0], got[1])
			}
			if got[0] != assembleGolden[tc.name] {
				t.Errorf("%q: %q,", tc.name, got[0])
			}
		})
	}
}
