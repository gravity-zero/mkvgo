package mp4

import (
	"context"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"

	"github.com/gravity-zero/mkvgo/mkv"
)

// heldFile is a file read as a remote FS serves one: the reader the head sniff keeps open for the engine.
type heldFile struct {
	*os.File
	closed *atomic.Int64
}

func (heldFile) Pin(string)               {}
func (heldFile) HintRange(off, end int64) {}
func (heldFile) Free(off, n int64) bool   { return false }
func (h heldFile) Close() error           { h.closed.Add(1); return h.File.Close() }

// heldFS opens its sources as heldFile and counts what is opened and closed.
func heldFS() (fs *mkv.FS, opened, closed *atomic.Int64) {
	opened, closed = &atomic.Int64{}, &atomic.Int64{}
	return &mkv.FS{Open: func(p string) (mkv.ReadSeekCloser, error) {
		f, err := os.Open(p)
		if err != nil {
			return nil, err
		}
		opened.Add(1)
		return heldFile{f, closed}, nil
	}}, opened, closed
}

// TestMuxClosesEveryReaderItOpens: a mux closes each reader it opened, the one its head sniff kept for the engine
// included, whether it writes its output or is refused on the way: an MP4/MOV source's was left open.
func TestMuxClosesEveryReaderItOpens(t *testing.T) {
	ctx := context.Background()
	mp4Src, mkvSrc := realFixture("bframes_aac.mp4"), realFixture("gop2s_aac.mkv")
	text := filepath.Join(t.TempDir(), "notes.txt")
	if err := os.WriteFile(text, []byte("neither media nor subtitles\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	cases := map[string]struct {
		tracks []mkv.TrackInput
		o      Options
		fails  bool
	}{
		"MP4 source":                         {tracks: []mkv.TrackInput{{SourcePath: mp4Src, TrackID: 1}, {SourcePath: mp4Src, TrackID: 2}}},
		"MP4 source, fast start":             {tracks: []mkv.TrackInput{{SourcePath: mp4Src, TrackID: 1}}, o: Options{FastStart: true}},
		"Matroska source":                    {tracks: []mkv.TrackInput{{SourcePath: mkvSrc, TrackID: 1}}},
		"both":                               {tracks: []mkv.TrackInput{{SourcePath: mp4Src, TrackID: 1}, {SourcePath: mkvSrc, TrackID: 2}}},
		"MP4 track not found":                {tracks: []mkv.TrackInput{{SourcePath: mp4Src, TrackID: 9}}, fails: true},
		"both, MP4 track not found":          {tracks: []mkv.TrackInput{{SourcePath: mkvSrc, TrackID: 1}, {SourcePath: mp4Src, TrackID: 9}}, fails: true},
		"Matroska track not found":           {tracks: []mkv.TrackInput{{SourcePath: mp4Src, TrackID: 1}, {SourcePath: mkvSrc, TrackID: 9}}, fails: true},
		"MP4 then a file of no known format": {tracks: []mkv.TrackInput{{SourcePath: mp4Src, TrackID: 1}, {SourcePath: text}}, fails: true},
		"output is the source":               {tracks: []mkv.TrackInput{{SourcePath: mp4Src, TrackID: 1}}, fails: true},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			fs, opened, closed := heldFS()
			c.o.FS = fs
			dst := filepath.Join(dir, "out.mp4")
			if name == "output is the source" {
				dst = mp4Src
			}
			for i := 0; i < 10; i++ {
				err := Mux(ctx, mkv.MuxOptions{OutputPath: dst, Tracks: c.tracks}, c.o)
				if (err != nil) != c.fails {
					t.Fatalf("mux %d: %v, want a failure: %v", i, err, c.fails)
				}
			}
			if o, cl := opened.Load(), closed.Load(); o != cl || o == 0 {
				t.Errorf("%d readers opened over 10 muxes, %d closed", o, cl)
			}
		})
	}
	// AddTrack sniffs its input the same way.
	fs, opened, closed := heldFS()
	for i := 0; i < 10; i++ {
		_ = AddTrack(ctx, mp4Src, filepath.Join(dir, "added.mp4"), mkv.TrackInput{SourcePath: mp4Src, TrackID: 9}, Options{FS: fs})
		if err := AddTrack(ctx, mp4Src, filepath.Join(dir, "added.mp4"), mkv.TrackInput{SourcePath: mp4Src, TrackID: 2}, Options{FS: fs}); err != nil {
			t.Fatal(err)
		}
	}
	if o, cl := opened.Load(), closed.Load(); o != cl {
		t.Errorf("AddTrack: %d readers opened, %d closed", o, cl)
	}
}
