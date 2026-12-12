package mp4

import (
	"context"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/gravity-zero/mkvgo/mkv"
)

// TestMuxEditCannotChangeWhatAPointerHolds: an Edit that writes through a pointer or into a slice of a track, in
// place of assigning the field, is refused as the assignment is: the state the edit is checked against shares no
// memory with the one it is handed. Changing an audio rate that way doubled the track's length.
func TestMuxEditCannotChangeWhatAPointerHolds(t *testing.T) {
	ctx := context.Background()
	mkvSrc, mp4Src := realFixture("gop2s_aac.mkv"), realFixture("bframes_aac.mp4")
	sources := map[string][]mkv.TrackInput{
		"Matroska source": {{SourcePath: mkvSrc, TrackID: 1}, {SourcePath: mkvSrc, TrackID: 2}},
		"MP4 source":      {{SourcePath: mp4Src, TrackID: 1}, {SourcePath: mp4Src, TrackID: 2}},
		"both":            {{SourcePath: mkvSrc, TrackID: 1}, {SourcePath: mp4Src, TrackID: 2}},
	}
	edits := map[string]func(c *mkv.Container){
		"the audio rate through its pointer": func(c *mkv.Container) { *c.Tracks[1].SampleRate /= 2 },
		"the audio rate assigned":            func(c *mkv.Container) { c.Tracks[1].SampleRate = f64p(*c.Tracks[1].SampleRate / 2) },
		"the width through its pointer":      func(c *mkv.Container) { *c.Tracks[0].Width *= 2 },
		"a byte of the codec configuration":  func(c *mkv.Container) { c.Tracks[0].CodecPrivate[1] ^= 0xFF },
	}
	dir := t.TempDir()
	for from, tracks := range sources {
		for what, edit := range edits {
			err := Mux(ctx, mkv.MuxOptions{OutputPath: filepath.Join(dir, "out.mp4"), Tracks: tracks, Edit: edit})
			if err == nil || !strings.Contains(err.Error(), "cannot be changed") {
				t.Errorf("%s, an edit of %s: %v, want it refused", from, what, err)
			}
		}
		// What an edit may change still goes through, and a refused edit left the sources as they were.
		ok := func(c *mkv.Container) { c.Tracks[1].Name, c.Info.Title = "Second", "T" }
		if err := Mux(ctx, mkv.MuxOptions{OutputPath: filepath.Join(dir, "out.mp4"), Tracks: tracks, Edit: ok}); err != nil {
			t.Errorf("%s, an edit of a name and the title: %v", from, err)
		}
	}
}

// TestCloneTrackSharesNoMemory: a track's copy equals it and holds none of its pointers, slices or nested values.
func TestCloneTrackSharesNoMemory(t *testing.T) {
	w := uint32(1920)
	src := mkv.Track{ID: 3, Codec: "hevc", CodecPrivate: []byte{1, 2, 3}, Width: &w, SampleRate: f64p(48000),
		HDR:                   &mkv.HDRStaticMetadata{},
		BlockAdditionMappings: []mkv.BlockAdditionMapping{{}, {}},
	}
	c := cloneTrack(&src)
	if !reflect.DeepEqual(c, src) {
		t.Fatalf("the copy differs:\n%+v\n%+v", c, src)
	}
	if c.Width == src.Width || c.SampleRate == src.SampleRate || c.HDR == src.HDR || &c.CodecPrivate[0] == &src.CodecPrivate[0] ||
		&c.BlockAdditionMappings[0] == &src.BlockAdditionMappings[0] {
		t.Error("the copy shares memory with its source")
	}
	var empty mkv.Track
	if e := cloneTrack(&empty); !reflect.DeepEqual(e, empty) {
		t.Errorf("the copy of an empty track: %+v", e)
	}
}
