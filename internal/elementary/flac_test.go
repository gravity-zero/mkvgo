package elementary

import (
	"bytes"
	"encoding/binary"
	"errors"
	"io"
	"runtime"
	"strings"
	"testing"

	"github.com/gravity-zero/mkvgo/internal/codec/flac"
	"github.com/gravity-zero/mkvgo/mkv"
)

// flacStreamInfo is a STREAMINFO block (header included): 2 channels, 16 bits, the given rate and block sizes.
func flacStreamInfo(rate uint32, minBS, maxBS uint16, maxFrame uint32, last bool) []byte {
	b := []byte{0, 0, 0, 34}
	if last {
		b[0] = 0x80
	}
	b = binary.BigEndian.AppendUint16(b, minBS)
	b = binary.BigEndian.AppendUint16(b, maxBS)
	b = append(b, 0, 0, 0, byte(maxFrame>>16), byte(maxFrame>>8), byte(maxFrame))
	// rate (20 bits), channels-1 (3), bits-1 (5), total samples (36)
	v := uint64(rate)<<44 | uint64(1)<<41 | uint64(15)<<36
	b = binary.BigEndian.AppendUint64(b, v)
	return append(b, make([]byte, 16)...)
}

// flacUTF8 codes n as a FLAC frame or sample number.
func flacUTF8(n uint64) []byte {
	if n < 0x80 {
		return []byte{byte(n)}
	}
	var out []byte
	bytesN := 2
	for n >= 1<<(5*bytesN+1) {
		bytesN++
	}
	for i := bytesN - 1; i > 0; i-- {
		out = append([]byte{0x80 | byte(n&0x3F)}, out...)
		n >>= 6
	}
	lead := byte(0xFF << (8 - bytesN))
	return append([]byte{lead | byte(n)}, out...)
}

// flacFrameHeader is a frame header (CRC-8 included) for a frame of bs samples numbered num.
func flacFrameHeader(num uint64, variable bool, bs int) []byte {
	h := []byte{0xFF, 0xF8, 7 << 4, 1 << 4}
	if variable {
		h[1] = 0xF9
	}
	h = append(h, flacUTF8(num)...)
	h = binary.BigEndian.AppendUint16(h, uint16(bs-1))
	return append(h, flac.CRC8(h))
}

// flacFrame is a whole frame: header, body, CRC-16 footer.
func flacFrame(num uint64, variable bool, bs int, body []byte) []byte {
	f := append(flacFrameHeader(num, variable, bs), body...)
	return binary.BigEndian.AppendUint16(f, flacCRC16(0, f))
}

func flacFile(meta []byte, frames ...[]byte) []byte {
	b := append([]byte("fLaC"), meta...)
	for _, f := range frames {
		b = append(b, f...)
	}
	return b
}

func framesOf(t *testing.T, s Stream) ([]mkv.Block, error) {
	t.Helper()
	var out []mkv.Block
	for range 100000 {
		b, err := s.Next()
		if err != nil {
			return out, err
		}
		out = append(out, b)
	}
	t.Fatal("no end after 100000 frames")
	return nil, nil
}

func TestOpenFLACFixedBlockSize(t *testing.T) {
	si := flacStreamInfo(44100, 4096, 4096, 0, true)
	frames := [][]byte{
		flacFrame(0, false, 4096, []byte{1, 2, 3, 4}),
		flacFrame(1, false, 4096, []byte{5, 6, 7}),
		flacFrame(2, false, 1000, []byte{8}),
	}
	s, err := OpenFLAC(bytes.NewReader(flacFile(si, frames...)))
	if err != nil {
		t.Fatal(err)
	}
	tr := s.Track()
	if tr.ID != 1 || tr.Type != mkv.AudioTrack || tr.Codec != "flac" || !bytes.Equal(tr.CodecPrivate, append([]byte("fLaC"), si...)) {
		t.Fatalf("track %+v", tr)
	}
	if *tr.SampleRate != 44100 || *tr.Channels != 2 || *tr.BitDepth != 16 {
		t.Fatalf("rate %v channels %v bits %v", *tr.SampleRate, *tr.Channels, *tr.BitDepth)
	}
	got, err := framesOf(t, s)
	if err != io.EOF {
		t.Fatalf("end: %v", err)
	}
	wantTC, wantDur := []int64{0, 93, 186}, []int64{93, 93, 22}
	if len(got) != 3 {
		t.Fatalf("%d frames", len(got))
	}
	for i, b := range got {
		if !bytes.Equal(b.Data, frames[i]) || b.Timecode != wantTC[i] || b.BlockTimecode != wantTC[i] || b.Duration != wantDur[i] ||
			!b.Keyframe || b.TrackNumber != 1 {
			t.Errorf("frame %d: tc %d dur %d key %v len %d", i, b.Timecode, b.Duration, b.Keyframe, len(b.Data))
		}
	}
}

// TestFLACFalseSync: a frame whose audio holds a whole valid-looking next header still ends where its CRC-16 says.
func TestFLACFalseSync(t *testing.T) {
	fake := append(flacFrameHeader(1, false, 4096), 0x11, 0x22, 0x33)
	frames := [][]byte{
		flacFrame(0, false, 4096, append([]byte{9}, fake...)),
		flacFrame(1, false, 4096, []byte{7, 7}),
	}
	s, err := OpenFLAC(bytes.NewReader(flacFile(flacStreamInfo(48000, 4096, 4096, 0, true), frames...)))
	if err != nil {
		t.Fatal(err)
	}
	got, err := framesOf(t, s)
	if err != io.EOF || len(got) != 2 || !bytes.Equal(got[0].Data, frames[0]) || !bytes.Equal(got[1].Data, frames[1]) {
		t.Fatalf("%d frames, %v", len(got), err)
	}
}

func TestFLACVariableBlockSize(t *testing.T) {
	frames := [][]byte{
		flacFrame(0, true, 1000, []byte{1}),
		flacFrame(1000, true, 2000, []byte{2}),
		flacFrame(3000, true, 500, []byte{3}),
	}
	s, err := OpenFLAC(bytes.NewReader(flacFile(flacStreamInfo(1000, 500, 2000, 0, true), frames...)))
	if err != nil {
		t.Fatal(err)
	}
	got, err := framesOf(t, s)
	if err != io.EOF || len(got) != 3 {
		t.Fatalf("%d frames, %v", len(got), err)
	}
	for i, tc := range []int64{0, 1000, 3000} {
		if got[i].Timecode != tc || !bytes.Equal(got[i].Data, frames[i]) {
			t.Errorf("frame %d at %d, want %d", i, got[i].Timecode, tc)
		}
	}
}

func TestFLACTruncated(t *testing.T) {
	frames := [][]byte{flacFrame(0, false, 4096, []byte{1, 2}), flacFrame(1, false, 4096, []byte{3, 4, 5, 6, 7})}
	file := flacFile(flacStreamInfo(48000, 4096, 4096, 0, true), frames...)
	file = file[:len(file)-3]
	s, err := OpenFLAC(bytes.NewReader(file))
	if err != nil {
		t.Fatal(err)
	}
	got, err := framesOf(t, s)
	if !errors.Is(err, ErrTruncated) || len(got) != 1 || !bytes.Equal(got[0].Data, frames[0]) {
		t.Fatalf("%d frames, %v", len(got), err)
	}
	if !strings.Contains(err.Error(), "byte") {
		t.Errorf("no offset in %q", err)
	}
}

func TestFLACID3v2AndID3v1(t *testing.T) {
	id3 := append([]byte("ID3\x04\x00\x00\x00\x00\x00\x05"), 1, 2, 3, 4, 5)
	frames := [][]byte{flacFrame(0, false, 4096, []byte{1}), flacFrame(1, false, 4096, []byte{2})}
	file := append(id3, flacFile(flacStreamInfo(48000, 4096, 4096, 0, true), frames...)...)
	file = append(file, append([]byte("TAG"), make([]byte, 125)...)...)
	s, err := OpenFLAC(bytes.NewReader(file))
	if err != nil {
		t.Fatal(err)
	}
	got, err := framesOf(t, s)
	if err != io.EOF || len(got) != 2 || !bytes.Equal(got[1].Data, frames[1]) {
		t.Fatalf("%d frames, %v", len(got), err)
	}
}

// TestFLACKeepsMetadataBlocks: every metadata block after STREAMINFO stays in the CodecPrivate, as the demux writes them back.
func TestFLACKeepsMetadataBlocks(t *testing.T) {
	meta := append(flacStreamInfo(48000, 4096, 4096, 0, false), 0x84, 0, 0, 3, 'a', 'b', 'c') // last: a VORBIS_COMMENT
	s, err := OpenFLAC(bytes.NewReader(flacFile(meta, flacFrame(0, false, 4096, []byte{1}))))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(s.Track().CodecPrivate, append([]byte("fLaC"), meta...)) {
		t.Fatalf("CodecPrivate % x", s.Track().CodecPrivate)
	}
}

// TestFLACHostileMetadataLength: a block declaring 16 MiB on a short file is refused without allocating it.
func TestFLACHostileMetadataLength(t *testing.T) {
	file := flacFile(append(flacStreamInfo(48000, 4096, 4096, 0, false), 0x06, 0xFF, 0xFF, 0xFF, 1, 2, 3))
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	_, err := OpenFLAC(bytes.NewReader(file))
	runtime.ReadMemStats(&after)
	if !errors.Is(err, ErrTruncated) {
		t.Fatalf("err %v", err)
	}
	if grown := after.TotalAlloc - before.TotalAlloc; grown > 1<<20 {
		t.Errorf("allocated %d bytes", grown)
	}
}

func TestOpenFLACRefusals(t *testing.T) {
	for name, file := range map[string][]byte{
		"not flac":          []byte("RIFF\x00\x00\x00\x00WAVE"),
		"no streaminfo":     flacFile([]byte{0x84, 0, 0, 1, 0}),
		"short streaminfo":  flacFile([]byte{0x80, 0, 0, 2, 0, 0}),
		"empty":             nil,
		"zero sample rate":  flacFile(flacStreamInfo(0, 4096, 4096, 0, true)),
		"garbage for frame": flacFile(flacStreamInfo(48000, 4096, 4096, 0, true), []byte{1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 16}),
	} {
		s, err := OpenFLAC(bytes.NewReader(file))
		if err == nil {
			_, err = s.Next()
		}
		if err == nil || err == io.EOF {
			t.Errorf("%s: accepted (%v)", name, err)
		}
	}
}

// TestFLACFrameOverMaxFrameSize: with STREAMINFO's max frame size set, the boundary scan stops there.
func TestFLACFrameOverMaxFrameSize(t *testing.T) {
	big := flacFrame(0, false, 4096, make([]byte, 200))
	s, err := OpenFLAC(bytes.NewReader(flacFile(flacStreamInfo(48000, 4096, 4096, 64, true), big, flacFrame(1, false, 4096, []byte{1}))))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Next(); err == nil || err == io.EOF || errors.Is(err, ErrTruncated) {
		t.Fatalf("err %v", err)
	}
}

func TestSniffFLAC(t *testing.T) {
	good := flacFile(flacStreamInfo(48000, 4096, 4096, 0, true))
	if !sniffFLAC(good) {
		t.Error("FLAC not recognised")
	}
	for _, b := range [][]byte{nil, []byte("fLa"), []byte("fLaX\x00"), append([]byte("fLaC"), 0x04, 0, 0, 34), []byte("OggS")} {
		if sniffFLAC(b) {
			t.Errorf("% x taken for FLAC", b)
		}
	}
}
