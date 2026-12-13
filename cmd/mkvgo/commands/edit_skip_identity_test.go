package commands_test

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/gravity-zero/mkvgo/cmd/mkvgo/commands"
	"github.com/gravity-zero/mkvgo/matroska"
	"github.com/gravity-zero/mkvgo/mp4"
)

// TestCmdEditPatchesTheTrackItNamesPastADrop: a patch names a track by the file's ID, and that track takes it
// whatever --skip-unsupported leaves out ahead of it: with a TTA track dropped from an MP4 output, the AAC track
// renamed is the one renamed, not the video added after it, which took its place in the output.
func TestCmdEditPatchesTheTrackItNamesPastADrop(t *testing.T) {
	ctx := context.Background()
	data := filepath.Join("..", "..", "..", "internal", "testdata")
	dir := t.TempDir()
	src := filepath.Join(dir, "src.mkv")
	if err := matroska.Mux(ctx, matroska.MuxOptions{OutputPath: src, Tracks: []matroska.TrackInput{
		{SourcePath: filepath.Join(data, "tta.mkv"), TrackID: 1},
		{SourcePath: filepath.Join(data, "bframes_aac.mp4"), TrackID: 2},
	}}); err != nil {
		t.Fatal(err)
	}
	added := map[string]string{
		"video added from a Matroska file": filepath.Join(data, "gop2s_aac.mkv"),
		"video added from an MP4":          filepath.Join(data, "bframes_aac.mp4"),
	}
	for name, file := range added {
		t.Run(name, func(t *testing.T) {
			dst := filepath.Join(t.TempDir(), "out.mp4")
			patch := `{"tracks":[{"id":2,"name":"Renamed","language":"fre"}],"add_tracks":[{"file":` + jsonString(file) + `,"track":1}]}`
			capture(t, func() { commands.CmdEdit([]string{"--skip-unsupported", src, "-o", dst, patch}) })
			c, _, err := mp4.OpenMeta(ctx, dst)
			if err != nil {
				t.Fatal(err)
			}
			if len(c.Tracks) != 2 {
				t.Fatalf("%d tracks, want the AAC and the video", len(c.Tracks))
			}
			for _, tr := range c.Tracks {
				switch tr.Type {
				case matroska.AudioTrack:
					if tr.Name != "Renamed" || tr.Language != "fre" {
						t.Errorf("the audio track is named %q in %q: want Renamed in fre", tr.Name, tr.Language)
					}
				case matroska.VideoTrack:
					if tr.Name == "Renamed" || tr.Language == "fre" {
						t.Errorf("the video track took the patch of the audio one: named %q in %q", tr.Name, tr.Language)
					}
				}
			}
		})
	}
}
