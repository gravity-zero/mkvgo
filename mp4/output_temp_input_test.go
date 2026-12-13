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

// TestTemporaryOutputIsNeverAnInput: an output is written to <output>.mkvgo.tmp, and readying that name removes
// what a killed run left there. A file the operation reads under that name, by its path, a path written another
// way, a hard link or a symbolic link, is no leftover: the operation is refused before anything is removed, and
// every input holds its bytes. A mux of such a source removed it.
func TestTemporaryOutputIsNeverAnInput(t *testing.T) {
	ctx := context.Background()
	mkvSrc, mp4Src := realFixture("gop2s_aac.mkv"), realFixture("bframes_aac.mp4")
	srt := []byte("1\n00:00:00,000 --> 00:00:01,000\nhello\n")
	type op struct {
		victim []byte // the input standing where the temporary file goes
		dst    string // the output's name
		run    func(victim, dst string) error
	}
	read := func(p string) []byte {
		b, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	mkvBytes, mp4Bytes := read(mkvSrc), read(mp4Src)
	one := func(p string, id uint64) mkv.TrackInput { return mkv.TrackInput{SourcePath: p, TrackID: id} }
	ops := map[string]op{
		"mux of a Matroska source": {mkvBytes, "out.mp4", func(v, dst string) error {
			return Mux(ctx, mkv.MuxOptions{OutputPath: dst, Tracks: everyTrackOf(t, v)})
		}},
		"mux of a Matroska source, fast start": {mkvBytes, "out.mp4", func(v, dst string) error {
			return Mux(ctx, mkv.MuxOptions{OutputPath: dst, Tracks: everyTrackOf(t, v)}, Options{FastStart: true})
		}},
		"mux of an MP4 source": {mp4Bytes, "out.mp4", func(v, dst string) error {
			return Mux(ctx, mkv.MuxOptions{OutputPath: dst, Tracks: []mkv.TrackInput{one(v, 1)}})
		}},
		"mux of a mix, the Matroska source": {mkvBytes, "out.mp4", func(v, dst string) error {
			return Mux(ctx, mkv.MuxOptions{OutputPath: dst, Tracks: []mkv.TrackInput{one(mp4Src, 1), one(v, 2)}})
		}},
		"mux of a mix, the MP4 source": {mp4Bytes, "out.mp4", func(v, dst string) error {
			return Mux(ctx, mkv.MuxOptions{OutputPath: dst, Tracks: []mkv.TrackInput{one(v, 1), one(mkvSrc, 2)}})
		}},
		"mux, the subtitle file": {srt, "out.mp4", func(v, dst string) error {
			return Mux(ctx, mkv.MuxOptions{OutputPath: dst, Tracks: []mkv.TrackInput{one(mp4Src, 1), {SourcePath: v}}})
		}},
		"remux to MP4":   {mkvBytes, "out.mp4", func(v, dst string) error { return RemuxToMP4(ctx, v, dst) }},
		"remux from MP4": {mp4Bytes, "out.mkv", func(v, dst string) error { return RemuxFromMP4(ctx, v, dst) }},
		"edit": {mp4Bytes, "out.mp4", func(v, dst string) error {
			return EditMetadata(ctx, v, dst, func(c *mkv.Container) { c.Info.Title = "t" })
		}},
		"join": {mp4Bytes, "out.mp4", func(v, dst string) error { return Join(ctx, []string{mp4Src, v}, dst) }},
		"merge": {mp4Bytes, "out.mp4", func(v, dst string) error {
			return Merge(ctx, mkv.MergeOptions{OutputPath: dst, Inputs: []mkv.MergeInput{{SourcePath: mp4Src}, {SourcePath: v}}})
		}},
		"add track, the track's file": {mp4Bytes, "out.mp4", func(v, dst string) error { return AddTrack(ctx, mp4Src, dst, one(v, 2)) }},
		"merge subtitle, the subtitle file": {srt, "out.mp4", func(v, dst string) error {
			return MergeSubtitle(ctx, mp4Src, v, dst, "eng", "")
		}},
		"split": {mp4Bytes, "p1.mp4", func(v, dst string) error {
			_, err := Split(ctx, mkv.SplitOptions{SourcePath: v, OutputDir: filepath.Dir(dst), Pattern: "p%d.mp4", Ranges: []mkv.TimeRange{{StartMs: 0, EndMs: 1000}}})
			return err
		}},
	}
	// How the input comes to name the temporary file: the path the operation is given, and the files to find whole.
	aliases := map[string]func(dir, tmp string, data []byte) (given string, files []string){
		"its path": func(dir, tmp string, data []byte) (string, []string) {
			return tmp, []string{tmp}
		},
		"a path written another way": func(dir, tmp string, data []byte) (string, []string) {
			return filepath.Join(dir, "sub", "..", filepath.Base(tmp)), []string{tmp}
		},
		"a hard link": func(dir, tmp string, data []byte) (string, []string) {
			real := filepath.Join(dir, "real")
			if err := os.Link(tmp, real); err != nil {
				t.Skip(err)
			}
			return real, []string{tmp, real}
		},
		"a symbolic link": func(dir, tmp string, data []byte) (string, []string) {
			link := filepath.Join(dir, "link")
			if err := os.Symlink(tmp, link); err != nil {
				t.Skip(err)
			}
			return link, []string{tmp, link}
		},
	}
	for name, o := range ops {
		for how, alias := range aliases {
			t.Run(name+"/"+how, func(t *testing.T) {
				dir := t.TempDir()
				if err := os.Mkdir(filepath.Join(dir, "sub"), 0o755); err != nil {
					t.Fatal(err)
				}
				dst := filepath.Join(dir, o.dst)
				tmp := dst + ".mkvgo.tmp"
				if err := os.WriteFile(tmp, o.victim, 0o644); err != nil {
					t.Fatal(err)
				}
				given, files := alias(dir, tmp, o.victim)
				err := o.run(given, dst)
				for _, f := range files {
					if got, rerr := os.ReadFile(f); rerr != nil || !bytes.Equal(got, o.victim) {
						t.Errorf("after the operation (%v), the input %s: %d bytes, %v: want its %d bytes", err, filepath.Base(f), len(got), rerr, len(o.victim))
					}
				}
				if err == nil || !strings.Contains(err.Error(), "is the file the output") || !strings.Contains(err.Error(), "rename this input, or write the output to another file") {
					t.Errorf("err = %v, want the refusal that names the input and says what to do", err)
				}
				if _, serr := os.Lstat(dst); serr == nil {
					t.Errorf("%s was written", o.dst)
				}
			})
		}
	}
}

// TestHLSTemporaryIsNeverTheSource: the per-track temporary file of an HLS packaging is created under a fixed name
// in the output directory; a source under that name is refused as any source in that directory, not emptied.
func TestHLSTemporaryIsNeverTheSource(t *testing.T) {
	dir := t.TempDir()
	want, err := os.ReadFile(realFixture("gop2s_aac.mkv"))
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"1", "2"} {
		src := filepath.Join(dir, ".mkvgo-hls-t"+id+".tmp")
		if err := os.WriteFile(src, want, 0o644); err != nil {
			t.Fatal(err)
		}
		err := RemuxToHLS(context.Background(), src, dir)
		if got, rerr := os.ReadFile(src); rerr != nil || !bytes.Equal(got, want) {
			t.Errorf("track %s: after the packaging (%v), the source: %d bytes, %v: want its %d bytes", id, err, len(got), rerr, len(want))
		}
		if err == nil {
			t.Errorf("track %s: the packaging succeeded", id)
		}
		_ = os.Remove(src)
	}
}
