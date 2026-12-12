// Package av1 reads the AV1 bitstream syntax the containers need: the leb128 sizes of its OBUs.
package av1

// Leb128 reads an AV1 leb128 of at most 8 bytes from the start of b; n is 0 when b holds no complete one.
func Leb128(b []byte) (v uint64, n int) {
	for i := 0; i < 8 && i < len(b); i++ {
		v |= uint64(b[i]&0x7F) << (7 * i)
		if b[i]&0x80 == 0 {
			return v, i + 1
		}
	}
	return 0, 0
}
