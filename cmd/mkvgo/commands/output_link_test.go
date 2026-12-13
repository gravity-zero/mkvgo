package commands

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gravity-zero/mkvgo/mp4"
)

// linkKinds are the ways a file comes to stand under another name.
var linkKinds = map[string]func(file, at string) error{"a hard link": os.Link, "a symbolic link": os.Symlink}

// TestExtractPNGNeverWritesThroughALinkToWhatItReads: a file of the output directory under a name the extraction
// writes (a picture, the manifest) that is a file it reads under another name is refused, not written through: the
// video, the .idx and the .sub of a pair read beside it.
func TestExtractPNGNeverWritesThroughALinkToWhatItReads(t *testing.T) {
	data := filepath.Join("..", "..", "..", "internal", "testdata")
	cases := map[string]struct {
		files  []string // copied to the test's directory; the first is the source the command is given
		victim string
		args   func(src, out string) []string
	}{
		"a track of the video":     {[]string{"vobsub.mkv"}, "vobsub.mkv", func(src, out string) []string { return []string{src, "-t", "1", "-o", out, "-format", "png"} }},
		"a pair, its .idx":         {[]string{"vobsub.idx", "vobsub.sub"}, "vobsub.idx", func(src, out string) []string { return []string{src, "-o", out} }},
		"a pair, the .sub it goes": {[]string{"vobsub.idx", "vobsub.sub"}, "vobsub.sub", func(src, out string) []string { return []string{src, "-o", out} }},
	}
	for name, c := range cases {
		for _, written := range []string{"00000.png", "00001.png", "cues.json"} {
			for how, link := range linkKinds {
				t.Run(name+"/"+written+"/"+how, func(t *testing.T) {
					dir := t.TempDir()
					want := map[string][]byte{}
					for _, f := range c.files {
						b, err := os.ReadFile(filepath.Join(data, f))
						if err != nil {
							t.Fatal(err)
						}
						if err := os.WriteFile(filepath.Join(dir, f), b, 0o644); err != nil {
							t.Fatal(err)
						}
						want[f] = b
					}
					out := filepath.Join(dir, "out")
					if err := os.Mkdir(out, 0o755); err != nil {
						t.Fatal(err)
					}
					if err := link(filepath.Join(dir, c.victim), filepath.Join(out, written)); err != nil {
						t.Skip(err)
					}
					Force = true
					defer func() { Force = false }()
					var code int
					captureStdout(t, func() {
						code = exitStatus(t, func() { CmdExtractSubtitle(c.args(filepath.Join(dir, c.files[0]), out)) })
					})
					for f, b := range want {
						if got, err := os.ReadFile(filepath.Join(dir, f)); err != nil || !bytes.Equal(got, b) {
							t.Errorf("after the extraction (exit %d), %s: %d bytes, %v: want its %d bytes", code, f, len(got), err, len(b))
						}
					}
					if code == -1 {
						t.Errorf("the extraction succeeded")
					}
				})
			}
		}
	}
}

// TestCMAFNeverWritesThroughALinkToARendition: a playlist or a manifest whose name in the output is a file of a
// rendition under another name is refused, not written through: the rendition's files are whole.
func TestCMAFNeverWritesThroughALinkToARendition(t *testing.T) {
	commandsOf := map[string]struct {
		written string
		run     func(out string, rungs []string)
	}{
		"cmaf-hls, the master playlist": {"master.m3u8", func(out string, rungs []string) { CmdCMAFHLS(append([]string{"-o", out}, rungs...)) }},
		"cmaf-mpd, the manifest": {"manifest.mpd", func(out string, rungs []string) {
			CmdCMAFMPD(append([]string{"-o", filepath.Join(out, "manifest.mpd")}, rungs...))
		}},
	}
	for name, c := range commandsOf {
		for how, link := range linkKinds {
			t.Run(name+"/"+how, func(t *testing.T) {
				root := t.TempDir()
				ladder, hd := filepath.Join(root, "ladder"), filepath.Join(root, "hd")
				if err := mp4.RemuxToABR(context.Background(), []string{cmafRegfix, cmafRegfix}, ladder, mp4.Options{SegmentMs: 1000}); err != nil {
					t.Fatalf("RemuxToABR: %v", err)
				}
				if err := os.Mkdir(hd, 0o755); err != nil {
					t.Fatal(err)
				}
				entries, err := os.ReadDir(filepath.Join(ladder, "v2"))
				if err != nil {
					t.Fatal(err)
				}
				for _, e := range entries { // the video rendition alone, as an encoder leaves one
					if n := e.Name(); n == "init.mp4" || (strings.HasPrefix(n, "seg") && !strings.HasPrefix(n, "seg_a") && strings.HasSuffix(n, ".m4s")) {
						if err := os.Rename(filepath.Join(ladder, "v2", n), filepath.Join(hd, n)); err != nil {
							t.Fatal(err)
						}
					}
				}
				init := filepath.Join(hd, "init.mp4")
				want, err := os.ReadFile(init)
				if err != nil {
					t.Fatal(err)
				}
				out := filepath.Join(root, "out")
				if err := os.Mkdir(out, 0o755); err != nil {
					t.Fatal(err)
				}
				if err := link(init, filepath.Join(out, c.written)); err != nil {
					t.Skip(err)
				}
				Force = true
				defer func() { Force = false }()
				if probe := exitStatus(t, func() { c.run(t.TempDir(), []string{hd}) }); probe != -1 {
					t.Fatalf("the command fails without a link too (exit %d)", probe)
				}
				code := exitStatus(t, func() { c.run(out, []string{hd}) })
				if got, err := os.ReadFile(init); err != nil || !bytes.Equal(got, want) {
					t.Errorf("after the command (exit %d), the rendition's init.mp4: %d bytes, %v: want its %d bytes", code, len(got), err, len(want))
				}
				if code == -1 {
					t.Errorf("the command succeeded")
				}
			})
		}
	}
}
