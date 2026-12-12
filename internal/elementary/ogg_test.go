package elementary

import (
	"bytes"
	"encoding/binary"
	"errors"
	"io"
	"runtime"
	"strings"
	"testing"

	"github.com/gravity-zero/mkvgo/internal/codec/ogg"
)

// oggTestPage is one page: its packets (the first continued from the page before when cont, the last left open
// for the next page when open), flags and granule.
type oggTestPage struct {
	packets [][]byte
	granule int64
	flags   byte
	open    bool
	serial  uint32
}

// oggFile writes the pages with their sequence numbers and checksums.
func oggFile(pages ...oggTestPage) []byte {
	var out []byte
	for seq, p := range pages {
		var lacing, body []byte
		for i, pkt := range p.packets {
			n := len(pkt)
			for ; n >= 255; n -= 255 {
				lacing = append(lacing, 255)
			}
			if !p.open || i != len(p.packets)-1 {
				lacing = append(lacing, byte(n))
			}
			body = append(body, pkt...)
		}
		h := make([]byte, 27)
		copy(h, "OggS")
		h[5] = p.flags
		binary.LittleEndian.PutUint64(h[6:], uint64(p.granule))
		binary.LittleEndian.PutUint32(h[14:], p.serial)
		binary.LittleEndian.PutUint32(h[18:], uint32(seq))
		h[26] = byte(len(lacing))
		page := append(append(h, lacing...), body...)
		binary.LittleEndian.PutUint32(page[22:], ogg.CRC(0, page))
		out = append(out, page...)
	}
	return out
}

// onePerPage puts each packet on a page of its own, the first beginning the stream and the last ending it.
func onePerPage(packets [][]byte, granules []int64) []oggTestPage {
	var pages []oggTestPage
	for i, p := range packets {
		pg := oggTestPage{packets: [][]byte{p}, granule: granules[i]}
		if i == 0 {
			pg.flags = 2
		}
		if i == len(packets)-1 {
			pg.flags |= 4
		}
		pages = append(pages, pg)
	}
	return pages
}

var (
	opusHead = []byte("OpusHead\x01\x02\x38\x01\x80\xbb\x00\x00\x00\x00\x00") // 2 ch, pre-skip 312, 48 kHz
	opusTags = []byte("OpusTags\x05\x00\x00\x00mkvgo\x00\x00\x00\x00")
)

func TestOpenOggOpus(t *testing.T) {
	p0, p1, p2 := []byte{0xFC, 1, 2}, []byte{0xFC, 3}, []byte{0xFF, 0x03, 9, 9} // CELT 20 ms; the last 3 frames of it
	file := oggFile(onePerPage([][]byte{opusHead, opusTags, p0, p1, p2}, []int64{0, 0, 960, 1920, 4800 - 100})...)
	for name, open := range map[string]func(io.Reader) (Stream, error){"OpenOggOpus": OpenOggOpus, "OpenOgg": OpenOgg} {
		s, err := open(bytes.NewReader(file))
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		tr := s.Track()
		if tr.Codec != "opus" || !bytes.Equal(tr.CodecPrivate, opusHead) || *tr.Channels != 2 || *tr.SampleRate != 48000 || tr.CodecDelay != 6_500_000 {
			t.Fatalf("%s: track %+v", name, tr)
		}
		got, err := framesOf(t, s)
		if err != io.EOF || len(got) != 3 {
			t.Fatalf("%s: %d frames, %v", name, len(got), err)
		}
		for i, w := range []struct {
			data          []byte
			tc, dur, trim int64
		}{{p0, 0, 20, 0}, {p1, 20, 20, 0}, {p2, 40, 60, 2_083_334}} {
			if b := got[i]; !bytes.Equal(b.Data, w.data) || b.Timecode != w.tc || b.Duration != w.dur || b.DiscardPaddingNs != w.trim || !b.Keyframe {
				t.Errorf("%s: frame %d: tc %d dur %d trim %d", name, i, b.Timecode, b.Duration, b.DiscardPaddingNs)
			}
		}
	}
}

// TestOggPacketSpanningPages: a packet longer than a page goes on over the next ones, with several packets on the last.
func TestOggPacketSpanningPages(t *testing.T) {
	big := append([]byte{0xFC}, bytes.Repeat([]byte{7}, 70000)...)
	small := []byte{0xFC, 1}
	pages := []oggTestPage{
		{packets: [][]byte{opusHead}, flags: 2}, {packets: [][]byte{opusTags}},
		{packets: [][]byte{big[:255*255]}, granule: -1, open: true},
		{packets: [][]byte{big[255*255:], small}, granule: 1920, flags: 1 | 4},
	}
	s, err := OpenOgg(bytes.NewReader(oggFile(pages...)))
	if err != nil {
		t.Fatal(err)
	}
	got, err := framesOf(t, s)
	if err != io.EOF || len(got) != 2 || !bytes.Equal(got[0].Data, big) || !bytes.Equal(got[1].Data, small) || got[1].Timecode != 20 {
		t.Fatalf("%d frames, %v", len(got), err)
	}
}

func TestOggBadCRC(t *testing.T) {
	file := oggFile(onePerPage([][]byte{opusHead, opusTags, {0xFC, 1}}, []int64{0, 0, 960})...)
	file[len(file)-1] ^= 1
	s, err := OpenOgg(bytes.NewReader(file))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Next(); err == nil || !strings.Contains(err.Error(), "checksum") {
		t.Fatalf("err %v", err)
	}
}

func TestOggSecondSerial(t *testing.T) {
	pages := onePerPage([][]byte{opusHead, opusTags, {0xFC, 1}, {0xFC, 2}}, []int64{0, 0, 960, 1920})
	pages[3].serial = 7
	s, err := OpenOgg(bytes.NewReader(oggFile(pages...)))
	if err != nil {
		t.Fatal(err)
	}
	got, err := framesOf(t, s)
	if len(got) != 1 || err == nil || !strings.Contains(err.Error(), "more than one stream") {
		t.Fatalf("%d frames, %v", len(got), err)
	}
}

func TestOggTruncated(t *testing.T) {
	file := oggFile(onePerPage([][]byte{opusHead, opusTags, {0xFC, 1}, {0xFC, 2, 3, 4, 5}}, []int64{0, 0, 960, 1920})...)
	s, err := OpenOgg(bytes.NewReader(file[:len(file)-2]))
	if err != nil {
		t.Fatal(err)
	}
	got, err := framesOf(t, s)
	if len(got) != 1 || !errors.Is(err, ErrTruncated) || !strings.Contains(err.Error(), "byte") {
		t.Fatalf("%d frames, %v", len(got), err)
	}
}

// TestOggHostilePacket: a packet continued page after page is refused at the cap, allocation bounded by it.
func TestOggHostilePacket(t *testing.T) {
	pages := []oggTestPage{{packets: [][]byte{opusHead}, flags: 2}, {packets: [][]byte{opusTags}}}
	chunk := make([]byte, 255*255)
	for range oggMaxPacket/len(chunk) + 2 {
		pages = append(pages, oggTestPage{packets: [][]byte{chunk}, granule: -1, open: true, flags: 1})
	}
	pages[2].flags = 0
	file := oggFile(pages...)
	s, err := OpenOgg(bytes.NewReader(file))
	if err != nil {
		t.Fatal(err)
	}
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	_, err = s.Next()
	runtime.ReadMemStats(&after)
	if err == nil || !strings.Contains(err.Error(), "packet runs past") {
		t.Fatalf("err %v", err)
	}
	if grown := after.TotalAlloc - before.TotalAlloc; grown > 4*oggMaxPacket { // the buffer doubles up to the cap: under twice the cap, plus the pages read
		t.Errorf("allocated %d bytes", grown)
	}
}

func TestOpenOggRefusesOtherCodecs(t *testing.T) {
	for first, name := range map[string]string{"\x80theora\x03\x02": "Theora", "\x7fFLAC\x01\x00": "FLAC", "Speex   1.2": "Speex", "whatever": "does not know"} {
		_, err := OpenOgg(bytes.NewReader(oggFile(oggTestPage{packets: [][]byte{[]byte(first)}, flags: 2})))
		if err == nil || !strings.Contains(err.Error(), name) {
			t.Errorf("%q: %v", first, err)
		}
	}
	if _, err := OpenOggVorbis(bytes.NewReader(oggFile(onePerPage([][]byte{opusHead, opusTags}, []int64{0, 0})...))); err == nil || !strings.Contains(err.Error(), "holds Opus, not Vorbis") {
		t.Errorf("Opus opened as Vorbis: %v", err)
	}
	if _, err := OpenOgg(bytes.NewReader([]byte("RIFF....WAVEfmt "))); err == nil {
		t.Error("a WAV opened as Ogg")
	}
}

func TestSniffOgg(t *testing.T) {
	if c := sniffOgg(oggFile(oggTestPage{packets: [][]byte{opusHead}, flags: 2})); c != "opus" {
		t.Errorf("Opus sniffed as %q", c)
	}
	if c := sniffOgg(oggFile(oggTestPage{packets: [][]byte{vorbisIdent(44100, 8, 11)}, flags: 2})); c != "vorbis" {
		t.Errorf("Vorbis sniffed as %q", c)
	}
	if c := sniffOgg(oggFile(oggTestPage{packets: [][]byte{[]byte("\x80theora....")}, flags: 2})); c != "theora" {
		t.Errorf("Theora sniffed as %q", c)
	}
	notBOS := oggFile(oggTestPage{packets: [][]byte{opusHead}})
	for _, b := range [][]byte{nil, []byte("OggS"), notBOS, []byte("fLaC\x00\x00\x00\x22")} {
		if c := sniffOgg(b); c != "" {
			t.Errorf("% x sniffed as %q", b[:min(len(b), 8)], c)
		}
	}
}
