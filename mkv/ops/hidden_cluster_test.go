package ops

import (
	"bytes"
	"context"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/gravity-zero/mkvgo/ebml"
	"github.com/gravity-zero/mkvgo/mkv"
	"github.com/gravity-zero/mkvgo/mkv/writer"
)

// hiddenClusterMKV is a file whose first Cluster lies inside stray bytes that decode as an element header: a reader
// looks past them and plays both Clusters, a walk that trusts the header's size meets the second one only.
func hiddenClusterMKV(t *testing.T) string {
	t.Helper()
	var seg bytes.Buffer
	mustNil(t, writer.WriteVoid(&seg, 200))
	mustNil(t, writer.WriteSegmentInfo(&seg, &mkv.SegmentInfo{TimecodeScale: 1_000_000, MuxingApp: "t", WritingApp: "t"}, 2000))
	mustNil(t, writer.WriteTracks(&seg, []mkv.Track{videoTrack(1)}))
	for tc := int64(0); tc < 2000; tc += 1000 {
		var cluster bytes.Buffer
		_, err := writer.WriteClusterOffsets(&cluster, tc, 1_000_000, []mkv.Block{{TrackNumber: 1, Timecode: tc, Keyframe: true, Data: make([]byte, 300)}})
		mustNil(t, err)
		if tc == 0 {
			seg.Write([]byte{0x74, 0x57}) // the size ends 40 null bytes short of the second Cluster
			ebml.WriteDataSize(&seg, int64(cluster.Len()-40))
		}
		seg.Write(cluster.Bytes())
	}
	var out bytes.Buffer
	head := []byte{0x42, 0x82, 0x88, 'm', 'a', 't', 'r', 'o', 's', 'k', 'a'}
	ebml.WriteElementID(&out, ebml.IDEBMLHeader)
	ebml.WriteDataSize(&out, int64(len(head)))
	out.Write(head)
	ebml.WriteElementID(&out, mkv.IDSegment)
	ebml.WriteDataSize(&out, int64(seg.Len()))
	out.Write(seg.Bytes())
	path := filepath.Join(t.TempDir(), "hidden.mkv")
	writeAll(t, path, out.Bytes())
	return path
}

// TestHiddenFirstClusterRefused: an operation walking the Segment by the declared sizes moved or indexed the second
// Cluster alone, and a rewrite lost the first one to every reader, all reported as done.
func TestHiddenFirstClusterRefused(t *testing.T) {
	ctx, shift := context.Background(), map[uint64]int64{1: 40_000_000}
	for name, run := range map[string]func(string) error{
		"RetimeTracks":        func(p string) error { return RetimeTracks(ctx, p, shift) },
		"RetimeTracksInPlace": func(p string) error { return RetimeTracksInPlace(ctx, p, shift) },
		"RetimeTracksReplace": func(p string) error { return RetimeTracksReplace(ctx, p, shift) },
		"ReindexInPlace":      func(p string) error { return ReindexInPlace(ctx, p) },
		"Reindex":             func(p string) error { return Reindex(ctx, p, p+".out.mkv") },
		"ReindexReplace":      func(p string) error { return ReindexReplace(ctx, p) },
	} {
		path := hiddenClusterMKV(t)
		start := readAll(t, path)
		if blocks, whole := storedBlocks(path); len(blocks) != 2 || !whole {
			t.Fatalf("the fixture reads %d blocks (whole %v), want 2", len(blocks), whole)
		}
		if err := run(path); !errors.Is(err, ErrCorruptSource) || !strings.Contains(err.Error(), "--resync") {
			t.Errorf("%s = %v, want ErrCorruptSource naming --resync", name, err)
		}
		if !bytes.Equal(start, readAll(t, path)) {
			t.Errorf("%s: the file changed", name)
		}
	}

	path := hiddenClusterMKV(t)
	want, _ := storedBlocks(path)
	mustNil(t, Reindex(ctx, path, path+".out.mkv", mkv.Options{Resync: true}))
	if got, whole := storedBlocks(path + ".out.mkv"); !whole || !slices.Equal(got, want) {
		t.Errorf("the resync the refusal names kept %d blocks (whole %v), want %d", len(got), whole, len(want))
	}
}
