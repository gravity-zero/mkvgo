package elementary

import (
	"bytes"
	"io"
	"testing"
)

// FuzzOpenOBU: any input read as an AV1 .obu stream gives units and an end, never a panic, within its allocation
// bound, whether the frame rate is given or not.
func FuzzOpenOBU(f *testing.F) {
	seq := obuOBU(obuTypeSequenceHeader, obuSeqPayload(obuSeqSpec{timing: true, equal: true, units: 1001, scale: 30000}))
	two := obuStreamOf(obuJoin(seq, obuFrame(0x10, 20)), obuFrame(0x30, 9), obuOBU(obuTypeFrameHeader, []byte{0x80}))
	f.Add(two, 0.0)
	f.Add(two[:len(two)-2], 0.0)
	f.Add(obuStreamOf(obuJoin(obuOBU(obuTypeSequenceHeader, obuFixtureSeq), obuFrame(0x10, 3)), obuFrame(0x30, 3)), 25.0)
	f.Add(obuStreamOf(obuJoin(obuOBU(obuTypeSequenceHeader, obuSeqPayload(obuSeqSpec{reduced: true})), obuFrame(0, 2))), 1e-3)
	f.Add(obuJoin(obuTD, obuTD, []byte{0x32}, obuLeb(1<<30)), 60.0)
	f.Fuzz(func(t *testing.T, data []byte, rate float64) {
		fuzzStream(t, data, func(r io.Reader) (Stream, error) { return OpenOBU(r, rate) }, true)
	})
}

// FuzzOpenM4V: any input read as an MPEG-4 Part 2 stream gives frames and an end, never a panic, within its
// allocation bound; the timecodes may go back (B-VOPs come in decode order).
func FuzzOpenM4V(f *testing.F) {
	headers, frames := m4vGOPStream(14)
	file := m4vFile(headers, frames)
	f.Add(file, 0.0)
	f.Add(file[:len(file)-len(frames[13].data)+5], 0.0)
	f.Add(append(append([]byte{}, headers...), m4vCode(m4vUserData, []byte("DivX503b1393p"))...), 0.0)
	bad := m4vHeaders(m4vVOLHeader(m4vVOLSpec{res: 25, width: 32, height: 32, badMarker: true}))
	enc := &m4vEncoder{res: 25}
	f.Add(m4vFile(bad, []m4vTestFrame{{data: enc.vop(0, 0, true, 3)}, {data: enc.vop(2, 1, true, 3)}}), 25.0)
	f.Add(append(m4vHeaders(m4vVOLHeader(m4vVOLSpec{res: 1, width: 1, height: 1})), bytes.Repeat([]byte{0, 0, 1, m4vVOP, 0x3F, 0xFF}, 40)...), 0.0)
	f.Fuzz(func(t *testing.T, data []byte, rate float64) {
		fuzzStream(t, data, func(r io.Reader) (Stream, error) { return OpenM4V(r, rate) }, false)
	})
}
