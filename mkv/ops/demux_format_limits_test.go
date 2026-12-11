package ops

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gravity-zero/mkvgo/internal/elementary"
	"github.com/gravity-zero/mkvgo/mkv"
)

// TestDemuxADTSChannelConfigAboveSeven: ADTS states the channels on 3 bits, so an AAC track whose AudioSpecificConfig
// names configuration 8 or above is not written as ADTS, as one with a program config element is not: it goes to a
// one-track Matroska file; 7 still fits.
func TestDemuxADTSChannelConfigAboveSeven(t *testing.T) {
	data := []byte{0xAA, 0xBB, 0xCC}
	for _, cc := range []byte{7, 8, 11, 13, 15} {
		asc := []byte{0x11, 0x80 | cc<<3} // LC (2), 48 kHz (3), then cc on 4 bits
		tr := mkv.Track{ID: 1, Type: mkv.AudioTrack, Codec: "aac", CodecPrivate: asc}
		var out bytes.Buffer
		f := demuxFormatOf(tr, false)
		if cc > 7 {
			if f.ext != "mkv" {
				t.Errorf("cc %d: written as .%s, want a one-track Matroska file", cc, f.ext)
			}
			continue
		}
		if err := f.frame(&out, mkv.Block{}, data); err != nil {
			t.Fatalf("cc %d: %v", cc, err)
		}
		got := out.Bytes()
		if len(got) != 7+len(data) || got[0] != 0xFF {
			t.Fatalf("cc %d: no ADTS header: % x", cc, got)
		}
		if gotCC, private := (got[2]&1)<<2|got[3]>>6, got[2]>>1&1; gotCC != cc || private != 0 {
			t.Errorf("cc %d: header states channels %d, private bit %d", cc, gotCC, private)
		}
	}
}

// TestDemuxWAVBigEndianPartialSample: a big-endian block that ends inside a sample has that sample completed by the
// next block before it is turned, and a remainder at the end of the stream goes out as it is: every byte written once,
// none invented, as the little-endian stream concatenates them.
func TestDemuxWAVBigEndianPartialSample(t *testing.T) {
	rate, ch, bits := 48000.0, uint8(1), uint8(16)
	tr := mkv.Track{ID: 1, Type: mkv.AudioTrack, Codec: "A_PCM/INT/BIG", SampleRate: &rate, Channels: &ch, BitDepth: &bits}
	f := wavFormat(tr)
	var out bytes.Buffer
	for _, blk := range [][]byte{{1, 2, 3, 4, 5}, {6, 7, 8, 9}} {
		if err := f.frame(&out, mkv.Block{}, blk); err != nil {
			t.Fatal(err)
		}
	}
	if f.end != nil {
		if err := f.end(&out); err != nil {
			t.Fatal(err)
		}
	}
	if want := []byte{2, 1, 4, 3, 6, 5, 8, 7, 9}; !bytes.Equal(out.Bytes(), want) {
		t.Fatalf("data % x, want % x", out.Bytes(), want)
	}
}

// supTimeFile is a .sup of one PCS+END display set written by supFormat at tc milliseconds.
func supTimeFile(tc int64) ([]byte, error) {
	var out bytes.Buffer
	err := supFormat().frame(&out, mkv.Block{Timecode: tc}, []byte{0x16, 0, 2, 0xAA, 0xBB, 0x80, 0, 0})
	return out.Bytes(), err
}

// TestDemuxSupTimeBeyond32Bits: the .sup header states the time on 32 bits at 90 kHz; the last millisecond that fits
// goes out and reads back through OpenSUP unchanged, a block past it or before zero is refused as a frame the file
// cannot hold rather than written at a wrapped time.
func TestDemuxSupTimeBeyond32Bits(t *testing.T) {
	const last = int64(0xFFFFFFFF / 90) // 47 721 858 ms, 13 h 15 min 21 s
	b, err := supTimeFile(last)
	if err != nil {
		t.Fatalf("the last time that fits: %v", err)
	}
	s, err := elementary.OpenSUP(bytes.NewReader(b))
	if err != nil {
		t.Fatal(err)
	}
	if blk, err := s.Next(); err != nil || blk.Timecode != last {
		t.Fatalf("read back at %d ms (%v), want %d", blk.Timecode, err, last)
	}
	for _, tc := range []int64{last + 1, 50_000_000, -1} {
		b, err := supTimeFile(tc)
		var fe *frameError
		if !errors.As(err, &fe) || !strings.Contains(err.Error(), "32 bits") {
			got := int64(-1)
			if len(b) >= 6 {
				got = int64(binary.BigEndian.Uint32(b[2:6]))
			}
			t.Errorf("block at %d ms: err = %v, PTS written %d (%d ms); want a refusal", tc, err, got, got/90)
		}
	}
}

// TestEditRefusesATrackAdded: an edit callback that adds a track, new or a copy of one there, is refused before
// anything is written: no block of the file belongs to it.
func TestEditRefusesATrackAdded(t *testing.T) {
	ctx := context.Background()
	edits := map[string]func(*mkv.Container){
		"new": func(c *mkv.Container) {
			c.Tracks = append(c.Tracks, mkv.Track{ID: 3, Type: mkv.AudioTrack, Codec: "A_OPUS"})
		},
		"copied": func(c *mkv.Container) { c.Tracks = append(c.Tracks, c.Tracks[1]) },
	}
	for name, edit := range edits {
		t.Run("EditMetadata/"+name, func(t *testing.T) {
			dir := t.TempDir()
			src := buildTestMKV(t, dir)
			dst := filepath.Join(dir, "out.mkv")
			err := EditMetadata(ctx, src, dst, edit)
			if err == nil || !strings.Contains(err.Error(), "added") || !strings.Contains(err.Error(), "AddTrack") {
				t.Fatalf("err = %v, want a refusal of the added track naming AddTrack", err)
			}
			if _, serr := os.Stat(dst); !os.IsNotExist(serr) {
				t.Fatalf("the refused edit left an output: stat err = %v", serr)
			}
		})
		t.Run("EditInPlace/"+name, func(t *testing.T) {
			src := buildTestMKV(t, t.TempDir())
			before := readAll(t, src)
			err := EditInPlace(ctx, src, edit)
			if err == nil || !strings.Contains(err.Error(), "added") || !strings.Contains(err.Error(), "AddTrack") {
				t.Fatalf("err = %v, want a refusal of the added track naming AddTrack", err)
			}
			if !bytes.Equal(before, readAll(t, src)) {
				t.Fatal("the refused edit changed the file")
			}
		})
	}
}
