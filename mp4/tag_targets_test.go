package mp4

import (
	"strings"
	"testing"

	"github.com/gravity-zero/mkvgo/mkv"
)

// TestTagOnAChapterIsNotAFileTag: a tag that targets a chapter, an edition or an attachment is not carried into an
// MP4 as a tag of the whole file, and Strict names what it targets.
func TestTagOnAChapterIsNotAFileTag(t *testing.T) {
	tags := []mkv.Tag{
		{SimpleTags: []mkv.SimpleTag{{Name: "ARTIST", Value: "file"}}},
		{ChapterUIDs: []uint64{7}, SimpleTags: []mkv.SimpleTag{{Name: "COMMENT", Value: "chapter"}}},
		{EditionUIDs: []uint64{8}, AttachmentUIDs: []uint64{9}, SimpleTags: []mkv.SimpleTag{{Name: "GENRE", Value: "edition"}}},
	}
	global := globalTags(&mkv.Container{Tags: tags})
	if len(global) != 1 || global[0].Value != "file" {
		t.Errorf("file-level tags = %+v, want the ARTIST alone", global)
	}
	kept, err := storableTags(tags, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(kept) != 1 || len(kept[0].SimpleTags) != 1 || kept[0].SimpleTags[0].Value != "file" {
		t.Errorf("storable tags = %+v, want the ARTIST alone", kept)
	}
	_, err = storableTags(tags[1:], true)
	if err == nil || !strings.Contains(err.Error(), `tag "COMMENT" targets a chapter, and an MP4 stores file-level tags only`) {
		t.Errorf("Strict = %v, want a refusal naming the chapter target", err)
	}
	_, err = storableTags(tags[2:], true)
	if err == nil || !strings.Contains(err.Error(), "targets an edition and an attachment") {
		t.Errorf("Strict = %v, want a refusal naming the edition and the attachment", err)
	}
}
