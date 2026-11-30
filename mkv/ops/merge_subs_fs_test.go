package ops

import (
	"context"
	"os"
	"testing"

	"github.com/gravity-zero/mkvgo/mkv"
	"github.com/gravity-zero/mkvgo/mkv/reader"
)

// TestMergeSubtitleAndASSReadTheSubtitleThroughTheFS: the subtitle file comes through Options.FS as the source
// does; both read it from the local disk whatever the FS was, so a subtitle on a remote source was not found.
func TestMergeSubtitleAndASSReadTheSubtitleThroughTheFS(t *testing.T) {
	data, err := os.ReadFile(buildTestMKV(t, t.TempDir()))
	if err != nil {
		t.Fatal(err)
	}
	m := mkv.NewMemFS()
	m.Put("/in.mkv", data)
	m.Put("/subs.srt", []byte("1\n00:00:00,000 --> 00:00:01,000\nHello\n"))
	m.Put("/subs.ass", []byte("[Events]\nFormat: Layer, Start, End, Style, Name, MarginL, MarginR, MarginV, Effect, Text\nDialogue: 0,0:00:00.00,0:00:01.00,Default,,0,0,0,,Hello\n"))

	ctx := context.Background()
	o := mkv.Options{FS: m.FS()}
	if err := MergeSubtitle(ctx, "/in.mkv", "/subs.srt", "/srt.mkv", "eng", "", o); err != nil {
		t.Fatalf("an SRT on the given FS: %v", err)
	}
	if err := MergeASS(ctx, "/in.mkv", "/subs.ass", "/ass.mkv", "eng", "", o); err != nil {
		t.Fatalf("an ASS on the given FS: %v", err)
	}
	for out, codec := range map[string]string{"/srt.mkv": "srt", "/ass.mkv": "ass"} {
		c, err := reader.OpenWithFS(ctx, out, m.FS())
		if err != nil {
			t.Fatalf("%s: %v", out, err)
		}
		if last := c.Tracks[len(c.Tracks)-1]; len(c.Tracks) != 3 || last.Codec != codec {
			t.Errorf("%s: %d tracks, the last one %q; want 3 and %q", out, len(c.Tracks), last.Codec, codec)
		}
	}
}
