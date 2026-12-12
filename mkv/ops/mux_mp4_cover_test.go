package ops

import (
	"bytes"
	"context"
	"path/filepath"
	"testing"

	"github.com/gravity-zero/mkvgo/mkv"
	"github.com/gravity-zero/mkvgo/mkv/reader"
	"github.com/gravity-zero/mkvgo/mp4"
)

var coverJPEG = []byte{0xFF, 0xD8, 0xFF, 0xE0, 0x00, 0x10, 'J', 'F', 'I', 'F', 0x00}

// coverMP4 is the interleaved fixture written again by RemuxToMP4 with a JPEG cover in its covr.
func coverMP4(t *testing.T) string {
	t.Helper()
	ctx := context.Background()
	dir := t.TempDir()
	plain, covered, out := filepath.Join(dir, "plain.mkv"), filepath.Join(dir, "covered.mkv"), filepath.Join(dir, "cover.mp4")
	mustNil(t, mp4.RemuxFromMP4(ctx, demuxMP4Fixture, plain))
	mustNil(t, AddAttachment(ctx, plain, covered, mkv.Attachment{Name: "front.jpg", MIMEType: "image/jpeg", Data: coverJPEG}))
	mustNil(t, mp4.RemuxToMP4(ctx, covered, out))
	return out
}

// TestMatroskaMuxOfAnMP4SourceKeepsTheCover: the cover of an MP4 source, listed by mp4.MuxOptionsFrom as OpenMeta
// lists it (cover.jpg, image/jpeg), goes into a Matroska mux as that attachment, alone or beside another source.
func TestMatroskaMuxOfAnMP4SourceKeepsTheCover(t *testing.T) {
	ctx := context.Background()
	src := coverMP4(t)
	opts, err := mp4.MuxOptionsFrom(ctx, src)
	mustNil(t, err)
	other := filepath.Join(t.TempDir(), "other.mkv")
	mustNil(t, mp4.RemuxFromMP4(ctx, demuxMP4Fixture, other))
	for name, tracks := range map[string][]mkv.TrackInput{
		"as it is":     opts.Tracks,
		"mkv then mp4": {{SourcePath: other, TrackID: 1}, {SourcePath: src, TrackID: 2}},
	} {
		o := opts
		o.Tracks, o.OutputPath = tracks, filepath.Join(t.TempDir(), "out.mkv")
		if err := Mux(ctx, o); err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		c, err := reader.OpenWithFS(ctx, o.OutputPath, nil)
		mustNil(t, err)
		if len(c.Attachments) != 1 || c.Attachments[0].Name != "cover.jpg" || c.Attachments[0].MIMEType != "image/jpeg" || !bytes.Equal(c.Attachments[0].Data, coverJPEG) {
			t.Errorf("%s: attachments %+v, want the MP4's cover as cover.jpg (image/jpeg)", name, c.Attachments)
		}
	}
}

// TestMatroskaMuxKeepsTheCoverOfAnMP4SourceUnlessToldNone: with no Attachments given (nil) the cover of an MP4
// source goes into the Matroska output; an empty list writes none, and a WebM, which carries none, gets none.
func TestMatroskaMuxKeepsTheCoverOfAnMP4SourceUnlessToldNone(t *testing.T) {
	ctx := context.Background()
	src := coverMP4(t)
	from, err := mp4.MuxOptionsFrom(ctx, src)
	mustNil(t, err)
	attachments := func(o mkv.MuxOptions) []mkv.Attachment {
		t.Helper()
		mustNil(t, Mux(ctx, o))
		c, err := reader.OpenWithFS(ctx, o.OutputPath, nil)
		mustNil(t, err)
		return c.Attachments
	}
	got := attachments(mkv.MuxOptions{OutputPath: filepath.Join(t.TempDir(), "out.mkv"), Tracks: from.Tracks})
	if len(got) != 1 || got[0].Name != "cover.jpg" || got[0].MIMEType != "image/jpeg" || !bytes.Equal(got[0].Data, coverJPEG) {
		t.Errorf("attachments %+v, want the MP4's cover as cover.jpg (image/jpeg)", got)
	}
	if got := attachments(mkv.MuxOptions{OutputPath: filepath.Join(t.TempDir(), "none.mkv"), Tracks: from.Tracks, Attachments: []mkv.Attachment{}}); len(got) != 0 {
		t.Errorf("told none: attachments %+v, want none", got)
	}
}
