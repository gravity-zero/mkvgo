package commands

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gravity-zero/mkvgo/matroska"
)

// An output the deep verification refused does not stay at the path the command was given: it reads as a result.
func TestReindexRemovesTheOutputItsVerificationRefused(t *testing.T) {
	fc := captureFatals(t)
	dir := t.TempDir()
	src := filepath.Join(dir, "bad.mkv")
	sample := filepath.Join("..", "..", "..", "internal", "testdata", "sample.mkv")
	if err := matroska.EditMetadata(context.Background(), sample, src, func(c *matroska.Container) { c.Tracks[1].Codec = "" }); err != nil {
		t.Fatal(err)
	}
	dst := filepath.Join(dir, "out.mkv")
	msg := fc.run(func() { CmdReindex([]string{src, dst, "--deep-verify", "--strict"}) })
	if !strings.Contains(msg, "no codec") {
		t.Fatalf("reindex --deep-verify --strict: %q, want the refusal of the track with no codec", msg)
	}
	if _, err := os.Stat(dst); !os.IsNotExist(err) {
		t.Fatalf("the refused output stayed at %s (stat: %v)", dst, err)
	}
	if !strings.Contains(msg, "removed") {
		t.Fatalf("the refusal %q does not say the output was removed", msg)
	}
}
