package mp4

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/gravity-zero/mkvgo/mkv"
)

// TestFailedMP4OutputKeepsTheFileAlreadyThere: on the OS an output is written beside its name and moved onto it
// once complete, as a Matroska one is: a write that fails, a source found cut short once the output is open among
// them, leaves the file already under that name as it was, and nothing else in its directory. A fast start of a
// raw stream cut short emptied then removed it.
func TestFailedMP4OutputKeepsTheFileAlreadyThere(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	mkvSrc := realFixture("gop2s_aac.mkv")
	stream := bytes.Repeat(adts(t, mkvSrc, trackOfType(t, mkvTracks(t, mkvSrc), mkv.AudioTrack).ID), 40)
	cutAAC := filepath.Join(dir, "cut.aac")
	if err := os.WriteFile(cutAAC, stream[:len(stream)-3], 0o644); err != nil {
		t.Fatal(err)
	}
	dst := filepath.Join(dir, "out.mp4")
	raw := mkv.MuxOptions{OutputPath: dst, Tracks: []mkv.TrackInput{{SourcePath: cutAAC}}}
	mp4Src := realFixture("bframes_aac.mp4")
	mixed := []mkv.TrackInput{{SourcePath: mp4Src, TrackID: 1}, {SourcePath: mkvSrc, TrackID: 2}}
	// Each write is run cut short after 0, 1, 2... of the points where it looks at its context, up to the count
	// that lets it through: every place it can stop at once its output is open.
	cases := map[string]func(ctx context.Context) error{
		"mux of a raw stream cut short, fast start": func(ctx context.Context) error { return Mux(ctx, raw, Options{FastStart: true}) },
		"mux of a raw stream cut short":             func(ctx context.Context) error { return Mux(ctx, raw) },
		"mux of blocks": func(ctx context.Context) error {
			return Mux(ctx, mkv.MuxOptions{OutputPath: dst, Tracks: everyTrackOf(t, mkvSrc)})
		},
		"mux of blocks, fast start": func(ctx context.Context) error {
			return Mux(ctx, mkv.MuxOptions{OutputPath: dst, Tracks: everyTrackOf(t, mkvSrc)}, Options{FastStart: true})
		},
		"mux of MP4 tracks": func(ctx context.Context) error {
			return Mux(ctx, mkv.MuxOptions{OutputPath: dst, Tracks: []mkv.TrackInput{{SourcePath: mp4Src, TrackID: 1}, {SourcePath: mp4Src, TrackID: 2}}})
		},
		"mux of a mix": func(ctx context.Context) error { return Mux(ctx, mkv.MuxOptions{OutputPath: dst, Tracks: mixed}) },
		"remux to MP4": func(ctx context.Context) error { return RemuxToMP4(ctx, mkvSrc, dst) },
		"remux to MP4, fast start": func(ctx context.Context) error {
			return RemuxToMP4(ctx, mkvSrc, dst, Options{FastStart: true})
		},
		"remux from MP4": func(ctx context.Context) error { return RemuxFromMP4(ctx, mp4Src, dst) },
		"edit of an MP4": func(ctx context.Context) error {
			return EditMetadata(ctx, mp4Src, dst, func(c *mkv.Container) { c.Info.Title = "t" })
		},
	}
	for name, write := range cases {
		t.Run(name, func(t *testing.T) {
			failed := 0
			for budget := int64(0); budget < 1<<20; budget += budget/2 + 1 {
				if err := os.WriteFile(dst, []byte("the file already there"), 0o640); err != nil {
					t.Fatal(err)
				}
				left := budget
				if write(stopsAfter{ctx, &left}) == nil {
					break
				}
				failed++
				if got, err := os.ReadFile(dst); err != nil || string(got) != "the file already there" {
					t.Fatalf("stopped after %d looks at its context: the output's name holds %q, %v: want the file as it was", budget, got, err)
				}
				onlyFiles(t, dir, "cut.aac", "out.mp4")
			}
			if failed == 0 {
				t.Error("the write never failed: the test expects it to")
			}
		})
	}
	// A write that succeeds replaces it, under the mode it had: 0o640 where the system keeps such a mode, what it
	// keeps of it elsewhere.
	_ = os.Remove(dst)
	if err := os.WriteFile(dst, []byte("the file already there"), 0o640); err != nil {
		t.Fatal(err)
	}
	had, err := os.Stat(dst)
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" && had.Mode().Perm() != 0o640 {
		t.Fatalf("the file already there has mode %v, want 0640", had.Mode().Perm())
	}
	if err := Mux(ctx, mkv.MuxOptions{OutputPath: dst, Tracks: everyTrackOf(t, mkvSrc)}, Options{FastStart: true}); err != nil {
		t.Fatal(err)
	}
	if st, err := os.Stat(dst); err != nil || st.Size() < 1000 || st.Mode().Perm() != had.Mode().Perm() {
		t.Errorf("after a mux that succeeds: %v, %v", st, err)
	}
	onlyFiles(t, dir, "cut.aac", "out.mp4")
}

// stopsAfter is a context cancelled once it was looked at left times.
type stopsAfter struct {
	context.Context
	left *int64
}

func (c stopsAfter) Err() error {
	if *c.left--; *c.left < 0 {
		return context.Canceled
	}
	return c.Context.Err()
}
