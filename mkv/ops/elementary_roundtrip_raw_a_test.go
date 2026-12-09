package ops

import (
	"bytes"
	"context"
	"io"
	"math"
	"os"
	"path/filepath"
	"testing"

	"github.com/gravity-zero/mkvgo/internal/elementary"
	"github.com/gravity-zero/mkvgo/mkv"
	"github.com/gravity-zero/mkvgo/mkv/reader"
)

// obuRTOpen demuxes src and opens the .obu its track 1 went to at frameRate.
func obuRTOpen(t *testing.T, src string, frameRate float64) elementary.Stream {
	t.Helper()
	f, err := os.Open(filepath.Join(demuxTo(t, src, false), "1.obu"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { f.Close() })
	s, err := elementary.OpenOBU(f, frameRate)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// TestElementaryOBURoundTripFixture: the AV1 track of av1.mkv demuxed to .obu reads back as the same av1C header,
// picture size and frame rate, and the same blocks, keyframes and times; its sequence header states no rate, so it is
// given.
func TestElementaryOBURoundTripFixture(t *testing.T) {
	src := filepath.Join(t.TempDir(), "av1.mkv")
	data, err := os.ReadFile("../../internal/testdata/av1.mkv")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(src, data, 0o644); err != nil {
		t.Fatal(err)
	}
	c, err := reader.Open(context.Background(), src)
	if err != nil {
		t.Fatal(err)
	}
	want := c.Tracks[0]
	if want.Codec != "av1" || want.DefaultDurationNs == 0 {
		t.Fatalf("fixture track %+v", want)
	}
	rate := 1e9 / float64(want.DefaultDurationNs)
	s := obuRTOpen(t, src, math.Round(rate*1000)/1000)
	got := s.Track()
	blocks0 := collectAllBlocks(t, src)
	// the fixture's av1C holds a sequence header that differs from the one its key frame carries (70 0b e0 there, 71 2b e4
	// in the stream): an .obu keeps only the stream's, which the av1C read back holds behind the same 4-byte header
	streamSeq := blocks0[0].Data[:len(want.CodecPrivate)-4]
	if bytes.Equal(streamSeq, want.CodecPrivate[4:]) {
		t.Fatal("the fixture's av1C now matches its stream: compare the whole CodecPrivate")
	}
	if got.Codec != "av1" || !bytes.Equal(got.CodecPrivate[:4], want.CodecPrivate[:4]) || !bytes.Equal(got.CodecPrivate[4:], streamSeq) ||
		*got.Width != *want.Width || *got.Height != *want.Height ||
		max(got.DefaultDurationNs-want.DefaultDurationNs, want.DefaultDurationNs-got.DefaultDurationNs) > 1 { // the source's is truncated, not rounded
		t.Fatalf("track read back %s % x %dx%d %d ns\nsource %s % x %dx%d %d ns", got.Codec, got.CodecPrivate, *got.Width, *got.Height, got.DefaultDurationNs,
			want.Codec, want.CodecPrivate, *want.Width, *want.Height, want.DefaultDurationNs)
	}
	var blocks []mkv.Block
	for _, b := range blocks0 {
		if b.TrackNumber == want.ID {
			blocks = append(blocks, b)
		}
	}
	frames := readStream(t, s)
	if len(frames) != len(blocks) || len(blocks) < 20 {
		t.Fatalf("%d units read back, %d blocks", len(frames), len(blocks))
	}
	for i, f := range frames {
		if !bytes.Equal(f.Data, blocks[i].Data) || f.Keyframe != blocks[i].Keyframe || f.Timecode != blocks[i].Timecode {
			t.Errorf("unit %d: tc %d (want %d) key %v (want %v) %d bytes (want %d)", i, f.Timecode, blocks[i].Timecode, f.Keyframe, blocks[i].Keyframe, len(f.Data), len(blocks[i].Data))
		}
	}
}

// TestElementaryOBUWriterAdditions: what Demux adds to or drops from a block comes back so: a keyframe stored without
// its sequence header reads back with the av1C's ahead of it, and a block that kept its temporal delimiter without it.
func TestElementaryOBUWriterAdditions(t *testing.T) {
	seq := []byte{0x0A, 0x0A, 0x00, 0x00, 0x00, 0x03, 0xb4, 0xff, 0x70, 0x0b, 0xe0, 0x01}
	tr := mkv.Track{ID: 1, Type: mkv.VideoTrack, Codec: "av1", CodecPrivate: append([]byte{0x81, 0x00, 0x0C, 0x00}, seq...), Width: u32(160), Height: u32(120)}
	key := []byte{0x32, 0x03, 0x10, 0xAA, 0xBB}
	inter := []byte{0x32, 0x02, 0x30, 0xCC}
	blocks := []mkv.Block{
		{TrackNumber: 1, Timecode: 0, Keyframe: true, Data: key},
		{TrackNumber: 1, Timecode: 40, Data: append([]byte{0x12, 0x00}, inter...)},
		{TrackNumber: 1, Timecode: 80, Data: inter},
	}
	var sets [][]mkv.Block
	sets = append(sets, blocks)
	src := buildMultiClusterMKV(t, t.TempDir(), "src.mkv", []mkv.Track{tr}, sets, 120)
	s := obuRTOpen(t, src, 25)
	frames := readStream(t, s)
	want := [][]byte{append(append([]byte{}, seq...), key...), inter, inter}
	if len(frames) != 3 {
		t.Fatalf("%d units", len(frames))
	}
	for i, f := range frames {
		if !bytes.Equal(f.Data, want[i]) || f.Timecode != blocks[i].Timecode || f.Keyframe != blocks[i].Keyframe {
			t.Errorf("unit %d: tc %d key %v % x", i, f.Timecode, f.Keyframe, f.Data)
		}
	}
}

// m4vRTBits writes bits MSB first, then next_start_code()'s stuffing.
type m4vRTBits struct {
	b []byte
	n int
}

func (w *m4vRTBits) put(v uint64, n int) *m4vRTBits {
	for i := n - 1; i >= 0; i-- {
		if w.n%8 == 0 {
			w.b = append(w.b, 0)
		}
		if v>>uint(i)&1 == 1 {
			w.b[len(w.b)-1] |= 1 << (7 - w.n%8)
		}
		w.n++
	}
	return w
}

func (w *m4vRTBits) aligned() []byte {
	w.put(0, 1)
	for w.n%8 != 0 {
		w.put(1, 1)
	}
	return w.b
}

// TestElementaryM4VRoundTrip: a synthetic MPEG-4 Part 2 track (no fixture holds one) in decode order, B-VOPs among
// its frames, a GOV ahead of every I-VOP, demuxed to .m4v reads back as the same headers, picture size, frame rate,
// frames, keyframes and times, the B-VOPs' earlier times included.
func TestElementaryM4VRoundTrip(t *testing.T) {
	const res, step = 24000, 1001
	vol := (&m4vRTBits{}).put(0, 1).put(0x11, 8).put(0, 1).put(1, 4).put(1, 1).put(1, 2).put(0, 2).put(0, 2).
		put(1, 1).put(res, 16).put(1, 1).put(1, 1).put(step, 15).put(1, 1).put(640, 13).put(1, 1).put(352, 13).put(1, 1).put(0, 1).put(1, 1).aligned()
	headers := bytes.Join([][]byte{{0, 0, 1, 0xB0, 0xF5}, {0, 0, 1, 0xB5, 0x09}, {0, 0, 1, 0x00}, {0, 0, 1, 0x20}, vol}, nil)
	tr := mkv.Track{ID: 1, Type: mkv.VideoTrack, Codec: "V_MPEG4/ISO/ASP", CodecPrivate: headers, Width: u32(640), Height: u32(352)}
	var base, lastBase int64
	vop := func(typ int, d int64) mkv.Block {
		ticks := d * step
		sec := ticks / res
		incr := sec - lastBase
		if typ != 2 {
			incr = sec - base
			lastBase, base = base, sec
		}
		w := (&m4vRTBits{}).put(uint64(typ), 2)
		for range incr {
			w.put(1, 1)
		}
		body := w.put(0, 1).put(1, 1).put(uint64(ticks%res), 15).put(1, 1).put(1, 1).aligned()
		for i := range 30 + int(d)*3 {
			body = append(body, byte(0x41+(i+int(d))%60))
		}
		return mkv.Block{TrackNumber: 1, Timecode: int64(math.Round(float64(ticks) * 1000 / res)), Keyframe: typ == 0, Data: append([]byte{0, 0, 1, 0xB6}, body...)}
	}
	var blocks []mkv.Block
	for gop := int64(0); gop < 5; gop++ {
		d0 := gop * 12
		gov := (&m4vRTBits{}).put(0, 5).put(0, 6).put(1, 1).put(uint64(d0*step/res), 6).put(1, 1).put(0, 1).aligned()
		base = d0 * step / res
		i := vop(0, d0)
		i.Data = append(append([]byte{0, 0, 1, 0xB3}, gov...), i.Data...)
		blocks = append(blocks, i)
		for p := d0 + 3; p < d0+12; p += 3 {
			blocks = append(blocks, vop(1, p), vop(2, p-2), vop(2, p-1))
		}
	}
	s := demuxBlocks(t, tr, blocks, "m4v", func(r io.Reader) (elementary.Stream, error) { return elementary.OpenM4V(r, 0) })
	got := s.Track()
	if got.Codec != tr.Codec || !bytes.Equal(got.CodecPrivate, headers) || *got.Width != 640 || *got.Height != 352 || got.DefaultDurationNs != 41708333 {
		t.Fatalf("track read back %+v", got)
	}
	frames := readStream(t, s)
	if len(frames) != len(blocks) {
		t.Fatalf("%d frames, want %d", len(frames), len(blocks))
	}
	for i, f := range frames {
		if !bytes.Equal(f.Data, blocks[i].Data) || f.Keyframe != blocks[i].Keyframe || f.Timecode != blocks[i].Timecode {
			t.Errorf("frame %d: tc %d (want %d) key %v %d bytes (want %d)", i, f.Timecode, blocks[i].Timecode, f.Keyframe, len(f.Data), len(blocks[i].Data))
		}
	}
}
