package ops

import (
	"bytes"
	"context"
	"encoding/binary"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gravity-zero/mkvgo/ebml"
	"github.com/gravity-zero/mkvgo/mkv"
	"github.com/gravity-zero/mkvgo/mkv/reader"
	"github.com/gravity-zero/mkvgo/mkv/writer"
)

// TestParseSeekHeadBodyBoundsADeclaredSize: a Seek entry declaring 2^56 bytes inside a SeekHead of a few bytes ends
// the parse, where it was allocated and panicked.
func TestParseSeekHeadBodyBoundsADeclaredSize(t *testing.T) {
	body := []byte{0x4D, 0xBB, 0x01, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFE, 0x53, 0xAB}
	if got := parseSeekHeadBody(body); len(got) != 0 {
		t.Errorf("parsed %d entries from a Seek past its SeekHead", len(got))
	}
}

// TestEditInPlaceRefusesAHeadRunningOverTheClusters: a head Void whose size runs over the first cluster would have
// the edit zero that span with its own Void; the edit is refused and the file left as it was.
func TestEditInPlaceRefusesAHeadRunningOverTheClusters(t *testing.T) {
	dir := t.TempDir()
	var blocks []mkv.Block
	for tc := int64(0); tc <= 2000; tc += 100 {
		blocks = append(blocks, mkv.Block{TrackNumber: 1, Timecode: tc, Keyframe: true, Data: make([]byte, 500)})
	}
	src := buildMinimalMKV(t, dir, "src.mkv", []mkv.Track{videoTrack(1)}, blocks, 2100)
	out := filepath.Join(dir, "muxed.mkv")
	mustNil(t, Mux(context.Background(), mkv.MuxOptions{OutputPath: out, Tracks: []mkv.TrackInput{{SourcePath: src, TrackID: 1}}}))
	data, err := os.ReadFile(out)
	mustNil(t, err)

	r := bytes.NewReader(data)
	h, _, err := ebml.ReadElementHeader(r)
	mustNil(t, err)
	_, _ = r.Seek(h.Size, 1)
	_, _, err = ebml.ReadElementHeader(r) // Segment
	mustNil(t, err)
	for {
		pos := int(r.Size()) - r.Len()
		eh, n, err := ebml.ReadElementHeader(r)
		mustNil(t, err)
		if eh.ID == mkv.IDCluster {
			t.Fatal("no Void before the first cluster")
		}
		if eh.ID == mkv.IDVoid {
			idLen := 1
			width := n - idLen
			if width < 2 {
				t.Fatalf("a %d-byte Void size field cannot reach the clusters", width)
			}
			var buf [8]byte // the widest size the field holds, its length marker set
			binary.BigEndian.PutUint64(buf[:], uint64(1)<<(7*width)|(uint64(1)<<(7*width)-2))
			copy(data[pos+idLen:], buf[8-width:])
			break
		}
		_, _ = r.Seek(eh.Size, 1)
	}
	mustNil(t, os.WriteFile(out, data, 0o644))
	err = EditInPlace(context.Background(), out, func(c *mkv.Container) { c.Info.Title = "edited" })
	if err == nil {
		t.Error("an edit over a head Void reaching into the clusters succeeded")
	}
	after, _ := os.ReadFile(out)
	if !bytes.Equal(after, data) {
		t.Error("the file was changed")
	}
}

// shortenHeadVoid writes a muxed file whose head Void declares gap bytes less than it fills, leaving that many null
// bytes before the first cluster. It returns the file, its bytes and where the first cluster starts.
func shortenHeadVoid(t *testing.T, gap int) (string, []byte, int) {
	t.Helper()
	dir := t.TempDir()
	var blocks []mkv.Block
	for tc := int64(0); tc <= 2000; tc += 100 {
		blocks = append(blocks, mkv.Block{TrackNumber: 1, Timecode: tc, Keyframe: true, Data: make([]byte, 500)})
	}
	src := buildMinimalMKV(t, dir, "src.mkv", []mkv.Track{videoTrack(1)}, blocks, 2100)
	out := filepath.Join(dir, "muxed.mkv")
	mustNil(t, Mux(context.Background(), mkv.MuxOptions{OutputPath: out, Tracks: []mkv.TrackInput{{SourcePath: src, TrackID: 1}}}))
	data, err := os.ReadFile(out)
	mustNil(t, err)

	r := bytes.NewReader(data)
	h, _, err := ebml.ReadElementHeader(r)
	mustNil(t, err)
	_, _ = r.Seek(h.Size, 1)
	_, _, err = ebml.ReadElementHeader(r) // Segment
	mustNil(t, err)
	voidPos, voidHdr, voidSize := -1, 0, int64(0)
	for {
		pos := int(r.Size()) - r.Len()
		eh, n, err := ebml.ReadElementHeader(r)
		mustNil(t, err)
		if eh.ID == mkv.IDCluster {
			if voidPos < 0 || voidPos+voidHdr+int(voidSize) != pos {
				t.Fatal("no Void right before the first cluster")
			}
			if voidSize < int64(gap) || !bytes.Equal(data[pos-gap:pos], make([]byte, gap)) {
				t.Fatalf("the last %d bytes of the Void are not null", gap)
			}
			width := voidHdr - 1
			var buf [8]byte
			binary.BigEndian.PutUint64(buf[:], uint64(1)<<(7*width)|uint64(voidSize-int64(gap)))
			copy(data[voidPos+1:], buf[8-width:])
			mustNil(t, os.WriteFile(out, data, 0o644))
			return out, data, pos
		}
		if eh.ID == mkv.IDVoid {
			voidPos, voidHdr, voidSize = pos, n, eh.Size
		}
		_, _ = r.Seek(eh.Size, 1)
	}
}

// TestEditInPlaceFillsNullBytesBeforeTheClusters: a head Void that declares 5 bytes less than it fills leaves 5 null
// bytes before the first cluster, which every player steps over. The edit steps over them too, its Void fills them,
// and the clusters stay as they were.
func TestEditInPlaceFillsNullBytesBeforeTheClusters(t *testing.T) {
	path, data, cluster := shortenHeadVoid(t, 5)
	mustNil(t, EditInPlace(context.Background(), path, func(c *mkv.Container) { c.Info.Title = "edited" }))
	after, err := os.ReadFile(path)
	mustNil(t, err)
	if !bytes.Equal(after[cluster:], data[cluster:]) {
		t.Error("the clusters changed")
	}
	region, err := findMetadataRegion(path, mkv.FSFrom(nil))
	mustNil(t, err)
	if region.end != int64(cluster) {
		t.Errorf("the head ends at %d, want the first cluster at %d", region.end, cluster)
	}
	r := bytes.NewReader(after[region.start:cluster])
	for r.Len() > 0 {
		eh, _, err := ebml.ReadElementHeader(r)
		mustNil(t, err) // the null bytes are gone: the head is whole elements up to the first cluster
		_, _ = r.Seek(eh.Size, 1)
	}
	c, err := reader.Open(context.Background(), path)
	mustNil(t, err)
	if c.Info.Title != "edited" {
		t.Errorf("title %q", c.Info.Title)
	}
}

// TestEditInPlaceRefusesALongNullRunBeforeTheClusters: a run of null bytes longer than maxZeroGap is damage, not a
// Void's miscount; the edit is refused and the file left as it was.
func TestEditInPlaceRefusesALongNullRunBeforeTheClusters(t *testing.T) {
	path, data, _ := shortenHeadVoid(t, maxZeroGap+1)
	if err := EditInPlace(context.Background(), path, func(c *mkv.Container) { c.Info.Title = "edited" }); err == nil {
		t.Error("an edit over a long null run succeeded")
	}
	if after, _ := os.ReadFile(path); !bytes.Equal(after, data) {
		t.Error("the file was changed")
	}
}

// TestReindexInPlaceRefusesBytesPastTheSegment: a file with another appended after its Segment would have the
// appended bytes swallowed into the extended Segment; the in-place reindex is refused and the file left as it was.
func TestReindexInPlaceRefusesBytesPastTheSegment(t *testing.T) {
	dir := t.TempDir()
	a, b := filepath.Join(dir, "a.mkv"), filepath.Join(dir, "b.mkv")
	sparseTracksMKV(t, a, []mkv.Track{videoTrack(1)})
	sparseTracksMKV(t, b, []mkv.Track{videoTrack(1)})
	da, _ := os.ReadFile(a)
	db, _ := os.ReadFile(b)
	cat := append(append([]byte(nil), da...), db...)
	mustNil(t, os.WriteFile(a, cat, 0o644))
	if err := ReindexInPlace(context.Background(), a); err == nil || !strings.Contains(err.Error(), "mkvgo reindex") {
		t.Errorf("in-place reindex of a file with bytes past its Segment: %v", err)
	}
	if after, _ := os.ReadFile(a); !bytes.Equal(after, cat) {
		t.Error("the file was changed")
	}
}

// TestDamagedJournalSaysWhatToDo: a journal whose CRC fails blocks every in-place operation, rightly (whether the last
// edit landed cannot be told); the refusal names the copy reindex that rebuilds the file.
func TestDamagedJournalSaysWhatToDo(t *testing.T) {
	path := filepath.Join(t.TempDir(), "a.mkv")
	sparseTracksMKV(t, path, []mkv.Track{videoTrack(1)})
	data, _ := os.ReadFile(path)
	trailer := make([]byte, inplaceTrailerLen)
	binary.BigEndian.PutUint32(trailer[0:4], 4)
	binary.BigEndian.PutUint32(trailer[4:8], 0xDEADBEEF)
	copy(trailer[8:24], inplaceJournalMagic[:])
	mustNil(t, os.WriteFile(path, append(append(data, "junk"...), trailer...), 0o644))
	err := ReindexInPlace(context.Background(), path)
	if err == nil || !strings.Contains(err.Error(), "mkvgo reindex (a copy") {
		t.Errorf("in-place reindex over a damaged journal: %v", err)
	}
}

type countingReadSeeker struct {
	mkv.ReadSeekCloser
	n *int64
}

func (c countingReadSeeker) Read(p []byte) (int, error) {
	n, err := c.ReadSeekCloser.Read(p)
	*c.n += int64(n)
	return n, err
}

// TestLastVideoKeyWithoutCuesReadsTheTail: a split by chapters on a file without Cues looks for its last video
// keyframe in the file's tail, where it read the whole file once before splitting it.
func TestLastVideoKeyWithoutCuesReadsTheTail(t *testing.T) {
	old := lastKeyWindow
	lastKeyWindow = 1 << 20
	t.Cleanup(func() { lastKeyWindow = old })
	path := filepath.Join(t.TempDir(), "nocues.mkv")
	f, err := os.Create(path)
	mustNil(t, err)
	mw := writer.NewMKVWriter(f)
	mustNil(t, mw.WriteStart())
	mustNil(t, mw.WriteMetadata(&mkv.Container{Info: mkv.SegmentInfo{TimecodeScale: 1_000_000, MuxingApp: "t", WritingApp: "t"},
		Chapters: []mkv.Chapter{{ID: 1, Title: "a", StartMs: 0}, {ID: 2, Title: "b", StartMs: 4000}}}, []mkv.Track{videoTrack(1), audioTrack(2)}, 5000))
	for tc := int64(0); tc < 5000; tc += 100 {
		mustNil(t, mw.WriteClusterWithCues(tc, 1_000_000, []mkv.Block{
			{TrackNumber: 1, Timecode: tc, Keyframe: tc%1000 == 0, Data: make([]byte, 200<<10)},
			{TrackNumber: 2, Timecode: tc, Keyframe: true, Data: make([]byte, 50<<10)},
		}))
	}
	mw.Cues = nil
	mustNil(t, mw.Finalize())
	mustNil(t, f.Close())
	c, err := reader.Open(context.Background(), path)
	mustNil(t, err)
	if len(c.Cues) != 0 {
		t.Fatal("the fixture has Cues")
	}
	var read int64
	fs := &mkv.FS{Open: func(p string) (mkv.ReadSeekCloser, error) {
		f, err := os.Open(p)
		return countingReadSeeker{f, &read}, err
	}}
	key, err := lastVideoKeyMs(context.Background(), path, fs, c)
	mustNil(t, err)
	st, _ := os.Stat(path)
	if key != 4000 || read > st.Size()/4 { // a 1 MiB window, then 4 MiB to reach a keyframe
		t.Errorf("last key %d (want 4000), %d of the file's %d bytes read", key, read, st.Size())
	}
}

// TestInPlaceRefusesAForgedHeadElementSize pins that a head element whose size field says more than the file holds
// is refused before a buffer of that size is allocated: the size came from the file, unchecked.
func TestInPlaceRefusesAForgedHeadElementSize(t *testing.T) {
	path := buildMinimalMKV(t, t.TempDir(), "src.mkv", []mkv.Track{videoTrack(1)}, testBlocks(1), 300)
	region := metadataRegion{headElems: map[uint32]tailElement{mkv.IDTags: {pos: 64, size: 1 << 40}}, headTwice: map[uint32]bool{}}
	same := map[uint32][]byte{mkv.IDTags: {1}}
	_, err := unchangedHead(path, mkv.FSFrom(nil), region, same, same)
	if err == nil || !strings.Contains(err.Error(), "forged") {
		t.Errorf("a 1 TiB head element: %v, want a refusal", err)
	}
}
