package ops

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
	other := salvageFixture(t, t.TempDir(), "other.mkv", 10)
	victim := readAll(t, other)
	ops := map[string]struct {
		dst string
		run func(v, dst string) error
	}{
		"mux": {"out.mkv", func(v, dst string) error {
			return Mux(ctx, mkv.MuxOptions{OutputPath: dst, Tracks: []mkv.TrackInput{{SourcePath: v, TrackID: 1}}})
		}},
		"mux, the second source": {"out.mkv", func(v, dst string) error {
			return Mux(ctx, mkv.MuxOptions{OutputPath: dst, Tracks: []mkv.TrackInput{{SourcePath: other, TrackID: 1}, {SourcePath: v, TrackID: 1}}})
		}},
		"merge": {"out.mkv", func(v, dst string) error {
			return Merge(ctx, mkv.MergeOptions{OutputPath: dst, Inputs: []mkv.MergeInput{{SourcePath: other}, {SourcePath: v}}})
		}},
		"join": {"out.mkv", func(v, dst string) error { return Join(ctx, []string{other, v}, dst) }},
		"edit": {"out.mkv", func(v, dst string) error {
			return EditMetadata(ctx, v, dst, func(c *mkv.Container) { c.Info.Title = "t" })
		}},
		"reindex": {"out.mkv", func(v, dst string) error { return Reindex(ctx, v, dst) }},
		"split": {"part_001.mkv", func(v, dst string) error {
			_, err := Split(ctx, mkv.SplitOptions{SourcePath: v, OutputDir: filepath.Dir(dst), Ranges: []mkv.TimeRange{{StartMs: 0, EndMs: 1000}}})
			return err
		}},
	}
	// How the input comes to name the temporary file: the path the operation is given, and the files to find whole.
	aliases := map[string]func(t *testing.T, dir, tmp string) (given string, files []string){
		"its path": func(t *testing.T, dir, tmp string) (string, []string) { return tmp, []string{tmp} },
		"a path written another way": func(t *testing.T, dir, tmp string) (string, []string) {
			return filepath.Join(dir, "sub", "..", filepath.Base(tmp)), []string{tmp}
		},
		"a hard link": func(t *testing.T, dir, tmp string) (string, []string) {
			real := filepath.Join(dir, "real")
			if err := os.Link(tmp, real); err != nil {
				t.Skip(err)
			}
			return real, []string{tmp, real}
		},
		"a symbolic link": func(t *testing.T, dir, tmp string) (string, []string) {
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
				tmp := dst + tempSuffix
				if err := os.WriteFile(tmp, victim, 0o644); err != nil {
					t.Fatal(err)
				}
				given, files := alias(t, dir, tmp)
				err := o.run(given, dst)
				for _, f := range files {
					if got, rerr := os.ReadFile(f); rerr != nil || !bytes.Equal(got, victim) {
						t.Errorf("after the operation (%v), the input %s: %d bytes, %v: want its %d bytes", err, filepath.Base(f), len(got), rerr, len(victim))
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

// TestReplaceTemporaryIsNeverTheFile: a replace in place writes to <file>.mkvgo.tmp; a hard link to the file under
// that name is the file, not a leftover, and the replace is refused with both names whole.
func TestReplaceTemporaryIsNeverTheFile(t *testing.T) {
	ctx := context.Background()
	replaces := map[string]func(path string) error{
		"reindex": func(path string) error { return ReindexReplace(ctx, path) },
		"retime":  func(path string) error { return RetimeTracksReplace(ctx, path, map[uint64]int64{1: 100_000_000}) },
	}
	for name, replace := range replaces {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			path := salvageFixture(t, dir, "in.mkv", 10)
			want := readAll(t, path)
			if err := os.Link(path, path+tempSuffix); err != nil {
				t.Skip(err)
			}
			err := replace(path)
			if err == nil || !strings.Contains(err.Error(), "is the file the output") {
				t.Errorf("err = %v, want the refusal that names the file", err)
			}
			for _, f := range []string{path, path + tempSuffix} {
				if got, rerr := os.ReadFile(f); rerr != nil || !bytes.Equal(got, want) {
					t.Errorf("after the replace, %s: %d bytes, %v: want its %d bytes", filepath.Base(f), len(got), rerr, len(want))
				}
			}
		})
	}
}

// TestRollbackSpoolNeverWritesOverAFile: the spool of a rollback delta is a file of its own beside the output,
// created exclusively; the source standing under the name it once took, <output>.rbspool.tmp, is read whole.
func TestRollbackSpoolNeverWritesOverAFile(t *testing.T) {
	origThreshold := rollbackSpillThreshold
	rollbackSpillThreshold = 1
	defer func() { rollbackSpillThreshold = origThreshold }()

	dir := t.TempDir()
	dst := filepath.Join(dir, "out.mkv")
	src := salvageFixture(t, dir, "out.mkv.rbspool.tmp", 10)
	want := readAll(t, src)
	var delta bytes.Buffer
	err := Reindex(context.Background(), src, dst, mkv.Options{RollbackSink: &delta, RollbackRequired: true})
	if got, rerr := os.ReadFile(src); rerr != nil || !bytes.Equal(got, want) {
		t.Fatalf("after the reindex (%v), the source: %d bytes, %v: want its %d bytes", err, len(got), rerr, len(want))
	}
	if err != nil {
		t.Fatal(err)
	}
	rollbackRoundTrip(t, dst, delta.Bytes(), want)
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 2 {
		t.Errorf("the directory holds %v, %v: want the source and the output", entries, err)
	}
}
