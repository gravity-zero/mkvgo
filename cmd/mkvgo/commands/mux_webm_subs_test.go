package commands

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gravity-zero/mkvgo/matroska"
)

// TestCmdMuxFlattensASSIntoWebM: an ASS file muxed into a .webm is refused naming --flatten-subs, and carried as
// WebVTT with it.
func TestCmdMuxFlattensASSIntoWebM(t *testing.T) {
	dir := t.TempDir()
	ass := filepath.Join(dir, "subs.ass")
	script := "[Script Info]\nScriptType: v4.00+\n\n[Events]\nFormat: Layer, Start, End, Style, Name, MarginL, MarginR, MarginV, Effect, Text\n" +
		"Dialogue: 0,0:00:00.05,0:00:00.15,Default,,0,0,0,,{\\i1}Hi{\\i0}\n"
	if err := os.WriteFile(ass, []byte(script), 0o644); err != nil {
		t.Fatal(err)
	}
	video := filepath.Join("..", "..", "..", "internal", "testdata", "vp9.webm")
	out := filepath.Join(dir, "out.webm")
	c := captureFatals(t)
	if msg := c.run(func() { CmdMux([]string{"-o", out, video, ass}) }); !strings.Contains(msg, "pass --flatten-subs") || strings.Contains(msg, "Options.") {
		t.Fatalf("without the flag: %q, want a refusal naming --flatten-subs", msg)
	}
	if _, err := os.Stat(out); !os.IsNotExist(err) {
		t.Fatal("a refused mux left an output")
	}
	if msg := c.run(func() { CmdMux([]string{"--flatten-subs", "-o", out, video, ass}) }); msg != "" {
		t.Fatalf("with the flag: %s", msg)
	}
	mc, err := matroska.Open(context.Background(), out)
	if err != nil {
		t.Fatal(err)
	}
	if mc.DocType != "webm" || len(mc.Tracks) != 2 || mc.Tracks[1].Codec != "webvtt" {
		t.Fatalf("DocType %q tracks %+v, want a WebM with a WebVTT track", mc.DocType, mc.Tracks)
	}
}
