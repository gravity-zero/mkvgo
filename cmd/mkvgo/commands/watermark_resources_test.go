package commands

import (
	"os"
	"path/filepath"
	"testing"
)

// watermark-segment and forensic-segment serve what their master names, by the names a player asks for.
func TestWatermarkCommandsServeTheNamesOfTheirMaster(t *testing.T) {
	src := filepath.Join("..", "..", "..", "internal", "testdata", "gop2s_aac.mkv")
	fc := captureFatals(t)
	dir := t.TempDir()
	for i, what := range []string{"master.m3u8", "audio1.m3u8", "init_a1.mp4", "seg_a1_00001.m4s", "iframe.m3u8", "seg00001.m4s"} {
		for name, run := range map[string]func(out string){
			"forensic-segment":  func(out string) { CmdForensicSegment([]string{src, what, "-o", out}) },
			"watermark-segment": func(out string) { CmdWatermarkSegment([]string{src, src, what, "--variant", "B", "-o", out}) },
		} {
			out := filepath.Join(dir, name+string(rune('a'+i)))
			if msg := fc.run(func() { run(out) }); msg != "" {
				t.Errorf("%s %s: %s", name, what, msg)
				continue
			}
			if fi, err := os.Stat(out); err != nil || fi.Size() == 0 {
				t.Errorf("%s %s wrote nothing (%v)", name, what, err)
			}
		}
	}
}
