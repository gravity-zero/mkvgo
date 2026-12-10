package ops

import (
	"bytes"
	"context"
	"path/filepath"
	"testing"

	"github.com/gravity-zero/mkvgo/mkv"
	"github.com/gravity-zero/mkvgo/mkv/reader"
)

// TestMuxReadsBackTheTheoraDemuxWrites: a Theora track is demuxed to an Ogg file (.ogv), which a mux reads back
// into the same track: the headers, the frames, their times and the keyframes.
func TestMuxReadsBackTheTheoraDemuxWrites(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	src := filepath.Join("..", "..", "internal", "testdata", "theora.mkv")
	mustNil(t, Demux(ctx, mkv.DemuxOptions{SourcePath: src, OutputDir: dir}))
	if names := dirNames(t, dir); len(names) != 1 || names[0] != "1.ogv" {
		t.Fatalf("files %v, want 1.ogv", names)
	}
	out := filepath.Join(dir, "back.mkv")
	mustNil(t, Mux(ctx, mkv.MuxOptions{OutputPath: out, Tracks: []mkv.TrackInput{{SourcePath: filepath.Join(dir, "1.ogv")}}}))
	want, got := framesOfTrack(t, src, 1), framesOfTrack(t, out, 1)
	if len(want) == 0 || len(got) != len(want) {
		t.Fatalf("%d frames, want %d", len(got), len(want))
	}
	for i := range want {
		if got[i].Timecode != want[i].Timecode || got[i].Keyframe != want[i].Keyframe || !bytes.Equal(got[i].Data, want[i].Data) {
			t.Fatalf("frame %d: at %d ms, key %v, %d bytes; want %d ms, key %v, %d bytes", i, got[i].Timecode, got[i].Keyframe, len(got[i].Data), want[i].Timecode, want[i].Keyframe, len(want[i].Data))
		}
	}
	a, err := reader.Open(ctx, src)
	mustNil(t, err)
	b, err := reader.Open(ctx, out)
	mustNil(t, err)
	ta, tb := a.Tracks[0], b.Tracks[0]
	if tb.Codec != ta.Codec || !bytes.Equal(tb.CodecPrivate, ta.CodecPrivate) || tb.DefaultDurationNs != ta.DefaultDurationNs ||
		tb.Width == nil || *tb.Width != *ta.Width || tb.Height == nil || *tb.Height != *ta.Height {
		t.Errorf("track: codec %q, %d bytes of CodecPrivate, %d ns a frame; want %q, %d bytes, %d ns", tb.Codec, len(tb.CodecPrivate), tb.DefaultDurationNs, ta.Codec, len(ta.CodecPrivate), ta.DefaultDurationNs)
	}
}
