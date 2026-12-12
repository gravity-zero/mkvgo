package ops

import (
	"testing"
	"time"
)

// TestHEVCSPSOfAHugePictureIsReadInBoundedTime: an SPS coding a picture 2^31 samples wide is read and answered; the
// count of its coding tree blocks no longer runs past 32 bits, where the read never came back.
func TestHEVCSPSOfAHugePictureIsReadInBoundedTime(t *testing.T) {
	rbsp := []byte{0x01, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0xa0, 0, 0, 0, 0x10, 0, 0, 0, 0x20, 0x49, 0x65, 0xff, 0xfc}
	done := make(chan int, 1)
	go func() {
		_, s, _ := parseHEVCSPSForPOC(rbsp)
		done <- s.sliceAddrBits
	}()
	select {
	case bits := <-done:
		if bits < 32 {
			t.Fatalf("%d bits of slice address, want the 32 or more a picture of over 2^31 coding tree blocks takes", bits)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("the SPS read did not come back in 2 s")
	}
}
