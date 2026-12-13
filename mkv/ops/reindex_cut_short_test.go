package ops

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A file cut inside a cluster is refused by its name, with what repairs it: Reindex and RetimeTracks said
// "reindex: read cluster body: unexpected EOF" and no more.
func TestCutShortSourceNamesItsRepair(t *testing.T) {
	whole, err := os.ReadFile("../../internal/testdata/gop2s_aac.mkv")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	cut := filepath.Join(dir, "cut.mkv")
	if err := os.WriteFile(cut, whole[:200000], 0o644); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	for name, err := range map[string]error{
		"Reindex":      Reindex(ctx, cut, filepath.Join(dir, "out.mkv")),
		"RetimeTracks": RetimeTracks(ctx, cut, map[uint64]int64{2: 100_000_000}),
	} {
		if err == nil || !errors.Is(err, io.ErrUnexpectedEOF) {
			t.Fatalf("%s of a cut file: %v, want io.ErrUnexpectedEOF", name, err)
		}
		if msg := err.Error(); !strings.Contains(msg, "cut short") || !strings.Contains(msg, "--resync") {
			t.Errorf("%s of a cut file: %q, want it named cut short, with --resync", name, msg)
		}
	}
}
