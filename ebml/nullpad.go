package ebml

import "io"

// MaxNullPad is the longest run of null bytes between two elements a walk steps over as padding: an element that
// declares fewer bytes than it holds (a Void, on real files) leaves such a run. No element starts on 0x00. A longer
// run is a zeroed region, media lost, and stays damage.
const MaxNullPad = 64

// NullPadLen is the length of the run of null bytes that opens b, when it is at most MaxNullPad long and b holds the
// byte that ends it; 0 otherwise.
func NullPadLen(b []byte) int {
	for i, c := range b[:min(len(b), MaxNullPad+1)] {
		if c != 0 {
			return i
		}
	}
	return 0
}

// NullPadAt is NullPadLen of the bytes at off in r, 0 unless the byte that ends the run lies before end (end < 0: no
// bound). The read position is left anywhere.
func NullPadAt(r io.ReadSeeker, off, end int64) int64 {
	if _, err := r.Seek(off, io.SeekStart); err != nil {
		return 0
	}
	var buf [MaxNullPad + 1]byte
	n, _ := io.ReadFull(r, buf[:])
	pad := int64(NullPadLen(buf[:n]))
	if end >= 0 && off+pad >= end {
		return 0
	}
	return pad
}
