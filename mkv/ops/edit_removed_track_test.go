package ops

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gravity-zero/mkvgo/mkv"
)

// TestEditRefusesATrackLeftOut: an edit callback that drops or renumbers a track is refused before anything is
// written, since the track's blocks would stay in the file with no track to belong to.
func TestEditRefusesATrackLeftOut(t *testing.T) {
	ctx := context.Background()
	edits := map[string]func(*mkv.Container){
		"removed":    func(c *mkv.Container) { c.Tracks = c.Tracks[:1] },
		"renumbered": func(c *mkv.Container) { c.Tracks[1].ID = 7 },
	}
	for name, edit := range edits {
		t.Run("EditMetadata/"+name, func(t *testing.T) {
			dir := t.TempDir()
			src := buildTestMKV(t, dir)
			dst := filepath.Join(dir, "out.mkv")
			err := EditMetadata(ctx, src, dst, edit)
			if err == nil || !strings.Contains(err.Error(), "track 2") || !strings.Contains(err.Error(), "RemoveTrack") {
				t.Fatalf("err = %v, want a refusal naming track 2 and RemoveTrack", err)
			}
			if _, serr := os.Stat(dst); !os.IsNotExist(serr) {
				t.Fatalf("the refused edit left an output: stat err = %v", serr)
			}
		})
		t.Run("EditInPlace/"+name, func(t *testing.T) {
			src := buildTestMKV(t, t.TempDir())
			before := readAll(t, src)
			err := EditInPlace(ctx, src, edit)
			if err == nil || !strings.Contains(err.Error(), "track 2") || !strings.Contains(err.Error(), "RemoveTrack") {
				t.Fatalf("err = %v, want a refusal naming track 2 and RemoveTrack", err)
			}
			if !bytes.Equal(before, readAll(t, src)) {
				t.Fatal("the refused edit changed the file")
			}
		})
	}
}

// TestEditKeepsEveryTrackReordered: the same tracks in another order are still an edit, not a removal.
func TestEditKeepsEveryTrackReordered(t *testing.T) {
	dir := t.TempDir()
	src := buildTestMKV(t, dir)
	dst := filepath.Join(dir, "out.mkv")
	err := EditMetadata(context.Background(), src, dst, func(c *mkv.Container) {
		c.Tracks[0], c.Tracks[1] = c.Tracks[1], c.Tracks[0]
	})
	mustNil(t, err)
	counts := map[uint64]int{}
	for _, b := range collectAllBlocks(t, dst) {
		counts[b.TrackNumber]++
	}
	if counts[1] != 2 || counts[2] != 2 {
		t.Fatalf("blocks per track = %v, want 2 and 2", counts)
	}
}
