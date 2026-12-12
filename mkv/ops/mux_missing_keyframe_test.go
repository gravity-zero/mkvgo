package ops

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gravity-zero/mkvgo/mkv"
	"github.com/gravity-zero/mkvgo/mp4"
)

// lostKeyframeH264 writes the fixture's video as a raw H.264 file that lost its second keyframe: the file, the byte the
// keyframe opened on, the fixture, and how many frames of it the file still gives (the first group, then the third on).
func lostKeyframeH264(t *testing.T, dir string) (lost string, from int, src string, kept int) {
	t.Helper()
	ctx := context.Background()
	src = filepath.Join("..", "..", "internal", "testdata", "gop2s_aac.mkv")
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
	lost = filepath.Join(dir, "lost.h264")
	mustNil(t, os.WriteFile(lost, append(append([]byte(nil), raw[:from]...), raw[to:]...), 0o644))
	return lost, from, src, keys[1] + len(frames) - keys[2]
}

// TestMuxReadsARawVideoOnPastAMissingKeyframe: a raw H.264 file that lost a keyframe, muxed alone, to Matroska and
// to MP4, comes out without the pictures up to its next one, and the span left out is reported.
func TestMuxReadsARawVideoOnPastAMissingKeyframe(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	lost, from, _, want := lostKeyframeH264(t, dir)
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
		if got := framesOfTrack(t, out, 1); len(got) != want {
			t.Fatalf("%d frames, want %d: the first group, then the source from its third keyframe on", len(got), want)
		}
	}
}

// TestMuxRefusesARawVideoThatLostAKeyframeBesideAnotherTrack: the pictures after the lost span are timed as if
// nothing were missing, so beside another track they would play early; the mux is refused, the file and the byte named.
func TestMuxRefusesARawVideoThatLostAKeyframeBesideAnotherTrack(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	lost, from, src, _ := lostKeyframeH264(t, dir)
	inputs := []mkv.TrackInput{{SourcePath: lost}, {SourcePath: src, TrackID: 2}}
	audio := filepath.Join(dir, "audio.mkv")
	mustNil(t, Mux(ctx, mkv.MuxOptions{OutputPath: audio, Tracks: inputs[1:]}))
	for name, run := range map[string]func(out string) error{
		"Mux to Matroska": func(out string) error { return Mux(ctx, mkv.MuxOptions{OutputPath: out + ".mkv", Tracks: inputs}) },
		"Mux to MP4":      func(out string) error { return mp4.Mux(ctx, mkv.MuxOptions{OutputPath: out + ".mp4", Tracks: inputs}) },
		"AddTrack":        func(out string) error { return AddTrack(ctx, audio, out+".mkv", inputs[0]) },
	} {
		out := filepath.Join(dir, "refused")
		err := run(out)
		if !errors.Is(err, mkv.ErrSourceTruncated) {
			t.Fatalf("%s: %v, want a refusal that is ErrSourceTruncated", name, err)
		}
		msg := err.Error()
		if !errors.Is(err, mkv.ErrSourceGap) || strings.Contains(msg, "declared end") {
			t.Errorf("%s: %q; want ErrSourceGap, which says nothing of a declared end", name, msg)
		}
		if n := strings.Count(msg, "lost.h264"); n != 1 {
			t.Errorf("%s: %q names the file %d times, want once", name, msg, n)
		}
		at := strings.Index(msg, "from byte ")
		var off int
		if at >= 0 {
			fmt.Sscanf(msg[at:], "from byte %d", &off)
		}
		if !strings.Contains(msg, "lost.h264") || off < from-64 || off > from+8 || !strings.Contains(msg, "mux this file alone") {
			t.Errorf("%s: %q; want the file, the byte (about %d) and what to do", name, msg, from)
		}
		for _, ext := range []string{".mkv", ".mp4"} {
			if _, serr := os.Stat(out + ext); serr == nil {
				t.Errorf("%s: an output is left at %s", name, out+ext)
			}
		}
	}
}
