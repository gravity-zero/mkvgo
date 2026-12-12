package commands

import (
	"path/filepath"
	"strings"
	"testing"
)

// TestMatroskaCommandsSayWhatToRunOnAnMP4: a command that takes a Matroska refuses an MP4 with what to run instead.
func TestMatroskaCommandsSayWhatToRunOnAnMP4(t *testing.T) {
	src := filepath.Join("..", "..", "..", "internal", "testdata", "bframes_aac.mp4")
	dir := t.TempDir()
	fc := captureFatals(t)
	for name, run := range map[string]func(){
		"add-attachment":    func() { CmdAddAttachment([]string{src, "-o", filepath.Join(dir, "a.mp4"), src}) },
		"remove-attachment": func() { CmdRemoveAttachment([]string{src, "-o", filepath.Join(dir, "b.mp4"), "1"}) },
		"reinterleave":      func() { CmdReinterleave([]string{src, "-o", filepath.Join(dir, "c.mp4")}) },
		"to-webm":           func() { CmdToWebM([]string{src, filepath.Join(dir, "d.webm")}) },
	} {
		if msg := fc.run(run); !strings.Contains(msg, "is an MP4/MOV and "+name+" takes a Matroska/WebM: ") || !strings.Contains(msg, "mkvgo ") {
			t.Errorf("%s: %q does not say what to run", name, msg)
		}
	}
}
