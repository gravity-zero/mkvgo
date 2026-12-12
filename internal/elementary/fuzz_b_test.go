package elementary

import (
	"bytes"
	"runtime"
	"testing"

	"github.com/gravity-zero/mkvgo/internal/costguard"
)

// fuzzOpened reads every frame open returns, checking the contract on hostile input: no panic, allocation bounded by
// the caps rather than by lengths the input states, timecodes that never go back, no empty frame.
func fuzzOpened(t *testing.T, b []byte, open func([]byte) (Stream, error)) {
	fuzzOpenedFrames(t, b, true, open)
}

// fuzzOpenedFrames is fuzzOpened for a format whose frames are not all keyframes when allKeys is false.
func fuzzOpenedFrames(t *testing.T, b []byte, allKeys bool, open func([]byte) (Stream, error)) {
	costguard.Fuzz(t, len(b), func() {
		var before, after runtime.MemStats
		runtime.ReadMemStats(&before)
		s, err := open(b)
		if err != nil {
			return
		}
		tr := s.Track()
		if tr.ID != 1 || tr.Codec == "" {
			t.Fatalf("track %+v", tr)
		}
		last := int64(-1)
		for range 1 << 16 {
			blk, err := s.Next()
			if err != nil {
				break
			}
			if len(blk.Data) == 0 || blk.Timecode < last || blk.TrackNumber != 1 || allKeys && !blk.Keyframe || blk.BlockTimecode != blk.Timecode {
				t.Fatalf("frame tc %d after %d, %d bytes", blk.Timecode, last, len(blk.Data))
			}
			last = blk.Timecode
		}
		runtime.ReadMemStats(&after)
		if grown := after.TotalAlloc - before.TotalAlloc; grown > 64<<20+64*uint64(len(b)) {
			t.Fatalf("%d bytes of input allocated %d", len(b), grown)
		}
	})
}

func FuzzOpenFLAC(f *testing.F) {
	si := flacStreamInfo(44100, 4096, 4096, 0, true)
	f.Add(flacFile(si, flacFrame(0, false, 4096, []byte{1, 2, 3}), flacFrame(1, false, 100, []byte{4})))
	f.Add(flacFile(flacStreamInfo(1000, 500, 2000, 0, true), flacFrame(0, true, 1000, []byte{1}), flacFrame(1000, true, 2000, []byte{2})))
	f.Add(append([]byte("ID3\x04\x00\x00\x00\x00\x00\x01\x00"), flacFile(si, flacFrame(0, false, 4096, nil))...))
	f.Add(flacFile(si))
	f.Add([]byte("fLaC"))
	f.Fuzz(func(t *testing.T, b []byte) {
		fuzzOpened(t, b, func(b []byte) (Stream, error) { return OpenFLAC(bytes.NewReader(b)) })
	})
}

func FuzzOpenOgg(f *testing.F) {
	f.Add(oggFile(onePerPage([][]byte{opusHead, opusTags, {0xFC, 1}, {0xFF, 0x03, 2}}, []int64{0, 0, 960, 3800})...))
	ident, setup := vorbisIdent(44100, 8, 11), vorbisSetup(false, true)
	f.Add(oggFile(onePerPage([][]byte{ident, vorbisComment, setup, {0, 1}, {2, 2}, {0, 3}}, []int64{0, 0, 0, 0, 576, 1100})...))
	f.Add(oggFile(onePerPage([][]byte{ident, vorbisComment, []byte("\x05vorbis"), {0, 1}}, []int64{0, 0, 0, 4410})...))
	f.Add(oggFile(oggTestPage{packets: [][]byte{opusHead}, flags: 2}, oggTestPage{packets: [][]byte{opusTags, {0xFC}}, granule: -1, open: true}))
	theora := append([]byte("\x80theora\x03\x02\x01"), make([]byte, 32)...)
	theora[16], theora[19], theora[25], theora[29], theora[41] = 64, 48, 25, 1, 6<<5 // 64x48, 25 fps, a 6-bit keyframe shift
	f.Add(oggFile(onePerPage([][]byte{theora, []byte("\x81theora"), []byte("\x82theora"), {0x00, 1}, {0x40, 2}, {0x40}}, []int64{0, 0, 0, 1 << 6, 1<<6 | 1, 1<<6 | 2})...))
	f.Fuzz(func(t *testing.T, b []byte) {
		fuzzOpenedFrames(t, b, false, func(b []byte) (Stream, error) { return OpenOgg(bytes.NewReader(b)) })
	})
}

func FuzzOpenCAF(f *testing.F) {
	cfg := alacConfig(4096, 16, 2, 44100)
	packets := [][]byte{{1, 2, 3}, bytes.Repeat([]byte{4}, 200)}
	f.Add(cafBytes(cafSpec{format: "alac", cookie: cfg, packets: packets}))
	f.Add(cafBytes(cafSpec{format: "alac", cookie: cfg, packets: packets, paktFirst: true, extra: "free", remainder: 100}))
	f.Add(cafBytes(cafSpec{format: "alac", cookie: cfg, packets: packets, sizeUnknown: true}))
	f.Fuzz(func(t *testing.T, b []byte) {
		fuzzOpened(t, b, func(b []byte) (Stream, error) { return OpenCAF(bytes.NewReader(b)) })
	})
}
