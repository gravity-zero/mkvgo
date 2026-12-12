package elementary

import (
	"bytes"
	"errors"
	"io"
	"strings"
	"testing"

	"github.com/gravity-zero/mkvgo/mkv"
)

// adtsFrame is one ADTS frame around payload: MPEG-4, the profile (object type less one), rate index and channel
// configuration given, a CRC when crc, blocks raw data blocks.
func adtsFrame(profile, sf, cc int, payload []byte, crc bool, blocks int) []byte {
	hl := 7
	if crc {
		hl = 9
	}
	n := hl + len(payload)
	prot := byte(1)
	if crc {
		prot = 0
	}
	h := []byte{
		0xFF, 0xF0 | prot,
		byte(profile<<6) | byte(sf<<2) | byte(cc>>2),
		byte(cc&3)<<6 | byte(n>>11),
		byte(n >> 3),
		byte(n&7)<<5 | 0x1F,
		0xFC | byte(blocks),
	}
	if crc {
		h = append(h, 0xAB, 0xCD)
	}
	return append(h, payload...)
}

// readAllFrames reads s to its end, returning the frames and the error that ended it.
func readAllFrames(t *testing.T, s Stream) ([]mkv.Block, error) {
	t.Helper()
	var out []mkv.Block
	for {
		b, err := s.Next()
		if err != nil {
			return out, err
		}
		out = append(out, b)
	}
}

func payloadN(i, n int) []byte { return bytes.Repeat([]byte{byte(i + 1)}, n) }

// TestADTSFramesAndTrack: each frame comes without its header (nor its CRC), timed by 1024 samples a frame from the
// exact position, and the track carries the AudioSpecificConfig the header describes.
func TestADTSFramesAndTrack(t *testing.T) {
	var file []byte
	for i := range 5 {
		file = append(file, adtsFrame(1, 4, 2, payloadN(i, 10+i), i%2 == 1, 0)...) // LC, 44.1 kHz, stereo
	}
	s, err := OpenADTS(bytes.NewReader(file))
	if err != nil {
		t.Fatal(err)
	}
	tr := s.Track()
	if tr.ID != 1 || tr.Type != mkv.AudioTrack || tr.Codec != "aac" || !bytes.Equal(tr.CodecPrivate, []byte{0x12, 0x10}) ||
		tr.SampleRate == nil || *tr.SampleRate != 44100 || tr.Channels == nil || *tr.Channels != 2 || tr.DefaultDurationNs != 23219955 {
		t.Fatalf("track %+v", tr)
	}
	got, err := readAllFrames(t, s)
	if err != io.EOF || len(got) != 5 {
		t.Fatalf("%d frames, %v", len(got), err)
	}
	for i, b := range got {
		want := (int64(i)*1024*1000*2 + 44100) / (2 * 44100)
		if !bytes.Equal(b.Data, payloadN(i, 10+i)) || b.Timecode != want || b.BlockTimecode != want || !b.Keyframe || b.TrackNumber != 1 {
			t.Errorf("frame %d: tc %d key %v data % x", i, b.Timecode, b.Keyframe, b.Data)
		}
	}
}

// TestADTSChannelsSeven: channel configuration 7 is eight channels.
func TestADTSChannelsSeven(t *testing.T) {
	s, err := OpenADTS(bytes.NewReader(adtsFrame(1, 3, 7, []byte{1}, false, 0)))
	if err != nil || *s.Track().Channels != 8 || !bytes.Equal(s.Track().CodecPrivate, []byte{0x11, 0xB8}) {
		t.Fatalf("%v %+v", err, s)
	}
}

// TestADTSTruncated: a stream cut inside a frame yields the frames before it, then ErrTruncated naming the offsets.
func TestADTSTruncated(t *testing.T) {
	file := append(adtsFrame(1, 3, 2, payloadN(0, 20), false, 0), adtsFrame(1, 3, 2, payloadN(1, 20), false, 0)...)
	for _, cut := range []int{len(file) - 5, 27 + 3} {
		s, err := OpenADTS(bytes.NewReader(file[:cut]))
		if err != nil {
			t.Fatal(err)
		}
		got, err := readAllFrames(t, s)
		if len(got) != 1 || !errors.Is(err, ErrTruncated) || !strings.Contains(err.Error(), "byte 27") {
			t.Errorf("cut %d: %d frames, %v", cut, len(got), err)
		}
		if _, again := s.Next(); !errors.Is(again, ErrTruncated) {
			t.Errorf("cut %d: the next call gave %v", cut, again)
		}
	}
}

// TestADTSParameterChange: a header changing the rate mid-stream is refused at its offset, after the frames before.
func TestADTSParameterChange(t *testing.T) {
	file := append(adtsFrame(1, 3, 2, payloadN(0, 20), false, 0), adtsFrame(1, 4, 2, payloadN(1, 20), false, 0)...)
	s, err := OpenADTS(bytes.NewReader(file))
	if err != nil {
		t.Fatal(err)
	}
	got, err := readAllFrames(t, s)
	if len(got) != 1 || err == nil || errors.Is(err, ErrTruncated) || !strings.Contains(err.Error(), "byte 27") {
		t.Errorf("%d frames, %v", len(got), err)
	}
}

// TestADTSID3Prefix: an ID3v2 tag ahead of the first frame is skipped by its declared size, footer included.
func TestADTSID3Prefix(t *testing.T) {
	for _, footer := range []bool{false, true} {
		tag := []byte{'I', 'D', '3', 4, 0, 0, 0, 0, 1, 2} // 130 bytes of frames
		n := 130
		if footer {
			tag[5] = 0x10
			n += 10
		}
		file := append(append(tag, make([]byte, n)...), adtsFrame(1, 3, 1, payloadN(0, 4), false, 0)...)
		if Sniff(file) != "adts" {
			t.Errorf("footer %v: Sniff %q", footer, Sniff(file))
		}
		s, err := OpenADTS(bytes.NewReader(file))
		if err != nil {
			t.Fatalf("footer %v: %v", footer, err)
		}
		got, err := readAllFrames(t, s)
		if len(got) != 1 || err != io.EOF || !bytes.Equal(got[0].Data, payloadN(0, 4)) {
			t.Errorf("footer %v: %d frames, %v", footer, len(got), err)
		}
	}
}

// TestADTSRefusals: what the header cannot describe, or what is not ADTS, is refused with a message saying so.
func TestADTSRefusals(t *testing.T) {
	mp3 := []byte{0xFF, 0xFB, 0x90, 0x64, 0, 0, 0, 0, 0}
	for name, c := range map[string]struct {
		file []byte
		want string
	}{
		"not adts":     {[]byte("hello world, not audio"), "not an ADTS"},
		"mpeg layer":   {mp3, "not an ADTS"},
		"pce channels": {adtsFrame(1, 3, 0, []byte{1}, false, 0), "program config element"},
		"bad rate":     {adtsFrame(1, 13, 2, []byte{1}, false, 0), "not an ADTS"},
		"empty":        {nil, "not an ADTS"},
	} {
		if _, err := OpenADTS(bytes.NewReader(c.file)); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v", name, err)
		}
	}
	s, err := OpenADTS(bytes.NewReader(adtsFrame(1, 3, 2, []byte{1, 2, 3}, false, 2)))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Next(); err == nil || !strings.Contains(err.Error(), "3 AAC frames") {
		t.Errorf("several raw data blocks: %v", err)
	}
	s, _ = OpenADTS(bytes.NewReader(append(adtsFrame(1, 3, 2, []byte{1}, false, 0), "garbage!"...)))
	if got, err := readAllFrames(t, s); len(got) != 1 || err == nil || errors.Is(err, ErrTruncated) || !strings.Contains(err.Error(), "byte 8") {
		t.Errorf("sync lost: %d frames, %v", len(got), err)
	}
}

// TestSniff: each format is told from its head, and near misses are claimed by none.
func TestSniff(t *testing.T) {
	two := append(adtsFrame(1, 3, 2, payloadN(0, 20), false, 0), adtsFrame(1, 3, 2, payloadN(1, 20), false, 0)...)
	ivf := ivfFile("VP90", 1000, 1, nil)
	for name, c := range map[string]struct {
		head []byte
		want string
	}{
		"adts two frames":     {two, "adts"},
		"adts first only":     {two[:10], "adts"},
		"adts second missing": {append(adtsFrame(1, 3, 2, payloadN(0, 20), false, 0), 0, 0), ""},
		"adts bad rate":       {adtsFrame(1, 15, 2, []byte{1}, false, 0), ""},
		"adts short length":   {[]byte{0xFF, 0xF1, 0x50, 0x80, 0x00, 0x9F, 0xFC}, ""},
		"mp3":                 {[]byte{0xFF, 0xFB, 0x90, 0x64, 0, 0, 0, 0, 0}, ""},
		"id3 past head":       {[]byte{'I', 'D', '3', 4, 0, 0, 0, 0, 1, 2, 0xFF, 0xF1}, ""},
		"ivf":                 {ivf, "ivf"},
		"ivf av1":             {ivfFile("AV01", 1000, 1, nil), "ivf"},
		"ivf other codec":     {ivfFile("H264", 1000, 1, nil), ""},
		"dkif short":          {[]byte("DKIF\x00\x00\x20\x00VP9"), ""},
		"wav":                 {[]byte("RIFF\x00\x00\x00\x00WAVEfmt "), "wav"},
		"rf64":                {[]byte("RF64\xff\xff\xff\xffWAVEds64"), "wav"},
		"riff avi":            {[]byte("RIFF\x00\x00\x00\x00AVI LIST"), ""},
		"empty":               {nil, ""},
		"zeros":               {make([]byte, 64), ""},
	} {
		if got := Sniff(c.head); got != c.want {
			t.Errorf("%s: Sniff = %q, want %q", name, got, c.want)
		}
	}
}
