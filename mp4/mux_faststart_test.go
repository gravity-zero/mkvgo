package mp4

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"testing"

	"github.com/gravity-zero/mkvgo/mkv"
)

// createdFS records the name of every file created through it; hinted makes its sources take range hints, as a
// remote reader does.
func createdFS(hinted bool) (*mkv.FS, func() []string) {
	var mu sync.Mutex
	var created []string
	fs := &mkv.FS{Create: func(p string) (mkv.WriteSeekCloser, error) {
		mu.Lock()
		created = append(created, filepath.Base(p))
		mu.Unlock()
		return os.Create(p)
	}}
	if hinted {
		fs.Open = hintedFS().Open
	}
	return fs, func() []string { return created }
}

func everyTrackOf(t *testing.T, src string) []mkv.TrackInput {
	t.Helper()
	var inputs []mkv.TrackInput
	for _, tr := range mkvTracks(t, src) {
		inputs = append(inputs, mkv.TrackInput{SourcePath: src, TrackID: tr.ID, IsDefault: tr.IsDefault})
	}
	return inputs
}

// TestMuxOfBlocksFollowsFastStart: a mux no source of which is an MP4 lays its output out as RemuxToMP4 does, moov
// last unless Options.FastStart, and a fast start of local sources reads them twice instead of writing a temporary
// file; a source that takes range hints is read once, its media through the temporary file.
func TestMuxOfBlocksFollowsFastStart(t *testing.T) {
	ctx := context.Background()
	src := realFixture("gop2s_aac.mkv")
	cases := []struct {
		name          string
		fast, hinted  bool
		order, create []string
	}{
		{"default", false, false, []string{"ftyp", "mdat", "moov"}, []string{"muxed.mp4"}},
		{"faststart", true, false, []string{"ftyp", "moov", "mdat"}, []string{"muxed.mp4"}},
		{"faststart-remote", true, true, []string{"ftyp", "moov", "mdat"}, []string{"muxed.mp4", "muxed.mp4.mdat.tmp"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			remuxed, muxed := filepath.Join(dir, "remuxed.mp4"), filepath.Join(dir, "muxed.mp4")
			if err := RemuxToMP4(ctx, src, remuxed, Options{FastStart: tc.fast}); err != nil {
				t.Fatal(err)
			}
			fs, created := createdFS(tc.hinted)
			if err := Mux(ctx, mkv.MuxOptions{OutputPath: muxed, Tracks: everyTrackOf(t, src)}, Options{FS: fs, FastStart: tc.fast}); err != nil {
				t.Fatal(err)
			}
			onlyFiles(t, dir, "remuxed.mp4", "muxed.mp4")
			if got := created(); !slices.Equal(got, tc.create) {
				t.Errorf("the mux created %v, want %v", got, tc.create)
			}
			if got := topLevelTypes(t, muxed); !slices.Equal(got, tc.order) {
				t.Errorf("boxes %v, want %v", got, tc.order)
			}
			if want := topLevelTypes(t, remuxed); !slices.Equal(want, tc.order) {
				t.Fatalf("the remux lays out %v: the test expects %v of both", want, tc.order)
			}
			want, got := walkFile(t, remuxed), walkFile(t, muxed)
			if len(got.tracks) != len(want.tracks) || len(got.tracks) == 0 {
				t.Fatalf("%d tracks, want %d", len(got.tracks), len(want.tracks))
			}
			for i, g := range got.tracks {
				sameBlocks(t, "track "+g.Codec, got.blocks[g.ID], want.blocks[want.tracks[i].ID])
			}
		})
	}
}

// TestMuxFastStartRunsEditOnce: the second pass of a fast start plans its tracks again without calling the
// caller's Edit a second time, and writes the blocks the one-pass layout holds.
func TestMuxFastStartRunsEditOnce(t *testing.T) {
	ctx := context.Background()
	src := realFixture("gop2s_aac.mkv")
	dir := t.TempDir()
	out := map[bool]string{false: filepath.Join(dir, "last.mp4"), true: filepath.Join(dir, "first.mp4")}
	for fast, path := range out {
		calls := 0
		opts := mkv.MuxOptions{OutputPath: path, Tracks: everyTrackOf(t, src), Title: "one", Edit: func(c *mkv.Container) { calls++ }}
		if err := Mux(ctx, opts, Options{FastStart: fast}); err != nil {
			t.Fatal(err)
		}
		if calls != 1 {
			t.Errorf("fast start %v: Edit called %d times, want once", fast, calls)
		}
	}
	a, b := walkFile(t, out[false]), walkFile(t, out[true])
	for i, g := range b.tracks {
		sameBlocks(t, "track "+g.Codec, b.blocks[g.ID], a.blocks[a.tracks[i].ID])
	}
}
