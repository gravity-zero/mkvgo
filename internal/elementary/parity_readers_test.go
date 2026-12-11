package elementary

import (
	"bytes"
	"errors"
	"io"
	"testing"

	"github.com/gravity-zero/mkvgo/internal/costguard"
)

// padded is a frame of n bytes opening on head.
func padded(n int, head ...byte) []byte { return append(head, make([]byte, n-len(head))...) }

func FuzzOpenAudioFrames(f *testing.F) {
	mp3 := padded(192, 0xFF, 0xFB, 0x54, 0xC4)
	dts := padded(1024, 0x7F, 0xFE, 0x80, 0x01, 0xFC, 0x3C, 0x3F, 0xF0, 0xB5, 0xE0, 0x01)
	hd := padded(64, 0x64, 0x58, 0x20, 0x25, 0, 0, 0x00, 0x07, 0xE0)
	thd := padded(116, 0xA0, 0x3A, 0xFF, 0xD8, 0xF8, 0x72, 0x6F, 0xBA, 0x00, 0x50, 0xA0, 0x01)
	f.Add(append(append([]byte{}, mp3...), mp3...))
	f.Add(append(append(append([]byte{}, dts...), hd...), dts...))
	f.Add(append(append([]byte{}, thd...), padded(40, 0x00, 0x14)...))
	f.Fuzz(func(t *testing.T, b []byte) {
		for _, format := range []string{"mpa", "dts", "mlp"} {
			fuzzOpenedFrames(t, b, format != "mlp", func(b []byte) (Stream, error) { return Open(format, bytes.NewReader(b), 0) })
		}
	})
}

// TestAudioFrameReadersCutTheirFrames: each reader hands out the frames of its seed, the DTS-HD extension with its core.
func TestAudioFrameReadersCutTheirFrames(t *testing.T) {
	mp3 := padded(192, 0xFF, 0xFB, 0x54, 0xC4)
	dts := padded(1024, 0x7F, 0xFE, 0x80, 0x01, 0xFC, 0x3C, 0x3F, 0xF0, 0xB5, 0xE0, 0x01)
	hd := padded(64, 0x64, 0x58, 0x20, 0x25, 0, 0, 0x00, 0x07, 0xE0)
	thd := padded(116, 0xA0, 0x3A, 0xFF, 0xD8, 0xF8, 0x72, 0x6F, 0xBA, 0x00, 0x50, 0xA0, 0x01)
	for _, c := range []struct {
		format string
		file   []byte
		sizes  []int
		times  []int64
		keys   []bool
	}{
		{"mpa", bytes.Repeat(mp3, 3), []int{192, 192, 192}, []int64{0, 24, 48}, []bool{true, true, true}},
		{"dts", append(append(append([]byte{}, dts...), hd...), dts...), []int{1088, 1024}, []int64{0, 11}, []bool{true, true}},
		{"mlp", append(append([]byte{}, thd...), padded(40, 0x00, 0x14)...), []int{116, 40}, []int64{0, 1}, []bool{true, false}},
	} {
		if got := SniffNamed(c.file, "x"); got != c.format {
			t.Errorf("%s: sniffed as %q", c.format, got)
		}
		s, err := Open(c.format, bytes.NewReader(c.file), 0)
		if err != nil {
			t.Fatalf("%s: %v", c.format, err)
		}
		for i := range c.sizes {
			b, err := s.Next()
			if err != nil || len(b.Data) != c.sizes[i] || b.Timecode != c.times[i] || b.Keyframe != c.keys[i] {
				t.Fatalf("%s frame %d: %d bytes at %d ms, key %v, err %v; want %d bytes at %d ms, key %v", c.format, i, len(b.Data), b.Timecode, b.Keyframe, err, c.sizes[i], c.times[i], c.keys[i])
			}
		}
		// a file cut inside its last frame is told so
		s, _ = Open(c.format, bytes.NewReader(c.file[:len(c.file)-5]), 0)
		var last error
		for last == nil {
			_, last = s.Next()
		}
		if !errors.Is(last, ErrTruncated) {
			t.Errorf("%s cut short: %v, want ErrTruncated", c.format, last)
		}
	}
}

// TestOggTheoraFramesAreTimedByTheirGranule: a frame a packet, the keyframe told by the packet, the time by the granule.
func TestOggTheoraFramesAreTimedByTheirGranule(t *testing.T) {
	ident := append([]byte("\x80theora\x03\x02\x01"), make([]byte, 32)...)
	ident[16], ident[19], ident[25], ident[29], ident[41] = 64, 48, 25, 1, 6<<5
	file := oggFile(onePerPage([][]byte{ident, []byte("\x81theora"), []byte("\x82theora"), {0x00, 1}, {0x40, 2}, {0x40}}, []int64{0, 0, 0, 1 << 6, 1<<6 | 1, 1<<6 | 3})...)
	s, err := OpenOgg(bytes.NewReader(file))
	if err != nil {
		t.Fatal(err)
	}
	if tr := s.Track(); tr.Codec != "V_THEORA" || *tr.Width != 64 || *tr.Height != 48 || tr.DefaultDurationNs != 40_000_000 {
		t.Fatalf("track %q %dx%d, %d ns a frame", tr.Codec, *tr.Width, *tr.Height, tr.DefaultDurationNs)
	}
	for i, want := range []struct {
		tc  int64
		key bool
	}{{0, true}, {40, false}, {120, false}} { // the third frame's granule leaves a frame out
		b, err := s.Next()
		if err != nil || b.Timecode != want.tc || b.Keyframe != want.key {
			t.Fatalf("frame %d: at %d ms, key %v, err %v; want %d ms, key %v", i, b.Timecode, b.Keyframe, err, want.tc, want.key)
		}
	}
}

// mpvTestStream is an MPEG-2 sequence at 25 frames a second: a sequence header and its extension, then a picture of
// each coding type given (1 I, 2 P, 3 B), a slice each.
func mpvTestStream(kinds ...byte) []byte {
	out := []byte{0, 0, 1, 0xB3, 0x04, 0x00, 0x30, 0x23, 0xFF, 0xFF, 0xE0, 0x18, 0, 0, 1, 0xB5, 0x14, 0x8A, 0x00, 0x01, 0x00, 0x00}
	for i, k := range kinds {
		if k == 1 && i > 0 {
			out = append(out, 0, 0, 1, 0xB8, 0x00, 0x08, 0x00, 0x40)
		}
		out = append(out, 0, 0, 1, 0x00, 0x00, k<<3, 0xFF, 0xF8, 0, 0, 1, 0xB5, 0x8F, 0xFF, 0xF3, 0x41, 0x80, 0, 0, 1, 0x01, 0x1B, byte(i))
	}
	return out
}

// TestMPEGVideoShowsBPicturesAheadOfThePictureTheyFollow: frames come in the order of the file, timed in the order shown.
func TestMPEGVideoShowsBPicturesAheadOfThePictureTheyFollow(t *testing.T) {
	file := mpvTestStream(1, 2, 3, 3, 1, 3)
	if got := SniffNamed(file, "x"); got != "mpv" {
		t.Fatalf("sniffed as %q", got)
	}
	s, err := Open("mpv", bytes.NewReader(file), 0)
	if err != nil {
		t.Fatal(err)
	}
	if tr := s.Track(); tr.Codec != "V_MPEG2" || *tr.Width != 64 || *tr.Height != 48 || tr.DefaultDurationNs != 40_000_000 {
		t.Fatalf("track %q %dx%d, %d ns a frame", tr.Codec, *tr.Width, *tr.Height, tr.DefaultDurationNs)
	}
	var total int
	for i, want := range []struct {
		tc  int64
		key bool
	}{{0, true}, {120, false}, {40, false}, {80, false}, {200, true}, {160, false}} {
		b, err := s.Next()
		if err != nil || b.Timecode != want.tc || b.Keyframe != want.key {
			t.Fatalf("frame %d: at %d ms, key %v, err %v; want %d ms, key %v", i, b.Timecode, b.Keyframe, err, want.tc, want.key)
		}
		total += len(b.Data)
	}
	if _, err := s.Next(); err != io.EOF || total != len(file) {
		t.Fatalf("end: %v, %d bytes handed out of %d", err, total, len(file))
	}
}

func FuzzOpenMPV(f *testing.F) {
	f.Add(mpvTestStream(1, 2, 3, 3, 1, 3))
	f.Add(mpvTestStream(3, 3, 2))
	f.Fuzz(func(t *testing.T, b []byte) {
		costguard.Fuzz(t, len(b), func() {
			s, err := Open("mpv", bytes.NewReader(b), 0)
			if err != nil {
				return
			}
			var total int
			for range 1 << 16 {
				blk, err := s.Next()
				if err != nil {
					break
				}
				if total += len(blk.Data); len(blk.Data) == 0 || blk.Timecode < 0 || total > len(b) {
					t.Fatalf("frame of %d bytes at %d ms, %d bytes handed out of %d", len(blk.Data), blk.Timecode, total, len(b))
				}
			}
		})
	})
}

// mp3InfoFrame is the frame an encoder opens an MP3 file on: no audio, its index, and the samples it added ahead of
// the audio (delay) and after it (padding).
func mp3InfoFrame(version string, delay, padding int) []byte {
	f := padded(192, 0xFF, 0xFB, 0x54, 0xC4) // MPEG-1 layer 3, 48 kHz, mono: 17 bytes of side information
	at := 4 + 17
	at += copy(f[at:], "Info\x00\x00\x00\x0F")
	at += 4 + 4 + 100 + 4 // frames, bytes, table of contents, quality
	copy(f[at:], version)
	f[at+21], f[at+22], f[at+23] = byte(delay>>4), byte(delay<<4)|byte(padding>>8), byte(padding)
	return f
}

// TestMP3EncoderPaddingIsCarried: the samples the encoder's opening frame says it added after the audio are the
// DiscardPadding of the last blocks; the ones ahead of the audio are left to play, the track stating no CodecDelay.
func TestMP3EncoderPaddingIsCarried(t *testing.T) {
	frame := padded(192, 0xFF, 0xFB, 0x54, 0xC4)
	ns := func(samples int64) int64 { return (samples*1_000_000_000 + 24000) / 48000 }
	for _, c := range []struct {
		name           string
		info           []byte
		last, lastButI int64 // samples the last block and the one before it leave out
	}{
		{"an encoder's tag", mp3InfoFrame("LAME3.100", 576, 1404), 875, 0},
		{"padding past one frame", mp3InfoFrame("Lavc61.19", 576, 2000), 1152, 2000 - 529 - 1152},
		{"padding the decoder's own delay covers", mp3InfoFrame("LAME3.100", 576, 300), 0, 0},
		{"no encoder named", mp3InfoFrame("\x00\x00\x00\x00\x00\x00\x00\x00\x00", 576, 1404), 0, 0},
	} {
		file := append(append([]byte{}, c.info...), bytes.Repeat(frame, 4)...)
		s, err := Open("mpa", bytes.NewReader(file), 0)
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		if got := s.Track().CodecDelay; got != 0 {
			t.Errorf("%s: CodecDelay %d ns, want none", c.name, got)
		}
		var blocks []int64
		for {
			b, err := s.Next()
			if err != nil {
				break
			}
			blocks = append(blocks, b.DiscardPaddingNs)
		}
		want := []int64{0, 0, ns(c.lastButI), ns(c.last)}
		if len(blocks) != 4 || blocks[0] != 0 || blocks[1] != 0 || blocks[2] != want[2] || blocks[3] != want[3] {
			t.Errorf("%s: DiscardPadding of the blocks %v, want %v", c.name, blocks, want)
		}
	}
}
