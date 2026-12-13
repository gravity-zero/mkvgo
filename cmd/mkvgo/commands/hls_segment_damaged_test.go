package commands

import (
	"bytes"
	"os"
	"path/filepath"
	"strconv"
	"testing"
)

// A segment built over a damaged region of its source says so, and counts for --exit-damaged, as to-hls does.
func TestHLSSegmentTellsTheDamageItPassedOver(t *testing.T) {
	whole, err := os.ReadFile(filepath.Join("..", "..", "..", "internal", "testdata", "gop2s_aac.mkv"))
	if err != nil {
		t.Fatal(err)
	}
	copy(whole[130000:], bytes.Repeat([]byte{0}, 4096))
	dir := t.TempDir()
	src := filepath.Join(dir, "damaged.mkv")
	if err := os.WriteFile(src, whole, 0o644); err != nil {
		t.Fatal(err)
	}
	fc := captureFatals(t)
	t.Cleanup(func() { ExitDamaged, sawDamage = false, false })
	ExitDamaged, sawDamage = true, false
	for n := 1; n <= 3; n++ {
		if msg := fc.run(func() {
			CmdHLSSegment([]string{src, strconv.Itoa(n), "-o", filepath.Join(dir, strconv.Itoa(n)+".m4s")})
		}); msg != "" {
			t.Fatalf("segment %d: %s", n, msg)
		}
	}
	if got := DamagedStatus(); got != 3 {
		t.Fatalf("hls-segment over a damaged source, --exit-damaged: status %d, want 3", got)
	}
}
