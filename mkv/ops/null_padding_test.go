package ops

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"io"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/gravity-zero/mkvgo/ebml"
	"github.com/gravity-zero/mkvgo/mkv"
	"github.com/gravity-zero/mkvgo/mkv/reader"
)

// TestNullPaddingIsNoDamage: the null bytes a short head Void leaves are padding for every reader. The read counts
// them in PaddingBytes, not ResyncedBytes; Diagnose reports a null-padding finding naming reindex-inplace, not damage;
// Validate names them as padding; a tolerant block walk passes over no damaged region.
func TestNullPaddingIsNoDamage(t *testing.T) {
	ctx := context.Background()
	src, _, _ := shortenHeadVoid(t, 5)

	c, err := reader.Open(ctx, src)
	mustNil(t, err)
	if c.PaddingBytes != 5 || c.ResyncedBytes != 0 {
		t.Errorf("padding %d, resynced %d; want 5 and 0", c.PaddingBytes, c.ResyncedBytes)
	}

	d, err := Diagnose(ctx, src)
	mustNil(t, err)
	if d.Healthy || len(d.Findings) != 1 || d.Findings[0].Kind != mkv.FindingNullPadding ||
		!strings.HasPrefix(d.Findings[0].Remedy, "mkvgo reindex-inplace") {
		t.Errorf("diagnose: healthy=%v findings=%+v, want one null-padding finding naming reindex-inplace", d.Healthy, d.Findings)
	}

	issues, err := Validate(ctx, src)
	mustNil(t, err)
	codes := make([]string, 0, len(issues))
	for _, is := range issues {
		codes = append(codes, is.Code)
	}
	if !slices.Contains(codes, "null-padding") || slices.Contains(codes, "undecodable-bytes") {
		t.Errorf("validate codes %v, want null-padding and no undecodable-bytes", codes)
	}

	f, err := os.Open(src)
	mustNil(t, err)
	defer f.Close()
	br, err := reader.NewBlockReader(f, c.Info.TimecodeScale)
	mustNil(t, err)
	br.SetSkipDamage(true)
	n := 0
	for {
		if _, err := br.Next(); errors.Is(err, io.EOF) {
			break
		} else {
			mustNil(t, err)
		}
		n++
	}
	if br.SkippedBytes() != 0 || n == 0 {
		t.Errorf("tolerant walk: %d blocks, %d bytes passed over as damage %v", n, br.SkippedBytes(), br.SkippedRanges())
	}
}

// TestStrictBlockWalkStepsOverNullBytesBetweenClusters: null bytes between two Clusters do not stop a strict block
// walk; a run longer than ebml.MaxNullPad still does.
func TestStrictBlockWalkStepsOverNullBytesBetweenClusters(t *testing.T) {
	src, _, _ := shortenHeadVoid(t, 0)
	want := trackTimecodes(t, src, 1)
	for _, tc := range []struct {
		gap  int
		pass bool
	}{{5, true}, {ebml.MaxNullPad, true}, {ebml.MaxNullPad + 1, false}} {
		path := insertNullsBeforeSecondCluster(t, src, tc.gap)
		got, err := strictTimecodes(path, 1)
		if tc.pass && (err != nil || !slices.Equal(got, want)) {
			t.Errorf("%d null bytes: %v, blocks at %v, want %v", tc.gap, err, got, want)
		}
		if !tc.pass && err == nil {
			t.Errorf("%d null bytes: the walk passed over them", tc.gap)
		}
	}
}

// strictTimecodes walks every block of path with a strict BlockReader and returns track's timecodes.
func strictTimecodes(path string, track uint64) ([]int64, error) {
	c, err := reader.Open(context.Background(), path)
	if err != nil {
		return nil, err
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	br, err := reader.NewBlockReader(f, c.Info.TimecodeScale)
	if err != nil {
		return nil, err
	}
	var out []int64
	for {
		b, err := br.Next()
		if errors.Is(err, io.EOF) {
			return out, nil
		}
		if err != nil {
			return out, err
		}
		if b.TrackNumber == track {
			out = append(out, b.Timecode)
		}
	}
}

// insertNullsBeforeSecondCluster writes a copy of src with n null bytes ahead of its second Cluster and its Segment
// size grown to hold them.
func insertNullsBeforeSecondCluster(t *testing.T, src string, n int) string {
	t.Helper()
	data, err := os.ReadFile(src)
	mustNil(t, err)
	r := bytes.NewReader(data)
	h, _, err := ebml.ReadElementHeader(r)
	mustNil(t, err)
	_, _ = r.Seek(h.Size, io.SeekCurrent)
	segSizeAt := int(r.Size()) - r.Len() + 4
	seg, segHdr, err := ebml.ReadElementHeader(r)
	mustNil(t, err)
	clusters := 0
	for {
		pos := int(r.Size()) - r.Len()
		eh, _, err := ebml.ReadElementHeader(r)
		mustNil(t, err)
		if eh.ID == mkv.IDCluster {
			clusters++
			if clusters == 2 {
				out := append(append(slices.Clone(data[:pos]), make([]byte, n)...), data[pos:]...)
				width := segHdr - 4
				var buf [8]byte
				binary.BigEndian.PutUint64(buf[:], uint64(1)<<(7*width)|uint64(seg.Size+int64(n)))
				copy(out[segSizeAt:], buf[8-width:])
				path := src + ".nulls.mkv"
				mustNil(t, os.WriteFile(path, out, 0o644))
				return path
			}
		}
		_, _ = r.Seek(eh.Size, io.SeekCurrent)
	}
}

// TestReindexInPlaceGrowsTheVoidOverNullPadding: the in-place reindex grows the Void the null bytes follow over them,
// so the file holds elements only: no padding left for a reader to step over, the bytes themselves unchanged, every
// block kept; its rollback delta gives the source back byte for byte.
func TestReindexInPlaceGrowsTheVoidOverNullPadding(t *testing.T) {
	ctx := context.Background()
	path, data, cluster := shortenHeadVoid(t, 5)
	want := trackTimecodes(t, path, 1)
	var delta bytes.Buffer
	mustNil(t, ReindexInPlace(ctx, path, mkv.Options{RollbackSink: &delta}))

	c, err := reader.Open(ctx, path)
	mustNil(t, err)
	if c.PaddingBytes != 0 || c.ResyncedBytes != 0 || len(c.Cues) == 0 {
		t.Errorf("padding %d, resynced %d, %d cues; want 0, 0 and cues", c.PaddingBytes, c.ResyncedBytes, len(c.Cues))
	}
	after, err := os.ReadFile(path)
	mustNil(t, err)
	if !bytes.Equal(after[cluster-5:cluster], make([]byte, 5)) {
		t.Error("the null bytes changed")
	}
	if got := trackTimecodes(t, path, 1); !slices.Equal(got, want) {
		t.Errorf("blocks at %v, want %v", got, want)
	}
	if d, err := Diagnose(ctx, path); err != nil || !d.Healthy {
		t.Errorf("diagnose after the repair: %v %+v", err, d)
	}
	restored := path + ".restored"
	mustNil(t, ApplyRollback(ctx, path, &delta, restored))
	if got, _ := os.ReadFile(restored); !bytes.Equal(got, data) {
		t.Error("the rollback does not give the source back")
	}
}

// TestReindexInPlaceRewritesTheSlotVoidOverNullPadding: when the Void the null bytes follow is the one behind the head
// SeekHead, the rewritten SeekHead slot covers them: no padding left, every block kept, the rollback exact.
func TestReindexInPlaceRewritesTheSlotVoidOverNullPadding(t *testing.T) {
	ctx := context.Background()
	path, data, _ := shortenHeadVoid(t, 0)
	r := bytes.NewReader(data)
	h, _, err := ebml.ReadElementHeader(r)
	mustNil(t, err)
	_, _ = r.Seek(h.Size, io.SeekCurrent)
	_, _, err = ebml.ReadElementHeader(r)
	mustNil(t, err)
	sawSeekHead := false
	for {
		pos := int(r.Size()) - r.Len()
		eh, n, err := ebml.ReadElementHeader(r)
		mustNil(t, err)
		if eh.ID == mkv.IDSeekHead {
			sawSeekHead = true
		}
		if eh.ID == mkv.IDVoid {
			if !sawSeekHead || eh.Size < 5 || !bytes.Equal(data[pos+n+int(eh.Size)-5:pos+n+int(eh.Size)], make([]byte, 5)) {
				t.Fatal("no Void with a null tail behind the head SeekHead")
			}
			width := n - 1
			var buf [8]byte
			binary.BigEndian.PutUint64(buf[:], uint64(1)<<(7*width)|uint64(eh.Size-5))
			copy(data[pos+1:], buf[8-width:])
			break
		}
		_, _ = r.Seek(eh.Size, io.SeekCurrent)
	}
	mustNil(t, os.WriteFile(path, data, 0o644))
	want := trackTimecodes(t, path, 1)
	var delta bytes.Buffer
	mustNil(t, ReindexInPlace(ctx, path, mkv.Options{RollbackSink: &delta}))
	c, err := reader.Open(ctx, path)
	mustNil(t, err)
	if c.PaddingBytes != 0 || c.ResyncedBytes != 0 || len(c.Cues) == 0 {
		t.Errorf("padding %d, resynced %d, %d cues; want 0, 0 and cues", c.PaddingBytes, c.ResyncedBytes, len(c.Cues))
	}
	if got := trackTimecodes(t, path, 1); !slices.Equal(got, want) {
		t.Errorf("blocks at %v, want %v", got, want)
	}
	restored := path + ".restored"
	mustNil(t, ApplyRollback(ctx, path, &delta, restored))
	if got, _ := os.ReadFile(restored); !bytes.Equal(got, data) {
		t.Error("the rollback does not give the source back")
	}
}
