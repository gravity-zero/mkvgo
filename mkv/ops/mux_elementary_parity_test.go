package ops

import (
	"bytes"
	"context"
	"path/filepath"
	"testing"

	"github.com/gravity-zero/mkvgo/mkv"
	"github.com/gravity-zero/mkvgo/mkv/reader"
)

// TestMuxReadsBackWhatDemuxWritesOfEachCodec: the file Demux writes for a track of these codecs is one a mux reads
// back into the same track - the frames, their times, the keyframes, and what the track states of itself.
func TestMuxReadsBackWhatDemuxWritesOfEachCodec(t *testing.T) {
	ctx := context.Background()
	for _, c := range []struct{ fixture, file string }{
		{"mp3.mkv", "1.mp3"},
		{"mp2.mkv", "1.mp2"},
		{"dts.mkv", "1.dts"},
		{"truehd.mkv", "1.truehd"},
		{"mlp.mkv", "1.mlp"},
		{"mpeg2.mkv", "1.mpeg2video"},
		{"mpeg1.mkv", "1.mpeg1video"},
	} {
		t.Run(c.fixture, func(t *testing.T) {
			dir := t.TempDir()
			src := filepath.Join("..", "..", "internal", "testdata", c.fixture)
			mustNil(t, Demux(ctx, mkv.DemuxOptions{SourcePath: src, OutputDir: dir}))
			if names := dirNames(t, dir); len(names) != 1 || names[0] != c.file {
				t.Fatalf("files %v, want %s", names, c.file)
			}
			out := filepath.Join(dir, "back.mkv")
			mustNil(t, Mux(ctx, mkv.MuxOptions{OutputPath: out, Tracks: []mkv.TrackInput{{SourcePath: filepath.Join(dir, c.file)}}}))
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
			if tb.Codec != ta.Codec || tb.Type != ta.Type || !bytes.Equal(tb.CodecPrivate, ta.CodecPrivate) {
				t.Errorf("track: %s %q with %d bytes of CodecPrivate, want %s %q with %d", tb.Type, tb.Codec, len(tb.CodecPrivate), ta.Type, ta.Codec, len(ta.CodecPrivate))
			}
			if d := tb.DefaultDurationNs - ta.DefaultDurationNs; ta.DefaultDurationNs != 0 && (d < -1 || d > 1) { // a writer may round it down
				t.Errorf("DefaultDuration %d ns, want %d", tb.DefaultDurationNs, ta.DefaultDurationNs)
			}
			if ta.SampleRate != nil && (tb.SampleRate == nil || *tb.SampleRate != *ta.SampleRate || tb.Channels == nil || *tb.Channels != *ta.Channels) {
				t.Errorf("audio: %v Hz, %v channels; want %v Hz, %d channels", tb.SampleRate, tb.Channels, *ta.SampleRate, *ta.Channels)
			}
			if ta.Width != nil && (tb.Width == nil || *tb.Width != *ta.Width || tb.Height == nil || *tb.Height != *ta.Height) {
				t.Errorf("picture: %v x %v, want %d x %d", tb.Width, tb.Height, *ta.Width, *ta.Height)
			}
		})
	}
}
