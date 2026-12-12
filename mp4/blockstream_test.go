package mp4

import (
	"bytes"
	"context"
	"errors"
	"io"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/gravity-zero/mkvgo/mkv"
)

// TestOpenBlocksIsTheRemuxWalk: the pulled stream holds the blocks, the order and the container the remux walk
// gives, each block's BlockTimecode its play time.
func TestOpenBlocksIsTheRemuxWalk(t *testing.T) {
	ctx := context.Background()
	for _, name := range []string{"bframes_aac.mp4", "negative_cts.mp4", "bframes_aac.mov", "interleaved.mp4"} {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join("..", "internal", "testdata", name)
			var want []mkv.Block
			wc, err := ForEachBlock(ctx, path, func(b mkv.Block) error { want = append(want, b); return nil })
			if err != nil {
				t.Fatal(err)
			}
			bs, err := OpenBlocks(ctx, path)
			if err != nil {
				t.Fatal(err)
			}
			defer bs.Close()
			if c := bs.Container(); !reflect.DeepEqual(c.Tracks, wc.Tracks) || c.DurationMs != wc.DurationMs || c.Path != wc.Path {
				t.Fatalf("container %+v, want the walk's %+v", c, wc)
			}
			var got []mkv.Block
			for {
				b, err := bs.Next()
				if errors.Is(err, io.EOF) {
					break
				}
				if err != nil {
					t.Fatal(err)
				}
				if b.BlockTimecode != b.Timecode {
					t.Fatalf("block at %d ms: BlockTimecode %d", b.Timecode, b.BlockTimecode)
				}
				got = append(got, b)
			}
			if len(got) != len(want) || len(got) == 0 {
				t.Fatalf("%d blocks, want %d", len(got), len(want))
			}
			for i := range got {
				g, w := got[i], want[i]
				if g.TrackNumber != w.TrackNumber || g.Timecode != w.Timecode || g.Keyframe != w.Keyframe || g.Duration != w.Duration || !bytes.Equal(g.Data, w.Data) {
					t.Fatalf("block %d: track %d at %d key %v, want track %d at %d key %v", i, g.TrackNumber, g.Timecode, g.Keyframe, w.TrackNumber, w.Timecode, w.Keyframe)
				}
			}
			if _, err := bs.Next(); !errors.Is(err, io.EOF) {
				t.Fatalf("after the end: %v, want io.EOF", err)
			}
		})
	}
}

// TestOpenBlocksStopsWithItsContext: a cancelled context ends the stream with its error.
func TestOpenBlocksStopsWithItsContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	bs, err := OpenBlocks(ctx, filepath.Join("..", "internal", "testdata", "bframes_aac.mp4"))
	if err != nil {
		t.Fatal(err)
	}
	defer bs.Close()
	cancel()
	if _, err := bs.Next(); !errors.Is(err, context.Canceled) {
		t.Fatalf("got %v, want context.Canceled", err)
	}
}
