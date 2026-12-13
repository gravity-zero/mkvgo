package mp4

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/gravity-zero/mkvgo/mkv"
)

var errCloseFails = errors.New("the close fails")

// closeCounted is a file whose close fails, counted under its path.
type closeCounted struct {
	*os.File
	path   string
	mu     *sync.Mutex
	closes map[string]int
}

func (f *closeCounted) Close() error {
	f.mu.Lock()
	f.closes[f.path]++
	f.mu.Unlock()
	_ = f.File.Close()
	return errCloseFails
}

// tempCloseFailsFS reads its sources as a remote FS serves them and creates files on the OS, the close of a
// temporary file (.tmp) failing; closes counts the closes of each.
func tempCloseFailsFS() (fs *mkv.FS, closes map[string]int) {
	held, _, _ := heldFS()
	var mu sync.Mutex
	closes = map[string]int{}
	wrap := func(f *os.File, p string, err error) (*closeCounted, error) {
		if err != nil {
			return nil, err
		}
		return &closeCounted{File: f, path: p, mu: &mu, closes: closes}, nil
	}
	return &mkv.FS{
		Open: held.Open,
		Create: func(p string) (mkv.WriteSeekCloser, error) {
			f, err := os.Create(p)
			if !strings.HasSuffix(p, ".tmp") {
				return f, err
			}
			return wrap(f, p, err)
		},
		OpenFile: func(p string, flag int, perm os.FileMode) (mkv.ReadWriteSeekCloser, error) {
			f, err := os.OpenFile(p, flag, perm)
			if !strings.HasSuffix(p, ".tmp") {
				return f, err
			}
			return wrap(f, p, err)
		},
	}, closes
}

// TestTemporaryFileIsClosedOnce: a temporary file whose close fails is closed that once: the write fails with the
// error and no path of its cleanup closes the file again. A second close of a file descriptor the process gave
// out again in between closes another file.
func TestTemporaryFileIsClosedOnce(t *testing.T) {
	ctx := context.Background()
	mkvSrc := realFixture("gop2s_aac.mkv")
	writes := map[string]func(dir string, fs *mkv.FS) error{
		"HLS": func(dir string, fs *mkv.FS) error {
			return RemuxToHLS(ctx, mkvSrc, dir, Options{FS: fs, SegmentMs: 1000})
		},
		"remux to MP4, fast start": func(dir string, fs *mkv.FS) error {
			return RemuxToMP4(ctx, mkvSrc, filepath.Join(dir, "out.mp4"), Options{FS: fs, FastStart: true})
		},
		"mux, fast start": func(dir string, fs *mkv.FS) error {
			return Mux(ctx, mkv.MuxOptions{OutputPath: filepath.Join(dir, "out.mp4"), Tracks: everyTrackOf(t, mkvSrc)}, Options{FS: fs, FastStart: true})
		},
		"mux of a mix": func(dir string, fs *mkv.FS) error {
			tracks := []mkv.TrackInput{{SourcePath: realFixture("bframes_aac.mp4"), TrackID: 1}, {SourcePath: mkvSrc, TrackID: 2}}
			return Mux(ctx, mkv.MuxOptions{OutputPath: filepath.Join(dir, "out.mp4"), Tracks: tracks}, Options{FS: fs})
		},
	}
	for name, write := range writes {
		t.Run(name, func(t *testing.T) {
			fs, closes := tempCloseFailsFS()
			err := write(t.TempDir(), fs)
			if len(closes) == 0 {
				t.Fatalf("no temporary file was created (%v): the test expects one", err)
			}
			if !errors.Is(err, errCloseFails) {
				t.Errorf("err = %v, want the close's error", err)
			}
			for p, n := range closes {
				if n != 1 {
					t.Errorf("%s was closed %d times", filepath.Base(p), n)
				}
			}
		})
	}
}
