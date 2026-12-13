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

// TestDemuxWritesHybridWavPackWithoutItsCorrection: a hybrid track whose blocks carry no correction data is a whole
// lossy stream, written as a .wv; a block that carries some (its BlockAdditions) is refused, the one file having
// no place for it.
func TestDemuxWritesHybridWavPackWithoutItsCorrection(t *testing.T) {
	sr := 44100.0
	track := mkv.Track{ID: 1, Type: mkv.AudioTrack, Codec: "A_WAVPACK4", CodecPrivate: []byte{0x10, 0x04}, SampleRate: &sr}
	hybrid := []byte{100, 0, 0, 0, 0x09, 0x18, 0x80, 0x04, 1, 2, 3, 4, 0xAA} // 100 samples, flags with the hybrid bit, checksum, a byte
	t.Run("lossy alone", func(t *testing.T) {
		dir := t.TempDir()
		src := buildMinimalMKV(t, dir, "src.mkv", []mkv.Track{track}, []mkv.Block{{TrackNumber: 1, Keyframe: true, Data: hybrid}}, 100)
		out := filepath.Join(dir, "out")
		mustNil(t, Demux(context.Background(), mkv.DemuxOptions{SourcePath: src, OutputDir: out}))
		got, err := os.ReadFile(filepath.Join(out, "1.wv"))
		mustNil(t, err)
		want := append([]byte("wvpk\x19\x00\x00\x00\x10\x04\x00\x00\x64\x00\x00\x00\x00\x00\x00\x00\x64\x00\x00\x00"), hybrid[4:]...)
		if !bytes.Equal(got, want) {
			t.Fatalf("1.wv is % x, want % x", got, want)
		}
		back := filepath.Join(dir, "back.mkv")
		mustNil(t, Mux(context.Background(), mkv.MuxOptions{OutputPath: back, Tracks: []mkv.TrackInput{{SourcePath: filepath.Join(out, "1.wv")}}}))
		if f := framesOfTrack(t, back, 1); len(f) != 1 || !bytes.Equal(f[0].Data, hybrid) {
			t.Fatalf("read back %d frames, want the one stored block", len(f))
		}
	})
	t.Run("with its correction", func(t *testing.T) {
		dir := t.TempDir()
		blk := mkv.Block{TrackNumber: 1, Keyframe: true, Data: hybrid, Additions: []mkv.BlockAddition{{ID: 1, Data: []byte{9, 9, 9, 9, 7}}}}
		src := buildMinimalMKV(t, dir, "src.mkv", []mkv.Track{track}, []mkv.Block{blk}, 100)
		if f := collectAllBlocks(t, src); len(f) != 1 || len(f[0].Additions) != 1 {
			t.Fatalf("the fixture lost its BlockAdditions: %d blocks", len(f))
		}
		out := filepath.Join(dir, "out")
		err := Demux(context.Background(), mkv.DemuxOptions{SourcePath: src, OutputDir: out})
		if err == nil || !strings.Contains(err.Error(), "correction") || !strings.Contains(err.Error(), "--raw") {
			t.Fatalf("%v; want a refusal that names the correction data and --raw", err)
		}
		if names := dirNames(t, out); len(names) != 0 {
			t.Errorf("files left: %v", names)
		}
	})
}

// TestMuxRefusesAHybridWavPackBesideItsCorrectionFile: a hybrid .wv is muxed as the lossy stream it is; with its
// .wvc beside it the mux is refused, the correction being what it would lose.
func TestMuxRefusesAHybridWavPackBesideItsCorrectionFile(t *testing.T) {
	block := func(flags uint32) []byte {
		h := make([]byte, 33)
		copy(h, "wvpk\x19\x00\x00\x00\x10\x04")
		h[20], h[24], h[25], h[26], h[27], h[32] = 100, byte(flags), byte(flags>>8), 0x80, 0x04, 0xAA
		return h
	}
	for _, c := range []struct {
		name    string
		flags   uint32
		wvc     string
		refused bool
	}{
		{name: "hybrid alone", flags: 0x1809},
		{name: "hybrid beside its correction", flags: 0x1809, wvc: "a.wvc", refused: true},
		{name: "hybrid beside its correction named in capitals", flags: 0x1809, wvc: "a.WVC", refused: true},
		{name: "lossless beside a stray wvc", flags: 0x1801, wvc: "a.wvc"},
	} {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()
			src := filepath.Join(dir, "a.wv")
			mustNil(t, os.WriteFile(src, block(c.flags), 0o644))
			if c.wvc != "" {
				mustNil(t, os.WriteFile(filepath.Join(dir, c.wvc), block(c.flags), 0o644))
			}
			out := filepath.Join(dir, "out.mkv")
			err := Mux(context.Background(), mkv.MuxOptions{OutputPath: out, Tracks: []mkv.TrackInput{{SourcePath: src}}})
			if !c.refused {
				mustNil(t, err)
				return
			}
			if err == nil || !strings.Contains(err.Error(), "correction") || !strings.Contains(err.Error(), "lost") {
				t.Fatalf("%v; want a refusal that names %s and says its correction would be lost", err, c.wvc)
			}
			// The refusal names the correction file: under the name it was written with, or, in a directory that
			// tells no case apart, under another spelling of it, which there is the same file.
			written := filepath.Join(dir, c.wvc)
			at := strings.Index(strings.ToLower(err.Error()), strings.ToLower(written))
			if at < 0 {
				t.Fatalf("%v; want a refusal that names %s", err, written)
			}
			named, nerr := os.Stat(err.Error()[at : at+len(written)])
			want, werr := os.Stat(written)
			if nerr != nil || werr != nil || !os.SameFile(named, want) {
				t.Fatalf("%v; the file it names is not %s (%v, %v)", err, written, nerr, werr)
			}
			if _, serr := os.Stat(out); serr == nil {
				t.Error("an output was left")
			}
		})
	}
}
