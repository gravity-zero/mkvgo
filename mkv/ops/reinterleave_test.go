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
	"github.com/gravity-zero/mkvgo/mkv/writer"
)

// buildStoredInBlocks is seconds of video (25 fps, a keyframe every 2 s, B-frames stored after the P-frame they
// precede), audio and a subtitle cue every 5 s, stored blockSec at a time: all the video clusters of a block,
// then its audio clusters, then its subtitle cluster - the Cluster timestamps step back at each change.
func buildStoredInBlocks(t *testing.T, dir, name string, seconds, blockSec int) string {
	t.Helper()
	path := filepath.Join(dir, name)
	f, err := os.Create(path)
	mustNil(t, err)
	defer f.Close()
	m := writer.NewMKVWriter(f)
	mustNil(t, m.WriteStart())
	c := &mkv.Container{Info: mkv.SegmentInfo{TimecodeScale: 1000000, MuxingApp: "t", WritingApp: "t"}}
	video := videoTrack(1)
	video.CodecPrivate = []byte{1, 100, 0, 31, 0xFF, 0xE1, 0, 4, 0x67, 100, 0, 31, 1, 0, 2, 0x68, 0xEF}
	audio := audioTrack(2)
	audio.CodecPrivate = []byte{0x11, 0x90}
	mustNil(t, m.WriteMetadata(c, []mkv.Track{video, audio, subtitleTrack(3, "srt")}, int64(seconds)*1000))
	payload := func(n int, seed int64) []byte {
		b := make([]byte, n)
		for i := range b {
			b[i] = byte(seed) + byte(i)
		}
		return b
	}
	for bs := 0; bs < seconds; bs += blockSec {
		end := min(bs+blockSec, seconds)
		for s := bs; s < end; s += 2 {
			var b []mkv.Block
			base := int64(s) * 1000
			order := []int64{0}
			for p := int64(3); p < 50; p += 3 {
				order = append(order, p, p-2, p-1)
			}
			order = append(order, 49)
			for i, fr := range order {
				b = append(b, mkv.Block{TrackNumber: 1, Timecode: base + fr*40, Keyframe: i == 0, Data: payload(180, base+fr)})
			}
			mustNil(t, m.WriteClusterWithCues(base, 1000000, b))
		}
		for s := bs; s < end; s += 2 {
			var b []mkv.Block
			for ms := int64(s) * 1000; ms < int64(s+2)*1000; ms += 32 {
				b = append(b, mkv.Block{TrackNumber: 2, Timecode: ms, Keyframe: true, Data: payload(48, ms)})
			}
			mustNil(t, m.WriteClusterWithCues(int64(s)*1000, 1000000, b))
		}
		for s := bs; s < end; s += 5 {
			ms := int64(s) * 1000
			mustNil(t, m.WriteClusterWithCues(ms, 1000000, []mkv.Block{
				{TrackNumber: 3, Timecode: ms, Keyframe: true, Duration: 2500, Data: payload(12, ms)},
			}))
		}
	}
	mustNil(t, m.Finalize())
	return path
}

// perTrack is each track's blocks in the order the file stores them.
func perTrack(t *testing.T, path string) map[uint64][]mkv.Block {
	t.Helper()
	out := map[uint64][]mkv.Block{}
	for _, b := range collectAllBlocks(t, path) {
		out[b.TrackNumber] = append(out[b.TrackNumber], b)
	}
	return out
}

func sameTrackBlocks(t *testing.T, want, got map[uint64][]mkv.Block) {
	t.Helper()
	if len(want) != len(got) {
		t.Fatalf("%d tracks with blocks, want %d", len(got), len(want))
	}
	for id, w := range want {
		g := got[id]
		if len(g) != len(w) {
			t.Fatalf("track %d: %d blocks, want %d", id, len(g), len(w))
		}
		for i := range w {
			if g[i].Timecode != w[i].Timecode || g[i].Keyframe != w[i].Keyframe || g[i].Duration != w[i].Duration || !bytes.Equal(g[i].Data, w[i].Data) {
				t.Fatalf("track %d block %d: time %d key %v dur %d (%d bytes), want time %d key %v dur %d (%d bytes)", id, i,
					g[i].Timecode, g[i].Keyframe, g[i].Duration, len(g[i].Data), w[i].Timecode, w[i].Keyframe, w[i].Duration, len(w[i].Data))
			}
		}
	}
}

// TestReinterleaveRestoresTimeOrder: a file stored in blocks comes out with its Cluster timestamps in order, the
// same frames on every track in the same order, its metadata, and an index a validation accepts; Mux refuses the
// same source when its blocks run past a Cluster's reach.
func TestReinterleaveRestoresTimeOrder(t *testing.T) {
	ctx := context.Background()
	for _, blockSec := range []int{20, 60, 540} {
		dir := t.TempDir()
		raw := buildStoredInBlocks(t, dir, "raw.mkv", 1080, blockSec)
		src := filepath.Join(dir, "src.mkv")
		mustNil(t, EditMetadata(ctx, raw, src, func(c *mkv.Container) {
			c.Info.Title = "My movie"
			c.Chapters = []mkv.Chapter{{ID: 1, Title: "Intro", StartMs: 0, EndMs: 60000}}
			c.Tags = append(c.Tags, mkv.Tag{SimpleTags: []mkv.SimpleTag{{Name: "ARTIST", Value: "someone"}}})
			c.Attachments = append(c.Attachments, mkv.Attachment{ID: 1, Name: "cover.jpg", MIMEType: "image/jpeg", Data: []byte("JPEGDATA")})
		}))
		before, err := Analyze(ctx, src)
		mustNil(t, err)
		if before.ClusterTimecodeBackstepMs < int64(blockSec-2)*1000 {
			t.Fatalf("blocks of %d s: the fixture steps back %d ms only", blockSec, before.ClusterTimecodeBackstepMs)
		}

		dst := filepath.Join(dir, "out.mkv")
		mustNil(t, Reinterleave(ctx, src, dst))

		after, err := Analyze(ctx, dst)
		mustNil(t, err)
		if after.ClusterTimecodeBackstepMs != 0 {
			t.Fatalf("blocks of %d s: the output steps back %d ms", blockSec, after.ClusterTimecodeBackstepMs)
		}
		for i, w := range before.Tracks {
			g := after.Tracks[i]
			if g.Frames != w.Frames || g.Packets != w.Packets || g.Bytes != w.Bytes || g.Keyframes != w.Keyframes {
				t.Fatalf("blocks of %d s, track %d: frames %d packets %d bytes %d keyframes %d, want %d %d %d %d", blockSec, w.TrackID,
					g.Frames, g.Packets, g.Bytes, g.Keyframes, w.Frames, w.Packets, w.Bytes, w.Keyframes)
			}
		}
		sameTrackBlocks(t, perTrack(t, src), perTrack(t, dst))

		want, err := reader.Open(ctx, src)
		mustNil(t, err)
		got, err := reader.Open(ctx, dst)
		mustNil(t, err)
		if got.Info.Title != "My movie" || len(got.Chapters) != 1 || len(got.Attachments) != 1 || string(got.Attachments[0].Data) != "JPEGDATA" || simpleTagCount(got, "ARTIST") != 1 {
			t.Fatalf("metadata lost: title %q, %d chapters, %d attachments, %d ARTIST", got.Info.Title, len(got.Chapters), len(got.Attachments), simpleTagCount(got, "ARTIST"))
		}
		for i, w := range want.Tracks {
			g := got.Tracks[i]
			if g.ID != w.ID || g.UID != w.UID || g.Codec != w.Codec || !bytes.Equal(g.CodecPrivate, w.CodecPrivate) || g.Language != w.Language {
				t.Fatalf("track %d changed: %+v, want %+v", i, g, w)
			}
		}
		if len(got.Cues) == 0 {
			t.Fatal("no Cues in the output")
		}
		issues, err := Validate(ctx, dst)
		mustNil(t, err)
		for _, is := range issues {
			if is.Severity == mkv.SeverityError || strings.HasPrefix(is.Code, "cues-") || is.Code == "timecode-backwards" {
				t.Fatalf("blocks of %d s: the output has issue %s: %s", blockSec, is.Code, is.Message)
			}
		}
	}
}

func simpleTagCount(c *mkv.Container, name string) int {
	n := 0
	for _, tag := range c.Tags {
		for _, st := range tag.SimpleTags {
			if strings.EqualFold(st.Name, name) {
				n++
			}
		}
	}
	return n
}

// TestReinterleaveKeepsAnOrderedFile: a file already in order keeps every track's frames.
func TestReinterleaveKeepsAnOrderedFile(t *testing.T) {
	dir := t.TempDir()
	src := landingMKV(t, dir, "ordered.mkv", 8, true)
	dst := filepath.Join(dir, "out.mkv")
	mustNil(t, Reinterleave(context.Background(), src, dst))
	sameTrackBlocks(t, perTrack(t, src), perTrack(t, dst))
}

// TestReinterleaveWritesLacedFramesOneABlock: laced audio keeps its frames, their bytes and their times; the
// frames of a track that states a frame duration go out one a block, as in every rewrite, so Packets grows.
func TestReinterleaveWritesLacedFramesOneABlock(t *testing.T) {
	dir := t.TempDir()
	laced := buildLacedAudioMKV(t, dir, "laced.mkv")
	out := filepath.Join(dir, "laced-out.mkv")
	mustNil(t, Reinterleave(context.Background(), laced, out))
	want, got := statsOf(t, laced, 1), statsOf(t, out, 1)
	if got.Frames != want.Frames || got.Bytes != want.Bytes || want.Packets != 1 || got.Packets != want.Frames {
		t.Fatalf("laced: frames %d bytes %d packets %d, want %d %d and a packet a frame (source: %d packet)",
			got.Frames, got.Bytes, got.Packets, want.Frames, want.Bytes, want.Packets)
	}
	sameTrackBlocks(t, perTrack(t, laced), perTrack(t, out))
}

// TestReinterleaveOnAFineTimebase: block times go through milliseconds, as in every rewrite of blocks: on a
// timebase finer than the millisecond a time read back is within a millisecond of the source's, and the timebase
// is kept.
func TestReinterleaveOnAFineTimebase(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	scaled := buildScaledFixture(t, dir, "scaled.mkv", nonDefaultScale, 6)
	out := filepath.Join(dir, "scaled-out.mkv")
	mustNil(t, Reinterleave(ctx, scaled, out))
	want, got := perTrack(t, scaled), perTrack(t, out)
	for id, w := range want {
		if len(got[id]) != len(w) {
			t.Fatalf("track %d: %d blocks, want %d", id, len(got[id]), len(w))
		}
		for i := range w {
			if d := got[id][i].Timecode - w[i].Timecode; d < -1 || d > 1 || !bytes.Equal(got[id][i].Data, w[i].Data) {
				t.Fatalf("track %d block %d: time %d, want %d within a millisecond, same bytes", id, i, got[id][i].Timecode, w[i].Timecode)
			}
		}
	}
	c, err := reader.Open(ctx, out)
	mustNil(t, err)
	if c.Info.TimecodeScale != nonDefaultScale {
		t.Fatalf("timebase %d, want %d", c.Info.TimecodeScale, nonDefaultScale)
	}
}

// TestMuxSaysToReinterleaveASourceStoredInBlocks: the refusal of a source whose blocks run past a Cluster's reach
// names the rewrite that puts it in order.
func TestMuxSaysToReinterleaveASourceStoredInBlocks(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	src := buildStoredInBlocks(t, dir, "src.mkv", 240, 120)
	err := Merge(ctx, mkv.MergeOptions{OutputPath: filepath.Join(dir, "merge.mkv"), Inputs: []mkv.MergeInput{{SourcePath: src}}})
	if err == nil || !strings.Contains(err.Error(), "reinterleave") {
		t.Fatalf("Merge: err = %v, want a refusal naming reinterleave", err)
	}
	if _, serr := os.Stat(filepath.Join(dir, "merge.mkv")); !os.IsNotExist(serr) {
		t.Fatalf("the refused merge left an output: %v", serr)
	}
	other := buildMinimalMKV(t, dir, "other.mkv", []mkv.Track{audioTrack(1)}, testBlocks(1), 300)
	err = AddTrack(ctx, src, filepath.Join(dir, "add.mkv"), mkv.TrackInput{SourcePath: other, TrackID: 1})
	if err == nil || !strings.Contains(err.Error(), "reinterleave") {
		t.Fatalf("AddTrack: err = %v, want a refusal naming reinterleave", err)
	}
}

// TestReinterleaveReadsTheFileOncePerTrack: the cost is one pass of the file a track, not more.
func TestReinterleaveReadsTheFileOncePerTrack(t *testing.T) {
	dir := t.TempDir()
	src := buildStoredInBlocks(t, dir, "src.mkv", 1080, 540)
	st, err := os.Stat(src)
	mustNil(t, err)
	var read int64
	fs := &mkv.FS{Open: func(path string) (mkv.ReadSeekCloser, error) {
		f, err := os.Open(path)
		if err != nil {
			return nil, err
		}
		return &landingTallyFile{File: f, n: &read}, nil
	}}
	mustNil(t, Reinterleave(context.Background(), src, filepath.Join(dir, "out.mkv"), mkv.Options{FS: fs}))
	t.Logf("read %d bytes of a %d byte file with 3 tracks: %.2fx", read, st.Size(), float64(read)/float64(st.Size()))
	if read > st.Size()*9/2 {
		t.Fatalf("read %d bytes of a %d byte file with 3 tracks", read, st.Size())
	}
}
