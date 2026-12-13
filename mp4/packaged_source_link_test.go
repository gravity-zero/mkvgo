package mp4

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"testing"
)

// TestPackagingNeverWritesThroughALinkToItsSource: a file of the output directory under a name the packaging writes
// that is the source under another name, a hard link or a symbolic link to it, is the source: the packaging is
// refused as for the source lying there under that name, and the source is whole. HLS, ABR and concat.
func TestPackagingNeverWritesThroughALinkToItsSource(t *testing.T) {
	ctx := context.Background()
	whole, err := os.ReadFile(realFixture("regfix.mkv"))
	if err != nil {
		t.Fatal(err)
	}
	packagings := map[string]struct {
		names []string
		run   func(src, dir string) error
	}{
		"HLS": {[]string{"master.m3u8", "playlist.m3u8", "init.mp4", "seg1.m4s"}, func(src, dir string) error {
			return RemuxToHLS(ctx, src, dir, Options{SegmentMs: 1000})
		}},
		"ABR": {[]string{"master.m3u8", "v1/playlist.m3u8", "v1/init.mp4", "v2/seg1.m4s"}, func(src, dir string) error {
			return RemuxToABR(ctx, []string{realFixture("regfix.mkv"), src}, dir, Options{SegmentMs: 1000})
		}},
		"concat": {[]string{"master.m3u8", "playlist.m3u8", "p1/init.mp4", "p2/seg1.m4s"}, func(src, dir string) error {
			return RemuxConcatToHLS(ctx, []string{realFixture("regfix.mkv"), src}, dir, Options{SegmentMs: 1000})
		}},
	}
	links := map[string]func(src, at string) error{"a hard link": os.Link, "a symbolic link": os.Symlink}
	for name, p := range packagings {
		for _, packaged := range p.names {
			for how, link := range links {
				t.Run(name+"/"+packaged+"/"+how, func(t *testing.T) {
					root := t.TempDir()
					src := filepath.Join(root, "source.mkv")
					if err := os.WriteFile(src, whole, 0o644); err != nil {
						t.Fatal(err)
					}
					dir := filepath.Join(root, "out")
					at := filepath.Join(dir, filepath.FromSlash(packaged))
					if err := os.MkdirAll(filepath.Dir(at), 0o755); err != nil {
						t.Fatal(err)
					}
					if err := link(src, at); err != nil {
						t.Skip(err)
					}
					err := p.run(src, dir)
					if got, rerr := os.ReadFile(src); rerr != nil || !bytes.Equal(got, whole) {
						t.Errorf("after the packaging (%v), the source: %d bytes, %v: want its %d bytes", err, len(got), rerr, len(whole))
					}
					if err == nil {
						t.Errorf("the packaging succeeded")
					}
				})
			}
		}
	}
}
