package ops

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

// TestMuxClosesEveryReaderItOpens: a mux to Matroska closes each reader it opened, the one its head sniff kept
// included, for a source it muxes and for one it gives up on as being of no format it reads.
func TestMuxClosesEveryReaderItOpens(t *testing.T) {
	dir := t.TempDir()
	text := filepath.Join(dir, "notes.txt")
	if err := os.WriteFile(text, []byte("neither media nor subtitles\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	srt := filepath.Join(dir, "a.srt")
	if err := os.WriteFile(srt, []byte("1\n00:00:01,000 --> 00:00:02,000\nhello\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	mkvSrc := filepath.Join("..", "..", "internal", "testdata", "gop2s_aac.mkv")
	cases := map[string]struct {
		tracks []mkv.TrackInput
		fails  bool
	}{
		"Matroska and subtitle file": {tracks: []mkv.TrackInput{{SourcePath: mkvSrc, TrackID: 1}, {SourcePath: srt}}},
		"a file of no known format":  {tracks: []mkv.TrackInput{{SourcePath: mkvSrc, TrackID: 1}, {SourcePath: text}}, fails: true},
		"subtitle track not found":   {tracks: []mkv.TrackInput{{SourcePath: srt, TrackID: 4}}, fails: true},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			var opened, closed atomic.Int64
			fs := &mkv.FS{Open: func(p string) (mkv.ReadSeekCloser, error) {
				f, err := os.Open(p)
				if err != nil {
					return nil, err
				}
				opened.Add(1)
				return heldFile{f, &closed}, nil
			}}
			for i := 0; i < 10; i++ {
				err := Mux(context.Background(), mkv.MuxOptions{OutputPath: filepath.Join(dir, "out.mkv"), Tracks: c.tracks}, mkv.Options{FS: fs})
				if (err != nil) != c.fails {
					t.Fatalf("mux %d: %v, want a failure: %v", i, err, c.fails)
				}
			}
			if o, cl := opened.Load(), closed.Load(); o != cl || o == 0 {
				t.Errorf("%d readers opened over 10 muxes, %d closed", o, cl)
			}
		})
	}
}
