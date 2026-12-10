package ops

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gravity-zero/mkvgo/mkv"
	"github.com/gravity-zero/mkvgo/mkv/reader"
)

// TestMuxRefusesASourceTrackTakenTwice: the same track of the same file named twice is refused before the output is
// created; it gave a track declared with no block.
func TestMuxRefusesASourceTrackTakenTwice(t *testing.T) {
	dir := t.TempDir()
	src := buildTestMKV(t, dir)
	out := filepath.Join(dir, "out.mkv")
	err := Mux(context.Background(), mkv.MuxOptions{OutputPath: out, Tracks: []mkv.TrackInput{
		{SourcePath: src, TrackID: 1}, {SourcePath: src, TrackID: 1, Name: "again"},
	}})
	if err == nil || !strings.Contains(err.Error(), "twice") {
		t.Fatalf("got %v, want a refusal that says the track is taken twice", err)
	}
	if _, serr := os.Stat(out); !os.IsNotExist(serr) {
		t.Fatal("the refused mux left an output")
	}
}

// TestMuxKeepsTrackUIDsDistinct: two sources whose tracks carry the same UID give tracks of different UIDs, as
// AddTrack gives.
func TestMuxKeepsTrackUIDsDistinct(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	src := buildTestMKV(t, dir)
	twin := filepath.Join(dir, "twin.mkv")
	data, err := os.ReadFile(src)
	mustNil(t, err)
	mustNil(t, os.WriteFile(twin, data, 0o644))
	out := filepath.Join(dir, "out.mkv")
	mustNil(t, Mux(ctx, mkv.MuxOptions{OutputPath: out, Tracks: []mkv.TrackInput{{SourcePath: src, TrackID: 1}, {SourcePath: twin, TrackID: 1}}}))
	c, err := reader.Open(ctx, out)
	mustNil(t, err)
	if len(c.Tracks) != 2 || c.Tracks[0].UID == c.Tracks[1].UID {
		t.Fatalf("tracks with UIDs %d and %d, want two different ones", c.Tracks[0].UID, c.Tracks[1].UID)
	}
}

// TestMuxNamesASourceCutShort: a Matroska source and an elementary one that stop inside their media are refused as
// truncated sources, by name, with what to do, and nothing is written.
func TestMuxNamesASourceCutShort(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	whole := filepath.Join("..", "..", "internal", "testdata", "gop2s_aac.mkv")
	data, err := os.ReadFile(whole)
	mustNil(t, err)
	cutMKV := filepath.Join(dir, "cut.mkv")
	mustNil(t, os.WriteFile(cutMKV, data[:len(data)*7/10], 0o644))
	mustNil(t, Demux(ctx, mkv.DemuxOptions{SourcePath: whole, OutputDir: dir, TrackIDs: []uint64{2}}))
	aac, err := os.ReadFile(filepath.Join(dir, "2.aac"))
	mustNil(t, err)
	cutAAC := filepath.Join(dir, "cut.aac")
	mustNil(t, os.WriteFile(cutAAC, aac[:len(aac)-3], 0o644))
	for _, in := range []mkv.TrackInput{{SourcePath: cutMKV, TrackID: 1}, {SourcePath: cutAAC}} {
		out := filepath.Join(dir, "out.mkv")
		err := Mux(ctx, mkv.MuxOptions{OutputPath: out, Tracks: []mkv.TrackInput{in}})
		if !errors.Is(err, mkv.ErrSourceTruncated) || !strings.Contains(err.Error(), filepath.Base(in.SourcePath)) || !strings.Contains(err.Error(), "once the file is complete") {
			t.Fatalf("%s: got %v, want ErrSourceTruncated naming the file and what to do", filepath.Base(in.SourcePath), err)
		}
		if _, serr := os.Stat(out); !os.IsNotExist(serr) {
			t.Fatalf("%s: the refused mux left an output", filepath.Base(in.SourcePath))
		}
	}
}

// TestMuxReportsProgressOnASourceThatIsNoMatroska: a mux of an elementary file alone reports its progress up to the
// whole of the file.
func TestMuxReportsProgressOnASourceThatIsNoMatroska(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	mustNil(t, Demux(ctx, mkv.DemuxOptions{SourcePath: filepath.Join("..", "..", "internal", "testdata", "gop2s_aac.mkv"), OutputDir: dir, TrackIDs: []uint64{2}}))
	var calls int
	var last, total int64
	mustNil(t, Mux(ctx, mkv.MuxOptions{OutputPath: filepath.Join(dir, "out.mkv"), Tracks: []mkv.TrackInput{{SourcePath: filepath.Join(dir, "2.aac")}}},
		mkv.Options{Progress: func(p, n int64) {
			if p < last {
				t.Errorf("progress went back from %d to %d", last, p)
			}
			calls, last, total = calls+1, p, n
		}}))
	if calls == 0 || total == 0 || last != total {
		t.Fatalf("%d progress calls ending at %d of %d, want some, ending at the whole", calls, last, total)
	}
}

// TestMuxStartsARawVideoAtItsFirstKeyframe: a raw H.264 file cut inside its first group of pictures is muxed from
// its next keyframe, and the head left out is reported once the mux has succeeded.
func TestMuxStartsARawVideoAtItsFirstKeyframe(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	src := filepath.Join("..", "..", "internal", "testdata", "gop2s_aac.mkv")
	mustNil(t, Demux(ctx, mkv.DemuxOptions{SourcePath: src, OutputDir: dir, TrackIDs: []uint64{1}}))
	raw, err := os.ReadFile(filepath.Join(dir, "1.h264"))
	mustNil(t, err)
	frames := framesOfTrack(t, src, 1)
	second := -1
	for i, f := range frames[1:] {
		if f.Keyframe {
			second = i + 1
			break
		}
	}
	if second < 0 {
		t.Skip("the fixture holds one keyframe")
	}
	cut := filepath.Join(dir, "cut.h264")
	mustNil(t, os.WriteFile(cut, raw[len(raw)/100+64:], 0o644)) // inside the first group of pictures
	var skips []mkv.DamagedRange
	out := filepath.Join(dir, "out.mkv")
	mustNil(t, Mux(ctx, mkv.MuxOptions{OutputPath: out, Tracks: []mkv.TrackInput{{SourcePath: cut}}}, mkv.Options{OnSkip: func(r mkv.DamagedRange) { skips = append(skips, r) }}))
	got := framesOfTrack(t, out, 1)
	if len(skips) != 1 || skips[0].StartOffset != 0 || skips[0].EndOffset <= 0 {
		t.Fatalf("skips %+v, want the head left out reported once", skips)
	}
	if len(got) != len(frames)-second || !got[0].Keyframe || !bytes.Equal(got[0].Data, frames[second].Data) {
		t.Fatalf("%d frames, the first key %v; want the %d from the source's second keyframe on", len(got), got[0].Keyframe, len(frames)-second)
	}
}
