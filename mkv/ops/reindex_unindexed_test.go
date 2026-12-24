package ops

import (
	"bytes"
	"context"
	"path/filepath"
	"testing"

	"github.com/gravity-zero/mkvgo/ebml"
	"github.com/gravity-zero/mkvgo/mkv"
	"github.com/gravity-zero/mkvgo/mkv/reader"
	"github.com/gravity-zero/mkvgo/mkv/writer"
)

// unindexedMKV writes a file without SeekHead: a Void of voidLen bytes, Info, Tracks, two clusters, then, with tail, the
// Tags and the Chapters and, when cued, the Cues, as a muxer that indexes nothing leaves them.
func unindexedMKV(t testing.TB, voidLen int, tail, cued bool) string {
	t.Helper()
	var seg bytes.Buffer
	mustNil(t, writer.WriteVoid(&seg, voidLen))
	mustNil(t, writer.WriteSegmentInfo(&seg, &mkv.SegmentInfo{TimecodeScale: 1_000_000, MuxingApp: "t", WritingApp: "t"}, 2000))
	mustNil(t, writer.WriteTracks(&seg, []mkv.Track{videoTrack(1)}))
	var cues []mkv.CuePoint
	for tc := int64(0); tc < 2000; tc += 1000 {
		cues = append(cues, mkv.CuePoint{TimeMs: tc, Track: 1, ClusterPos: int64(seg.Len())})
		_, err := writer.WriteClusterOffsets(&seg, tc, 1_000_000, []mkv.Block{{TrackNumber: 1, Timecode: tc, Keyframe: true, Data: make([]byte, 300)}})
		mustNil(t, err)
	}
	if tail {
		mustNil(t, writer.WriteTags(&seg, movieTags("kept")))
		mustNil(t, writer.WriteChapters(&seg, []mkv.Chapter{{ID: 1, Title: "one"}}))
	}
	if cued {
		mustNil(t, writer.WriteCues(&seg, cues, 1_000_000))
	}
	var out bytes.Buffer
	head := []byte{0x42, 0x82, 0x88, 'm', 'a', 't', 'r', 'o', 's', 'k', 'a'}
	ebml.WriteElementID(&out, ebml.IDEBMLHeader)
	ebml.WriteDataSize(&out, int64(len(head)))
	out.Write(head)
	ebml.WriteElementID(&out, mkv.IDSegment)
	ebml.WriteDataSize(&out, int64(seg.Len()))
	out.Write(seg.Bytes())
	path := filepath.Join(t.TempDir(), "tail.mkv")
	writeAll(t, path, out.Bytes())
	return path
}

// TestReindexInPlaceKeepsUnindexedTail: once the head indexes the Cues, a reader takes it as the file's index. The Tags
// and Chapters behind the media, found by a scan until then, must be in it, or the reindex be refused.
func TestReindexInPlaceKeepsUnindexedTail(t *testing.T) {
	for _, cued := range []bool{false, true} {
		for _, room := range []int{200, 40} {
			path := unindexedMKV(t, room, true, cued)
			start := readAll(t, path)
			before, err := reader.Open(context.Background(), path)
			mustNil(t, err)
			if len(before.Tags) != 1 || len(before.Chapters) != 1 {
				t.Fatalf("cued %v: the fixture reads %d tags and %d chapters", cued, len(before.Tags), len(before.Chapters))
			}
			if err := ReindexInPlace(context.Background(), path); err != nil {
				if room == 200 {
					t.Errorf("cued %v: refused with room for the index: %v", cued, err)
				}
				if !bytes.Equal(start, readAll(t, path)) {
					t.Errorf("cued %v, room %d: refused, but the file changed", cued, room)
				}
				continue
			}
			full, err := reader.Open(context.Background(), path)
			mustNil(t, err)
			head, err := reader.OpenMeta(context.Background(), path, reader.WithTags(), reader.WithChapters())
			mustNil(t, err)
			for name, c := range map[string]*mkv.Container{"Open": full, "OpenMeta": head} {
				if len(c.Tags) != 1 || len(c.Chapters) != 1 {
					t.Errorf("cued %v, room %d: %s reads %d tags and %d chapters after the reindex, want 1 and 1", cued, room, name, len(c.Tags), len(c.Chapters))
				}
			}
		}
	}
}

// TestReindexInPlaceRefusesDamagedEnd: a walk of the blocks loses the framing behind a last block declaring fewer bytes
// than it holds, so an index appended there is not reached by it.
func TestReindexInPlaceRefusesDamagedEnd(t *testing.T) {
	path := unindexedMKV(t, 200, false, false)
	data := readAll(t, path)
	at := bytes.LastIndex(data, []byte{0xA3, 0x41, 0x30}) // the last SimpleBlock, 304 bytes
	if at < 0 {
		t.Fatal("no SimpleBlock of 304 bytes in the fixture")
	}
	data[at+1], data[at+2] = 0x40, 0xC8 // now 200
	writeAll(t, path, data)
	blocks, whole := storedBlocks(path)
	if err := ReindexInPlace(context.Background(), path); err == nil {
		after, ok := storedBlocks(path)
		t.Fatalf("reindexed: %d blocks (whole %v), had %d (whole %v)", len(after), ok, len(blocks), whole)
	}
	if !bytes.Equal(data, readAll(t, path)) {
		t.Error("refused, but the file changed")
	}
}
