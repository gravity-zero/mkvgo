package ops

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/gravity-zero/mkvgo/mkv"
	"github.com/gravity-zero/mkvgo/mkv/reader"
	"github.com/gravity-zero/mkvgo/mkv/writer"
)

// RemoveTrack must drop the tags that target a removed track's UID - leaving
// them in would produce orphan tags pointing at a track that no longer exists.
// Global tags (TargetID 0) and tags on kept tracks survive.
func TestRemoveTrack_DropsTagsOfRemovedTrack(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "src.mkv")
	f, err := os.Create(src)
	if err != nil {
		t.Fatal(err)
	}
	c := &mkv.Container{
		Info: mkv.SegmentInfo{TimecodeScale: 1_000_000, MuxingApp: "test", WritingApp: "test"},
		Tags: []mkv.Tag{
			{TargetType: "MOVIE", SimpleTags: []mkv.SimpleTag{{Name: "TITLE", Value: "global"}}},
			{TargetType: "TRACK", TargetID: 1, SimpleTags: []mkv.SimpleTag{{Name: "BPS", Value: "100"}}},
			{TargetType: "TRACK", TargetID: 2, SimpleTags: []mkv.SimpleTag{{Name: "BPS", Value: "200"}}},
		},
	}
	tracks := []mkv.Track{videoTrack(1), audioTrack(2)} // UID defaults to ID at write time
	blocks := []mkv.Block{
		{TrackNumber: 1, Timecode: 0, Keyframe: true, Data: []byte("v")},
		{TrackNumber: 2, Timecode: 0, Keyframe: true, Data: []byte("a")},
	}
	mw := writer.NewMKVWriter(f)
	if err := mw.WriteStart(); err != nil {
		t.Fatal(err)
	}
	if err := mw.WriteMetadata(c, tracks, 1000); err != nil {
		t.Fatal(err)
	}
	if err := mw.WriteClusterWithCues(0, 1_000_000, blocks); err != nil {
		t.Fatal(err)
	}
	if err := mw.Finalize(); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}

	dst := filepath.Join(dir, "out.mkv")
	if err := RemoveTrack(context.Background(), src, dst, []uint64{2}); err != nil {
		t.Fatal(err)
	}
	got, err := reader.Open(context.Background(), dst)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Tags) != 2 {
		t.Fatalf("tags = %+v, want 2 (global + track 1; track 2's tag dropped)", got.Tags)
	}
	for _, tag := range got.Tags {
		if tag.TargetID == 2 {
			t.Errorf("orphan tag targeting removed track UID 2 survived: %+v", tag)
		}
	}
}

// TestRemoveTrackNarrowsTagsOnSeveralTracks: a tag on several tracks stops targeting the one removed and stays on
// the others; one left with no track stays when it targets a chapter too, and goes when the tracks were all it had.
func TestRemoveTrackNarrowsTagsOnSeveralTracks(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "src.mkv")
	f, err := os.Create(src)
	mustNil(t, err)
	c := &mkv.Container{
		Info: mkv.SegmentInfo{TimecodeScale: 1_000_000, MuxingApp: "test", WritingApp: "test"},
		Tags: []mkv.Tag{
			{TargetID: 2, OtherTrackUIDs: []uint64{1, 3}, SimpleTags: []mkv.SimpleTag{{Name: "COMMENT", Value: "three tracks"}}},
			{TargetID: 2, ChapterUIDs: []uint64{9}, SimpleTags: []mkv.SimpleTag{{Name: "COMMENT", Value: "track and chapter"}}},
			{TargetID: 2, OtherTrackUIDs: []uint64{2}, SimpleTags: []mkv.SimpleTag{{Name: "COMMENT", Value: "removed alone"}}},
			{ChapterUIDs: []uint64{9}, SimpleTags: []mkv.SimpleTag{{Name: "COMMENT", Value: "chapter"}}},
		},
	}
	tracks := []mkv.Track{videoTrack(1), audioTrack(2), audioTrack(3)}
	mw := writer.NewMKVWriter(f)
	mustNil(t, mw.WriteStart())
	mustNil(t, mw.WriteMetadata(c, tracks, 1000))
	mustNil(t, mw.WriteClusterWithCues(0, 1_000_000, []mkv.Block{
		{TrackNumber: 1, Timecode: 0, Keyframe: true, Data: []byte("v")},
		{TrackNumber: 2, Timecode: 0, Keyframe: true, Data: []byte("a")},
		{TrackNumber: 3, Timecode: 0, Keyframe: true, Data: []byte("b")},
	}))
	mustNil(t, mw.Finalize())
	mustNil(t, f.Close())

	dst := filepath.Join(dir, "out.mkv")
	mustNil(t, RemoveTrack(context.Background(), src, dst, []uint64{2}))
	got, err := reader.Open(context.Background(), dst)
	mustNil(t, err)
	byComment := map[string]mkv.Tag{}
	for _, tag := range got.Tags {
		if v := mkv.SimpleTagValue(tag.SimpleTags, "COMMENT"); v != "" {
			byComment[v] = tag
		}
	}
	if tag, ok := byComment["three tracks"]; !ok || tag.TargetID != 1 || len(tag.OtherTrackUIDs) != 1 || tag.OtherTrackUIDs[0] != 3 {
		t.Errorf("tag on tracks 2, 1, 3 = %+v (present %v), want tracks 1 and 3", tag, ok)
	}
	if tag, ok := byComment["track and chapter"]; !ok || tag.TargetID != 0 || len(tag.ChapterUIDs) != 1 || tag.ChapterUIDs[0] != 9 {
		t.Errorf("tag on track 2 and chapter 9 = %+v (present %v), want chapter 9 alone", tag, ok)
	}
	if tag, ok := byComment["removed alone"]; ok {
		t.Errorf("tag on the removed track alone survived: %+v", tag)
	}
	if tag, ok := byComment["chapter"]; !ok || len(tag.ChapterUIDs) != 1 || tag.ChapterUIDs[0] != 9 {
		t.Errorf("tag on chapter 9 = %+v (present %v), want it kept on chapter 9", tag, ok)
	}
}
