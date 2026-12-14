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

// muxEditSource is a three-track file for the Edit tests, and the options that mux it to out.
func muxEditSource(t *testing.T, dir string) mkv.MuxOptions {
	t.Helper()
	raw := buildMinimalMKV(t, dir, "raw.mkv", []mkv.Track{videoTrack(1), audioTrack(2), subtitleTrack(3, "srt")}, []mkv.Block{
		{TrackNumber: 1, Timecode: 0, Keyframe: true, Data: []byte("video0")},
		{TrackNumber: 2, Timecode: 0, Keyframe: true, Data: []byte("audio0")},
		{TrackNumber: 3, Timecode: 0, Keyframe: true, Data: []byte("subs0")},
	}, 200)
	return mkv.MuxOptions{
		OutputPath: filepath.Join(dir, "out.mkv"),
		Tracks: []mkv.TrackInput{
			{SourcePath: raw, TrackID: 1},
			{SourcePath: raw, TrackID: 2, Name: "From input"},
			{SourcePath: raw, TrackID: 3},
		},
		Title: "Before",
		Tags:  []mkv.Tag{{SimpleTags: []mkv.SimpleTag{{Name: "ARTIST", Value: "someone"}}}},
	}
}

// TestMuxEditSetsFlagsAndTitle: what Edit sets on the output's metadata is what the file reads back with.
func TestMuxEditSetsFlagsAndTitle(t *testing.T) {
	ctx := context.Background()
	opts := muxEditSource(t, t.TempDir())
	var seenTags int
	opts.Edit = func(c *mkv.Container) {
		seenTags = len(c.Tags)
		c.Tracks[1].HearingImpaired = true
		c.Tracks[1].Commentary = true
		c.Info.Title = "After"
	}
	mustNil(t, Mux(ctx, opts))

	got, err := reader.Open(ctx, opts.OutputPath)
	mustNil(t, err)
	if got.Info.Title != "After" {
		t.Fatalf("title = %q, want After", got.Info.Title)
	}
	if a := got.Tracks[1]; !a.HearingImpaired || !a.Commentary || a.ID != 2 {
		t.Fatalf("track 2 = %+v, want hearing impaired and commentary", a)
	}
	if v := got.Tracks[0]; v.HearingImpaired || v.Commentary {
		t.Fatalf("track 1 took the flags: %+v", v)
	}
	if seenTags != 1 {
		t.Fatalf("Edit saw %d tags, want the caller's one and no statistics", seenTags)
	}
	if n := simpleTagCount(got, "ARTIST"); n != 1 {
		t.Fatalf("%d ARTIST tags, want 1", n)
	}
	if n := simpleTagCount(got, "NUMBER_OF_FRAMES"); n != 3 {
		t.Fatalf("%d NUMBER_OF_FRAMES tags, want one per track", n)
	}
}

// TestMuxEditWritesWhatItChanges: tags, chapters and attachments Edit sets are written in place of the options'.
func TestMuxEditWritesWhatItChanges(t *testing.T) {
	ctx := context.Background()
	opts := muxEditSource(t, t.TempDir())
	opts.Edit = func(c *mkv.Container) {
		c.Tags = []mkv.Tag{{SimpleTags: []mkv.SimpleTag{{Name: "COMMENT", Value: "edited"}}}}
		c.Chapters = []mkv.Chapter{{ID: 1, Title: "Edited", StartMs: 0, EndMs: 100}}
		c.Attachments = []mkv.Attachment{{ID: 1, Name: "note.txt", MIMEType: "text/plain", Data: []byte("hello")}}
	}
	mustNil(t, Mux(ctx, opts))

	got, err := reader.Open(ctx, opts.OutputPath)
	mustNil(t, err)
	if simpleTagCount(got, "ARTIST") != 0 || simpleTagCount(got, "COMMENT") != 1 {
		t.Fatalf("tags = %+v, want COMMENT in place of ARTIST", got.Tags)
	}
	if len(got.Chapters) != 1 || got.Chapters[0].Title != "Edited" {
		t.Fatalf("chapters = %+v", got.Chapters)
	}
	if len(got.Attachments) != 1 || string(got.Attachments[0].Data) != "hello" {
		t.Fatalf("attachments = %+v", got.Attachments)
	}
}

// TestMuxEditRunsAfterTrackInput: Edit sees the name a TrackInput set, and what it writes wins.
func TestMuxEditRunsAfterTrackInput(t *testing.T) {
	ctx := context.Background()
	opts := muxEditSource(t, t.TempDir())
	var seen string
	opts.Edit = func(c *mkv.Container) {
		seen = c.Tracks[1].Name
		c.Tracks[1].Name = "From edit"
	}
	mustNil(t, Mux(ctx, opts))
	if seen != "From input" {
		t.Fatalf("Edit saw name %q, want the TrackInput's", seen)
	}
	got, err := reader.Open(ctx, opts.OutputPath)
	mustNil(t, err)
	if got.Tracks[1].Name != "From edit" {
		t.Fatalf("name = %q, want Edit's", got.Tracks[1].Name)
	}
}

// TestMuxEditRefusesChangingTheTrackList: an Edit that drops, renumbers or adds a track is refused before the
// output is created: no file appears, and one already there is left as it was.
func TestMuxEditRefusesChangingTheTrackList(t *testing.T) {
	cases := map[string]func(*mkv.Container){
		"removed":    func(c *mkv.Container) { c.Tracks = c.Tracks[:2] },
		"renumbered": func(c *mkv.Container) { c.Tracks[2].ID = 7 },
		"added": func(c *mkv.Container) {
			c.Tracks = append(c.Tracks, mkv.Track{ID: 4, UID: 4, Type: mkv.SubtitleTrack, Codec: "S_TEXT/UTF8"})
		},
	}
	for name, edit := range cases {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			dir := t.TempDir()
			opts := muxEditSource(t, dir)
			opts.Edit = edit
			if err := Mux(ctx, opts); err == nil || !strings.Contains(err.Error(), "track") {
				t.Fatalf("err = %v, want a refusal naming the track list", err)
			}
			if _, err := os.Stat(opts.OutputPath); !os.IsNotExist(err) {
				t.Fatalf("an output was created: %v", err)
			}
			if entries, _ := os.ReadDir(dir); len(entries) != 1 {
				t.Fatalf("files left in the directory: %v", entries)
			}

			existing := []byte("already here")
			mustNil(t, os.WriteFile(opts.OutputPath, existing, 0o644))
			if err := Mux(ctx, opts); err == nil {
				t.Fatal("the refused Edit wrote over an existing file")
			}
			if b, _ := os.ReadFile(opts.OutputPath); !bytes.Equal(b, existing) {
				t.Fatalf("the existing file changed: %q", b)
			}
		})
	}
}

// TestMuxEditAttachmentByPathIsAnInput: an attachment Edit adds from a file on disk is guarded like a source, so
// the output cannot be that file.
func TestMuxEditAttachmentByPathIsAnInput(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	opts := muxEditSource(t, dir)
	font := filepath.Join(dir, "font.ttf")
	mustNil(t, os.WriteFile(font, []byte("font-bytes"), 0o644))
	opts.OutputPath = font
	opts.Edit = func(c *mkv.Container) {
		c.Attachments = append(c.Attachments, mkv.Attachment{ID: 1, Name: "font.ttf", Size: 10, DataPath: font})
	}
	if err := Mux(ctx, opts); err == nil {
		t.Fatal("the output was allowed to be the attachment Edit reads")
	}
	if b, _ := os.ReadFile(font); string(b) != "font-bytes" {
		t.Fatalf("the attachment file changed: %q", b)
	}
}

// TestMuxKeepsTagTargetLevel: the level of a tag's target, given in the options, is what the file reads back with.
func TestMuxKeepsTagTargetLevel(t *testing.T) {
	ctx := context.Background()
	opts := muxEditSource(t, t.TempDir())
	opts.Tags = []mkv.Tag{
		{TargetTypeValue: 70, TargetType: "COLLECTION", SimpleTags: []mkv.SimpleTag{{Name: "TITLE", Value: "Show"}}},
		{TargetTypeValue: 60, TargetType: "SEASON", SimpleTags: []mkv.SimpleTag{{Name: "PART_NUMBER", Value: "2"}}},
	}
	mustNil(t, Mux(ctx, opts))

	got, err := reader.Open(ctx, opts.OutputPath)
	mustNil(t, err)
	levels := map[string]uint64{}
	for _, tag := range got.Tags {
		if tag.TargetType != "" {
			levels[tag.TargetType] = tag.TargetTypeValue
		}
	}
	if levels["COLLECTION"] != 70 || levels["SEASON"] != 60 {
		t.Fatalf("target levels = %v, want COLLECTION 70 and SEASON 60", levels)
	}
}
