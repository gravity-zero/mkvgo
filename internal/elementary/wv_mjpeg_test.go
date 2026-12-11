package elementary

import (
	"bytes"
	"encoding/binary"
	"errors"
	"io"
	"testing"

	"github.com/gravity-zero/mkvgo/internal/costguard"
)

// wvBlock is a WavPack block of version 0x410 at 44.1 kHz: its header, then body.
func wvBlock(index, samples, flags uint32, body ...byte) []byte {
	h := make([]byte, 32, 32+len(body))
	copy(h, "wvpk")
	binary.LittleEndian.PutUint32(h[4:], uint32(24+len(body)))
	binary.LittleEndian.PutUint16(h[8:], 0x410)
	binary.LittleEndian.PutUint32(h[16:], index)
	binary.LittleEndian.PutUint32(h[20:], samples)
	binary.LittleEndian.PutUint32(h[24:], flags|9<<23|1)
	binary.LittleEndian.PutUint32(h[28:], 0xC0FFEE00+index)
	return append(h, body...)
}

// TestWavPackFramesAreStoredAsMatroskaStoresThem: a frame of one block drops its size, a frame of several keeps each;
// a block without samples is passed over, the last frame says how long it lasts.
func TestWavPackFramesAreStoredAsMatroskaStoresThem(t *testing.T) {
	var file []byte
	file = append(file, wvBlock(0, 0, wvSingle, 9, 9)...)                // metadata alone
	file = append(file, wvBlock(0, 22050, wvInitial, 1, 2, 3)...)        // front pair
	file = append(file, wvBlock(0, 22050, wvMono, 4)...)                 // centre
	file = append(file, wvBlock(0, 22050, wvFinal, 5, 6)...)             // rear pair
	file = append(file, wvBlock(22050, 22050, wvInitial, 7)...)          //
	file = append(file, wvBlock(22050, 22050, wvMono, 8)...)             //
	file = append(file, wvBlock(22050, 22050, wvFinal, 9)...)            //
	file = append(file, wvBlock(44100, 100, wvInitial|wvFinal, 0xAA)...) // a frame of one block, shorter
	if got := SniffNamed(file, "x"); got != "wv" {
		t.Fatalf("sniffed as %q", got)
	}
	s, err := Open("wv", bytes.NewReader(file), 0)
	if err != nil {
		t.Fatal(err)
	}
	tr := s.Track()
	if tr.Codec != "A_WAVPACK4" || !bytes.Equal(tr.CodecPrivate, []byte{0x10, 0x04}) || *tr.SampleRate != 44100 || *tr.Channels != 5 || tr.DefaultDurationNs != 500_000_000 {
		t.Fatalf("track %q % x, %v Hz, %d channels, %d ns a frame", tr.Codec, tr.CodecPrivate, *tr.SampleRate, *tr.Channels, tr.DefaultDurationNs)
	}
	le := func(v uint32) []byte { return binary.LittleEndian.AppendUint32(nil, v) }
	flags := func(f uint32) []byte { return le(f | 9<<23 | 1) }
	first := bytes.Join([][]byte{le(22050),
		flags(wvInitial), le(0xC0FFEE00), le(3), {1, 2, 3},
		flags(wvMono), le(0xC0FFEE00), le(1), {4},
		flags(wvFinal), le(0xC0FFEE00), le(2), {5, 6}}, nil)
	b, err := s.Next()
	if err != nil || !bytes.Equal(b.Data, first) || b.Timecode != 0 || b.Duration != 0 || !b.Keyframe {
		t.Fatalf("first frame: % x at %d ms, err %v; want % x", b.Data, b.Timecode, err, first)
	}
	if b, err = s.Next(); err != nil || b.Timecode != 500 {
		t.Fatalf("second frame at %d ms, err %v", b.Timecode, err)
	}
	last := bytes.Join([][]byte{le(100), flags(wvInitial | wvFinal), le(0xC0FFEE00 + 44100), {0xAA}}, nil)
	if b, err = s.Next(); err != nil || !bytes.Equal(b.Data, last) || b.Timecode != 1000 || b.Duration != 2 {
		t.Fatalf("last frame: % x at %d ms for %d ms, err %v; want % x", b.Data, b.Timecode, b.Duration, err, last)
	}
	if _, err = s.Next(); err != io.EOF {
		t.Fatalf("end: %v", err)
	}
}

// TestWavPackHybridIsReadAsItsLossyStream: a hybrid file without its correction is a whole lossy stream, read as
// any other; the stream says it is hybrid, for a caller that looks for the correction file.
func TestWavPackHybridIsReadAsItsLossyStream(t *testing.T) {
	s, err := Open("wv", bytes.NewReader(wvBlock(0, 100, wvSingle|wvHybrid, 1)), 0)
	if err != nil {
		t.Fatal(err)
	}
	b, err := s.Next()
	if err != nil || len(b.Data) != 13 || binary.LittleEndian.Uint32(b.Data[4:])&wvHybrid == 0 {
		t.Fatalf("block % x, err %v; want the hybrid block as stored", b.Data, err)
	}
	if h, ok := s.(interface{ Hybrid() bool }); !ok || !h.Hybrid() {
		t.Fatal("the stream does not say it is hybrid")
	}
	plain, _ := Open("wv", bytes.NewReader(wvBlock(0, 100, wvSingle, 1)), 0)
	if plain.(interface{ Hybrid() bool }).Hybrid() {
		t.Fatal("a lossless stream says it is hybrid")
	}
}

func FuzzOpenWV(f *testing.F) {
	f.Add(append(wvBlock(0, 22050, wvInitial, 1, 2, 3), wvBlock(0, 22050, wvFinal, 5, 6)...))
	f.Add(wvBlock(0, 100, wvSingle|wvHybrid, 1))
	f.Add(append(wvBlock(0, 0, wvSingle, 0x27, 2, 0x44, 0xAC, 0, 0), wvBlock(0, 100, wvSingle|15<<23, 0x27, 2, 0x44, 0xAC, 0, 0)...))
	f.Fuzz(func(t *testing.T, b []byte) {
		fuzzOpened(t, b, func(b []byte) (Stream, error) { return Open("wv", bytes.NewReader(b), 0) })
	})
}

// jpegImage is a JPEG of the size given: a frame header, extra segments, then a scan of the coded bytes given.
func jpegImage(w, h int, scan []byte, segments ...[]byte) []byte {
	seg := func(marker byte, body []byte) []byte {
		return append([]byte{0xFF, marker, byte((len(body) + 2) >> 8), byte(len(body) + 2)}, body...)
	}
	out := []byte{0xFF, 0xD8}
	for _, s := range segments {
		out = append(out, s...)
	}
	out = append(out, seg(0xC0, []byte{8, byte(h >> 8), byte(h), byte(w >> 8), byte(w), 1, 1, 0x11, 0})...)
	out = append(out, seg(0xDA, []byte{1, 1, 0, 0, 63, 0})...)
	out = append(out, scan...)
	return append(out, 0xFF, 0xD9)
}

// TestMJPEGFollowsEachImageBySegmentLength: an image embedded in a segment of another (an EXIF thumbnail), a coded
// 0xFF and a restart marker inside a scan do not cut the image; fill bytes between two images are passed over.
func TestMJPEGFollowsEachImageBySegmentLength(t *testing.T) {
	thumb := jpegImage(8, 8, []byte{1, 2, 3})
	exif := append([]byte{0xFF, 0xE1, byte((len(thumb) + 8) >> 8), byte(len(thumb) + 8)}, append([]byte("Exif\x00\x00"), thumb...)...)
	first := jpegImage(64, 48, []byte{0x12, 0xFF, 0x00, 0x34, 0xFF, 0xD3, 0x56, 0xFF, 0xFF, 0x00}, exif)
	second := jpegImage(64, 48, []byte{0x99})
	file := bytes.Join([][]byte{first, {0xFF, 0x00, 0x00}, second}, nil)
	if got := SniffNamed(file, "x"); got != "mjpeg" {
		t.Fatalf("sniffed as %q", got)
	}
	if _, err := Open("mjpeg", bytes.NewReader(file), 0); !errors.Is(err, ErrNoFrameRate) {
		t.Fatalf("without a frame rate: %v, want ErrNoFrameRate", err)
	}
	s, err := Open("mjpeg", bytes.NewReader(file), 25)
	if err != nil {
		t.Fatal(err)
	}
	if tr := s.Track(); tr.Codec != "V_MJPEG" || *tr.Width != 64 || *tr.Height != 48 || tr.DefaultDurationNs != 40_000_000 {
		t.Fatalf("track %q %dx%d, %d ns a frame", tr.Codec, *tr.Width, *tr.Height, tr.DefaultDurationNs)
	}
	for i, want := range [][]byte{first, second} {
		b, err := s.Next()
		if err != nil || !bytes.Equal(b.Data, want) || b.Timecode != int64(i)*40 || !b.Keyframe {
			t.Fatalf("image %d: %d bytes at %d ms, err %v; want %d bytes", i, len(b.Data), b.Timecode, err, len(want))
		}
	}
	if _, err := s.Next(); err != io.EOF {
		t.Fatalf("end: %v", err)
	}
	s, _ = Open("mjpeg", bytes.NewReader(file[:len(file)-3]), 25)
	s.Next()
	if _, err := s.Next(); !errors.Is(err, ErrTruncated) {
		t.Fatalf("cut short: %v, want ErrTruncated", err)
	}
}

func FuzzOpenMJPEG(f *testing.F) {
	thumb := jpegImage(8, 8, []byte{1, 2, 3})
	exif := append([]byte{0xFF, 0xE1, byte((len(thumb) + 8) >> 8), byte(len(thumb) + 8)}, append([]byte("Exif\x00\x00"), thumb...)...)
	f.Add(append(jpegImage(64, 48, []byte{0x12, 0xFF, 0x00, 0xFF, 0xD3}, exif), jpegImage(64, 48, []byte{9})...))
	f.Fuzz(func(t *testing.T, b []byte) {
		costguard.Fuzz(t, len(b), func() {
			s, err := Open("mjpeg", bytes.NewReader(b), 25)
			if err != nil {
				return
			}
			var total int
			for range 1 << 16 {
				blk, err := s.Next()
				if err != nil {
					break
				}
				if total += len(blk.Data); len(blk.Data) == 0 || !blk.Keyframe || total > len(b) {
					t.Fatalf("image of %d bytes, %d handed out of %d", len(blk.Data), total, len(b))
				}
			}
		})
	})
}
