// Package h26x reads and writes the NAL unit syntax H.264 and HEVC share.
package h26x

// AppendRBSP appends a NAL payload to dst less its emulation prevention bytes (a 0x03 after two zero bytes).
func AppendRBSP(dst, b []byte) []byte {
	zeros := 0
	for _, c := range b {
		if zeros >= 2 && c == 3 {
			zeros = 0
			continue
		}
		if c == 0 {
			zeros++
		} else {
			zeros = 0
		}
		dst = append(dst, c)
	}
	return dst
}

// RBSP returns a NAL payload less its emulation prevention bytes, in a new slice of the payload's length.
func RBSP(b []byte) []byte { return AppendRBSP(make([]byte, 0, len(b)), b) }

// AppendRBSPPrefix appends to out, up to its capacity, the start of a NAL payload less its emulation prevention bytes.
func AppendRBSPPrefix(out, b []byte) []byte {
	zeros := 0
	for _, c := range b {
		if len(out) == cap(out) {
			break
		}
		if zeros >= 2 && c == 3 {
			zeros = 0
			continue
		}
		if c == 0 {
			zeros++
		} else {
			zeros = 0
		}
		out = append(out, c)
	}
	return out
}

// AppendEPB appends an RBSP to dst with the emulation prevention bytes a NAL unit needs; closeZero also appends a
// 0x03 after an RBSP that ends on a zero byte, so the NAL unit does not.
func AppendEPB(dst, rbsp []byte, closeZero bool) []byte {
	zeros := 0
	for _, c := range rbsp {
		if zeros >= 2 && c <= 3 {
			dst = append(dst, 3)
			zeros = 0
		}
		if c == 0 {
			zeros++
		} else {
			zeros = 0
		}
		dst = append(dst, c)
	}
	if closeZero && zeros > 0 {
		dst = append(dst, 3)
	}
	return dst
}
