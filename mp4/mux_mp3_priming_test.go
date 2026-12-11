package mp4

import (
	"bytes"
	"context"
	"encoding/binary"
	"os"
	"path/filepath"
	"testing"

	"github.com/gravity-zero/mkvgo/mkv"
)

// mp3File is a raw MP3 file of n frames (MPEG-1 layer 3, 44.1 kHz, 1152 samples and 417 bytes a frame); with a
// delay, it opens on the encoder's info frame, which states it.
func mp3File(n, delay, padding int) []byte {
	frame := func() []byte { return append([]byte{0xFF, 0xFB, 0x90, 0x00}, make([]byte, 413)...) }
	var out []byte
	if delay > 0 {
		f := frame()
		copy(f[36:], "Info")
		copy(f[44:], "LAME3.100")
		f[65], f[66], f[67] = byte(delay>>4), byte(delay<<4)|byte(padding>>8), byte(padding)
		out = f
	}
	for range n {
		out = append(out, frame()...)
	}
	return out
}

// TestMuxSkipsThePrimingARawMP3States: the samples an MP3 encoder says come ahead of the audio (its delay, plus the
// decoder's own 529) are skipped by the track's edit list; a file whose encoder states none gets no edit list.
func TestMuxSkipsThePrimingARawMP3States(t *testing.T) {
	for _, tc := range []struct {
		name       string
		delay      int
		media, seg uint32 // the edit: where the audio starts (samples), how long it plays (ms)
	}{
		{name: "stated", delay: 576, media: 1105, seg: 20*1152*1000/44100 - 1105*1000/44100},
		{name: "none"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			src, out := filepath.Join(dir, "a.mp3"), filepath.Join(dir, "out.mp4")
			if err := os.WriteFile(src, mp3File(20, tc.delay, 1404), 0o644); err != nil {
				t.Fatal(err)
			}
			if err := Mux(context.Background(), mkv.MuxOptions{OutputPath: out, Tracks: []mkv.TrackInput{{SourcePath: src}}}); err != nil {
				t.Fatal(err)
			}
			data, err := os.ReadFile(out)
			if err != nil {
				t.Fatal(err)
			}
			at := bytes.Index(data, []byte("elst"))
			if tc.media == 0 {
				if at >= 0 {
					t.Fatal("an edit list was written for a file that states no priming")
				}
				return
			}
			if at < 0 {
				t.Fatal("no edit list: the priming would play")
			}
			e := data[at+4:]
			if n, seg, media := binary.BigEndian.Uint32(e[4:]), binary.BigEndian.Uint32(e[8:]), binary.BigEndian.Uint32(e[12:]); n != 1 || media != tc.media || seg != tc.seg {
				t.Fatalf("%d edits, the first plays %d ms from sample %d; want one, %d ms from sample %d", n, seg, media, tc.seg, tc.media)
			}
		})
	}
}
