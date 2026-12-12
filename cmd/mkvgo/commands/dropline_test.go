package commands

import (
	"bytes"
	"encoding/binary"
	"os"
	"path/filepath"
	"testing"

	"github.com/gravity-zero/mkvgo/mp4"
)

// TestDropLineNamesATrackAsTracksListsIt: a track left out of an MP4 is named by the ID `tracks` lists it under, its
// own track_ID beside it when the two differ, and by its track_ID alone when the list does not hold it.
func TestDropLineNamesATrackAsTracksListsIt(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("..", "..", "..", "internal", "testdata", "bframes_aac.mp4"))
	if err != nil {
		t.Fatal(err)
	}
	first := bytes.Index(data, []byte("tkhd"))
	second := first + 4 + bytes.Index(data[first+4:], []byte("tkhd"))
	off := second + 4 + 12
	if data[second+4] == 1 {
		off = second + 4 + 20
	}
	binary.BigEndian.PutUint32(data[off:], 7) // the audio: track 2 of the list, track_ID 7 of the file
	src := filepath.Join(t.TempDir(), "ids.mp4")
	if err := os.WriteFile(src, data, 0o644); err != nil {
		t.Fatal(err)
	}
	mkvSrc := filepath.Join("..", "..", "..", "internal", "testdata", "sample.mkv")
	for _, c := range []struct {
		name string
		srcs []string
		id   uint64
		want string
	}{
		{"listed under another ID", []string{src}, 7, "dropped track 2 (file track 7) (aac): why"},
		{"listed under its own ID", []string{src}, 1, "dropped track 1 (aac): why"},
		{"not listed", []string{src}, 9, "dropped track 9 (aac): why"},
		{"a Matroska source", []string{mkvSrc}, 7, "dropped track 7 (aac): why"},
		{"an MP4 beside a Matroska", []string{src, mkvSrc}, 7, "dropped track 7 (aac): why"},
		{"no source known", nil, 7, "dropped track 7 (aac): why"},
	} {
		got := dropText(mp4.DroppedTrack{ID: c.id, Codec: "aac", Reason: "why"}, listedTrackIDs(c.srcs))
		if got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
}
