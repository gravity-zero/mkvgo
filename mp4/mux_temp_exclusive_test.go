package mp4

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/gravity-zero/mkvgo/mkv"
)

// TestMuxTemporariesTouchNoFileAlreadyThere: the temporary files of a mux, the tracks of a mix of sources and the
// media of a fast start read once, are files of their own: one a user keeps under the name they used to take, the
// output's with .tracks.tmp or .mdat.tmp, is neither written over nor removed, whether the mux succeeds or not, and
// none is left behind.
func TestMuxTemporariesTouchNoFileAlreadyThere(t *testing.T) {
	ctx := context.Background()
	mkvSrc, mp4Src := realFixture("gop2s_aac.mkv"), realFixture("bframes_aac.mp4")
	mixed := []mkv.TrackInput{{SourcePath: mp4Src, TrackID: 1}, {SourcePath: mkvSrc, TrackID: 2}}
	cases := map[string]struct {
		kept   string
		tracks []mkv.TrackInput
		o      Options
		fails  bool
	}{
		"mix of sources":             {kept: ".tracks.tmp", tracks: mixed},
		"mix of sources, refused":    {kept: ".tracks.tmp", tracks: mixed, o: Options{Strict: true}, fails: true},
		"fast start read once":       {kept: ".mdat.tmp", tracks: everyTrackOf(t, mkvSrc), o: Options{FastStart: true, FS: hintedFS()}},
		"fast start read once, text": {kept: ".mdat.tmp", tracks: everyTrackOf(t, realFixture("sample_subs.mkv")), o: Options{FastStart: true, FS: hintedFS()}},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			dst := filepath.Join(dir, "out.mp4")
			kept := dst + c.kept
			if err := os.WriteFile(kept, []byte("kept"), 0o644); err != nil {
				t.Fatal(err)
			}
			opts := mkv.MuxOptions{OutputPath: dst, Tracks: c.tracks}
			if c.fails { // a tag an MP4 cannot store, refused once the temporary file is written
				opts.Edit = func(c *mkv.Container) { c.Tracks[0].Codec = "other" }
			}
			err := Mux(ctx, opts, c.o)
			if (err != nil) != c.fails {
				t.Fatalf("mux: %v, want a failure: %v", err, c.fails)
			}
			if got, rerr := os.ReadFile(kept); rerr != nil || string(got) != "kept" {
				t.Errorf("the file kept at %s: %q, %v", filepath.Base(kept), got, rerr)
			}
			want := []string{filepath.Base(kept)}
			if !c.fails {
				want = append(want, "out.mp4")
			}
			onlyFiles(t, dir, want...)
		})
	}
}

// TestCreateTempNamesAFileOfItsOwn: each temporary file is a new one, created under a name no file held, on the OS
// and through an FS that only creates.
func TestCreateTempNamesAFileOfItsOwn(t *testing.T) {
	dst := filepath.Join(t.TempDir(), "out.mp4")
	seen := map[string]bool{}
	for _, fs := range []*mkv.FS{nil, {Create: func(p string) (mkv.WriteSeekCloser, error) { return os.Create(p) }}} {
		for i := 0; i < 20; i++ {
			f, name, err := createTemp(fs, dst, "mdat")
			if err != nil {
				t.Fatal(err)
			}
			f.Close()
			if ok, _ := filepath.Match(dst+".mdat-*.tmp", name); !ok || seen[name] {
				t.Fatalf("temporary file %s: not a new name of the output's", name)
			}
			seen[name] = true
		}
	}
}
