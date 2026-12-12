package elementary

import (
	"bytes"
	"encoding/binary"
	"io"
	"testing"

	"github.com/gravity-zero/mkvgo/internal/codec/vorbis"
)

// vorbisIdent is an identification header: 2 channels, the rate, block sizes 1<<e0 and 1<<e1.
func vorbisIdent(rate uint32, e0, e1 byte) []byte {
	b := append([]byte("\x01vorbis"), 0, 0, 0, 0, 2)
	b = binary.LittleEndian.AppendUint32(b, rate)
	b = append(b, make([]byte, 12)...)
	return append(b, e1<<4|e0, 1)
}

// vorbisSetup is a setup header ending on the modes (short or long blocks), written LSB-first as an encoder does;
// what comes before them is filler the reader never parses.
func vorbisSetup(long ...bool) []byte {
	var bits []byte
	put := func(v uint32, n int) {
		for i := range n {
			bits = append(bits, byte(v>>i&1))
		}
	}
	put(0xA5A5, 16) // filler standing for the codebooks
	put(uint32(len(long)-1), 6)
	for _, l := range long {
		flag := uint32(0)
		if l {
			flag = 1
		}
		put(flag, 1)
		put(0, 16)
		put(0, 16)
		put(0, 8)
	}
	put(1, 1) // framing
	out := []byte("\x05vorbis")
	for i := 0; i < len(bits); i += 8 {
		var c byte
		for j := 0; j < 8 && i+j < len(bits); j++ {
			c |= bits[i+j] << j
		}
		out = append(out, c)
	}
	return out
}

var vorbisComment = []byte("\x03vorbis\x05\x00\x00\x00mkvgo\x00\x00\x00\x00\x01")

func vorbisCodecPrivate(ident, setup []byte) []byte {
	cp := vorbis.XiphLace(vorbis.XiphLace([]byte{2}, len(ident)), len(vorbisComment))
	return append(append(append(cp, ident...), vorbisComment...), setup...)
}

func TestOpenOggVorbisTimed(t *testing.T) {
	ident, setup := vorbisIdent(44100, 8, 11), vorbisSetup(false, true) // 256 and 2048 samples
	short, long := []byte{0 << 1, 1}, []byte{1 << 1, 2}
	packets := [][]byte{short, long, long, short}
	// ends: 0, 64+512, +512+512, +512+64; the last page 10 samples short of it
	granules := []int64{0, 576, 1600, 2176 - 10}
	headers := onePerPage([][]byte{ident, vorbisComment, setup}, []int64{0, 0, 0})
	headers[2].flags = 0
	audio := onePerPage(packets, granules)
	audio[0].flags = 0
	multi := []oggTestPage{audio[0], {packets: [][]byte{long, long}, granule: 1600}, audio[3]}
	for name, pages := range map[string][]oggTestPage{"a packet a page": append(headers, audio...), "two on a page": append(headers, multi...)} {
		s, err := OpenOgg(bytes.NewReader(oggFile(pages...)))
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		tr := s.Track()
		if tr.Codec != "vorbis" || !bytes.Equal(tr.CodecPrivate, vorbisCodecPrivate(ident, setup)) || *tr.SampleRate != 44100 || *tr.Channels != 2 {
			t.Fatalf("%s: track %+v", name, tr)
		}
		got, err := framesOf(t, s)
		if err != io.EOF || len(got) != 4 {
			t.Fatalf("%s: %d frames, %v", name, len(got), err)
		}
		for i, tc := range []int64{0, 0, 13, 36} {
			if got[i].Timecode != tc || !bytes.Equal(got[i].Data, packets[i]) {
				t.Errorf("%s: frame %d at %d, want %d", name, i, got[i].Timecode, tc)
			}
		}
		if p := got[3].DiscardPaddingNs; p != 226757 {
			t.Errorf("%s: padding %d ns", name, p)
		}
	}
}

// TestOpenOggVorbisByGranule: a setup header whose modes cannot be read leaves each packet at the granule before it.
func TestOpenOggVorbisByGranule(t *testing.T) {
	ident, setup := vorbisIdent(44100, 8, 11), []byte("\x05vorbis-setup-header")
	packets := [][]byte{{0, 0}, {0, 1}, {0, 2}}
	pages := onePerPage(append([][]byte{ident, vorbisComment, setup}, packets...), []int64{0, 0, 0, 4410, 8820, 13230})
	s, err := OpenOggVorbis(bytes.NewReader(oggFile(pages...)))
	if err != nil {
		t.Fatal(err)
	}
	got, err := framesOf(t, s)
	if err != io.EOF || len(got) != 3 {
		t.Fatalf("%d frames, %v", len(got), err)
	}
	for i, tc := range []int64{0, 100, 200} {
		if got[i].Timecode != tc {
			t.Errorf("frame %d at %d, want %d", i, got[i].Timecode, tc)
		}
	}
}

func TestOpenOggVorbisRefusesMissingHeaders(t *testing.T) {
	ident := vorbisIdent(44100, 8, 11)
	for name, pages := range map[string][]oggTestPage{
		"no setup":   onePerPage([][]byte{ident, vorbisComment}, []int64{0, 0}),
		"no comment": onePerPage([][]byte{ident, {0, 1}, {0, 2}}, []int64{0, 0, 0}),
		"zero rate":  onePerPage([][]byte{vorbisIdent(0, 8, 11), vorbisComment, vorbisSetup(false)}, []int64{0, 0, 0}),
	} {
		if _, err := OpenOggVorbis(bytes.NewReader(oggFile(pages...))); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}
