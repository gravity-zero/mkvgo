package elementary

import (
	"bytes"
	"io"
	"testing"
)

// mpaTestFrame is a frame of zeros behind the header head, at the size the header states.
func mpaTestFrame(t *testing.T, head [4]byte) []byte {
	t.Helper()
	h, ok := parseMPAHeader(head[:])
	if !ok {
		t.Fatalf("header % x is no frame", head)
	}
	return append(head[:], make([]byte, h.size-4)...)
}

// TestMPAInfoFrameIsReadBack: the Info frame written ahead of a layer 3 stream is passed over by OpenMPA, which
// reads from it the priming and the end trim it was given, in MPEG-1 stereo, MPEG-1 mono and MPEG-2 mono.
func TestMPAInfoFrameIsReadBack(t *testing.T) {
	for name, head := range map[string][4]byte{
		"mpeg1 stereo": {0xFF, 0xFB, 0x90, 0x00},
		"mpeg1 mono":   {0xFF, 0xFB, 0x92, 0xC0},
		"mpeg2 mono":   {0xFF, 0xF3, 0x84, 0xC0},
	} {
		t.Run(name, func(t *testing.T) {
			frame := mpaTestFrame(t, head)
			h, _ := parseMPAHeader(frame)
			ns := func(samples int64) int64 { return (samples*1_000_000_000 + h.rate/2) / h.rate }
			for _, tc := range []struct{ priming, trim int64 }{{1105, 875}, {0, 875}, {1105, 0}, {0, 0}} {
				info := NewMPAInfo(frame)
				if HoldsMPAInfo(frame) || !HoldsMPAInfo(info) {
					t.Fatalf("an audio frame taken for an Info frame, or the Info frame not told as one")
				}
				if ih, ok := parseMPAHeader(info); !ok || !h.continues(ih) || ih.channels != h.channels || len(info) != ih.size {
					t.Fatalf("the info frame % x does not continue the stream", info[:4])
				}
				FillMPAInfo(info, 20, uint32(len(info)+20*len(frame)), ns(tc.priming), ns(tc.trim))
				s, err := OpenMPA(bytes.NewReader(append(info, bytes.Repeat(frame, 20)...)))
				if err != nil {
					t.Fatal(err)
				}
				wantPriming := tc.priming
				if tc.priming == 0 && tc.trim > 0 {
					wantPriming = mpaDecoderDelay // a frame that states a trim states the decoder's delay with it
				}
				if got := s.(Primed).PrimingNs(); got != ns(wantPriming) {
					t.Errorf("priming %d trim %d: priming read back as %d ns, want %d", tc.priming, tc.trim, got, ns(wantPriming))
				}
				blocks, err := readAllFrames(t, s)
				if err != io.EOF || len(blocks) != 20 {
					t.Fatalf("%d frames, %v: want the 20 audio frames", len(blocks), err)
				}
				var trimmed int64
				for _, b := range blocks {
					trimmed += b.DiscardPaddingNs
				}
				if d := trimmed - ns(tc.trim); d < -1 || d > 1 {
					t.Errorf("priming %d trim %d: %d ns trimmed, want %d", tc.priming, tc.trim, trimmed, ns(tc.trim))
				}
			}
		})
	}
}

// TestMPAInfoOnlyForLayer3: a layer 2 frame, or what is no frame, gets no Info frame.
func TestMPAInfoOnlyForLayer3(t *testing.T) {
	for name, first := range map[string][]byte{"layer 2": {0xFF, 0xFD, 0x90, 0x00}, "no frame": {1, 2, 3, 4}, "empty": nil} {
		if info := NewMPAInfo(first); info != nil {
			t.Errorf("%s: an Info frame of %d bytes", name, len(info))
		}
	}
}
