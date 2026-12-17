package ops

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/gravity-zero/mkvgo/mkv"
	"github.com/gravity-zero/mkvgo/mkv/reader"
)

// TestZeroGapLen: a run of 1 to maxZeroGap null bytes ended by another byte is a gap; no run, a longer one or one
// the buffer does not see the end of is not.
func TestZeroGapLen(t *testing.T) {
	gap := func(n int) []byte { return append(make([]byte, n), 0x1F) }
	for _, tc := range []struct {
		name string
		b    []byte
		want int
	}{
		{"empty", nil, 0},
		{"no run", []byte{0x1F, 0}, 0},
		{"one", gap(1), 1},
		{"five", gap(5), 5},
		{"max", gap(maxZeroGap), maxZeroGap},
		{"past max", gap(maxZeroGap + 1), 0},
		{"no end", make([]byte, 8), 0},
	} {
		if got := zeroGapLen(tc.b); got != tc.want {
			t.Errorf("%s: %d, want %d", tc.name, got, tc.want)
		}
	}
}

// TestReindexStepsOverNullBytesBeforeTheClusters: reindex drops the 5 null bytes a short head Void leaves, keeps
// every block, and its rollback delta gives the source back byte for byte.
func TestReindexStepsOverNullBytesBeforeTheClusters(t *testing.T) {
	ctx := context.Background()
	src, data, _ := shortenHeadVoid(t, 5)
	want := trackTimecodes(t, src, 1)
	dir := filepath.Dir(src)
	dst := filepath.Join(dir, "out.mkv")
	var delta bytes.Buffer
	mustNil(t, Reindex(ctx, src, dst, mkv.Options{DeepVerify: true, RollbackSink: &delta}))
	if got := trackTimecodes(t, dst, 1); !slices.Equal(got, want) {
		t.Errorf("blocks at %v, want %v", got, want)
	}
	restored := filepath.Join(dir, "restored.mkv")
	mustNil(t, ApplyRollback(ctx, dst, &delta, restored))
	if got, _ := os.ReadFile(restored); !bytes.Equal(got, data) {
		t.Error("the rollback does not give the source back")
	}
}

// TestReindexInPlaceStepsOverNullBytesBeforeTheClusters: the in-place reindex walks past the null bytes and indexes
// every cluster; the bytes before the first cluster stay as they were.
func TestReindexInPlaceStepsOverNullBytesBeforeTheClusters(t *testing.T) {
	ctx := context.Background()
	path, _, cluster := shortenHeadVoid(t, 5)
	want := trackTimecodes(t, path, 1)
	mustNil(t, ReindexInPlace(ctx, path))
	after, err := os.ReadFile(path)
	mustNil(t, err)
	if !bytes.Equal(after[cluster-5:cluster], make([]byte, 5)) {
		t.Error("the null bytes before the first cluster changed")
	}
	c, err := reader.Open(ctx, path)
	mustNil(t, err)
	if len(c.Cues) == 0 {
		t.Error("no Cues")
	}
	if got := trackTimecodes(t, path, 1); !slices.Equal(got, want) {
		t.Errorf("blocks at %v, want %v", got, want)
	}
}

// TestRetimeStepsOverNullBytesBeforeTheClusters: retime, in place and by a rewrite, walks past the null bytes and
// shifts every block.
func TestRetimeStepsOverNullBytesBeforeTheClusters(t *testing.T) {
	for name, retime := range map[string]func(context.Context, string, map[uint64]int64, ...mkv.Options) error{
		"in place": RetimeTracksInPlace,
		"replace":  RetimeTracksReplace,
	} {
		t.Run(name, func(t *testing.T) {
			path, _, _ := shortenHeadVoid(t, 5)
			before := trackTimecodes(t, path, 1)
			mustNil(t, retime(context.Background(), path, map[uint64]int64{1: 100_000_000}))
			got := trackTimecodes(t, path, 1)
			if len(got) != len(before) {
				t.Fatalf("%d blocks, want %d", len(got), len(before))
			}
			for i := range before {
				if got[i] != before[i]+100 {
					t.Fatalf("block %d at %d, want %d", i, got[i], before[i]+100)
				}
			}
		})
	}
}

// TestStrictWalksRefuseALongNullRunBeforeTheClusters: a run longer than maxZeroGap is damage, not a Void's miscount;
// reindex and retime refuse it as a corrupt source and leave the file as it was.
func TestStrictWalksRefuseALongNullRunBeforeTheClusters(t *testing.T) {
	ctx := context.Background()
	for name, run := range map[string]func(string) error{
		"reindex":         func(p string) error { return Reindex(ctx, p, filepath.Join(filepath.Dir(p), "out.mkv")) },
		"retime in place": func(p string) error { return RetimeTracksInPlace(ctx, p, map[uint64]int64{1: 100_000_000}) },
	} {
		t.Run(name, func(t *testing.T) {
			path, data, _ := shortenHeadVoid(t, maxZeroGap+1)
			if err := run(path); !errors.Is(err, ErrCorruptSource) {
				t.Errorf("err = %v, want ErrCorruptSource", err)
			}
			if after, _ := os.ReadFile(path); !bytes.Equal(after, data) {
				t.Error("the file was changed")
			}
		})
	}
}
