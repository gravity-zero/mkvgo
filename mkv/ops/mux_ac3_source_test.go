package ops

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/gravity-zero/mkvgo/mkv"
	"github.com/gravity-zero/mkvgo/mkv/reader"
)

// TestMuxReadsBackTheAC3DemuxWrites: an .ac3 file is a source of a mux, and the track demuxed from the result is the
// file again.
func TestMuxReadsBackTheAC3DemuxWrites(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	var data []byte
	for i := byte(1); i <= 5; i++ { // syncframes at 48 kHz, 192 kb/s (768 bytes), 3/2 with LFE, bsid 8
		f := bytes.Repeat([]byte{i}, 768)
		copy(f, []byte{0x0B, 0x77, 0, 0, 0x14, 8 << 3, 7<<5 | 1})
		data = append(data, f...)
	}
	src := filepath.Join(dir, "in.ac3")
	mustNil(t, os.WriteFile(src, data, 0o644))
	out := filepath.Join(dir, "out.mkv")
	mustNil(t, Mux(ctx, mkv.MuxOptions{OutputPath: out, Tracks: []mkv.TrackInput{{SourcePath: src}}}))
	c, err := reader.Open(ctx, out)
	mustNil(t, err)
	if tr := c.Tracks[0]; tr.Codec != "ac3" || tr.Channels == nil || *tr.Channels != 6 || c.DurationMs != 160 {
		t.Fatalf("track %s, duration %d ms; want ac3 with 6 channels over 160 ms", tr.Codec, c.DurationMs)
	}
	mustNil(t, Demux(ctx, mkv.DemuxOptions{SourcePath: out, OutputDir: filepath.Join(dir, "d")}))
	back, err := os.ReadFile(filepath.Join(dir, "d", "1.ac3"))
	mustNil(t, err)
	if !bytes.Equal(back, data) {
		t.Fatalf("the demuxed .ac3 is %d bytes, not the %d of the file muxed", len(back), len(data))
	}
}
