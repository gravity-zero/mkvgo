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
	"github.com/gravity-zero/mkvgo/mp4"
)

func testdata(name string) string { return filepath.Join("..", "..", "internal", "testdata", name) }

// remuxedMP4 is the MP4 fixture name remuxed to Matroska in dir, and what the remux declares.
func remuxedMP4(t *testing.T, dir, name string) (string, *mkv.Container) {
	t.Helper()
	ref := filepath.Join(dir, "ref-"+name+".mkv")
	mustNil(t, mp4.RemuxFromMP4(context.Background(), testdata(name), ref))
	c, err := reader.Open(context.Background(), ref)
	mustNil(t, err)
	return ref, c
}

func trackIDOfType(t *testing.T, c *mkv.Container, kind mkv.TrackType) uint64 {
	t.Helper()
	for _, tr := range c.Tracks {
		if tr.Type == kind {
			return tr.ID
		}
	}
	t.Fatalf("%s holds no %s track", c.Path, kind)
	return 0
}

// sameFrames fails unless track gotID of got holds the frames (time, keyframe, bytes) track wantID of want holds.
func sameFrames(t *testing.T, got string, gotID uint64, want string, wantID uint64) {
	t.Helper()
	g, w := framesOfTrack(t, got, gotID), framesOfTrack(t, want, wantID)
	if len(g) != len(w) || len(g) == 0 {
		t.Fatalf("track %d: %d frames, want %d", gotID, len(g), len(w))
	}
	for i := range g {
		if g[i].Timecode != w[i].Timecode || g[i].Keyframe != w[i].Keyframe || !bytes.Equal(g[i].Data, w[i].Data) {
			t.Fatalf("track %d frame %d: at %d key %v %d bytes, want at %d key %v %d bytes", gotID, i, g[i].Timecode, g[i].Keyframe, len(g[i].Data), w[i].Timecode, w[i].Keyframe, len(w[i].Data))
		}
	}
}

// TestMuxTakesTheTracksOfAnMP4: every track of an MP4, B-frames and negative composition offsets included, comes out
// of a mux with the frames its remux to Matroska writes, numbered as the remux numbers them.
func TestMuxTakesTheTracksOfAnMP4(t *testing.T) {
	ctx := context.Background()
	for _, name := range []string{"bframes_aac.mp4", "negative_cts.mp4"} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			ref, rc := remuxedMP4(t, dir, name)
			var inputs []mkv.TrackInput
			for _, tr := range rc.Tracks {
				inputs = append(inputs, mkv.TrackInput{SourcePath: testdata(name), TrackID: tr.ID})
			}
			out := filepath.Join(dir, "out.mkv")
			mustNil(t, Mux(ctx, mkv.MuxOptions{OutputPath: out, Tracks: inputs}))
			c, err := reader.Open(ctx, out)
			mustNil(t, err)
			if len(c.Tracks) != len(rc.Tracks) || c.DurationMs <= 0 {
				t.Fatalf("%d tracks, duration %d ms; want %d tracks and a duration", len(c.Tracks), c.DurationMs, len(rc.Tracks))
			}
			for i, tr := range rc.Tracks {
				if c.Tracks[i].Codec != tr.Codec || !bytes.Equal(c.Tracks[i].CodecPrivate, tr.CodecPrivate) {
					t.Fatalf("track %d: codec %s, want %s with its CodecPrivate", i+1, c.Tracks[i].Codec, tr.Codec)
				}
				sameFrames(t, out, c.Tracks[i].ID, ref, tr.ID)
			}
		})
	}
}

// TestMuxMixesAMatroskaAndAnMP4Track: a video track of a Matroska file and the audio of an MP4 share one output, each
// with its own frames.
func TestMuxMixesAMatroskaAndAnMP4Track(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	ref, rc := remuxedMP4(t, dir, "bframes_aac.mp4")
	mkvSrc := testdata("gop2s_aac.mkv")
	mc, err := reader.Open(ctx, mkvSrc)
	mustNil(t, err)
	video, audio := trackIDOfType(t, mc, mkv.VideoTrack), trackIDOfType(t, rc, mkv.AudioTrack)
	out := filepath.Join(dir, "out.mkv")
	mustNil(t, Mux(ctx, mkv.MuxOptions{OutputPath: out, Tracks: []mkv.TrackInput{
		{SourcePath: mkvSrc, TrackID: video},
		{SourcePath: testdata("bframes_aac.mp4"), TrackID: audio, Language: "fre"},
	}}))
	c, err := reader.Open(ctx, out)
	mustNil(t, err)
	if len(c.Tracks) != 2 || c.Tracks[1].Type != mkv.AudioTrack || c.Tracks[1].Language != "fre" {
		t.Fatalf("tracks %+v, want the video then the French audio", c.Tracks)
	}
	sameFrames(t, out, 1, mkvSrc, video)
	sameFrames(t, out, 2, ref, audio)
}

// TestAddTrackTakesAnMP4Track: the audio of an MP4 added to a Matroska file lands as its last track, frames intact.
func TestAddTrackTakesAnMP4Track(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	ref, rc := remuxedMP4(t, dir, "bframes_aac.mp4")
	base := testdata("gop2s_aac.mkv")
	bc, err := reader.Open(ctx, base)
	mustNil(t, err)
	audio := trackIDOfType(t, rc, mkv.AudioTrack)
	out := filepath.Join(dir, "out.mkv")
	mustNil(t, AddTrack(ctx, base, out, mkv.TrackInput{SourcePath: testdata("bframes_aac.mp4"), TrackID: audio, Name: "Commentary"}))
	c, err := reader.Open(ctx, out)
	mustNil(t, err)
	last := c.Tracks[len(c.Tracks)-1]
	if len(c.Tracks) != len(bc.Tracks)+1 || last.Name != "Commentary" || last.Codec != rc.Tracks[audio-1].Codec {
		t.Fatalf("tracks %+v, want the base's and the MP4 audio", c.Tracks)
	}
	sameFrames(t, out, last.ID, ref, audio)
	for _, tr := range bc.Tracks {
		sameFrames(t, out, tr.ID, base, tr.ID)
	}
}

// TestMuxToWebM: a .webm output is a WebM, and a track WebM does not carry, or an attachment, is refused before the
// output is created.
func TestMuxToWebM(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	src := testdata("vp9.webm")
	sc, err := reader.Open(ctx, src)
	mustNil(t, err)
	video := trackIDOfType(t, sc, mkv.VideoTrack)
	out := filepath.Join(dir, "out.WebM")
	mustNil(t, Mux(ctx, mkv.MuxOptions{OutputPath: out, Tracks: []mkv.TrackInput{{SourcePath: src, TrackID: video}}}))
	c, err := reader.Open(ctx, out)
	mustNil(t, err)
	if c.DocType != "webm" {
		t.Fatalf("DocType %q, want webm", c.DocType)
	}
	sameFrames(t, out, 1, src, video)

	_, rc := remuxedMP4(t, dir, "bframes_aac.mp4")
	h264 := filepath.Join(dir, "h264.webm")
	err = Mux(ctx, mkv.MuxOptions{OutputPath: h264, Tracks: []mkv.TrackInput{{SourcePath: testdata("bframes_aac.mp4"), TrackID: trackIDOfType(t, rc, mkv.VideoTrack)}}})
	if err == nil || !strings.Contains(err.Error(), "WebM") || !strings.Contains(err.Error(), ".mkv") {
		t.Fatalf("an H.264 track to WebM: got %v, want a refusal that says to write a .mkv", err)
	}
	if _, serr := os.Stat(h264); !os.IsNotExist(serr) {
		t.Fatal("a refused mux left an output")
	}

	attached := filepath.Join(dir, "attached.webm")
	err = Mux(ctx, mkv.MuxOptions{OutputPath: attached, Tracks: []mkv.TrackInput{{SourcePath: src, TrackID: video}},
		Attachments: []mkv.Attachment{{Name: "cover.jpg", MIMEType: "image/jpeg", Data: []byte{0xFF, 0xD8}}}})
	if err == nil || !strings.Contains(err.Error(), "attachment") || !strings.Contains(err.Error(), ".mkv") {
		t.Fatalf("an attachment to WebM: got %v, want a refusal that says what to do", err)
	}
	if _, serr := os.Stat(attached); !os.IsNotExist(serr) {
		t.Fatal("a refused mux left an output")
	}
}

// TestMuxNumbersAnMP4sTracksAsItsMetadataDoes: a track is asked for under the ID mp4.OpenMeta lists it with, the
// one the MP4 mux takes too, whatever tracks the remux to Matroska leaves out before it; asking for one of those
// names why it is left out.
func TestMuxNumbersAnMP4sTracksAsItsMetadataDoes(t *testing.T) {
	ctx := context.Background()
	for _, name := range []string{"tmcd.mov", "aac_ulaw.mov", "quicktime.mov", "bframes_aac.mp4"} {
		meta, _, err := mp4.OpenMeta(ctx, testdata(name))
		mustNil(t, err)
		for _, want := range meta.Tracks {
			out := filepath.Join(t.TempDir(), "out.mkv")
			err := Mux(ctx, mkv.MuxOptions{OutputPath: out, Tracks: []mkv.TrackInput{{SourcePath: testdata(name), TrackID: want.ID}}})
			if want.Unsupported != "" {
				if err == nil || !strings.Contains(err.Error(), want.Unsupported) {
					t.Fatalf("%s track %d: got %v, want a refusal with %q", name, want.ID, err, want.Unsupported)
				}
				continue
			}
			mustNil(t, err)
			c, err := reader.Open(ctx, out)
			mustNil(t, err)
			if len(c.Tracks) != 1 || c.Tracks[0].Codec != want.Codec || c.Tracks[0].Type != want.Type {
				t.Fatalf("%s track %d: got %+v, want the %s %s track", name, want.ID, c.Tracks, want.Codec, want.Type)
			}
		}
	}
}
