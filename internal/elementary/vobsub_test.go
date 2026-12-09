package elementary

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"strings"
	"testing"

	"github.com/gravity-zero/mkvgo/mkv"
)

// vobPackLen is a DVD pack's size; vobPack pads every pack to it.
const vobPackLen = 2048

// vobPack is one 2 KiB pack of a .sub: the MPEG-2 pack header, a private stream 1 packet carrying payload for
// substream, padding to the pack's end.
func vobPack(substream byte, payload []byte) []byte {
	p := []byte{0, 0, 1, 0xba, 0x44, 0, 4, 0, 4, 1, 0, 0, 3, 0xf8}
	pes := append([]byte{0x81, 0x80, 5, 0x21, 0, 1, 0, 1, substream}, payload...)
	p = append(p, 0, 0, 1, 0xbd, byte(len(pes)>>8), byte(len(pes)))
	p = append(p, pes...)
	if pad := vobPackLen - len(p) - 6; pad >= 0 {
		p = append(p, 0, 0, 1, 0xbe, byte(pad>>8), byte(pad))
		p = append(p, make([]byte, pad)...)
	}
	return p
}

// vobUnit is a subpicture unit of n bytes: its size, then fill.
func vobUnit(n int, fill byte) []byte {
	u := bytes.Repeat([]byte{fill}, n)
	u[0], u[1] = byte(n>>8), byte(n)
	return u
}

// vobPerPack is the payload a vobPack carries in one pack.
const vobPerPack = vobPackLen - 14 - 6 - 9 - 6

// vobPacks spreads unit over as many packs of substream as it needs.
func vobPacks(substream byte, unit []byte) []byte {
	var out []byte
	for len(unit) > 0 {
		n := min(len(unit), vobPerPack)
		out = append(out, vobPack(substream, unit[:n])...)
		unit = unit[n:]
	}
	return out
}

const vobTestHeader = "# VobSub index file, v7 (do not modify this line!)\n#\n# a comment\nsize: 720x480\n\npalette: 000000, ffffff, 808080, 0000ff, 000000, ffffff, 808080, 0000ff, 000000, ffffff, 808080, 0000ff, 000000, ffffff, 808080, 0000ff\nforced subs: OFF\n\n# Language index in use\nlangidx: 1\n\n"

const vobTestPrivate = "size: 720x480\npalette: 000000, ffffff, 808080, 0000ff, 000000, ffffff, 808080, 0000ff, 000000, ffffff, 808080, 0000ff, 000000, ffffff, 808080, 0000ff\nforced subs: OFF\n"

// vobOpen opens the stream lang of idx and sub.
func vobOpen(t *testing.T, idx string, sub []byte, lang int) Stream {
	t.Helper()
	s, err := OpenVobSub(strings.NewReader(idx), bytes.NewReader(sub), lang)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// vobReadAll reads s to its end, returning the blocks and the error that ended them.
func vobReadAll(t *testing.T, s Stream) ([]mkv.Block, error) {
	t.Helper()
	var out []mkv.Block
	for {
		b, err := s.Next()
		if err != nil {
			if _, again := s.Next(); again != err {
				t.Fatalf("error after the end: %v, then %v", err, again)
			}
			return out, err
		}
		if b.TrackNumber != 1 || !b.Keyframe || b.BlockTimecode != b.Timecode || b.Duration != 0 || len(b.Data) == 0 {
			t.Fatalf("block %+v", b)
		}
		out = append(out, b)
	}
}

// Two languages interleaved in the .sub: each stream's blocks are its packets' payloads between its entries, a unit
// an entry splits giving two blocks, times with the delay applied and never going back.
func TestOpenVobSub_TwoLanguages(t *testing.T) {
	en0, en1, en2 := vobUnit(3000, 1), vobUnit(500, 2), vobUnit(700, 3)
	fr0 := vobUnit(4500, 4)
	var sub []byte
	at := func() int64 { return int64(len(sub)) }
	posEn0 := at()
	sub = append(sub, vobPack(0x20, en0[:vobPerPack])...)
	posFr0 := at()
	sub = append(sub, vobPacks(0x21, fr0)...)
	sub = append(sub, vobPack(0x20, en0[vobPerPack:])...) // en0 ends after the French unit
	posEn1 := at()
	sub = append(sub, vobPack(0x20, en1)...)
	posEn2 := at()
	sub = append(sub, vobPack(0x20, en2[:300])...)
	posEn2b := at() // the .idx places an entry on the unit's second pack, a little earlier than the first
	sub = append(sub, vobPack(0x20, en2[300:])...)
	idx := vobTestHeader + fmt.Sprintf(`id: en, index: 0
timestamp: 00:00:01:000, filepos: %09x
timestamp: 00:00:02:500, filepos: %09x
timestamp: 00:00:04:010, filepos: %09x
timestamp: 00:00:04:000, filepos: %09x
timestamp: 00:00:09:000, filepos: %09x
id: fr, index: 1
alt: Francais
delay: 00:00:00:250
timestamp: 00:00:01:000, filepos: %09x
`, posEn0, posEn1, posEn2, posEn2b, len(sub), posFr0)

	langs, err := VobSubLanguages(strings.NewReader(idx))
	if err != nil || len(langs) != 2 || langs[0] != (VobSubLanguage{0, "en", ""}) || langs[1] != (VobSubLanguage{1, "fr", "Francais"}) {
		t.Fatalf("languages %+v, err %v", langs, err)
	}
	for lang, want := range [][]struct {
		tc   int64
		data []byte
	}{
		{{1000, en0}, {2500, en1}, {4010, en2[:300]}, {4010, en2[300:]}},
		{{1250, fr0}},
	} {
		s := vobOpen(t, idx, sub, lang)
		tr := s.Track()
		if tr.ID != 1 || tr.Type != mkv.SubtitleTrack || tr.Codec != "vobsub" || string(tr.CodecPrivate) != vobTestPrivate || tr.Language != langs[lang].Language {
			t.Fatalf("stream %d: track %+v, private %q", lang, tr, tr.CodecPrivate)
		}
		got, err := vobReadAll(t, s)
		if !errors.Is(err, io.EOF) || len(got) != len(want) {
			t.Fatalf("stream %d: %d blocks, end %v; want %d", lang, len(got), err, len(want))
		}
		for i, w := range want {
			if got[i].Timecode != w.tc || !bytes.Equal(got[i].Data, w.data) {
				t.Errorf("stream %d block %d: %d ms, %d bytes; want %d ms, %d bytes", lang, i, got[i].Timecode, len(got[i].Data), w.tc, len(w.data))
			}
		}
	}
}

// Refusals: an index that names no stream, a stream it does not hold, entries out of the .sub's order, a .sub that
// is no MPEG-2 program stream, one cut inside a packet or inside a unit, a range past the cap.
func TestOpenVobSub_Refusals(t *testing.T) {
	unit := vobUnit(3000, 5)
	sub := vobPacks(0x20, unit)
	idx := vobTestHeader + "id: en, index: 0\ntimestamp: 00:00:01:000, filepos: 000000000\n"
	for name, c := range map[string]struct {
		idx  string
		lang int
		want string
	}{
		"no stream":    {vobTestHeader, 0, "names no stream"},
		"no such lang": {idx, 1, "holds 1 subtitle stream(s), from 0: no stream 1"},
		"negative":     {idx, -1, "no stream -1"},
		"out of order": {vobTestHeader + "id: en, index: 0\ntimestamp: 00:00:01:000, filepos: 800\ntimestamp: 00:00:02:000, filepos: 0\n", 0, "regenerate the .idx"},
	} {
		if _, err := OpenVobSub(strings.NewReader(c.idx), bytes.NewReader(sub), c.lang); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: err %v, want %q", name, err, c.want)
		}
	}

	mpeg1 := append([]byte{}, sub...)
	mpeg1[4] = 0x21
	notPacket := append([]byte{}, sub...)
	notPacket[0] = 9
	for name, c := range map[string]struct {
		sub   []byte
		want  string
		trunc bool
	}{
		"mpeg-1 pack":   {mpeg1, "not an MPEG-2 program stream pack", false},
		"no packet":     {notPacket, "byte 0 does not start an MPEG packet", false},
		"cut in packet": {sub[:100], "stops at byte 100 inside a packet", true},
		"cut in unit":   {sub[:vobPackLen], "ends 987 bytes short of the unit's end", true},
	} {
		got, err := vobReadAll(t, vobOpen(t, idx, c.sub, 0))
		if len(got) != 0 || err == nil || !strings.Contains(err.Error(), c.want) || errors.Is(err, ErrTruncated) != c.trunc {
			t.Errorf("%s: %d blocks, err %v; want %q", name, len(got), err, c.want)
		}
	}

	var big []byte
	for i := 0; len(big)/vobPackLen*vobPerPack <= vobMaxBlock; i++ {
		big = append(big, vobPack(0x20, vobUnit(vobPerPack, byte(i)))...)
	}
	got, err := vobReadAll(t, vobOpen(t, idx+fmt.Sprintf("timestamp: 00:00:02:000, filepos: %x\n", len(big)), big, 0))
	if len(got) != 0 || err == nil || !strings.Contains(err.Error(), "gathers more than 1048576 bytes") {
		t.Errorf("past the cap: %d blocks, err %v", len(got), err)
	}
}

// The last entry stops at its unit's end: the .sub's packets past it are not read into it.
func TestOpenVobSub_LastEntryStopsAtUnitEnd(t *testing.T) {
	sub := append(vobPacks(0x20, vobUnit(100, 6)), vobPack(0x20, []byte{7, 7, 7})...)
	got, err := vobReadAll(t, vobOpen(t, vobTestHeader+"id: en, index: 0\ntimestamp: 00:00:01:000, filepos: 0\n", sub, 0))
	if !errors.Is(err, io.EOF) || len(got) != 1 || !bytes.Equal(got[0].Data, vobUnit(100, 6)) {
		t.Fatalf("%d blocks, err %v", len(got), err)
	}
}

func TestSniffVobSubIndex(t *testing.T) {
	for head, want := range map[string]bool{
		vobTestHeader:                    true,
		"\xef\xbb\xbf" + vobTestHeader:   true,
		"# VobSub index":                 false,
		"size: 720x480\n":                false,
		string(supSeg(0, 0x16, nil)):     false,
		"#  VobSub index file, v7 (do!)": false,
	} {
		if got := sniffVobSubIndex([]byte(head)); got != want {
			t.Errorf("%q: %v, want %v", head, got, want)
		}
	}
}
