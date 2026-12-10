package ops

import (
	"bytes"
	"context"
	"encoding/binary"
	"os"
	"path/filepath"
	"testing"

	"github.com/gravity-zero/mkvgo/mkv"
	"github.com/gravity-zero/mkvgo/mp4"
)

// TestMuxReadsARawVideoOnPastAMissingKeyframe: a raw H.264 file that lost a keyframe is muxed, to Matroska and to
// MP4, without the pictures up to its next one, and the span left out is reported; it was refused midway.
func TestMuxReadsARawVideoOnPastAMissingKeyframe(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	src := filepath.Join("..", "..", "internal", "testdata", "gop2s_aac.mkv")
	mustNil(t, Demux(ctx, mkv.DemuxOptions{SourcePath: src, OutputDir: dir, TrackIDs: []uint64{1}}))
	raw, err := os.ReadFile(filepath.Join(dir, "1.h264"))
	mustNil(t, err)
	frames := framesOfTrack(t, src, 1)
	var keys []int
	for i, f := range frames {
		if f.Keyframe {
			keys = append(keys, i)
		}
	}
	if len(keys) < 3 {
		t.Skip("the fixture holds fewer than three keyframes")
	}
	// Where each frame's last NAL unit sits in the raw file: the lost keyframe runs from its own to the next frame's.
	at, pos := map[int]int{}, 0
	for i := 0; i <= keys[1]+1; i++ {
		d := frames[i].Data
		var nal []byte
		for len(d) >= 4 {
			n := int(binary.BigEndian.Uint32(d))
			nal, d = d[4:4+n], d[4+n:]
		}
		j := bytes.Index(raw[pos:], nal)
		if j < 0 {
			t.Fatalf("frame %d is not found in the raw file", i)
		}
		at[i], pos = pos+j, pos+j+len(nal)
	}
	from, to := at[keys[1]]-4, at[keys[1]+1]-4
	lost := filepath.Join(dir, "lost.h264")
	mustNil(t, os.WriteFile(lost, append(append([]byte(nil), raw[:from]...), raw[to:]...), 0o644))
	for _, ext := range []string{".mkv", ".mp4"} {
		var skips []mkv.DamagedRange
		onSkip := func(r mkv.DamagedRange) { skips = append(skips, r) }
		out := filepath.Join(dir, "out"+ext)
		in := mkv.MuxOptions{OutputPath: out, Tracks: []mkv.TrackInput{{SourcePath: lost}}}
		if ext == ".mp4" {
			mustNil(t, mp4.Mux(ctx, in, mp4.Options{OnSkip: onSkip}))
		} else {
			mustNil(t, Mux(ctx, in, mkv.Options{OnSkip: onSkip}))
		}
		if len(skips) != 1 || skips[0].StartOffset < int64(from)-64 || skips[0].StartOffset > int64(from)+8 || skips[0].EndOffset <= skips[0].StartOffset {
			t.Fatalf("%s: skips %+v, want one span from about byte %d", ext, skips, from)
		}
		if ext == ".mp4" {
			continue
		}
		got := framesOfTrack(t, out, 1)
		want := keys[1] + len(frames) - keys[2]
		if len(got) != want || !got[keys[1]].Keyframe || !bytes.Equal(got[keys[1]].Data, frames[keys[2]].Data) {
			t.Fatalf("%d frames, want %d: the first group, then the source from its third keyframe on", len(got), want)
		}
	}
}
