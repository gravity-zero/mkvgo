// Package ogg holds the Ogg page checksum and the sample count of the Opus packets Ogg carries.
package ogg

// crcTable is the Ogg page checksum's table: CRC-32, polynomial 0x04C11DB7, unreflected, initial 0.
var crcTable = func() (t [256]uint32) {
	for i := range t {
		r := uint32(i) << 24
		for range 8 {
			r = r<<1 ^ 0x04C11DB7*(r>>31)
		}
		t[i] = r
	}
	return t
}()

// CRC continues the Ogg page checksum c over b; a page's starts from 0 with its checksum field zeroed.
func CRC(c uint32, b []byte) uint32 {
	for _, x := range b {
		c = c<<8 ^ crcTable[byte(c>>24)^x]
	}
	return c
}

// OpusPacketSamples is how many 48 kHz samples an Opus packet decodes to, from its TOC byte and frame count
// (RFC 6716 3.1); 0 for an empty or malformed packet.
func OpusPacketSamples(p []byte) int {
	if len(p) == 0 {
		return 0
	}
	cfg := p[0] >> 3
	var per int
	switch {
	case cfg < 12: // SILK: 10, 20, 40, 60 ms
		per = [4]int{480, 960, 1920, 2880}[cfg&3]
	case cfg < 16: // hybrid: 10, 20 ms
		per = [2]int{480, 960}[cfg&1]
	default: // CELT: 2.5, 5, 10, 20 ms
		per = [4]int{120, 240, 480, 960}[cfg&3]
	}
	switch p[0] & 3 {
	case 0:
		return per
	case 1, 2:
		return 2 * per
	}
	if len(p) < 2 {
		return 0
	}
	return int(p[1]&0x3F) * per
}
