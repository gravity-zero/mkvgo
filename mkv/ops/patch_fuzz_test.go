package ops

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/gravity-zero/mkvgo/mkv"
	"github.com/gravity-zero/mkvgo/mkv/reader"
)

// patchSeeds are small files with what the in-place patches touch: a SeekHead, Voids, Cues, CRC-32s, BlockGroups, lacing.
func patchSeeds(f *testing.F) [][]byte {
	f.Helper()
	var seeds [][]byte
	for _, tags := range [][]mkv.Tag{nil, movieTags("seed")} {
		data, err := tightHeadBytes(tags)
		if err != nil {
			f.Fatal(err)
		}
		seeds = append(seeds, data)
	}
	for _, room := range []int{40, 200} {
		seeds = append(seeds, readAll(f, unindexedMKV(f, room, true, room == 200)))
	}
	for _, name := range []string{"mp3.mkv", "vobsub.mkv", "meta.mkv", "sample_subs.mkv", "two_video_ass.mkv"} {
		data, err := os.ReadFile(filepath.Join("..", "..", "internal", "testdata", name))
		if err != nil {
			f.Fatal(err)
		}
		if len(data) <= 64<<10 {
			seeds = append(seeds, data)
		}
	}
	return seeds
}

// storedBlock is a block as its file stores it: its time in timecode units.
type storedBlock struct {
	track uint64
	ticks int64
	key   bool
	data  string
}

// storedBlocks reads a file's blocks, and whether the walk reached the end without an error.
func storedBlocks(path string) ([]storedBlock, bool) {
	f, err := os.Open(path)
	if err != nil {
		return nil, false
	}
	defer f.Close()
	br, err := reader.NewBlockReader(f, 1_000_000)
	if err != nil {
		return nil, false
	}
	var out []storedBlock
	for {
		b, err := br.Next()
		if err != nil {
			return out, errors.Is(err, io.EOF)
		}
		out = append(out, storedBlock{track: b.TrackNumber, ticks: b.Timecode, key: b.Keyframe, data: string(b.Data)})
	}
}

// patchTarget writes data to a file, first undoing what an interrupted patch it may hold left: every in-place patch starts there.
func patchTarget(t *testing.T, data []byte) (path string, start []byte, ok bool) {
	t.Helper()
	path = filepath.Join(t.TempDir(), "f.mkv")
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := RecoverInPlace(context.Background(), path); err != nil {
		return "", nil, false
	}
	return path, readAll(t, path), true
}

// FuzzReindexInPlace pins the in-place contract: the reindex is refused with the file as it was, or it lands and the
// file opens with the metadata and every block it had.
func FuzzReindexInPlace(f *testing.F) {
	for _, s := range patchSeeds(f) {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, data []byte) {
		path, start, ok := patchTarget(t, data)
		if !ok {
			return
		}
		before, openErr := reader.Open(context.Background(), path)
		blocks, whole := storedBlocks(path)
		if err := ReindexInPlace(context.Background(), path); err != nil {
			if !bytes.Equal(start, readAll(t, path)) {
				t.Fatalf("refused (%v) but the file changed", err)
			}
			return
		}
		if openErr != nil {
			return
		}
		after, err := reader.Open(context.Background(), path)
		if err != nil {
			t.Fatalf("reindexed file no longer opens: %v", err)
		}
		if (before.Info.Title != "" && after.Info.Title != before.Info.Title) || len(after.Tracks) != len(before.Tracks) || len(after.Tags) < len(before.Tags) ||
			len(after.Chapters) < len(before.Chapters) || len(after.Attachments) < len(before.Attachments) {
			t.Fatalf("metadata lost: title %q, %d tracks, %d tags, %d chapters, %d attachments; was %q, %d, %d, %d, %d",
				after.Info.Title, len(after.Tracks), len(after.Tags), len(after.Chapters), len(after.Attachments),
				before.Info.Title, len(before.Tracks), len(before.Tags), len(before.Chapters), len(before.Attachments))
		}
		if got, ok := storedBlocks(path); (whole && !ok) || !slices.Equal(got, blocks) {
			t.Fatalf("%d blocks after the reindex (whole %v), had %d (whole %v), or not the same ones", len(got), ok, len(blocks), whole)
		}
	})
}

// FuzzRetimeInPlace pins the in-place contract: the retime is refused with the file as it was, or every block of the
// shifted track moves by the shift and nothing else changes.
func FuzzRetimeInPlace(f *testing.F) {
	for _, s := range patchSeeds(f) {
		f.Add(s, uint8(1), int32(40))
		f.Add(s, uint8(1), int32(-40))
		f.Add(s, uint8(2), int32(7))
	}
	f.Fuzz(func(t *testing.T, data []byte, track uint8, ticks int32) {
		path, start, ok := patchTarget(t, data)
		if !ok {
			return
		}
		c, err := reader.Open(context.Background(), path)
		if err != nil {
			return
		}
		scale := c.Info.TimecodeScale
		if scale <= 0 {
			scale = 1_000_000
		}
		if scale > 1<<31 {
			return // the shift would not fit the nanoseconds it is asked in
		}
		blocks, whole := storedBlocks(path)
		if err := RetimeTracksInPlace(context.Background(), path, map[uint64]int64{uint64(track): int64(ticks) * scale}); err != nil {
			if !bytes.Equal(start, readAll(t, path)) {
				t.Fatalf("refused (%v) but the file changed", err)
			}
			return
		}
		if n := len(readAll(t, path)); n != len(start) {
			t.Fatalf("the file went from %d to %d bytes", len(start), n)
		}
		for i := range blocks {
			if blocks[i].track == uint64(track) {
				blocks[i].ticks += int64(ticks)
			}
		}
		got, ok := storedBlocks(path)
		if ok != whole || len(got) != len(blocks) {
			t.Fatalf("%d blocks after the retime (whole %v), had %d (whole %v)", len(got), ok, len(blocks), whole)
		}
		for i := range got {
			if got[i] != blocks[i] {
				t.Fatalf("block %d: track %d at %d (key %v, %d bytes), want track %d at %d (key %v, %d bytes)", i,
					got[i].track, got[i].ticks, got[i].key, len(got[i].data), blocks[i].track, blocks[i].ticks, blocks[i].key, len(blocks[i].data))
			}
		}
	})
}
