package ops

import (
	"context"
	"encoding/hex"
	"errors"
	"path/filepath"
	"testing"

	"github.com/gravity-zero/mkvgo/mkv"
	"github.com/gravity-zero/mkvgo/mp4"
)

func reorderOf(t *testing.T, path string) VideoReorder {
	t.Helper()
	r, err := VideoReorderDepth(context.Background(), path)
	if err != nil {
		t.Fatalf("%s: %v", filepath.Base(path), err)
	}
	return *r
}

// TestVideoReorderDepthMeasuresWhatNothingDeclares: a stream whose parameter sets state no depth is measured on its
// first frames, on Matroska and on MP4 - one frame held back when B-frames sit between references, none without.
func TestVideoReorderDepthMeasuresWhatNothingDeclares(t *testing.T) {
	dir := t.TempDir()
	for _, tc := range []struct {
		name      string
		reordered bool
		depth     int
	}{{"reordered", true, 1}, {"in order", false, 0}} {
		src := landingMKV(t, dir, tc.name+".mkv", 6, tc.reordered)
		m4 := filepath.Join(dir, tc.name+".mp4")
		mustNil(t, mp4.RemuxToMP4(context.Background(), src, m4))
		for _, path := range []string{src, m4} {
			want := VideoReorder{TrackID: 1, Depth: tc.depth, MeasuredFrames: reorderMeasureFrames}
			if got := reorderOf(t, path); got != want {
				t.Errorf("%s: %+v, want %+v", filepath.Base(path), got, want)
			}
		}
	}
}

// TestVideoReorderDepthKeepsTheDeclaredOne: a depth the configuration record declares is returned as it is, even
// where the first frames show less.
func TestVideoReorderDepthKeepsTheDeclaredOne(t *testing.T) {
	x264Pyramid, err := hex.DecodeString("0164000cffe100186764000cacd941419f9f011000003e90000bb800f142996001000668ebe3cb22c0fdf8f800")
	mustNil(t, err)
	video := videoTrack(1)
	video.CodecPrivate = x264Pyramid
	path := buildMinimalMKV(t, t.TempDir(), "declared.mkv", []mkv.Track{video}, []mkv.Block{
		{TrackNumber: 1, Timecode: 0, Keyframe: true, Data: []byte{0, 0, 0, 1, 0x65}},
		{TrackNumber: 1, Timecode: 40, Data: []byte{0, 0, 0, 1, 0x41}},
	}, 1000)
	if got, want := reorderOf(t, path), (VideoReorder{TrackID: 1, Depth: 2, Declared: true}); got != want {
		t.Errorf("%+v, want %+v", got, want)
	}
}

// TestVideoReorderDepthReadsParameterSetsInTheStream: an HEVC whose configuration record holds no parameter set
// declares its depth in its first keyframe, and that is the one returned - not the lesser one its frames show.
func TestVideoReorderDepthReadsParameterSetsInTheStream(t *testing.T) {
	x265, err := hex.DecodeString("0101600000009000000000003cf000fcfdf8f800000f03200001001840010c01ffff01600000030090000003000003003c959809" +
		"210001002942010101600000030090000003000003003ca00a080b9f796566924caf01680800001f480002ee0040" +
		"22000100074401c172b46240")
	mustNil(t, err)
	// The record's parameter sets move into the keyframe, each behind its 4-byte length.
	var frame []byte
	p := x265[23:]
	for a := 0; a < int(x265[22]); a++ {
		count := int(p[1])<<8 | int(p[2])
		p = p[3:]
		for i := 0; i < count; i++ {
			n := int(p[0])<<8 | int(p[1])
			frame = append(frame, 0, 0, byte(n>>8), byte(n))
			frame = append(frame, p[2:2+n]...)
			p = p[2+n:]
		}
	}
	bare := append([]byte(nil), x265[:23]...)
	bare[22] = 0
	video := videoTrack(1)
	video.Codec, video.CodecPrivate = "hevc", bare
	path := buildMinimalMKV(t, t.TempDir(), "inband.mkv", []mkv.Track{video}, []mkv.Block{
		{TrackNumber: 1, Timecode: 0, Keyframe: true, Data: frame},
		{TrackNumber: 1, Timecode: 40, Data: []byte{0, 0, 0, 1, 0x02}},
	}, 1000)
	if got, want := reorderOf(t, path), (VideoReorder{TrackID: 1, Depth: 2, Declared: true}); got != want {
		t.Errorf("%+v, want %+v", got, want)
	}
}

// TestVideoReorderDepthNeedsAVideoTrack: a file without video is refused by name.
func TestVideoReorderDepthNeedsAVideoTrack(t *testing.T) {
	path := buildMinimalMKV(t, t.TempDir(), "audio.mkv", []mkv.Track{audioTrack(2)}, []mkv.Block{
		{TrackNumber: 2, Timecode: 0, Keyframe: true, Data: []byte("a")},
	}, 1000)
	if _, err := VideoReorderDepth(context.Background(), path); !errors.Is(err, ErrNoVideo) {
		t.Fatalf("err = %v, want ErrNoVideo", err)
	}
}

func TestMeasuredReorderDepth(t *testing.T) {
	for _, tc := range []struct {
		pts  []int64
		want int
	}{
		{nil, 0},
		{[]int64{0, 40, 80}, 0},
		{[]int64{0, 120, 40, 80}, 1},
		{[]int64{0, 160, 80, 40, 120}, 2},
	} {
		if got := measuredReorderDepth(tc.pts); got != tc.want {
			t.Errorf("%v: depth %d, want %d", tc.pts, got, tc.want)
		}
	}
}
