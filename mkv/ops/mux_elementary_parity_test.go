package ops

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gravity-zero/mkvgo/mkv"
	"github.com/gravity-zero/mkvgo/mkv/reader"
)

// TestMuxReadsBackWhatDemuxWritesOfEachCodec: the file Demux writes for a track of these codecs is one a mux reads
// back into the same track - the frames, their times, the keyframes, and what the track states of itself.
func TestMuxReadsBackWhatDemuxWritesOfEachCodec(t *testing.T) {
	ctx := context.Background()
	for _, c := range []struct {
		fixture, file string
		rate          float64 // the frame rate a file that states none is muxed at
	}{
		{fixture: "tta.mkv", file: "1.mkv"},
		{fixture: "ffv1.mkv", file: "1.mkv"},
		{fixture: "prores.mkv", file: "1.mkv"},
		{fixture: "wavpack.mkv", file: "1.wv"},
		{fixture: "wavpack51.mkv", file: "1.wv"},
		{fixture: "mjpeg.mkv", file: "1.mjpeg", rate: 25},
		{fixture: "mp3.mkv", file: "1.mp3"},
		{fixture: "mp2.mkv", file: "1.mp2"},
		{fixture: "dts.mkv", file: "1.dts"},
		{fixture: "truehd.mkv", file: "1.truehd"},
		{fixture: "mlp.mkv", file: "1.mlp"},
		{fixture: "mpeg2.mkv", file: "1.mpeg2video"},
		{fixture: "mpeg1.mkv", file: "1.mpeg1video"},
	} {
		t.Run(c.fixture, func(t *testing.T) {
			dir := t.TempDir()
			src := filepath.Join("..", "..", "internal", "testdata", c.fixture)
			mustNil(t, Demux(ctx, mkv.DemuxOptions{SourcePath: src, OutputDir: dir}))
			if names := dirNames(t, dir); len(names) != 1 || names[0] != c.file {
				t.Fatalf("files %v, want %s", names, c.file)
			}
			out := filepath.Join(dir, "back.mkv")
			mustNil(t, Mux(ctx, mkv.MuxOptions{OutputPath: out, Tracks: []mkv.TrackInput{{SourcePath: filepath.Join(dir, c.file), FrameRate: c.rate}}}))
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

// TestDemuxRawKeepsThePayloadsOfACodecWithNoFileOfItsOwn: Raw writes the stored payloads end to end under the
// codec's name, where the default is a Matroska file of the one track.
func TestDemuxRawKeepsThePayloadsOfACodecWithNoFileOfItsOwn(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	src := filepath.Join("..", "..", "internal", "testdata", "tta.mkv")
	mustNil(t, Demux(ctx, mkv.DemuxOptions{SourcePath: src, OutputDir: dir, Raw: true}))
	if names := dirNames(t, dir); len(names) != 1 || names[0] != "1.tta" {
		t.Fatalf("files %v, want 1.tta", names)
	}
	var want []byte
	for _, b := range framesOfTrack(t, src, 1) {
		want = append(want, b.Data...)
	}
	got, err := os.ReadFile(filepath.Join(dir, "1.tta"))
	mustNil(t, err)
	if !bytes.Equal(got, want) {
		t.Errorf("%d bytes, want the %d of the frames end to end", len(got), len(want))
	}
}

// TestDemuxedOneTrackMatroskaIsAWholeFile: it states its duration and holds an index, as a muxed file does.
func TestDemuxedOneTrackMatroskaIsAWholeFile(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	src := filepath.Join("..", "..", "internal", "testdata", "prores.mkv")
	mustNil(t, Demux(ctx, mkv.DemuxOptions{SourcePath: src, OutputDir: dir}))
	a, err := reader.Open(ctx, src)
	mustNil(t, err)
	b, err := reader.Open(ctx, filepath.Join(dir, "1.mkv"))
	mustNil(t, err)
	if len(b.Tracks) != 1 || b.DurationMs != a.DurationMs || len(b.Cues) == 0 {
		t.Errorf("%d tracks, %d ms, %d cue points; want 1 track, %d ms and an index", len(b.Tracks), b.DurationMs, len(b.Cues), a.DurationMs)
	}
	issues, err := Validate(ctx, filepath.Join(dir, "1.mkv"))
	mustNil(t, err)
	for _, i := range issues {
		if i.Severity == mkv.SeverityError {
			t.Errorf("validation: %+v", i)
		}
	}
}

// TestDemuxRefusesHybridWavPack: a hybrid block's correction data has no place in the one .wv file; the demux says
// so rather than write a file that lost it.
func TestDemuxRefusesHybridWavPack(t *testing.T) {
	dir := t.TempDir()
	sr := 44100.0
	track := mkv.Track{ID: 1, Type: mkv.AudioTrack, Codec: "A_WAVPACK4", CodecPrivate: []byte{0x10, 0x04}, SampleRate: &sr}
	hybrid := []byte{100, 0, 0, 0, 0x09, 0x18, 0x80, 0x04, 1, 2, 3, 4, 0xAA} // 100 samples, flags with the hybrid bit, checksum, a byte
	src := buildMinimalMKV(t, dir, "src.mkv", []mkv.Track{track}, []mkv.Block{{TrackNumber: 1, Keyframe: true, Data: hybrid}}, 100)
	out := filepath.Join(dir, "out")
	err := Demux(context.Background(), mkv.DemuxOptions{SourcePath: src, OutputDir: out})
	if err == nil || !strings.Contains(err.Error(), "hybrid") || !strings.Contains(err.Error(), "--raw") {
		t.Fatalf("%v; want a refusal that names the hybrid mode and --raw", err)
	}
	if names := dirNames(t, out); len(names) != 0 {
		t.Errorf("files left: %v", names)
	}
}
