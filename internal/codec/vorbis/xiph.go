package vorbis

// XiphLace appends n as a Xiph lacing size: a run of 255s and a final byte below 255.
func XiphLace(b []byte, n int) []byte {
	for ; n >= 255; n -= 255 {
		b = append(b, 255)
	}
	return append(b, byte(n))
}

// XiphSplit splits a Xiph-laced CodecPrivate: the count less one, the sizes of all but the last (each a run of
// 255s and a final byte), then the packets.
func XiphSplit(cp []byte) ([][]byte, bool) {
	if len(cp) < 1 {
		return nil, false
	}
	n := int(cp[0]) + 1
	pos := 1
	sizes := make([]int, n-1)
	for i := range sizes {
		for {
			if pos >= len(cp) {
				return nil, false
			}
			sizes[i] += int(cp[pos])
			pos++
			if cp[pos-1] != 255 {
				break
			}
		}
	}
	out := make([][]byte, 0, n)
	for _, sz := range sizes {
		if pos+sz > len(cp) {
			return nil, false
		}
		out = append(out, cp[pos:pos+sz])
		pos += sz
	}
	return append(out, cp[pos:]), true
}
