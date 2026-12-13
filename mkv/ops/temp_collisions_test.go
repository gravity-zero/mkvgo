package ops

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/gravity-zero/mkvgo/mkv"
)

// TestMergeTemporariesAreNeverAnInput: every file a merge reads is whole after a merge whose temporary files
// would stand where it is, by its path or by a hard link: an input that gives the merge no track (its title and
// attachments alone), the subtitle file and the sources of a merge with subtitles, which is written in two steps
// through <output>.tmp. The merge is refused before anything is removed.
func TestMergeTemporariesAreNeverAnInput(t *testing.T) {
	ctx := context.Background()
	srt := []byte("1\n00:00:00,000 --> 00:00:01,000\nhello\n")
	type files struct{ base, extra, srt, dst string }
	cases := map[string]struct {
		victim func(f files) string // the input the temporary file would take the place of
		at     string               // the temporary name, after the output's
		run    func(f files) error
	}{
		"merge, the input that gives no track": {func(f files) string { return f.base }, ".mkvgo.tmp", func(f files) error {
			return Merge(ctx, mkv.MergeOptions{OutputPath: f.dst, Inputs: []mkv.MergeInput{{SourcePath: f.base, TrackIDs: []uint64{99}}, {SourcePath: f.extra}}})
		}},
		"merge with subtitles, the subtitle file in the first step": {func(f files) string { return f.srt }, ".tmp.mkvgo.tmp", func(f files) error {
			return MergeWithSubtitles(ctx, f.base, f.srt, f.dst, "eng", "", []mkv.MergeInput{{SourcePath: f.extra}})
		}},
		"merge with subtitles, the base in the second step": {func(f files) string { return f.base }, ".mkvgo.tmp", func(f files) error {
			return MergeWithSubtitles(ctx, f.base, f.srt, f.dst, "eng", "", []mkv.MergeInput{{SourcePath: f.extra}})
		}},
		"merge with subtitles, a source in the second step": {func(f files) string { return f.extra }, ".mkvgo.tmp", func(f files) error {
			return MergeWithSubtitles(ctx, f.base, f.srt, f.dst, "eng", "", []mkv.MergeInput{{SourcePath: f.extra}})
		}},
		"merge with subtitles, a source as the file between the steps": {func(f files) string { return f.extra }, ".tmp", func(f files) error {
			return MergeWithSubtitles(ctx, f.base, f.srt, f.dst, "eng", "", []mkv.MergeInput{{SourcePath: f.extra}})
		}},
	}
	for name, c := range cases {
		for _, link := range []bool{false, true} {
			t.Run(name, func(t *testing.T) {
				dir := t.TempDir()
				f := files{base: filepath.Join(dir, "base.mkv"), extra: filepath.Join(dir, "extra.mkv"), srt: filepath.Join(dir, "subs.srt"), dst: filepath.Join(dir, "out.mkv")}
				tmp := f.dst + c.at
				if !link { // the input itself stands under the temporary name
					switch c.victim(f) {
					case f.base:
						f.base = tmp
					case f.extra:
						f.extra = tmp
					case f.srt:
						f.srt = tmp
					}
				}
				salvageFixture(t, dir, filepath.Base(f.base), 10)
				salvageFixture(t, dir, filepath.Base(f.extra), 10)
				if err := os.WriteFile(f.srt, srt, 0o644); err != nil {
					t.Fatal(err)
				}
				if link {
					if err := os.Link(c.victim(f), tmp); err != nil {
						t.Skip(err)
					}
				}
				want := map[string][]byte{}
				for _, p := range []string{f.base, f.extra, f.srt, tmp} {
					want[p] = readAll(t, p)
				}
				err := c.run(f)
				if err == nil {
					t.Errorf("link %v: the merge succeeded", link)
				}
				for p, b := range want {
					if got, rerr := os.ReadFile(p); rerr != nil || !bytes.Equal(got, b) {
						t.Errorf("link %v: after the merge (%v), %s: %d bytes, %v: want its %d bytes", link, err, filepath.Base(p), len(got), rerr, len(b))
					}
				}
			})
		}
	}
}
