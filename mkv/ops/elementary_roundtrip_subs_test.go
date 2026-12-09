package ops

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"io"
	"os"
	"testing"

	"github.com/gravity-zero/mkvgo/internal/elementary"
	"github.com/gravity-zero/mkvgo/mkv"
	"github.com/gravity-zero/mkvgo/mkv/reader"
	"github.com/gravity-zero/mkvgo/mkv/subtitle"
)

// supDisplaySet is a synthetic PGS display set as a block holds it: a composition, a window, a palette, an object of
// n bytes, the end segment.
func supDisplaySet(i, n int) []byte {
	var out []byte
	for _, seg := range []struct {
		typ     byte
		payload []byte
	}{{0x16, []byte{7, 0x80, 4, 0x38, 0x10, byte(i), 0x80}}, {0x17, []byte{1, 0, 0, 0}}, {0x14, []byte{0, byte(i), 1, 2, 3}}, {0x15, bytes.Repeat([]byte{byte(i)}, n)}, {0x80, nil}} {
		out = append(out, seg.typ, byte(len(seg.payload)>>8), byte(len(seg.payload)))
		out = append(out, seg.payload...)
	}
	return out
}

// supSameBlocks reports where got and want differ in time or bytes.
func supSameBlocks(t *testing.T, got, want []mkv.Block) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("%d blocks, want %d", len(got), len(want))
	}
	for i := range want {
		if got[i].Timecode != want[i].Timecode || !bytes.Equal(got[i].Data, want[i].Data) {
			t.Errorf("block %d: %d ms, %d bytes; want %d ms, %d bytes", i, got[i].Timecode, len(got[i].Data), want[i].Timecode, len(want[i].Data))
		}
	}
}

// TestElementarySUPRoundTrip: a PGS track demuxed to .sup reads back as a PGS track and the same display sets at the
// same milliseconds; a duration the source block had is not in the .sup and comes back as none.
func TestElementarySUPRoundTrip(t *testing.T) {
	tr := mkv.Track{ID: 1, Type: mkv.SubtitleTrack, Codec: "pgs"}
	var blocks []mkv.Block
	for i := range 23 {
		tc := int64(i)*1733 + int64(i%3)
		blocks = append(blocks, mkv.Block{TrackNumber: 1, Timecode: tc, Duration: 1200, Keyframe: true, Data: supDisplaySet(i, 10+i*997)})
		blocks = append(blocks, mkv.Block{TrackNumber: 1, Timecode: tc + 1200, Keyframe: true, Data: []byte{0x16, 0, 3, 7, 0x80, 0, 0x80, 0, 0}}) // a clearing set
	}
	s := demuxBlocks(t, tr, blocks, "sup", elementary.OpenSUP)
	if got := s.Track(); got.Type != mkv.SubtitleTrack || got.Codec != "pgs" || got.ID != 1 {
		t.Fatalf("track %+v", got)
	}
	got := readStream(t, s)
	supSameBlocks(t, got, blocks)
	for i, b := range got {
		if b.Duration != 0 || !b.Keyframe {
			t.Fatalf("block %d: duration %d, keyframe %v", i, b.Duration, b.Keyframe)
		}
	}
}

// TestElementarySUPRealFile: the sample .sup reads as the display sets ForEachSUPDisplaySet gives, and those, muxed
// into a Matroska and demuxed again, read back the same.
func TestElementarySUPRealFile(t *testing.T) {
	f, err := os.Open(pgsSampleSup)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	s, err := elementary.OpenSUP(f)
	if err != nil {
		t.Fatal(err)
	}
	blocks := readStream(t, s)
	var want []mkv.Block
	data, err := os.ReadFile(pgsSampleSup)
	if err != nil {
		t.Fatal(err)
	}
	err = subtitle.ForEachSUPDisplaySet(bytes.NewReader(data), func(ms int64, set []byte) error {
		want = append(want, mkv.Block{Timecode: ms, Data: append([]byte(nil), set...)})
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(want) != 2 {
		t.Fatalf("the sample holds %d display sets, want 2", len(want))
	}
	supSameBlocks(t, blocks, want)
	supSameBlocks(t, readStream(t, demuxBlocks(t, s.Track(), blocks, "sup", elementary.OpenSUP)), blocks)
}

// TestElementaryVobSubMatchesMatroska: the .idx/.sub pair the VobSub sample was muxed from reads as the sample's
// track: its codec, its CodecPrivate (the .idx header Matroska keeps), its language, and every block, the units an
// index entry splits and the earlier entry time raised to the one before included.
func TestElementaryVobSubMatchesMatroska(t *testing.T) {
	c, err := reader.Open(context.Background(), vobsubSampleMKV)
	if err != nil {
		t.Fatal(err)
	}
	mf, err := os.Open(vobsubSampleMKV)
	if err != nil {
		t.Fatal(err)
	}
	defer mf.Close()
	br, err := reader.NewBlockReader(mf, c.Info.TimecodeScale)
	if err != nil {
		t.Fatal(err)
	}
	var want []mkv.Block
	for {
		b, err := br.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		b.Data = append([]byte(nil), b.Data...)
		want = append(want, b)
	}

	idx, err := os.Open(vobsubSampleIdx)
	if err != nil {
		t.Fatal(err)
	}
	defer idx.Close()
	langs, err := elementary.VobSubLanguages(idx)
	if err != nil || len(langs) != 1 || langs[0].Language != "en" {
		t.Fatalf("languages %+v, err %v", langs, err)
	}
	if _, err := idx.Seek(0, io.SeekStart); err != nil {
		t.Fatal(err)
	}
	sub, err := os.Open(vobsubSampleSub)
	if err != nil {
		t.Fatal(err)
	}
	defer sub.Close()
	s, err := elementary.OpenVobSub(idx, sub, langs[0].Index)
	if err != nil {
		t.Fatal(err)
	}
	src, got := c.Tracks[0], s.Track()
	if got.Type != src.Type || got.Codec != src.Codec || !bytes.Equal(got.CodecPrivate, src.CodecPrivate) || got.Language != src.Language {
		t.Fatalf("track %+v private %q, want %+v private %q", got, got.CodecPrivate, src, src.CodecPrivate)
	}
	blocks := readStream(t, s)
	if len(want) != 46 {
		t.Fatalf("the sample holds %d blocks, want 46", len(want))
	}
	supSameBlocks(t, blocks, want)
	split := 0
	for i, b := range blocks {
		if b.Duration != want[i].Duration {
			t.Errorf("block %d: duration %d, want %d", i, b.Duration, want[i].Duration)
		}
		if binary.BigEndian.Uint16(b.Data) != uint16(len(b.Data)) {
			split++
		}
	}
	if split != 6 {
		t.Errorf("%d blocks hold part of a unit, want the 3 units an entry splits, in two", split)
	}
}
