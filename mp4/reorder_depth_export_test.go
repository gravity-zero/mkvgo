package mp4

import (
	"encoding/hex"
	"testing"

	"github.com/gravity-zero/mkvgo/mkv"
)

// ReorderDepth tells a depth of zero the stream declares from a depth nothing states.
func TestReorderDepthSaysWhetherItIsDeclared(t *testing.T) {
	unhex := func(s string) []byte {
		b, err := hex.DecodeString(s)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	x264Pyramid := unhex("0164000cffe100186764000cacd941419f9f011000003e90000bb800f142996001000668ebe3cb22c0fdf8f800")
	x264NoB := unhex("0164000cffe100176764000cacb60a0cfcf808800001f480005dc0078a157001000668eac3cb22c0fdf8f800")
	x265 := unhex("0101600000009000000000003cf000fcfdf8f800000f03200001001840010c01ffff01600000030090000003000003003c959809" +
		"210001002942010101600000030090000003000003003ca00a080b9f796566924caf01680800001f480002ee0040" +
		"22000100074401c172b46240")
	cases := []struct {
		name     string
		track    mkv.Track
		depth    int
		declared bool
	}{
		{"x264 B-pyramid", mkv.Track{Codec: "h264", CodecPrivate: x264Pyramid}, 2, true},
		{"x264 without B-frames", mkv.Track{Codec: "h264", CodecPrivate: x264NoB}, 0, true},
		{"x265 B-pyramid", mkv.Track{Codec: "hevc", CodecPrivate: x265}, 2, true},
		{"no record", mkv.Track{Codec: "h264"}, 0, false},
		{"a truncated record", mkv.Track{Codec: "h264", CodecPrivate: x264Pyramid[:20]}, 0, false},
		{"another codec", mkv.Track{Codec: "vp9", CodecPrivate: x264Pyramid}, 0, false},
	}
	for _, tc := range cases {
		depth, declared := ReorderDepth(&tc.track)
		if depth != tc.depth || declared != tc.declared {
			t.Errorf("%s: ReorderDepth = %d, %v, want %d, %v", tc.name, depth, declared, tc.depth, tc.declared)
		}
	}
}
