package elementary

import (
	"bytes"
	"encoding/binary"
	"errors"
	"io"
	"strings"
	"testing"

	"github.com/gravity-zero/mkvgo/mkv"
)

// wavFmt is a fmt chunk body: tag, channels, rate, bits; ext adds the extensible tail with sub as its sub-format.
func wavFmt(tag uint16, channels uint16, rate uint32, bits uint16, ext bool, sub uint16) []byte {
	width := uint32(bits+7) / 8
	b := binary.LittleEndian.AppendUint16(nil, tag)
	b = binary.LittleEndian.AppendUint16(b, channels)
	b = binary.LittleEndian.AppendUint32(b, rate)
	b = binary.LittleEndian.AppendUint32(b, rate*uint32(channels)*width)
	b = binary.LittleEndian.AppendUint16(b, channels*uint16(width))
	b = binary.LittleEndian.AppendUint16(b, bits)
	if ext {
		b = binary.LittleEndian.AppendUint16(b, 22)
		b = binary.LittleEndian.AppendUint16(b, bits)
		b = binary.LittleEndian.AppendUint32(b, 3)
		b = binary.LittleEndian.AppendUint16(b, sub)
		b = append(b, 0x00, 0x00, 0x00, 0x00, 0x10, 0x00, 0x80, 0x00, 0x00, 0xAA, 0x00, 0x38, 0x9B, 0x71)
	}
	return b
}

// riffChunk is a chunk: its id, size and body, and the pad byte an odd size takes.
func riffChunk(id string, body []byte) []byte {
	b := binary.LittleEndian.AppendUint32([]byte(id), uint32(len(body)))
	b = append(b, body...)
	if len(body)%2 == 1 {
		b = append(b, 0)
	}
	return b
}

// wavFile is a RIFF WAVE of the chunks given.
func wavFile(chunks ...[]byte) []byte {
	var body []byte
	for _, c := range chunks {
		body = append(body, c...)
	}
	b := binary.LittleEndian.AppendUint32([]byte("RIFF"), uint32(4+len(body)))
	return append(append(b, "WAVE"...), body...)
}

// pcmBytes is n bytes counting up from 0.
func pcmBytes(n int) []byte {
	p := make([]byte, n)
	for i := range p {
		p[i] = byte(i * 7)
	}
	return p
}

// concatData joins the frames' payloads.
func concatData(bs []mkv.Block) []byte {
	var out []byte
	for _, b := range bs {
		out = append(out, b.Data...)
	}
	return out
}

// TestWAVBlocks: the samples come in blocks of a fixed number of sample frames, an exact number of nanoseconds, the
// last one shorter, each timed from its first sample's exact position; extra chunks (one odd-sized) are skipped.
func TestWAVBlocks(t *testing.T) {
	const rate = 44100
	align := 2 * 2
	pcm := pcmBytes(align * 3000) // 3000 sample frames: 882, 882, 882, 354
	file := wavFile(riffChunk("fmt ", wavFmt(1, 2, rate, 16, false, 0)), riffChunk("LIST", []byte("odd")), riffChunk("junk", make([]byte, 6)), riffChunk("data", pcm), riffChunk("LIST", []byte("after")))
	if Sniff(file) != "wav" {
		t.Fatal("not sniffed")
	}
	s, err := OpenWAV(bytes.NewReader(file))
	if err != nil {
		t.Fatal(err)
	}
	tr := s.Track()
	if tr.ID != 1 || tr.Type != mkv.AudioTrack || tr.Codec != "pcm" || *tr.SampleRate != rate || *tr.Channels != 2 || *tr.BitDepth != 16 || tr.DefaultDurationNs != 20_000_000 {
		t.Fatalf("track %+v", tr)
	}
	got, err := readAllFrames(t, s)
	if err != io.EOF || len(got) != 4 || !bytes.Equal(concatData(got), pcm) {
		t.Fatalf("%d frames, %v", len(got), err)
	}
	for i, b := range got {
		if b.Timecode != int64(i)*20 || !b.Keyframe || len(b.Data) != []int{882, 882, 882, 354}[i]*align {
			t.Errorf("frame %d: tc %d, %d bytes", i, b.Timecode, len(b.Data))
		}
	}
}

// TestWAVFormats: float, extensible integer and extensible float give the codecs the demux writes them from.
func TestWAVFormats(t *testing.T) {
	for name, c := range map[string]struct {
		fmt   []byte
		codec string
		bits  uint8
		ch    uint8
	}{
		"float":          {wavFmt(3, 2, 48000, 32, false, 0), "A_PCM/FLOAT/IEEE", 32, 2},
		"double":         {wavFmt(3, 1, 48000, 64, false, 0), "A_PCM/FLOAT/IEEE", 64, 1},
		"extensible int": {wavFmt(0xFFFE, 6, 48000, 24, true, 1), "pcm", 24, 6},
		"extensible flt": {wavFmt(0xFFFE, 6, 48000, 32, true, 3), "A_PCM/FLOAT/IEEE", 32, 6},
		"8 bit":          {wavFmt(1, 1, 8000, 8, false, 0), "pcm", 8, 1},
	} {
		s, err := OpenWAV(bytes.NewReader(wavFile(riffChunk("fmt ", c.fmt), riffChunk("data", pcmBytes(int(c.bits)/8*int(c.ch)*10)))))
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		tr := s.Track()
		if tr.Codec != c.codec || *tr.BitDepth != c.bits || *tr.Channels != c.ch {
			t.Errorf("%s: %s %d bits %d channels", name, tr.Codec, *tr.BitDepth, *tr.Channels)
		}
		if got, err := readAllFrames(t, s); len(got) != 1 || err != io.EOF || len(got[0].Data) != int(c.bits)/8*int(c.ch)*10 {
			t.Errorf("%s: %d frames, %v", name, len(got), err)
		}
	}
}

// TestWAVStreamedSizes: a data size of 0 or 0xFFFFFFFF (a writer that could not seek back), or RF64, reads to the end.
func TestWAVStreamedSizes(t *testing.T) {
	pcm := pcmBytes(4 * 1000)
	fmtc := riffChunk("fmt ", wavFmt(1, 2, 48000, 16, false, 0))
	for _, size := range []uint32{0, 0xFFFFFFFF} {
		file := wavFile(fmtc, binary.LittleEndian.AppendUint32([]byte("data"), size))
		file = append(file, pcm...)
		s, err := OpenWAV(bytes.NewReader(file))
		if err != nil {
			t.Fatal(err)
		}
		if got, err := readAllFrames(t, s); err != io.EOF || !bytes.Equal(concatData(got), pcm) {
			t.Errorf("size %#x: %d frames, %v", size, len(got), err)
		}
	}
	ds64 := make([]byte, 28)
	binary.LittleEndian.PutUint64(ds64[8:], uint64(len(pcm)-8)) // the data size: the trailing 8 bytes are another chunk's
	rf := append([]byte("RF64\xff\xff\xff\xffWAVE"), riffChunk("ds64", ds64)...)
	rf = append(append(append(rf, fmtc...), "data\xff\xff\xff\xff"...), pcm...)
	s, err := OpenWAV(bytes.NewReader(rf))
	if err != nil {
		t.Fatal(err)
	}
	if got, err := readAllFrames(t, s); err != io.EOF || !bytes.Equal(concatData(got), pcm[:len(pcm)-8]) {
		t.Errorf("rf64: %d bytes, %v", len(concatData(got)), err)
	}
}

// TestWAVTruncated: a data chunk shorter than it says, or ending inside a sample frame, delivers the whole sample
// frames, then ErrTruncated.
func TestWAVTruncated(t *testing.T) {
	pcm := pcmBytes(4 * 100)
	full := wavFile(riffChunk("fmt ", wavFmt(1, 2, 48000, 16, false, 0)), riffChunk("data", pcm))
	for _, c := range []struct {
		file []byte
		want int
	}{
		{full[:len(full)-40], 4 * 90},
		{full[:len(full)-41], 4 * 89},
		{append(wavFile(riffChunk("fmt ", wavFmt(1, 2, 48000, 16, false, 0)), []byte("data\x00\x00\x00\x00")), pcm[:4*50+3]...), 4 * 50},
	} {
		s, err := OpenWAV(bytes.NewReader(c.file))
		if err != nil {
			t.Fatal(err)
		}
		got, err := readAllFrames(t, s)
		if !errors.Is(err, ErrTruncated) || !bytes.Equal(concatData(got), pcm[:c.want]) {
			t.Errorf("%d bytes delivered, want %d; %v", len(concatData(got)), c.want, err)
		}
	}
}

// TestWAVRefusals: what is not WAV, or not PCM, or not describable as a Matroska PCM track, is refused saying so.
func TestWAVRefusals(t *testing.T) {
	fmtc := riffChunk("fmt ", wavFmt(1, 2, 48000, 16, false, 0))
	odd := wavFmt(1, 2, 48000, 12, false, 0)
	for name, c := range map[string]struct {
		file []byte
		want string
	}{
		"not riff":       {[]byte("hello there, not a wave"), "not a WAV"},
		"avi":            {append([]byte("RIFF\x00\x00\x00\x00AVI "), fmtc...), "not a WAV"},
		"no fmt":         {wavFile(riffChunk("data", pcmBytes(8))), "fmt"},
		"no data":        {wavFile(fmtc), "no data chunk"},
		"mp3 in wav":     {wavFile(riffChunk("fmt ", wavFmt(0x55, 2, 48000, 16, false, 0)), riffChunk("data", pcmBytes(8))), "PCM"},
		"12 bit":         {wavFile(riffChunk("fmt ", odd), riffChunk("data", pcmBytes(8))), "12-bit"},
		"float 24":       {wavFile(riffChunk("fmt ", wavFmt(3, 2, 48000, 24, false, 0)), riffChunk("data", pcmBytes(8))), "float"},
		"zero channels":  {wavFile(riffChunk("fmt ", wavFmt(1, 0, 48000, 16, false, 0)), riffChunk("data", pcmBytes(8))), "channels"},
		"zero rate":      {wavFile(riffChunk("fmt ", wavFmt(1, 2, 0, 16, false, 0)), riffChunk("data", pcmBytes(8))), "rate"},
		"huge fmt":       {wavFile(binary.LittleEndian.AppendUint32([]byte("fmt "), 0x7FFFFFFF)), "fmt"},
		"bad sub-format": {wavFile(riffChunk("fmt ", wavFmt(0xFFFE, 2, 48000, 16, true, 2)), riffChunk("data", pcmBytes(8))), "PCM"},
	} {
		if _, err := OpenWAV(bytes.NewReader(c.file)); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// TestPCMBlockSamples: a block is an exact number of nanoseconds within 20-40 ms where the rate allows, close to 25 ms
// otherwise, and never so large that a block outgrows the cap.
func TestPCMBlockSamples(t *testing.T) {
	for _, c := range []struct {
		rate  int64
		align int
		want  int64
	}{
		{48000, 4, 960}, {44100, 4, 882}, {22050, 2, 441}, {11025, 1, 441}, {8000, 1, 160}, {96000, 24, 1920},
		{44101, 4, 1103}, {768000, 2040, maxPCMBlock / 2040},
	} {
		if got := pcmBlockSamples(c.rate, c.align); got != c.want {
			t.Errorf("rate %d align %d: %d samples, want %d", c.rate, c.align, got, c.want)
		}
	}
}
