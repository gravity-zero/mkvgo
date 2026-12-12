package ops

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gravity-zero/mkvgo/mkv"
)

// TestMuxSaysWhatItReadsOfAnUnknownFile: a source of no format a mux reads is refused in those words, with the
// formats it does read, not as a Matroska file with a bad header.
func TestMuxSaysWhatItReadsOfAnUnknownFile(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "1.theora")
	mustNil(t, os.WriteFile(src, bytes.Repeat([]byte{0x80, 0x74, 0x68, 0x65, 0x6F, 0x72, 0x61, 0, 9}, 100), 0o644))
	err := Mux(context.Background(), mkv.MuxOptions{OutputPath: filepath.Join(dir, "o.mkv"), Tracks: []mkv.TrackInput{{SourcePath: src}}})
	if err == nil || !strings.Contains(err.Error(), "1.theora") || !strings.Contains(err.Error(), "is in no format a mux reads") || strings.Contains(err.Error(), "ebml") {
		t.Fatalf("err = %v, want the file named as of no format a mux reads", err)
	}
	// A Matroska file that is damaged keeps the Matroska reader's word.
	bad := filepath.Join(dir, "bad.mkv")
	mustNil(t, os.WriteFile(bad, []byte{0x1A, 0x45, 0xDF, 0xA3, 0x84, 1, 2, 3, 4}, 0o644))
	err = Mux(context.Background(), mkv.MuxOptions{OutputPath: filepath.Join(dir, "o.mkv"), Tracks: []mkv.TrackInput{{SourcePath: bad}}})
	if err == nil || strings.Contains(err.Error(), "is in no format a mux reads") {
		t.Fatalf("err = %v, want the Matroska reader's refusal", err)
	}
}
