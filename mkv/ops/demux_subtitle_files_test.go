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

// subtitleTrackOf is the ID of the first track of the file at path whose codec is codec, 0 for none.
func subtitleTrackOf(t *testing.T, path, codec string) uint64 {
	t.Helper()
	c, err := reader.Open(context.Background(), path)
	mustNil(t, err)
	for _, tr := range c.Tracks {
		if tr.Codec == codec {
			return tr.ID
		}
	}
	return 0
}

// cuesOf are the blocks of track id, for comparing a subtitle track with another.
func cuesOf(t *testing.T, path string, id uint64) []mkv.Block {
	t.Helper()
	var out []mkv.Block
	for _, b := range collectAllBlocks(t, path) {
		if b.TrackNumber == id {
			out = append(out, b)
		}
	}
	return out
}

// TestDemuxWritesSubtitleFilesMuxReadsBack: a text subtitle track is demuxed to the file of its format - SRT, ASS,
// WebVTT, cues numbered and timed - which a mux takes back with the same cues, where the texts were written one
// after the other, their times lost, under the format's name.
func TestDemuxWritesSubtitleFilesMuxReadsBack(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	vtt := filepath.Join(dir, "in.vtt")
	mustNil(t, os.WriteFile(vtt, []byte("WEBVTT\n\nNOTE a note kept\n\nfirst\n00:00:01.000 --> 00:00:02.500 line:10%\nHello <i>there</i>\n\n00:00:03.000 --> 00:00:04.000\nTwo\nlines\n"), 0o644))
	vttMKV := filepath.Join(dir, "vtt.mkv")
	mustNil(t, Mux(ctx, mkv.MuxOptions{OutputPath: vttMKV, Tracks: []mkv.TrackInput{{SourcePath: vtt}}}))
	for name, tc := range map[string]struct{ src, codec, ext string }{
		"srt":    {filepath.Join("..", "..", "internal", "testdata", "sample_subs.mkv"), "srt", ".srt"},
		"ass":    {filepath.Join("..", "..", "internal", "testdata", "two_video_ass.mkv"), "ass", ".ass"},
		"webvtt": {vttMKV, "webvtt", ".vtt"},
	} {
		id := subtitleTrackOf(t, tc.src, tc.codec)
		if id == 0 {
			t.Fatalf("%s: the fixture holds no %s track", name, tc.codec)
		}
		want := cuesOf(t, tc.src, id)
		out := filepath.Join(dir, name)
		mustNil(t, Demux(ctx, mkv.DemuxOptions{SourcePath: tc.src, OutputDir: out, TrackIDs: []uint64{id}}))
		names := dirNames(t, out)
		if len(names) != 1 || filepath.Ext(names[0]) != tc.ext {
			t.Fatalf("%s: files %v, want one %s", name, names, tc.ext)
		}
		back := filepath.Join(dir, name+".mkv")
		if err := Mux(ctx, mkv.MuxOptions{OutputPath: back, Tracks: []mkv.TrackInput{{SourcePath: filepath.Join(out, names[0])}}}); err != nil {
			t.Fatalf("%s: mux of the demuxed file: %v", name, err)
		}
		got := cuesOf(t, back, 1)
		if len(got) != len(want) || len(want) == 0 {
			t.Fatalf("%s: %d cues back, want %d", name, len(got), len(want))
		}
		for i := range want {
			if got[i].Timecode != want[i].Timecode || got[i].Duration != want[i].Duration || !bytes.Equal(got[i].Data, want[i].Data) {
				t.Fatalf("%s: cue %d is %d+%d ms %q, want %d+%d ms %q", name, i, got[i].Timecode, got[i].Duration, got[i].Data, want[i].Timecode, want[i].Duration, want[i].Data)
			}
			if len(got[i].Additions) != len(want[i].Additions) {
				t.Fatalf("%s: cue %d has %d additions, want %d", name, i, len(got[i].Additions), len(want[i].Additions))
			}
		}
	}
}
