package vorbis

import (
	"bytes"
	"testing"
)

// setupTail writes a setup header whose end holds the modes (their blockflags) and the framing bit, packed LSB first.
func setupTail(long []bool) []byte {
	var out []byte
	var acc, n uint
	put := func(v uint32, bits int) {
		for i := range bits {
			acc |= uint(v>>i&1) << n
			if n++; n == 8 {
				out, acc, n = append(out, byte(acc)), 0, 0
			}
		}
	}
	for _, b := range []byte("\x05vorbis") {
		put(uint32(b), 8)
	}
	put(0x1ABC, 13)
	put(uint32(len(long)-1), 6)
	for _, l := range long {
		flag := uint32(0)
		if l {
			flag = 1
		}
		put(flag, 1)
		put(0, 16) // window type
		put(0, 16) // transform type
		put(0, 8)  // mapping
	}
	put(1, 1) // framing
	if n > 0 {
		out = append(out, byte(acc))
	}
	return out
}

// testIdent is an identification header with block sizes 256 and 2048.
func testIdent() []byte {
	ident := append([]byte("\x01vorbis\x00\x00\x00\x00\x01\x44\xac\x00\x00"), make([]byte, 12)...)
	return append(ident, 0xB8, 0x01)
}

// FuzzParseVorbisBlocks pins that any pair of headers is read without a panic into at most 64 modes, block sizes a
// decoder accepts, and a mode field wide enough for every mode.
func FuzzParseVorbisBlocks(f *testing.F) {
	ident := testIdent()
	f.Add(ident, setupTail([]bool{false, true}))
	f.Add(ident, setupTail([]bool{true}))
	f.Add(ident, []byte("\x05vorbis-setup-header"))
	f.Fuzz(func(t *testing.T, ident, setup []byte) {
		vb, ok := ParseBlocks(ident, setup)
		if !ok {
			return
		}
		if n := len(vb.long); n == 0 || n > 64 || 1<<vb.modeBits < n || vb.size[0] < 64 || vb.size[1] > 8192 || vb.size[0] > vb.size[1] {
			t.Fatalf("modes %d (%d bits), blocks %v", len(vb.long), vb.modeBits, vb.size)
		}
		for b := range 256 {
			if s := vb.BlockSize([]byte{byte(b)}); s != 0 && s != vb.size[0] && s != vb.size[1] {
				t.Fatalf("packet %#x: block %d", b, s)
			}
		}
	})
}

// TestParseBlocksReadsModes: the modes come back in order with their block sizes; a header packet codes no block.
func TestParseBlocksReadsModes(t *testing.T) {
	vb, ok := ParseBlocks(testIdent(), setupTail([]bool{false, true, true}))
	if !ok {
		t.Fatal("setup not read")
	}
	if vb.size != [2]int{256, 2048} || vb.modeBits != 2 {
		t.Fatalf("blocks %v, mode bits %d", vb.size, vb.modeBits)
	}
	for _, c := range []struct {
		p    byte
		want int
	}{{0 << 1, 256}, {1 << 1, 2048}, {2 << 1, 2048}, {3 << 1, 0}, {1, 0}} {
		if got := vb.BlockSize([]byte{c.p}); got != c.want {
			t.Errorf("packet %#x: block %d, want %d", c.p, got, c.want)
		}
	}
	if vb.BlockSize(nil) != 0 {
		t.Error("an empty packet codes a block")
	}
}

// TestXiphLaceSplitRoundTrip: headers laced by XiphLace split back as they were, a cut lacing refused.
func TestXiphLaceSplitRoundTrip(t *testing.T) {
	a, b, c := bytes.Repeat([]byte{1}, 300), bytes.Repeat([]byte{2}, 255), []byte{3, 4}
	cp := XiphLace(XiphLace([]byte{2}, len(a)), len(b))
	if want := []byte{2, 255, 45, 255, 0}; !bytes.Equal(cp, want) {
		t.Fatalf("lacing % x, want % x", cp, want)
	}
	cp = append(append(append(cp, a...), b...), c...)
	got, ok := XiphSplit(cp)
	if !ok || len(got) != 3 || !bytes.Equal(got[0], a) || !bytes.Equal(got[1], b) || !bytes.Equal(got[2], c) {
		t.Fatalf("split %v, %d packets", ok, len(got))
	}
	for _, cut := range [][]byte{nil, {2}, {2, 255}, cp[:300]} {
		if _, ok := XiphSplit(cut); ok {
			t.Errorf("% x split", cut[:min(len(cut), 8)])
		}
	}
}
