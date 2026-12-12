package ops

import (
	"bytes"
	"context"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gravity-zero/mkvgo/mkv"
	"github.com/gravity-zero/mkvgo/mkv/reader"
)

// framesOfTrack is the frames of track id in path: time, keyframe and bytes.
func framesOfTrack(t *testing.T, path string, id uint64) []mkv.Block {
	t.Helper()
	var out []mkv.Block
	for _, b := range collectAllBlocks(t, path) {
		if b.TrackNumber == id {
			out = append(out, mkv.Block{Timecode: b.Timecode, Keyframe: b.Keyframe, Data: b.Data})
		}
	}
	return out
}

// TestMuxReadsBackWhatDemuxWrites: a track demuxed to its elementary file and muxed from that file alone comes back
// with the frames, the times and the codec it had.
func TestMuxReadsBackWhatDemuxWrites(t *testing.T) {
	ctx := context.Background()
	for name, tc := range map[string]struct {
		fixture string
		kind    mkv.TrackType
		ext     string
		rate    float64 // for a stream that states none
	}{
		"aac-adts": {"gop2s_aac.mkv", mkv.AudioTrack, ".aac", 0},
		"vp9-ivf":  {"vp9.webm", mkv.VideoTrack, ".ivf", 0},
		"h264":     {"gop2s_aac.mkv", mkv.VideoTrack, ".h264", 0},
		"hevc":     {"hevc_slices.mkv", mkv.VideoTrack, ".hevc", 0},
		"av1-obu":  {"av1.mkv", mkv.VideoTrack, ".obu", -1},
	} {
		t.Run(name, func(t *testing.T) {
			src := filepath.Join("..", "..", "internal", "testdata", tc.fixture)
			c, err := reader.Open(ctx, src)
			mustNil(t, err)
			var want mkv.Track
			for _, tr := range c.Tracks {
				if tr.Type == tc.kind {
					want = tr
					break
				}
			}
			if want.ID == 0 {
				t.Fatalf("%s holds no %s track", tc.fixture, tc.kind)
			}
			dir := t.TempDir()
			mustNil(t, Demux(ctx, mkv.DemuxOptions{SourcePath: src, OutputDir: dir, TrackIDs: []uint64{want.ID}}))
			matches, _ := filepath.Glob(filepath.Join(dir, "*"+tc.ext))
			if len(matches) != 1 {
				t.Fatalf("demux wrote %v, want one %s file", matches, tc.ext)
			}
			out := filepath.Join(dir, "back.mkv")
			in := mkv.TrackInput{SourcePath: matches[0], Language: "eng"}
			if tc.rate < 0 { // the stream states no rate: refused without one, timed by the one given
				err := Mux(ctx, mkv.MuxOptions{OutputPath: out, Tracks: []mkv.TrackInput{in}})
				if err == nil || !strings.Contains(err.Error(), "TrackInput.FrameRate") {
					t.Fatalf("got %v, want a refusal that names TrackInput.FrameRate", err)
				}
				in.FrameRate = math.Round(1e12/float64(want.DefaultDurationNs)) / 1000
			}
			mustNil(t, Mux(ctx, mkv.MuxOptions{OutputPath: out, Tracks: []mkv.TrackInput{in}}))

			back, err := reader.Open(ctx, out)
			mustNil(t, err)
			if len(back.Tracks) != 1 || back.Tracks[0].Codec != want.Codec || back.Tracks[0].Type != want.Type || back.Tracks[0].Language != "eng" {
				t.Fatalf("tracks %+v, want one %s %s track", back.Tracks, want.Codec, want.Type)
			}
			if back.DurationMs <= 0 {
				t.Fatalf("the output declares no duration")
			}
			got, wantBlocks := framesOfTrack(t, out, 1), framesOfTrack(t, src, want.ID)
			if len(got) != len(wantBlocks) || len(got) == 0 {
				t.Fatalf("%d frames, want %d", len(got), len(wantBlocks))
			}
			t0 := wantBlocks[0].Timecode // an elementary file carries no start time: the track comes back from 0
			for i := range got {
				if d := got[i].Timecode - (wantBlocks[i].Timecode - t0); d < -1 || d > 1 || got[i].Keyframe != wantBlocks[i].Keyframe || !bytes.Equal(got[i].Data, wantBlocks[i].Data) {
					t.Fatalf("frame %d: at %d key %v %d bytes, want at %d key %v %d bytes", i, got[i].Timecode, got[i].Keyframe, len(got[i].Data), wantBlocks[i].Timecode-t0, wantBlocks[i].Keyframe, len(wantBlocks[i].Data))
				}
			}
		})
	}
}

// TestMuxRefusesAnElementaryFileCutShort: a file that stops inside a frame is refused before the output is created.
func TestMuxRefusesAnElementaryFileCutShort(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	src := filepath.Join("..", "..", "internal", "testdata", "gop2s_aac.mkv")
	c, err := reader.Open(ctx, src)
	mustNil(t, err)
	var id uint64
	for _, tr := range c.Tracks {
		if tr.Type == mkv.AudioTrack {
			id = tr.ID
		}
	}
	mustNil(t, Demux(ctx, mkv.DemuxOptions{SourcePath: src, OutputDir: dir, TrackIDs: []uint64{id}}))
	matches, _ := filepath.Glob(filepath.Join(dir, "*.aac"))
	whole := readAll(t, matches[0])
	cut := filepath.Join(dir, "cut.aac")
	mustNil(t, os.WriteFile(cut, whole[:len(whole)-3], 0o644))
	out := filepath.Join(dir, "out.mkv")
	err = Mux(ctx, mkv.MuxOptions{OutputPath: out, Tracks: []mkv.TrackInput{{SourcePath: cut}}})
	if err == nil {
		t.Fatal("a cut file was muxed without a word")
	}
	if _, statErr := os.Stat(out); !os.IsNotExist(statErr) {
		t.Fatal("a refused mux left an output")
	}
}

// TestMuxTakesBitmapSubtitleFiles: a .sup and a .idx (with its .sub beside it) are sources of a mux, the VobSub
// track the one the Matroska of the same streams holds.
func TestMuxTakesBitmapSubtitleFiles(t *testing.T) {
	ctx := context.Background()
	data := filepath.Join("..", "..", "internal", "testdata")
	dir := t.TempDir()

	sup := filepath.Join(dir, "sup.mkv")
	mustNil(t, Mux(ctx, mkv.MuxOptions{OutputPath: sup, Tracks: []mkv.TrackInput{{SourcePath: filepath.Join(data, "pgs_sub.sup")}}}))
	c, err := reader.Open(ctx, sup)
	mustNil(t, err)
	if len(c.Tracks) != 1 || c.Tracks[0].Codec != "pgs" || len(framesOfTrack(t, sup, 1)) == 0 {
		t.Fatalf("tracks %+v, want one PGS track with its display sets", c.Tracks)
	}

	vob := filepath.Join(dir, "vob.mkv")
	mustNil(t, Mux(ctx, mkv.MuxOptions{OutputPath: vob, Tracks: []mkv.TrackInput{{SourcePath: filepath.Join(data, "vobsub.idx"), TrackID: 1}}}))
	c, err = reader.Open(ctx, vob)
	mustNil(t, err)
	ref, err := reader.Open(ctx, filepath.Join(data, "vobsub.mkv"))
	mustNil(t, err)
	var want mkv.Track
	for _, tr := range ref.Tracks {
		if tr.Codec == "vobsub" {
			want = tr
			break
		}
	}
	if len(c.Tracks) != 1 || c.Tracks[0].Codec != "vobsub" || want.ID == 0 {
		t.Fatalf("tracks %+v, want one VobSub track", c.Tracks)
	}
	got, wantBlocks := framesOfTrack(t, vob, 1), framesOfTrack(t, filepath.Join(data, "vobsub.mkv"), want.ID)
	if len(got) != len(wantBlocks) || len(got) == 0 {
		t.Fatalf("%d VobSub blocks, want %d", len(got), len(wantBlocks))
	}
	for i := range got {
		if got[i].Timecode != wantBlocks[i].Timecode || !bytes.Equal(got[i].Data, wantBlocks[i].Data) {
			t.Fatalf("block %d: at %d, %d bytes, want at %d, %d bytes", i, got[i].Timecode, len(got[i].Data), wantBlocks[i].Timecode, len(wantBlocks[i].Data))
		}
	}
}
