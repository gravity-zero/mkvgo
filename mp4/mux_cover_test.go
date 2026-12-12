package mp4

import (
	"bytes"
	"context"
	"path/filepath"
	"testing"

	"github.com/gravity-zero/mkvgo/mkv"
)

// coverMP4 is an MP4 of one video track whose covr holds a JPEG, as RemuxToMP4 writes it.
func coverMP4(t *testing.T) string {
	t.Helper()
	src := buildMKVWithCover(t, []mkv.Attachment{{ID: 7, Name: "cover.jpg", MIMEType: "image/jpeg", Data: jpegStub}})
	out := filepath.Join(t.TempDir(), "cover.mp4")
	if err := RemuxToMP4(context.Background(), src, out); err != nil {
		t.Fatal(err)
	}
	return out
}

// plainMKV is a Matroska source of one AAC track and no attachment.
func plainMKV(t *testing.T) string {
	t.Helper()
	tr := mkv.Track{ID: 1, Type: mkv.AudioTrack, Codec: "aac", CodecPrivate: fakeASC, Channels: u8p(2), SampleRate: f64p(44100)}
	return buildMKV(t, []mkv.Track{tr}, []genBlock{{track: 1, pts: 0, key: true, data: []byte{1, 2, 3}}, {track: 1, pts: 23, key: true, data: []byte{4, 5}}})
}

// checkCover says what an output lists when it is not the one JPEG cover of the MP4 source.
func checkCover(t *testing.T, what string, atts []mkv.Attachment) {
	t.Helper()
	if len(atts) != 1 || atts[0].Name != "cover.jpg" || atts[0].MIMEType != "image/jpeg" || !bytes.Equal(atts[0].Data, jpegStub) {
		t.Errorf("%s: attachments %+v, want the one cover.jpg (image/jpeg) of the MP4 source", what, atts)
	}
}

// TestMuxOptionsFromAnMP4ListsItsCover: the options that mux an MP4 again as it is carry its cover, as those of a
// Matroska carry its attachments, and mp4.Mux writes it (matroska.Mux: mkv/ops).
func TestMuxOptionsFromAnMP4ListsItsCover(t *testing.T) {
	ctx := context.Background()
	opts, err := MuxOptionsFrom(ctx, coverMP4(t))
	if err != nil {
		t.Fatal(err)
	}
	checkCover(t, "MuxOptionsFrom", opts.Attachments)
	opts.OutputPath = filepath.Join(t.TempDir(), "out.mp4")
	if err := Mux(ctx, opts); err != nil {
		t.Fatalf("mp4.Mux: %v", err)
	}
	c, _, err := OpenMeta(ctx, opts.OutputPath)
	if err != nil {
		t.Fatal(err)
	}
	checkCover(t, "mp4.Mux output", c.Attachments)
}

// TestMuxOfAnMP4SourceKeepsTheCover: an mp4.Mux naming the cover its MP4 source holds writes it, whatever the other
// sources and their order.
func TestMuxOfAnMP4SourceKeepsTheCover(t *testing.T) {
	ctx := context.Background()
	src, other := coverMP4(t), plainMKV(t)
	meta, _, err := OpenMeta(ctx, src)
	if err != nil {
		t.Fatal(err)
	}
	for name, tracks := range map[string][]mkv.TrackInput{
		"mp4 alone":    {{SourcePath: src, TrackID: 1}},
		"mp4 then mkv": {{SourcePath: src, TrackID: 1}, {SourcePath: other, TrackID: 1}},
		"mkv then mp4": {{SourcePath: other, TrackID: 1}, {SourcePath: src, TrackID: 1}},
	} {
		out := filepath.Join(t.TempDir(), "out.mp4")
		if err := Mux(ctx, mkv.MuxOptions{OutputPath: out, Tracks: tracks, Attachments: meta.Attachments}); err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		c, _, err := OpenMeta(ctx, out)
		if err != nil {
			t.Fatal(err)
		}
		checkCover(t, name, c.Attachments)
	}
}

// TestMuxKeepsTheCoverOfAnMP4SourceUnlessToldNone: with no Attachments given (nil) the cover of an MP4 source is
// kept, wherever that source stands; an empty list writes none.
func TestMuxKeepsTheCoverOfAnMP4SourceUnlessToldNone(t *testing.T) {
	ctx := context.Background()
	src, other := coverMP4(t), plainMKV(t)
	for name, tracks := range map[string][]mkv.TrackInput{
		"mp4 alone":    {{SourcePath: src, TrackID: 1}},
		"mp4 then mkv": {{SourcePath: src, TrackID: 1}, {SourcePath: other, TrackID: 1}},
		"mkv then mp4": {{SourcePath: other, TrackID: 1}, {SourcePath: src, TrackID: 1}},
	} {
		out := filepath.Join(t.TempDir(), "out.mp4")
		if err := Mux(ctx, mkv.MuxOptions{OutputPath: out, Tracks: tracks}); err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		c, _, err := OpenMeta(ctx, out)
		if err != nil {
			t.Fatal(err)
		}
		checkCover(t, name, c.Attachments)
		none := filepath.Join(t.TempDir(), "none.mp4")
		if err := Mux(ctx, mkv.MuxOptions{OutputPath: none, Tracks: tracks, Attachments: []mkv.Attachment{}}); err != nil {
			t.Errorf("%s, told none: %v", name, err)
			continue
		}
		if c, _, err = OpenMeta(ctx, none); err != nil || len(c.Attachments) != 0 {
			t.Errorf("%s, told none: %v, attachments %+v, want none", name, err, c.Attachments)
		}
	}
}
