package ops

import (
	"bytes"
	"context"
	"errors"
	"path/filepath"
	"testing"

	"github.com/gravity-zero/mkvgo/ebml"
	"github.com/gravity-zero/mkvgo/mkv"
)

// Stray bytes ahead of the closing Cues are read over because the Cues stand right behind them. A reindex in place voids
// those Cues: with the new ones too far away, the walk ended on an error where the file read to its end.
func TestReindexInPlaceKeepsTheEndReadable(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	data := readAll(t, salvageFixture(t, dir, "clean.mkv", 12))
	cues := findAll(data, []byte{0x1C, 0x53, 0xBB, 0x6B})
	at := cues[len(cues)-1]
	stray := []byte{0x67, 0xC8, 0x80, 0x67, 0xC8, 0x80} // two empty SimpleTags outside any Tags: what frames neither
	data = append(append(append([]byte{}, data[:at]...), stray...), data[at:]...)

	seg := findAll(data, []byte{0x18, 0x53, 0x80, 0x67})[0]
	h, n, err := ebml.ReadElementHeader(bytes.NewReader(data[seg:]))
	if err != nil {
		t.Fatal(err)
	}
	size, err := encodeDataSizeFixed(h.Size+int64(len(stray)), n-4)
	if err != nil {
		t.Fatal(err)
	}
	copy(data[seg+4:], size)
	path := filepath.Join(dir, "stray.mkv")
	writeAll(t, path, data)

	blocks, whole := storedBlocks(path)
	if !whole || len(blocks) == 0 {
		t.Fatalf("fixture: %d blocks, whole %v", len(blocks), whole)
	}
	if err := ReindexInPlace(ctx, path); !errors.Is(err, ErrIndexNotHeadDiscoverable) {
		_, whole := storedBlocks(path)
		t.Fatalf("ReindexInPlace: %v (the file reads to its end: %v), want ErrIndexNotHeadDiscoverable", err, whole)
	}
	if !bytes.Equal(readAll(t, path), data) {
		t.Fatal("refused, but the file changed")
	}

	out := filepath.Join(dir, "out.mkv")
	if err := Reindex(ctx, path, out, mkv.Options{Resync: true}); err != nil {
		t.Fatalf("the repair the refusal names: %v", err)
	}
	if got, whole := storedBlocks(out); !whole || len(got) != len(blocks) {
		t.Fatalf("after the repair: %d blocks, whole %v, want %d", len(got), whole, len(blocks))
	}
}
