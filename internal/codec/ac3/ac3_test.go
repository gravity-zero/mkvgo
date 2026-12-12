package ac3

import "testing"

// TestFrameBytes: the size is the rate's bytes for 1536 samples, the forms it is reckoned in agreeing for every code.
func TestFrameBytes(t *testing.T) {
	for fscod := -1; fscod <= 3; fscod++ {
		for code := -1; code <= 64; code++ {
			got := FrameBytes(fscod, code)
			if fscod < 0 || fscod > 2 || code < 0 || code >= 38 {
				if got != 0 {
					t.Errorf("fscod %d, code %d: %d bytes, want 0", fscod, code, got)
				}
				continue
			}
			kbps := Bitrates[code>>1]
			want := [3]int{4 * kbps, 2 * (kbps*320/147 + code&1), 6 * kbps}[fscod]
			if fscod == 1 && 2*(kbps*1000*1536/44100/16+code&1) != want {
				t.Fatalf("code %d: the 44.1 kHz forms disagree", code)
			}
			if got != want {
				t.Errorf("fscod %d, code %d: %d bytes, want %d", fscod, code, got, want)
			}
		}
	}
	if FrameBytes(0, 0) != 128 || FrameBytes(1, 37) != 2*(640*96000/44100+1) || FrameBytes(2, 37) != 3840 {
		t.Error("known sizes")
	}
}
