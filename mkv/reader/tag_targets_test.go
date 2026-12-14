package reader

import (
	"bytes"
	"reflect"
	"testing"

	"github.com/gravity-zero/mkvgo/mkv"
	"github.com/gravity-zero/mkvgo/mkv/writer"
)

// TestTagTargetsSurviveRewrite: every UID a tag's Targets hold (tracks, editions, chapters, attachments) is written
// back by a rewrite, in the order read; a tag on a chapter did come back as a tag on the whole file.
func TestTagTargetsSurviveRewrite(t *testing.T) {
	targets := masterElem(mkv.IDTargets,
		uintElem(mkv.IDTargetTypeValue, 30, 1),
		uintElem(mkv.IDTagTrackUID, 0x11, 1),
		uintElem(mkv.IDTagTrackUID, 0x12, 1),
		uintElem(mkv.IDTagEditionUID, 0x21, 1),
		uintElem(mkv.IDTagEditionUID, 0x22, 1),
		uintElem(mkv.IDTagChapterUID, 0x31, 1),
		uintElem(mkv.IDTagChapterUID, 0x32, 1),
		uintElem(mkv.IDTagAttachmentUID, 0x41, 1),
		uintElem(mkv.IDTagAttachmentUID, 0x42, 1),
	)
	tag := masterElem(mkv.IDTag, targets, masterElem(mkv.IDSimpleTag, strElem(mkv.IDTagName, "TITLE"), strElem(mkv.IDTagString, "v")))
	var seg bytes.Buffer
	seg.Write(masterElem(mkv.IDInfo, uintElem(mkv.IDTimecodeScale, 1_000_000, 3)))
	seg.Write(masterElem(mkv.IDTags, tag))
	c, err := readMKV(wrapSegment(seg.Bytes()))
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := writer.WriteTags(&out, c.Tags); err != nil {
		t.Fatal(err)
	}
	want := []byte{
		0x63, 0xC5, 0x81, 0x11, 0x63, 0xC5, 0x81, 0x12,
		0x63, 0xC9, 0x81, 0x21, 0x63, 0xC9, 0x81, 0x22,
		0x63, 0xC4, 0x81, 0x31, 0x63, 0xC4, 0x81, 0x32,
		0x63, 0xC6, 0x81, 0x41, 0x63, 0xC6, 0x81, 0x42,
	}
	if !bytes.Contains(out.Bytes(), want) {
		t.Errorf("rewritten Targets lack the UIDs read, in order:\n got % x\nwant % x inside", out.Bytes(), want)
	}
}

// TestTagTargetsRead: TargetID is the first track targeted, the lists hold the rest in order, and a zero UID, which
// targets them all as no UID does, is not kept.
func TestTagTargetsRead(t *testing.T) {
	targets := masterElem(mkv.IDTargets,
		uintElem(mkv.IDTagTrackUID, 0, 1),
		uintElem(mkv.IDTagTrackUID, 7, 1),
		uintElem(mkv.IDTagTrackUID, 8, 1),
		uintElem(mkv.IDTagEditionUID, 0, 1),
		uintElem(mkv.IDTagChapterUID, 31, 1),
		uintElem(mkv.IDTagAttachmentUID, 41, 1),
		uintElem(mkv.IDTagAttachmentUID, 42, 1),
	)
	var seg bytes.Buffer
	seg.Write(masterElem(mkv.IDInfo, uintElem(mkv.IDTimecodeScale, 1_000_000, 3)))
	seg.Write(masterElem(mkv.IDTags, masterElem(mkv.IDTag, targets), masterElem(mkv.IDTag, masterElem(mkv.IDTargets, uintElem(mkv.IDTagChapterUID, 5, 1)))))
	c, err := readMKV(wrapSegment(seg.Bytes()))
	if err != nil {
		t.Fatal(err)
	}
	want := mkv.Tag{TargetID: 7, OtherTrackUIDs: []uint64{8}, ChapterUIDs: []uint64{31}, AttachmentUIDs: []uint64{41, 42}}
	if got := c.Tags[0]; !reflect.DeepEqual(got, want) {
		t.Errorf("tag = %+v, want %+v", got, want)
	}
	if got := c.Tags[0].TrackUIDs(); !reflect.DeepEqual(got, []uint64{7, 8}) {
		t.Errorf("TrackUIDs = %v, want [7 8]", got)
	}
	if c.Tags[0].FileLevel() || c.Tags[1].FileLevel() {
		t.Errorf("a tag on tracks or on a chapter reads as file-level: %+v", c.Tags)
	}
	if file := (mkv.Tag{TargetType: "MOVIE"}); !file.FileLevel() {
		t.Error("a tag with no UID does not read as file-level")
	}
}
