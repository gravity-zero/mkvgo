package mp4

import "testing"

// TestReadLEB128Refusals: a size cut short and one past 8 bytes are refused, each with its own message.
func TestReadLEB128Refusals(t *testing.T) {
	cont := []byte{0x80, 0x80, 0x80, 0x80, 0x80, 0x80, 0x80, 0x80, 0x80}
	for n := 0; n <= len(cont); n++ {
		want := "mp4: cenc: av1: truncated leb128 in OBU size field"
		if n >= 8 {
			want = "mp4: cenc: av1: leb128 exceeds the 8-byte maximum"
		}
		if v, k, err := readLEB128(cont[:n]); err == nil || err.Error() != want || v != 0 || k != 0 {
			t.Errorf("%d bytes: %d, %d, %v; want %q", n, v, k, err, want)
		}
	}
	if v, k, err := readLEB128([]byte{0x81, 0x01, 0xFF}); err != nil || v != 129 || k != 2 {
		t.Errorf("129: %d, %d, %v", v, k, err)
	}
}
