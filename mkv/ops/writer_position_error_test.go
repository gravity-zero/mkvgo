package ops

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/gravity-zero/mkvgo/mkv"
)

// positionFails is an output file whose position cannot be told from its failAt-th asking on.
type positionFails struct {
	*os.File
	asked, failAt int
}

var errNoPosition = errors.New("the position cannot be told")

func (f *positionFails) Seek(off int64, whence int) (int64, error) {
	if off == 0 && whence == io.SeekCurrent {
		if f.asked++; f.asked >= f.failAt {
			return 0, errNoPosition
		}
	}
	return f.File.Seek(off, whence)
}

// TestWriterReportsAPositionItCannotTell: the Matroska writer places its index, its sizes and its metadata by the
// position of its output; when the output cannot tell it, the write fails with that error, wherever it happens.
// It was taken for position 0 and the file, its offsets wrong, announced as written.
func TestWriterReportsAPositionItCannotTell(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	src := salvageFixture(t, dir, "in.mkv", 10)
	writes := map[string]func(dst string, o mkv.Options) error{
		"mux": func(dst string, o mkv.Options) error {
			return Mux(ctx, mkv.MuxOptions{OutputPath: dst, Tracks: []mkv.TrackInput{{SourcePath: src, TrackID: 1}, {SourcePath: src, TrackID: 2}}}, o)
		},
		"reindex": func(dst string, o mkv.Options) error { return Reindex(ctx, src, dst, o) },
		"edit": func(dst string, o mkv.Options) error {
			return EditMetadata(ctx, src, dst, func(c *mkv.Container) { c.Info.Title = "t" }, o)
		},
	}
	for name, write := range writes {
		t.Run(name, func(t *testing.T) {
			for failAt := 1; ; failAt++ {
				var out *positionFails
				fs := &mkv.FS{Create: func(p string) (mkv.WriteSeekCloser, error) {
					f, err := os.Create(p)
					out = &positionFails{File: f, failAt: failAt}
					return out, err
				}}
				err := write(filepath.Join(dir, "out.mkv"), mkv.Options{FS: fs})
				if out == nil {
					t.Fatalf("no output was created: %v", err)
				}
				if out.asked < failAt {
					if err != nil {
						t.Fatalf("with every position told: %v", err)
					}
					if failAt == 1 {
						t.Fatal("the write never asked for its position")
					}
					return // every asking of the write was failed once
				}
				if !errors.Is(err, errNoPosition) {
					t.Errorf("position refused at asking %d: err = %v, want the output's error", failAt, err)
				}
			}
		})
	}
}
