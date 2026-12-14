package mp4

import (
	"bytes"
	"context"
	"os"
	"reflect"
	"strings"
	"testing"

	"github.com/gravity-zero/mkvgo/mkv"
)

// seriesTags is an episode's tags as Matroska states them: the show's title at level 70, the season's number at
// level 60, the episode's number and title at level 50.
func seriesTags() []mkv.Tag {
	return []mkv.Tag{
		{TargetTypeValue: 70, TargetType: "COLLECTION", SimpleTags: []mkv.SimpleTag{{Name: "TITLE", Value: "The Show"}}},
		{TargetTypeValue: 60, TargetType: "SEASON", SimpleTags: []mkv.SimpleTag{{Name: "PART_NUMBER", Value: "2"}}},
		{TargetTypeValue: 50, TargetType: "EPISODE", SimpleTags: []mkv.SimpleTag{{Name: "PART_NUMBER", Value: "5"}, {Name: "ARTIST", Value: "Someone"}}},
	}
}

// TestSeriesTagsReachTheTVAtoms: the show's title, the season and the episode number are written as the tvsh, tvsn
// and tves atoms, the numbers as 4-byte integers, and read back at the levels they came from.
func TestSeriesTagsReachTheTVAtoms(t *testing.T) {
	c := &mkv.Container{Info: mkv.SegmentInfo{Title: "The Episode"}, Tags: seriesTags()}
	meta := buildMovieMeta(c.Info.Title, globalTags(c), nil, nil)
	for atom, data := range map[string][]byte{
		"tvsh": append([]byte{0, 0, 0, 1, 0, 0, 0, 0}, "The Show"...),
		"tvsn": {0, 0, 0, 21, 0, 0, 0, 0, 0, 0, 0, 2},
		"tves": {0, 0, 0, 21, 0, 0, 0, 0, 0, 0, 0, 5},
	} {
		if !bytes.Contains(meta, append([]byte(atom+"\x00\x00\x00"+string(rune(8+len(data)))+"data"), data...)) {
			t.Errorf("no %s atom holding % x in the movie metadata", atom, data)
		}
	}
	if title := tagValue(&mkv.Container{Tags: seriesTags()}, "TITLE"); title != "" {
		t.Errorf("the title of a file that has none = %q, want none: the show's is not the file's", title)
	}
	boxes, err := iterBoxes(container("udta", meta)[8:])
	if err != nil {
		t.Fatal(err)
	}
	tags, title, _, _ := parseMP4Tags(boxes)
	if title != "The Episode" {
		t.Errorf("title = %q, want the episode's, not the show's", title)
	}
	want := []mkv.Tag{
		{SimpleTags: []mkv.SimpleTag{{Name: "TITLE", Value: "The Episode"}, {Name: "PART_NUMBER", Value: "5"}, {Name: "ARTIST", Value: "Someone"}}},
		{TargetTypeValue: 70, TargetType: "COLLECTION", SimpleTags: []mkv.SimpleTag{{Name: "TITLE", Value: "The Show"}}},
		{TargetTypeValue: 60, TargetType: "SEASON", SimpleTags: []mkv.SimpleTag{{Name: "PART_NUMBER", Value: "2"}}},
	}
	if got := movieTags(tags); !reflect.DeepEqual(got, want) {
		t.Errorf("tags read back = %+v\nwant %+v", got, want)
	}
}

// TestSeriesNumbersOfAnyWidthAreRead: a season or episode number is read whatever the width its writer gave it.
func TestSeriesNumbersOfAnyWidthAreRead(t *testing.T) {
	for _, num := range [][]byte{{7}, {0, 7}, {0, 0, 0, 7}, {0, 0, 0, 0, 0, 0, 0, 7}} {
		data := fullBox("data", 0, 21, func(w *bw) {
			w.u32(0)
			w.bytes(num)
		})
		boxes, err := iterBoxes(container("udta", ilstMeta(container("tvsn", data)))[8:])
		if err != nil {
			t.Fatal(err)
		}
		tags, _, _, _ := parseMP4Tags(boxes)
		want := []mkv.Tag{{TargetTypeValue: 60, TargetType: "SEASON", SimpleTags: []mkv.SimpleTag{{Name: "PART_NUMBER", Value: "7"}}}}
		if got := movieTags(tags); !reflect.DeepEqual(got, want) {
			t.Errorf("a %d-byte season number read as %+v, want %+v", len(num), got, want)
		}
	}
}

// TestSeriesTagsThroughAnMP4Edit: series tags set on an MP4 are read back from the file at their levels, and the
// title stays the file's.
func TestSeriesTagsThroughAnMP4Edit(t *testing.T) {
	path := editFixture(t)
	if err := EditInPlace(context.Background(), path, func(c *mkv.Container) {
		c.Info.Title = "The Episode"
		c.Tags = seriesTags()
	}); err != nil {
		t.Fatal(err)
	}
	c := mustMeta(t, path)
	if c.Info.Title != "The Episode" {
		t.Errorf("title = %q, want The Episode", c.Info.Title)
	}
	levels := map[uint64]string{}
	for _, tag := range c.Tags {
		for _, st := range tag.SimpleTags {
			if st.Name == "PART_NUMBER" || (st.Name == "TITLE" && tag.TargetTypeValue == 70) {
				levels[tag.TargetTypeValue] = st.Value
			}
		}
	}
	if want := map[uint64]string{70: "The Show", 60: "2", 0: "5"}; !reflect.DeepEqual(levels, want) {
		t.Errorf("series values by level = %v, want %v (tags %+v)", levels, want, c.Tags)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if n := bytes.Count(raw, []byte("tvsh")); n != 1 {
		t.Errorf("%d tvsh atoms in the file, want 1", n)
	}
	// A second edit replaces the atoms, it does not add to them.
	if err := EditInPlace(context.Background(), path, func(c *mkv.Container) {
		for i := range c.Tags {
			if c.Tags[i].TargetTypeValue == 60 {
				c.Tags[i].SimpleTags[0].Value = "3"
			}
		}
	}); err != nil {
		t.Fatal(err)
	}
	for _, tag := range mustMeta(t, path).Tags {
		if tag.TargetTypeValue == 60 && tag.SimpleTags[0].Value != "3" {
			t.Errorf("season after the second edit = %q, want 3", tag.SimpleTags[0].Value)
		}
	}
}

// TestStorableTagsKeepSeriesLevels: Mux to MP4 keeps the series tags with their levels, and refuses under Strict a
// season number that is not one, saying what to give.
func TestStorableTagsKeepSeriesLevels(t *testing.T) {
	kept, err := storableTags(seriesTags(), true)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(kept, seriesTags()) {
		t.Errorf("storable tags = %+v, want the series tags as given", kept)
	}
	bad := []mkv.Tag{{TargetTypeValue: 60, SimpleTags: []mkv.SimpleTag{{Name: "PART_NUMBER", Value: "two"}}}}
	if _, err := storableTags(bad, true); err == nil || !strings.Contains(err.Error(), `tag "PART_NUMBER" is "two", and an MP4 stores a season or episode number as a whole number`) {
		t.Errorf("Strict = %v, want a refusal of the season number that is not one", err)
	}
	if kept, err := storableTags(bad, false); err != nil || len(kept) != 0 {
		t.Errorf("without Strict = %+v, %v, want the tag left out", kept, err)
	}
}
