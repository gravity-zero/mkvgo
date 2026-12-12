package elementary

import (
	"bytes"
	"io"
	"runtime"
	"testing"

	"github.com/gravity-zero/mkvgo/internal/costguard"
)

// fuzzStream opens data with open and reads it to its end: no panic, every frame non-empty, timecodes non-decreasing
// when the stream is audio, and the allocation bounded by the caps whatever the lengths the input states.
func fuzzStream(t *testing.T, data []byte, open func(io.Reader) (Stream, error), audio bool) {
	costguard.Fuzz(t, len(data), func() {
		var before, after runtime.MemStats
		runtime.ReadMemStats(&before)
		s, err := open(bytes.NewReader(data))
		if err != nil {
			return
		}
		prev := int64(-1 << 63)
		for {
			b, err := s.Next()
			if err != nil {
				if _, again := s.Next(); again == nil {
					t.Fatalf("a frame after the error %v", err)
				}
				break
			}
			if len(b.Data) == 0 {
				t.Fatal("an empty frame")
			}
			if audio && b.Timecode < prev {
				t.Fatalf("timecode %d after %d", b.Timecode, prev)
			}
			prev = b.Timecode
		}
		runtime.ReadMemStats(&after)
		if spent := after.TotalAlloc - before.TotalAlloc; spent > 16<<20+16*uint64(len(data)) {
			t.Fatalf("%d bytes allocated for a %d-byte input", spent, len(data))
		}
	})
}

// FuzzOpenADTS: any input read as ADTS gives frames and an end, never a panic, within its allocation bound.
func FuzzOpenADTS(f *testing.F) {
	two := append(adtsFrame(1, 3, 2, payloadN(0, 20), false, 0), adtsFrame(1, 3, 2, payloadN(1, 20), true, 0)...)
	f.Add(two)
	f.Add(two[:30])
	f.Add(append([]byte{'I', 'D', '3', 4, 0, 0x10, 0, 0, 0, 2, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0}, two...))
	f.Add(adtsFrame(0, 11, 7, payloadN(2, 3), false, 1))
	f.Add(append(adtsFrame(1, 3, 2, payloadN(0, 2), false, 0), adtsFrame(1, 3, 1, payloadN(0, 2), false, 0)...))
	f.Fuzz(func(t *testing.T, data []byte) { fuzzStream(t, data, OpenADTS, true) })
}

// FuzzOpenIVF: any input read as IVF gives frames and an end, never a panic, within its allocation bound.
func FuzzOpenIVF(f *testing.F) {
	f.Add(ivfFile("VP90", 1000, 1, []ivfTestFrame{{0, []byte{0x82, 1}}, {40, nil}, {-3, []byte{0x86, 2, 3}}}))
	f.Add(ivfFile("VP80", 30000, 1001, []ivfTestFrame{{0, []byte{0x10}}, {1 << 62, []byte{0x11}}}))
	f.Add(ivfFile("VP80", 1, 0xFFFFFFFF, []ivfTestFrame{{1 << 40, []byte{0x10}}}))
	f.Add(append(ivfFile("VP90", 1000, 1, nil), 0xF0, 0xFF, 0xFF, 0x03, 0, 0, 0, 0, 0, 0, 0, 0, 1))
	f.Fuzz(func(t *testing.T, data []byte) { fuzzStream(t, data, OpenIVF, false) })
}

// FuzzOpenWAV: any input read as WAV gives frames and an end, never a panic, within its allocation bound.
func FuzzOpenWAV(f *testing.F) {
	fmtc := riffChunk("fmt ", wavFmt(1, 2, 48000, 16, false, 0))
	f.Add(wavFile(fmtc, riffChunk("LIST", []byte("odd")), riffChunk("data", pcmBytes(4*1000+3))))
	f.Add(append(wavFile(fmtc, []byte("data\x00\x00\x00\x00")), pcmBytes(301)...))
	f.Add(wavFile(riffChunk("fmt ", wavFmt(0xFFFE, 255, 768000, 64, true, 3)), riffChunk("data", pcmBytes(64))))
	f.Add(append([]byte("RF64\xff\xff\xff\xffWAVE"), riffChunk("ds64", make([]byte, 28))...))
	f.Fuzz(func(t *testing.T, data []byte) { fuzzStream(t, data, OpenWAV, true) })
}
