package elementary

import (
	"bytes"
	"strings"
	"testing"
)

// TestH264StartsAtItsFirstKeyframe: what a stream holds before its first IDR picture is passed over and counted; the
// frames from the IDR on come out as they do from a stream that opens on it.
func TestH264StartsAtItsFirstKeyframe(t *testing.T) {
	sps, pps := h26xAVCSPS(h26xAVCDefaults()), h26xAVCPPS()
	g, _ := h26xAVCGOP(1)
	p := h26xAVCSlice(false, 2, 0, 1, 2, 0, 0, false, 9)
	whole, err := OpenH264(bytes.NewReader(h26xAnnexB(append([][]byte{sps, pps}, g...)...)), 25)
	if err != nil {
		t.Fatal(err)
	}
	want, err := h26xReadAll(t, whole)
	if err != nil {
		t.Fatal(err)
	}
	for name, head := range map[string][][]byte{
		"slices without their parameter sets": {p, p},
		"a picture that is no keyframe":       {sps, pps, p},
	} {
		s, err := OpenH264(bytes.NewReader(h26xAnnexB(append(append(head, sps, pps), g...)...)), 25)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		hs, ok := s.(HeadSkipper)
		if !ok || hs.SkippedHead() <= 0 {
			t.Fatalf("%s: the reader does not say it passed over the head", name)
		}
		got, err := h26xReadAll(t, s)
		if err != nil || len(got) != len(want) {
			t.Fatalf("%s: %v, %d frames, want %d", name, err, len(got), len(want))
		}
		for i := range got {
			if got[i].tc != want[i].tc || got[i].key != want[i].key || !bytes.Equal(got[i].data, want[i].data) {
				t.Fatalf("%s: frame %d differs from the stream that opens on the keyframe", name, i)
			}
		}
	}
	if hs, ok := whole.(HeadSkipper); !ok || hs.SkippedHead() != 0 {
		t.Fatal("a stream that opens on its keyframe says it passed over bytes")
	}
	_, err = OpenH264(bytes.NewReader(h26xAnnexB(sps, pps, p, p)), 25)
	if err == nil || !strings.Contains(err.Error(), "holds no keyframe") {
		t.Fatalf("got %v, want a refusal of a stream with no keyframe", err)
	}
}
