package mp4

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gravity-zero/mkvgo/mkv"
)

// TestMuxTakesTheOnlyTrackOfAnMP4ByID0: a TrackID of 0 is the only track of an MP4 source that holds one, as it
// is of any other source and in a mux to MKV, alone or next to a source of another kind; on a source of several
// tracks it is refused with what to give.
func TestMuxTakesTheOnlyTrackOfAnMP4ByID0(t *testing.T) {
	ctx := context.Background()
	_, single, _ := frameCountedPCM(t, "pcm s16le")
	video := realFixture("gop2s_aac.mkv")
	dir := t.TempDir()
	for name, with := range map[string][]mkv.TrackInput{"alone": nil, "with a Matroska source": {{SourcePath: video, TrackID: 1}}} {
		var out [2][]byte
		for id := uint64(0); id < 2; id++ {
			dst := filepath.Join(dir, "out.mp4")
			tracks := append([]mkv.TrackInput{{SourcePath: single, TrackID: id}}, with...)
			if err := Mux(ctx, mkv.MuxOptions{OutputPath: dst, Tracks: tracks}); err != nil {
				t.Fatalf("%s, TrackID %d: %v", name, id, err)
			}
			var err error
			if out[id], err = os.ReadFile(dst); err != nil {
				t.Fatal(err)
			}
		}
		if !bytes.Equal(out[0], out[1]) {
			t.Errorf("%s: TrackID 0 and 1 of a one-track MP4 write different files", name)
		}
	}
	several := realFixture("bframes_aac.mp4")
	for name, with := range map[string][]mkv.TrackInput{"alone": nil, "with a Matroska source": {{SourcePath: video, TrackID: 1}}} {
		tracks := append([]mkv.TrackInput{{SourcePath: several}}, with...)
		err := Mux(ctx, mkv.MuxOptions{OutputPath: filepath.Join(dir, "no.mp4"), Tracks: tracks})
		if err == nil || !strings.Contains(err.Error(), "name the one to take by its track ID") || strings.Contains(err.Error(), "track 0 not found") {
			t.Errorf("%s: TrackID 0 of an MP4 of several tracks: %v", name, err)
		}
	}
}
