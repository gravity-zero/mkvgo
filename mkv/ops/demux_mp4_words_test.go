package ops

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/gravity-zero/mkvgo/mkv"
)

// TestDemuxMP4RefusalWords: a demux of an MP4 refuses an uncarriable track word for word, naming DemuxOptions.
func TestDemuxMP4RefusalWords(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	var reason string
	mustNil(t, Demux(ctx, mkv.DemuxOptions{SourcePath: demuxMP4DroppedFixture, OutputDir: filepath.Join(dir, "a"), SkipUnsupported: true,
		OnDrop: func(d mkv.DroppedTrack) { reason = d.Reason }}))
	if reason == "" {
		t.Fatal("no track dropped")
	}
	want := "mp4: track 1 (ulaw): " + reason + " (set DemuxOptions.SkipUnsupported to drop it)"
	if err := Demux(ctx, mkv.DemuxOptions{SourcePath: demuxMP4DroppedFixture, OutputDir: filepath.Join(dir, "b")}); err == nil || err.Error() != want {
		t.Errorf("refused: %v, want %q", err, want)
	}
	want = "mp4: track 1 (ulaw): " + reason + " (dropped, which DemuxOptions.Strict refuses)"
	if err := Demux(ctx, mkv.DemuxOptions{SourcePath: demuxMP4DroppedFixture, OutputDir: filepath.Join(dir, "c"), SkipUnsupported: true, Strict: true}); err == nil || err.Error() != want {
		t.Errorf("strict: %v, want %q", err, want)
	}
}
