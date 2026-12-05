package ops

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gravity-zero/mkvgo/mkv"
	"github.com/gravity-zero/mkvgo/mkv/reader"
)

// buildDescribedMKV is a file with everything MuxOptionsFrom carries: three tracks with names and flags, a title,
// a chapter, a tag of its own, the statistics tags a mux writes, and an attachment.
func buildDescribedMKV(t *testing.T, dir string) string {
	t.Helper()
	sub := subtitleTrack(3, "srt")
	sub.Name, sub.Language, sub.IsForced = "Signs", "fre", true
	audio := audioTrack(2)
	audio.Name, audio.IsDefault = "Stereo", true
	raw := buildMinimalMKV(t, dir, "raw.mkv", []mkv.Track{videoTrack(1), audio, sub}, []mkv.Block{
		{TrackNumber: 1, Timecode: 0, Keyframe: true, Data: []byte("video0")},
		{TrackNumber: 2, Timecode: 0, Keyframe: true, Data: []byte("audio0")},
		{TrackNumber: 3, Timecode: 0, Keyframe: true, Data: []byte("subs0")},
		{TrackNumber: 1, Timecode: 100, Data: []byte("video1")},
		{TrackNumber: 2, Timecode: 100, Keyframe: true, Data: []byte("audio1")},
	}, 200)
	path := filepath.Join(dir, "described.mkv")
	mustNil(t, Mux(context.Background(), mkv.MuxOptions{
		OutputPath: path,
		Tracks: []mkv.TrackInput{
			{SourcePath: raw, TrackID: 1},
			{SourcePath: raw, TrackID: 2, IsDefault: true},
			{SourcePath: raw, TrackID: 3},
		},
		Title:       "My movie",
		Chapters:    []mkv.Chapter{{ID: 1, Title: "Intro", StartMs: 0, EndMs: 100}},
		Tags:        []mkv.Tag{{SimpleTags: []mkv.SimpleTag{{Name: "ARTIST", Value: "someone"}}}},
		Attachments: []mkv.Attachment{{ID: 1, Name: "cover.jpg", MIMEType: "image/jpeg", Description: "front cover", Data: []byte("JPEGDATA")}},
	}))
	return path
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

// TestMuxOptionsFromRebuildsTheSource: the options MuxOptionsFrom fills, muxed as they are, write the source's
// tracks, title, chapters, attachments and own tags again, and one set of statistics, not the source's and a new one.
func TestMuxOptionsFromRebuildsTheSource(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	src := buildDescribedMKV(t, dir)

	opts, err := MuxOptionsFrom(ctx, src)
	mustNil(t, err)
	if opts.OutputPath != "" {
		t.Fatalf("OutputPath = %q, want it left to the caller", opts.OutputPath)
	}
	opts.OutputPath = filepath.Join(dir, "out.mkv")
	mustNil(t, Mux(ctx, opts))

	want, err := reader.Open(ctx, src)
	mustNil(t, err)
	got, err := reader.Open(ctx, opts.OutputPath)
	mustNil(t, err)
	if got.Info.Title != "My movie" {
		t.Fatalf("title = %q", got.Info.Title)
	}
	if len(got.Tracks) != len(want.Tracks) {
		t.Fatalf("%d tracks, want %d", len(got.Tracks), len(want.Tracks))
	}
	for i, w := range want.Tracks {
		g := got.Tracks[i]
		if g.ID != w.ID || g.Type != w.Type || g.Codec != w.Codec || g.Name != w.Name || g.Language != w.Language || g.IsDefault != w.IsDefault || g.IsForced != w.IsForced {
			t.Fatalf("track %d = %+v, want %+v", i, g, w)
		}
	}
	if !got.Tracks[1].IsDefault || !got.Tracks[2].IsForced {
		t.Fatalf("default/forced lost: %+v", got.Tracks)
	}
	if len(got.Chapters) != 1 || got.Chapters[0].Title != "Intro" {
		t.Fatalf("chapters = %+v", got.Chapters)
	}
	if len(got.Attachments) != 1 || string(got.Attachments[0].Data) != "JPEGDATA" || got.Attachments[0].Description != "front cover" {
		t.Fatalf("attachments = %+v", got.Attachments)
	}
	if n := simpleTagCount(got, "ARTIST"); n != 1 {
		t.Fatalf("%d ARTIST tags, want 1", n)
	}
	if n := simpleTagCount(got, "NUMBER_OF_FRAMES"); n != len(got.Tracks) {
		t.Fatalf("%d NUMBER_OF_FRAMES tags for %d tracks: the source's statistics were carried next to the new ones", n, len(got.Tracks))
	}
	counts := map[uint64]int{}
	for _, b := range collectAllBlocks(t, opts.OutputPath) {
		counts[b.TrackNumber]++
	}
	if counts[1] != 2 || counts[2] != 2 || counts[3] != 1 {
		t.Fatalf("blocks per track = %v", counts)
	}
}

// TestMuxOptionsFromIsEditedBeforeTheMux: the caller drops a track and adds one from another file ahead of the
// source's audio, in one write.
func TestMuxOptionsFromIsEditedBeforeTheMux(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	src := buildDescribedMKV(t, dir)
	dub := buildMinimalMKV(t, dir, "dub.mkv", []mkv.Track{audioTrack(1)}, []mkv.Block{
		{TrackNumber: 1, Timecode: 0, Keyframe: true, Data: []byte("dub0")},
	}, 200)

	opts, err := MuxOptionsFrom(ctx, src)
	mustNil(t, err)
	opts.Tracks = []mkv.TrackInput{
		opts.Tracks[0],
		{SourcePath: dub, TrackID: 1, Language: "ara", Name: "Dub"},
		opts.Tracks[1],
	}
	opts.OutputPath = filepath.Join(dir, "out.mkv")
	mustNil(t, Mux(ctx, opts))

	got, err := reader.Open(ctx, opts.OutputPath)
	mustNil(t, err)
	if len(got.Tracks) != 3 || got.Tracks[1].Name != "Dub" || got.Tracks[1].Language != "ara" || got.Tracks[2].Name != "Stereo" || !got.Tracks[2].IsDefault {
		t.Fatalf("tracks = %+v", got.Tracks)
	}
	if got.Info.Title != "My movie" {
		t.Fatalf("title = %q", got.Info.Title)
	}
}

// TestMuxOptionsFromRefusesAnUnreadableSource: a source that does not open gives an error, not empty options.
func TestMuxOptionsFromRefusesAnUnreadableSource(t *testing.T) {
	if _, err := MuxOptionsFrom(context.Background(), filepath.Join(t.TempDir(), "missing.mkv")); err == nil {
		t.Fatal("a missing source gave options")
	}
}

// TestTrackInputIsForced: nil keeps the source's forced flag, a value replaces it, in Mux and in AddTrack.
func TestTrackInputIsForced(t *testing.T) {
	ctx := context.Background()
	yes, no := true, false
	cases := []struct {
		name   string
		source bool
		set    *bool
		want   bool
	}{
		{"kept set", true, nil, true},
		{"kept clear", false, nil, false},
		{"cleared", true, &no, false},
		{"set", false, &yes, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			sub := subtitleTrack(1, "srt")
			sub.IsForced = tc.source
			subs := buildMinimalMKV(t, dir, "subs.mkv", []mkv.Track{sub}, []mkv.Block{
				{TrackNumber: 1, Timecode: 0, Keyframe: true, Data: []byte("subs0")},
			}, 200)
			in := mkv.TrackInput{SourcePath: subs, TrackID: 1, IsForced: tc.set}

			muxed := filepath.Join(dir, "mux.mkv")
			mustNil(t, Mux(ctx, mkv.MuxOptions{OutputPath: muxed, Tracks: []mkv.TrackInput{in}}))
			c, err := reader.Open(ctx, muxed)
			mustNil(t, err)
			if c.Tracks[0].IsForced != tc.want {
				t.Fatalf("Mux: forced = %v, want %v", c.Tracks[0].IsForced, tc.want)
			}

			added := filepath.Join(dir, "add.mkv")
			mustNil(t, AddTrack(ctx, buildTestMKV(t, dir), added, in))
			c, err = reader.Open(ctx, added)
			mustNil(t, err)
			if last := c.Tracks[len(c.Tracks)-1]; last.IsForced != tc.want {
				t.Fatalf("AddTrack: forced = %v, want %v", last.IsForced, tc.want)
			}
		})
	}
}
