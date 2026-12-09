package elementary

import (
	"io"
	"testing"
)

// FuzzOpenH264: any input read as H.264 Annex-B gives frames and an end, never a panic, within its allocation bound.
func FuzzOpenH264(f *testing.F) {
	g, _ := h26xAVCGOP(1)
	gop := h26xAnnexB(append([][]byte{h26xAVCSPS(h26xAVCDefaults()), h26xAVCPPS()}, g...)...)
	f.Add(gop)
	f.Add(gop[:len(gop)-3])
	o := h26xAVCDefaults()
	o.pocType, o.refOffsets, o.offNonRef, o.timing = 1, []int32{4, -1, 7}, -2, false
	f.Add(h26xAnnexB(h26xAVCSPS(o), h26xAVCPPS(), h26xAVCSlice(true, 3, 2, 0, 0, 1, 0, false, 1), h26xAVCSlice(false, 0, 1, 1, 0, 1, -3, false, 2)))
	o = h26xAVCDefaults()
	o.pocType, o.reorder = 2, -1
	f.Add(h26xAnnexB([]byte{0x09, 0xF0}, h26xAVCSPS(o), h26xAVCPPS(), []byte{0x06, 5, 1, 0, 0x80}, h26xAVCSlice(true, 3, 2, 0, 0, 2, 0, false, 1), []byte{0x0A}))
	f.Add([]byte{0, 0, 1, 0x67, 0, 0, 0, 1, 0x68, 0, 0, 1, 0x65})
	f.Fuzz(func(t *testing.T, data []byte) {
		fuzzStream(t, data, func(r io.Reader) (Stream, error) { return OpenH264(r, 25) }, false)
		sniffH264(data)
	})
}

// FuzzOpenHEVC: any input read as HEVC Annex-B gives frames and an end, never a panic, within its allocation bound.
func FuzzOpenHEVC(f *testing.F) {
	o := h26xHEVCDefaults()
	sei := h26xNALUnit(h26xHEVCHeader(39), []byte{5, 2, 0xAB, 0xCD, 0x80})
	open := h26xAnnexB(h26xHEVCVPS(o), h26xHEVCSPS(o), h26xHEVCPPS(), sei, h26xHEVCSlice(21, true, false, 0, 2, 8, 1),
		h26xHEVCSlice(8, true, false, 0, 0, 6, 2), h26xHEVCSlice(8, false, true, 5, 0, 0, 3), h26xHEVCSlice(1, true, false, 0, 1, 12, 4),
		h26xHEVCHeader(36), h26xHEVCSlice(19, true, false, 0, 2, 0, 5))
	f.Add(open)
	f.Add(open[:len(open)-2])
	o.spsTiming, o.vpsTiming = false, true
	f.Add(h26xHEVCStream(o, h26xHEVCSlice(20, true, false, 0, 2, 0, 1), []byte{0x02, 0x09, 0xAA}, h26xNALUnit(h26xHEVCHeader(40), []byte{1, 1, 0, 0x80})))
	f.Add([]byte{0, 0, 1, 0x40, 1, 0, 0, 1, 0x42, 1, 0, 0, 1, 0x44, 1, 0, 0, 1, 0x26, 1})
	f.Fuzz(func(t *testing.T, data []byte) {
		fuzzStream(t, data, func(r io.Reader) (Stream, error) { return OpenHEVC(r, 25) }, false)
		sniffHEVC(data)
	})
}
