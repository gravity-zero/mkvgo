package ops

import (
	"bytes"
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/gravity-zero/mkvgo/internal/elementary"
	"github.com/gravity-zero/mkvgo/mkv"
)

// demuxBlocks writes a Matroska of track (ID 1) and blocks, ten a cluster, demuxes it, and opens the file the track
// went to, named by ext, with open.
func demuxBlocks(t *testing.T, track mkv.Track, blocks []mkv.Block, ext string, open func(io.Reader) (elementary.Stream, error)) elementary.Stream {
	t.Helper()
	var sets [][]mkv.Block
	for i := 0; i < len(blocks); i += 10 {
		sets = append(sets, blocks[i:min(i+10, len(blocks))])
	}
	src := buildMultiClusterMKV(t, t.TempDir(), "src.mkv", []mkv.Track{track}, sets, blocks[len(blocks)-1].Timecode+1)
	f, err := os.Open(filepath.Join(demuxTo(t, src, false), "1."+ext))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { f.Close() })
	s, err := open(f)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// readStream reads s to its end, which must be a clean one.
func readStream(t *testing.T, s elementary.Stream) []mkv.Block {
	t.Helper()
	var out []mkv.Block
	for {
		b, err := s.Next()
		if errors.Is(err, io.EOF) {
			return out
		}
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, b)
	}
}

// sameAudio reports whether got states the rate, channels and bit depth want does.
func sameAudio(got, want mkv.Track) bool {
	eqF := got.SampleRate != nil && want.SampleRate != nil && *got.SampleRate == *want.SampleRate
	eqC := got.Channels != nil && want.Channels != nil && *got.Channels == *want.Channels
	eqB := (got.BitDepth == nil && want.BitDepth == nil) || (got.BitDepth != nil && want.BitDepth != nil && *got.BitDepth == *want.BitDepth)
	return eqF && eqC && eqB
}

// TestElementaryADTSRoundTrip: an AAC track demuxed to ADTS reads back as the same track and the same frames, timed
// at their sample positions.
func TestElementaryADTSRoundTrip(t *testing.T) {
	for _, c := range []struct {
		asc  []byte
		rate float64
		ch   uint8
	}{
		{[]byte{0x11, 0x90}, 48000, 2}, // LC
		{[]byte{0x12, 0x08}, 44100, 1}, // LC, mono
		{[]byte{0x09, 0x90}, 48000, 2}, // Main
		{[]byte{0x11, 0xB8}, 48000, 8}, // channel configuration 7: 7.1
		{[]byte{0x13, 0x88}, 22050, 1}, // LC, 22.05 kHz
	} {
		tr := mkv.Track{ID: 1, Type: mkv.AudioTrack, Codec: "aac", CodecPrivate: c.asc, SampleRate: f64(c.rate), Channels: u8(c.ch)}
		var blocks []mkv.Block
		for i := range 37 {
			tc := (int64(i)*1024*2000 + int64(c.rate)) / (2 * int64(c.rate))
			blocks = append(blocks, mkv.Block{TrackNumber: 1, Timecode: tc, Keyframe: true, Data: bytes.Repeat([]byte{byte(i + 1)}, 50+i*13)})
		}
		s := demuxBlocks(t, tr, blocks, "aac", elementary.OpenADTS)
		got := s.Track()
		if got.Codec != "aac" || !bytes.Equal(got.CodecPrivate, tr.CodecPrivate) || !sameAudio(got, tr) || got.Type != mkv.AudioTrack {
			t.Errorf("% x: track %s % x %v Hz %v ch", c.asc, got.Codec, got.CodecPrivate, *got.SampleRate, *got.Channels)
		}
		frames := readStream(t, s)
		if len(frames) != len(blocks) {
			t.Fatalf("% x: %d frames, want %d", c.asc, len(frames), len(blocks))
		}
		for i, f := range frames {
			if !bytes.Equal(f.Data, blocks[i].Data) || f.Keyframe != blocks[i].Keyframe || f.Timecode != blocks[i].Timecode {
				t.Errorf("% x: frame %d: tc %d (want %d), %d bytes (want %d)", c.asc, i, f.Timecode, blocks[i].Timecode, len(f.Data), len(blocks[i].Data))
			}
		}
	}
}

// TestElementaryIVFRoundTrip: a VP8 or VP9 track demuxed to IVF reads back as the same track, frames, keyframes and
// timestamps.
func TestElementaryIVFRoundTrip(t *testing.T) {
	for _, c := range []struct {
		codec      string
		key, inter byte
	}{{"vp8", 0x10, 0x11}, {"vp9", 0x82, 0x86}} {
		tr := mkv.Track{ID: 1, Type: mkv.VideoTrack, Codec: c.codec, Width: u32(1280), Height: u32(720)}
		var blocks []mkv.Block
		for i := range 31 {
			first := c.inter
			if i%12 == 0 {
				first = c.key
			}
			data := append([]byte{first}, bytes.Repeat([]byte{byte(i)}, 20+i*7)...)
			blocks = append(blocks, mkv.Block{TrackNumber: 1, Timecode: int64(i)*1001/30 + int64(i%2), Keyframe: i%12 == 0, Data: data})
		}
		s := demuxBlocks(t, tr, blocks, "ivf", elementary.OpenIVF)
		got := s.Track()
		if got.Codec != c.codec || got.CodecPrivate != nil || got.Type != mkv.VideoTrack || got.Width == nil || *got.Width != 1280 || got.Height == nil || *got.Height != 720 {
			t.Errorf("%s: track %+v", c.codec, got)
		}
		frames := readStream(t, s)
		if len(frames) != len(blocks) {
			t.Fatalf("%s: %d frames, want %d", c.codec, len(frames), len(blocks))
		}
		for i, f := range frames {
			if !bytes.Equal(f.Data, blocks[i].Data) || f.Keyframe != blocks[i].Keyframe || f.Timecode != blocks[i].Timecode {
				t.Errorf("%s: frame %d: tc %d (want %d) key %v", c.codec, i, f.Timecode, blocks[i].Timecode, f.Keyframe)
			}
		}
	}
}

// TestElementaryWAVRoundTrip: a PCM track demuxed to WAV reads back as the same samples and description, in blocks of
// its own timed at their sample positions; big-endian integers come back little-endian, the one order WAV has.
func TestElementaryWAVRoundTrip(t *testing.T) {
	for _, c := range []struct {
		codec, want string
		ch, bits    uint8
	}{
		{"pcm", "pcm", 2, 16},
		{"A_PCM/INT/LIT", "pcm", 1, 8},
		{"pcm", "pcm", 6, 24},
		{"A_PCM/FLOAT/IEEE", "A_PCM/FLOAT/IEEE", 2, 32},
		{"A_PCM/FLOAT/IEEE", "A_PCM/FLOAT/IEEE", 3, 64},
		{"A_PCM/INT/BIG", "pcm", 2, 24},
	} {
		const rate = 48000
		tr := mkv.Track{ID: 1, Type: mkv.AudioTrack, Codec: c.codec, SampleRate: f64(rate), Channels: u8(c.ch), BitDepth: u8(c.bits)}
		width := int(c.bits / 8)
		align := int(c.ch) * width
		var blocks []mkv.Block
		var want []byte
		for i := range 37 { // 10 ms each
			data := make([]byte, 480*align)
			for j := range data {
				data[j] = byte(i*31 + j*7)
			}
			blocks = append(blocks, mkv.Block{TrackNumber: 1, Timecode: int64(i) * 10, Keyframe: true, Data: data})
			for k := 0; k < len(data); k += width {
				for j := range width {
					if c.codec == "A_PCM/INT/BIG" {
						want = append(want, data[k+width-1-j])
					} else {
						want = append(want, data[k+j])
					}
				}
			}
		}
		s := demuxBlocks(t, tr, blocks, "wav", elementary.OpenWAV)
		got := s.Track()
		if got.Codec != c.want || !sameAudio(got, tr) || got.Type != mkv.AudioTrack || got.CodecPrivate != nil {
			t.Errorf("%s %d bits: track %s %v Hz %v ch %v bits", c.codec, c.bits, got.Codec, *got.SampleRate, *got.Channels, *got.BitDepth)
		}
		frames := readStream(t, s)
		var pcm []byte
		var pos int64
		for i, f := range frames {
			if wantTC := (pos*2000 + rate) / (2 * rate); f.Timecode != wantTC || !f.Keyframe {
				t.Errorf("%s %d bits: block %d at %d ms, want %d", c.codec, c.bits, i, f.Timecode, wantTC)
			}
			pcm = append(pcm, f.Data...)
			pos += int64(len(f.Data) / align)
		}
		if !bytes.Equal(pcm, want) {
			t.Errorf("%s %d bits: %d bytes of samples read back, want %d, or not the same", c.codec, c.bits, len(pcm), len(want))
		}
	}
}
