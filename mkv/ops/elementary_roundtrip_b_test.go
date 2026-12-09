package ops

import (
	"bytes"
	"encoding/binary"
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/gravity-zero/mkvgo/internal/elementary"
	"github.com/gravity-zero/mkvgo/mkv"
)

// roundTripElementary demuxes a Matroska of one track and reads the file written back: the same frames, at the same
// times (the source's are the exact sample positions rounded), with the same padding and the same description.
func roundTripElementary(t *testing.T, track mkv.Track, blocks []mkv.Block, name string, open func(*os.File) (elementary.Stream, error)) {
	t.Helper()
	dir := t.TempDir()
	var sets [][]mkv.Block
	for i := 0; i < len(blocks); i += 10 {
		sets = append(sets, blocks[i:min(i+10, len(blocks))])
	}
	src := buildMultiClusterMKV(t, dir, "src.mkv", []mkv.Track{track}, sets, blocks[len(blocks)-1].Timecode+100)
	f, err := os.Open(filepath.Join(demuxTo(t, src, false), name))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	s, err := open(f)
	if err != nil {
		t.Fatal(err)
	}
	got := s.Track()
	if got.ID != 1 || got.Type != mkv.AudioTrack || got.Codec != track.Codec || !bytes.Equal(got.CodecPrivate, track.CodecPrivate) ||
		got.CodecDelay != track.CodecDelay || !sameF64(got.SampleRate, track.SampleRate) || !sameU8(got.Channels, track.Channels) || !sameU8(got.BitDepth, track.BitDepth) {
		t.Fatalf("track read back %+v\nsource %+v", got, track)
	}
	for i, want := range blocks {
		b, err := s.Next()
		if err != nil {
			t.Fatalf("frame %d: %v", i, err)
		}
		if !bytes.Equal(b.Data, want.Data) || b.Timecode != want.Timecode || b.BlockTimecode != want.Timecode || b.DiscardPaddingNs != want.DiscardPaddingNs || !b.Keyframe || b.TrackNumber != 1 {
			t.Errorf("frame %d: tc %d padding %d len %d; want tc %d padding %d len %d", i, b.Timecode, b.DiscardPaddingNs, len(b.Data), want.Timecode, want.DiscardPaddingNs, len(want.Data))
		}
	}
	if _, err := s.Next(); err != io.EOF {
		t.Fatalf("after the last frame: %v", err)
	}
}

func sameF64(a, b *float64) bool { return a == nil && b == nil || a != nil && b != nil && *a == *b }
func sameU8(a, b *uint8) bool    { return a == nil && b == nil || a != nil && b != nil && *a == *b }

// rtBlocks makes keyframes of track 1 at the rounded positions of the sample counts each one starts at.
func rtBlocks(rate int64, data [][]byte, starts []int64) []mkv.Block {
	out := make([]mkv.Block, len(data))
	for i := range data {
		out[i] = mkv.Block{TrackNumber: 1, Keyframe: true, Data: data[i], Timecode: (starts[i]*2000 + rate) / (2 * rate)}
	}
	return out
}

func TestElementaryRoundTripOpus(t *testing.T) {
	head := []byte("OpusHead\x01\x02\x38\x01\x80\xbb\x00\x00\x00\x00\x00") // 2 ch, pre-skip 312
	track := mkv.Track{ID: 1, Type: mkv.AudioTrack, Codec: "opus", CodecPrivate: head, SampleRate: f64(48000), Channels: u8(2), CodecDelay: 6_500_000}
	var data [][]byte
	var starts []int64
	pos := int64(0)
	for i := range 25 {
		p := []byte{0xFC, byte(i), 1, 2} // CELT 20 ms
		n := int64(960)
		switch i % 3 {
		case 1:
			p, n = []byte{0xF4, byte(i)}, 480 // CELT 10 ms
		case 2:
			p, n = []byte{0xFF, 0x03, byte(i), 5}, 2880 // three 20 ms frames
		}
		data, starts = append(data, p), append(starts, pos)
		pos += n
	}
	blocks := rtBlocks(48000, data, starts)
	blocks[len(blocks)-1].DiscardPaddingNs = 2_083_334 // 100 samples
	roundTripElementary(t, track, blocks, "1.opus", func(f *os.File) (elementary.Stream, error) { return elementary.OpenOgg(f) })
}

// rtVorbisSetup is a setup header ending on two modes, short then long blocks, LSB-first as an encoder writes it.
func rtVorbisSetup() []byte {
	var bits []byte
	put := func(v uint32, n int) {
		for i := range n {
			bits = append(bits, byte(v>>i&1))
		}
	}
	put(0x5A5A, 16)
	put(1, 6) // two modes
	for _, flag := range []uint32{0, 1} {
		put(flag, 1)
		put(0, 40)
	}
	put(1, 1)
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

func rtVorbisTrack(setup []byte) mkv.Track {
	ident := append([]byte("\x01vorbis\x00\x00\x00\x00\x02"), binary.LittleEndian.AppendUint32(nil, 44100)...)
	ident = append(append(ident, make([]byte, 12)...), 11<<4|8, 1) // blocks of 256 and 2048
	comment := []byte("\x03vorbis\x05\x00\x00\x00mkvgo\x00\x00\x00\x00\x01")
	cp := append([]byte{2, byte(len(ident)), byte(len(comment))}, ident...)
	cp = append(append(cp, comment...), setup...)
	return mkv.Track{ID: 1, Type: mkv.AudioTrack, Codec: "vorbis", CodecPrivate: cp, SampleRate: f64(44100), Channels: u8(2)}
}

func TestElementaryRoundTripVorbis(t *testing.T) {
	var data [][]byte
	var starts []int64
	pos, prev := int64(0), 0
	for i := range 23 {
		long := i%4 == 1 || i%4 == 2
		size := 256
		p := []byte{0, byte(i)}
		if long {
			size, p[0] = 2048, 1<<1
		}
		data, starts = append(data, p), append(starts, pos) // a packet starts where the one before ends
		if prev > 0 {
			pos += int64(prev/4 + size/4)
		}
		prev = size
	}
	blocks := rtBlocks(44100, data, starts)
	blocks[len(blocks)-1].DiscardPaddingNs = 226_757 // 10 samples
	roundTripElementary(t, rtVorbisTrack(rtVorbisSetup()), blocks, "1.ogg", func(f *os.File) (elementary.Stream, error) { return elementary.OpenOgg(f) })
}

// TestElementaryRoundTripVorbisUnreadableModes: a setup whose modes cannot be read leaves the granules to the block
// times, which come back for every packet but the first, put at 0.
func TestElementaryRoundTripVorbisUnreadableModes(t *testing.T) {
	var data [][]byte
	var starts []int64
	for i := range 12 {
		data, starts = append(data, []byte{0, byte(i)}), append(starts, int64(i)*4410)
	}
	roundTripElementary(t, rtVorbisTrack([]byte("\x05vorbis-setup-header")), rtBlocks(44100, data, starts), "1.ogg",
		func(f *os.File) (elementary.Stream, error) { return elementary.OpenOggVorbis(f) })
}

// rtFLACFrame is a FLAC frame of bs samples (header with its CRC-8, body, CRC-16 footer), numbered num.
func rtFLACFrame(num uint64, bs int, body []byte) []byte {
	crc8 := func(b []byte) (c byte) {
		for _, x := range b {
			c ^= x
			for range 8 {
				c = c<<1 ^ byte(0x07*int(c>>7))
			}
		}
		return c
	}
	crc16 := func(b []byte) (c uint16) {
		for _, x := range b {
			c ^= uint16(x) << 8
			for range 8 {
				c = c<<1 ^ uint16(0x8005*int(c>>15))
			}
		}
		return c
	}
	h := []byte{0xFF, 0xF8, 7 << 4, 1 << 4, byte(num)} // block size on 16 bits, rate from STREAMINFO, 2 channels
	h = binary.BigEndian.AppendUint16(h, uint16(bs-1))
	f := append(append(h, crc8(h)), body...)
	return binary.BigEndian.AppendUint16(f, crc16(f))
}

func TestElementaryRoundTripFLAC(t *testing.T) {
	si := []byte{0, 0, 0, 34, 0x10, 0, 0x10, 0, 0, 0, 0, 0, 0, 0}
	si = binary.BigEndian.AppendUint64(si, uint64(44100)<<44|uint64(1)<<41|uint64(15)<<36)
	si = append(si, make([]byte, 16)...)
	cp := append(append([]byte("fLaC"), si...), 0x84, 0, 0, 4, 'm', 'k', 'v', 'g') // a last VORBIS_COMMENT block
	track := mkv.Track{ID: 1, Type: mkv.AudioTrack, Codec: "flac", CodecPrivate: cp, SampleRate: f64(44100), Channels: u8(2), BitDepth: u8(16)}
	var data [][]byte
	var starts []int64
	for i := range 21 {
		bs := 4096
		if i == 20 {
			bs = 1234
		}
		body := bytes.Repeat([]byte{byte(i)}, 10+i)
		if i == 3 { // a false sync: the next frame's header inside this one's audio
			body = append(body, rtFLACFrame(4, 4096, nil)[:8]...)
		}
		data, starts = append(data, rtFLACFrame(uint64(i), bs, body)), append(starts, int64(i)*4096)
	}
	roundTripElementary(t, track, rtBlocks(44100, data, starts), "1.flac", func(f *os.File) (elementary.Stream, error) { return elementary.OpenFLAC(f) })
}

func TestElementaryRoundTripALAC(t *testing.T) {
	cfg := binary.BigEndian.AppendUint32(nil, 4096)
	cfg = append(cfg, 0, 16, 40, 10, 14, 2, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0)
	cfg = binary.BigEndian.AppendUint32(cfg, 44100)
	track := mkv.Track{ID: 1, Type: mkv.AudioTrack, Codec: "A_ALAC", CodecPrivate: cfg, SampleRate: f64(44100), Channels: u8(2), BitDepth: u8(16)}
	var data [][]byte
	var starts []int64
	for i := range 15 {
		data, starts = append(data, bytes.Repeat([]byte{byte(i + 1)}, []int{3, 200, 17000}[i%3]+i)), append(starts, int64(i)*4096)
	}
	roundTripElementary(t, track, rtBlocks(44100, data, starts), "1.caf", func(f *os.File) (elementary.Stream, error) { return elementary.OpenCAF(f) })
}
