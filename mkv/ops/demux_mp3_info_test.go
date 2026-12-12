package ops

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/gravity-zero/mkvgo/mkv"
)

// lameMP3 is a raw MP3 of n frames (MPEG-1 layer 3, 44.1 kHz) behind an encoder's Info frame that states delay and
// padding.
func lameMP3(n, delay, padding int) []byte {
	frame := func() []byte { return append([]byte{0xFF, 0xFB, 0x90, 0x00}, make([]byte, 413)...) }
	out := frame()
	copy(out[36:], "Info")
	copy(out[44:], "LAME3.100")
	out[65], out[66], out[67] = byte(delay>>4), byte(delay<<4)|byte(padding>>8), byte(padding)
	for range n {
		out = append(out, frame()...)
	}
	return out
}

// TestDemuxOfMP3KeepsWhatADecoderDrops: an MP3 track whose last blocks carry a DiscardPadding is demuxed behind an
// Info frame that states it, so the file muxed again gives the blocks the track had, DiscardPadding included.
func TestDemuxOfMP3KeepsWhatADecoderDrops(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	raw, first, second := filepath.Join(dir, "in.mp3"), filepath.Join(dir, "first.mkv"), filepath.Join(dir, "second.mkv")
	mustNil(t, os.WriteFile(raw, lameMP3(20, 576, 1404), 0o644))
	mustNil(t, Mux(ctx, mkv.MuxOptions{OutputPath: first, Tracks: []mkv.TrackInput{{SourcePath: raw}}}))
	out := filepath.Join(dir, "out")
	mustNil(t, Demux(ctx, mkv.DemuxOptions{SourcePath: first, OutputDir: out}))
	mustNil(t, Mux(ctx, mkv.MuxOptions{OutputPath: second, Tracks: []mkv.TrackInput{{SourcePath: filepath.Join(out, "1.mp3")}}}))
	want, got := collectAllBlocks(t, first), collectAllBlocks(t, second)
	if len(got) != len(want) || len(want) != 20 {
		t.Fatalf("%d blocks back, %d in the first file, want 20 in both", len(got), len(want))
	}
	var dropped int64
	for i := range want {
		dropped += want[i].DiscardPaddingNs
		if got[i].Timecode != want[i].Timecode || got[i].DiscardPaddingNs != want[i].DiscardPaddingNs || len(got[i].Data) != len(want[i].Data) {
			t.Errorf("block %d: at %d ms, %d ns dropped, %d bytes; want at %d ms, %d ns dropped, %d bytes",
				i, got[i].Timecode, got[i].DiscardPaddingNs, len(got[i].Data), want[i].Timecode, want[i].DiscardPaddingNs, len(want[i].Data))
		}
	}
	if dropped == 0 {
		t.Fatal("the first file drops nothing from its end: the test needs a source that does")
	}
}

// TestDemuxOfMP3KeepsTheInfoFrameItsTrackOpensOn: a track whose first block is the encoder's own Info frame goes out
// as stored, with no second Info frame ahead of it.
func TestDemuxOfMP3KeepsTheInfoFrameItsTrackOpensOn(t *testing.T) {
	raw := lameMP3(3, 576, 1404)
	rate, ch := 44100.0, uint8(2)
	tr := mkv.Track{ID: 1, Type: mkv.AudioTrack, Codec: "A_MPEG/L3", SampleRate: &rate, Channels: &ch}
	var blocks []mkv.Block
	for i := 0; i*417 < len(raw); i++ {
		blocks = append(blocks, mkv.Block{TrackNumber: 1, Timecode: int64(i * 26), Keyframe: true, Data: raw[i*417 : (i+1)*417]})
	}
	src := buildMultiClusterMKV(t, t.TempDir(), "src.mkv", []mkv.Track{tr}, [][]mkv.Block{blocks}, 104)
	if got := readAll(t, filepath.Join(demuxTo(t, src, false), "1.mp3")); !bytes.Equal(got, raw) {
		t.Fatalf("%d bytes written, want the %d stored", len(got), len(raw))
	}
}
