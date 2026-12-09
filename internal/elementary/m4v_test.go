package elementary

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"math"
	"math/bits"
	"strings"
	"testing"
)

// m4vAlign ends a header with next_start_code()'s stuffing: a 0, then 1s to the byte boundary.
func m4vAlign(w *obuBitWriter) []byte {
	w.put(0, 1)
	for w.n%8 != 0 {
		w.put(1, 1)
	}
	return w.b
}

func m4vCode(c byte, body []byte) []byte { return append([]byte{0, 0, 1, c}, body...) }

// m4vVOLSpec is a VOL m4vVOLHeader writes: rectangular, ASP, with an object layer identifier and control parameters.
type m4vVOLSpec struct {
	res, fixed    uint32
	width, height uint32
	badMarker     bool
}

func m4vVOLHeader(c m4vVOLSpec) []byte {
	w := &obuBitWriter{}
	w.put(0, 1)    // random_accessible_vol
	w.put(0x11, 8) // Advanced Simple
	w.put(1, 1)    // is_object_layer_identifier
	w.put(5, 4)
	w.put(1, 3)
	w.put(0xF, 4) // extended PAR
	w.put(0x0A0B, 16)
	w.put(1, 1) // vol_control_parameters
	w.put(1, 2)
	w.put(0, 1)
	w.put(0, 1) // no vbv_parameters
	w.put(0, 2) // rectangular
	w.put(1, 1)
	w.put(uint64(c.res), 16)
	if c.badMarker {
		w.put(0, 1)
	} else {
		w.put(1, 1)
	}
	nb := max(bits.Len32(c.res-1), 1)
	if c.fixed > 0 {
		w.put(1, 1)
		w.put(uint64(c.fixed), nb)
	} else {
		w.put(0, 1)
	}
	w.put(1, 1)
	w.put(uint64(c.width), 13)
	w.put(1, 1)
	w.put(uint64(c.height), 13)
	w.put(1, 1)
	w.put(0, 1) // interlaced
	w.put(1, 1) // obmc_disable
	return m4vCode(0x20, m4vAlign(w))
}

// m4vHeaders is a VOS (Advanced Simple level 5), a visual object, a video object, then the VOL.
func m4vHeaders(vol []byte) []byte {
	w := &obuBitWriter{}
	w.put(0, 1) // is_visual_object_identifier
	w.put(1, 4) // video
	w.put(0, 1) // video_signal_type
	return bytes.Join([][]byte{m4vCode(m4vVOS, []byte{0xF5}), m4vCode(m4vVO, m4vAlign(w)), m4vCode(0x00, nil), vol}, nil)
}

func m4vGOVHeader(h, m, s int) []byte {
	w := &obuBitWriter{}
	w.put(uint64(h), 5)
	w.put(uint64(m), 6)
	w.put(1, 1)
	w.put(uint64(s), 6)
	w.put(1, 1) // closed_gov
	w.put(0, 1)
	return m4vCode(m4vGOV, m4vAlign(w))
}

// m4vEncoder writes VOPs at tick times of a resolution, their modulo_time_base counted as an encoder does: an I or P
// VOP's from the previous I or P VOP's second, a B-VOP's from the one before that.
type m4vEncoder struct {
	res            uint32
	base, lastBase int64
}

func (e *m4vEncoder) vop(typ int, ticks int64, coded bool, payload int) []byte {
	sec := ticks / int64(e.res)
	incr := sec - e.lastBase
	if typ != 2 {
		incr = sec - e.base
		e.lastBase, e.base = e.base, sec
	}
	w := &obuBitWriter{}
	w.put(uint64(typ), 2)
	for range incr {
		w.put(1, 1)
	}
	w.put(0, 1)
	w.put(1, 1)
	w.put(uint64(ticks%int64(e.res)), max(bits.Len32(e.res-1), 1))
	w.put(1, 1)
	if coded {
		w.put(1, 1)
	} else {
		w.put(0, 1)
	}
	body := m4vAlign(w)
	for i := range payload {
		body = append(body, byte(0x41+i%50))
	}
	return m4vCode(m4vVOP, body)
}

// m4vTestFrame is a frame of a synthetic stream and the time and keyframe flag it must read back with.
type m4vTestFrame struct {
	data []byte
	ms   int64
	key  bool
}

// m4vGOPStream is n frames at 30000/1001 in decode order I P B B P B B ..., a GOV ahead of every I, the VOL repeated
// ahead of the second I, the 7th frame not coded; the stream's headers, then its frames.
func m4vGOPStream(n int) ([]byte, []m4vTestFrame) {
	const res, step = 30000, 1001
	headers := m4vHeaders(m4vVOLHeader(m4vVOLSpec{res: res, fixed: step, width: 720, height: 480}))
	enc := &m4vEncoder{res: res}
	var out []m4vTestFrame
	// display order index of each frame in decode order: I0 P3 B1 B2 P6 B4 B5 P9 B7 B8 I10 ...
	for d := 0; len(out) < n; {
		if d%10 == 0 {
			ticks := int64(d) * step
			pre := m4vGOVHeader(0, 0, int(ticks/res))
			if d == 10 {
				pre = append(m4vVOLHeader(m4vVOLSpec{res: res, fixed: step, width: 720, height: 480}), pre...)
			}
			enc.base = ticks / res // the GOV sets the time base
			out = append(out, m4vTestFrame{append(pre, enc.vop(0, ticks, true, 40+d)...), m4vMs(ticks, res), true})
			d++
			continue
		}
		p := d + 2
		out = append(out, m4vTestFrame{enc.vop(1, int64(p)*step, len(out) != 6, 20+d), m4vMs(int64(p)*step, res), false})
		for b := d; b < p && len(out) < n; b++ {
			out = append(out, m4vTestFrame{enc.vop(2, int64(b)*step, true, 10+b), m4vMs(int64(b)*step, res), false})
		}
		d = p + 1
	}
	return headers, out[:n]
}

func m4vMs(ticks int64, res uint32) int64 {
	return int64(math.Round(float64(ticks) * 1000 / float64(res)))
}

func m4vFile(headers []byte, frames []m4vTestFrame) []byte {
	b := append([]byte{}, headers...)
	for _, f := range frames {
		b = append(b, f.data...)
	}
	return b
}

// TestM4VFramesTimesKeys: the headers are the CodecPrivate, each VOP with the headers ahead of it a block in stored
// order, timed by its own time stamp across GOVs and second boundaries, keyframes the I-VOPs.
func TestM4VFramesTimesKeys(t *testing.T) {
	headers, frames := m4vGOPStream(70)
	s, err := OpenM4V(bytes.NewReader(m4vFile(headers, frames)), 0)
	if err != nil {
		t.Fatal(err)
	}
	tr := s.Track()
	if tr.ID != 1 || tr.Codec != "V_MPEG4/ISO/ASP" || !bytes.Equal(tr.CodecPrivate, headers) || tr.Width == nil || *tr.Width != 720 ||
		tr.Height == nil || *tr.Height != 480 || tr.FrameRate == nil || *tr.FrameRate != 30000.0/1001 || tr.DefaultDurationNs != 33366667 {
		t.Fatalf("track %+v", tr)
	}
	got, err := readAllFrames(t, s)
	if err != io.EOF || len(got) != len(frames) {
		t.Fatalf("%d frames, %v", len(got), err)
	}
	for i, b := range got {
		if !bytes.Equal(b.Data, frames[i].data) || b.Timecode != frames[i].ms || b.BlockTimecode != frames[i].ms || b.Keyframe != frames[i].key {
			t.Errorf("frame %d: tc %d (want %d) key %v len %d (want %d)", i, b.Timecode, frames[i].ms, b.Keyframe, len(b.Data), len(frames[i].data))
		}
	}
}

// TestM4VNoFixedRate: a VOL without a fixed rate times the VOPs all the same, and states no frame rate.
func TestM4VNoFixedRate(t *testing.T) {
	headers := m4vHeaders(m4vVOLHeader(m4vVOLSpec{res: 25, width: 320, height: 240}))
	enc := &m4vEncoder{res: 25}
	file := m4vFile(headers, []m4vTestFrame{{data: enc.vop(0, 0, true, 5)}, {data: enc.vop(1, 26, true, 5)}, {data: enc.vop(1, 51, true, 5)}})
	s, err := OpenM4V(bytes.NewReader(file), 50)
	if err != nil {
		t.Fatal(err)
	}
	if tr := s.Track(); tr.FrameRate != nil || tr.DefaultDurationNs != 0 {
		t.Errorf("track %+v", tr)
	}
	got, err := readAllFrames(t, s)
	if err != io.EOF || len(got) != 3 || got[1].Timecode != 1040 || got[2].Timecode != 2040 {
		t.Fatalf("%+v %v", got, err)
	}
}

// TestM4VGOVTimeBase: a GOV's time code is the time base the I-VOP after it counts from.
func TestM4VGOVTimeBase(t *testing.T) {
	headers := m4vHeaders(m4vVOLHeader(m4vVOLSpec{res: 1000, width: 16, height: 16}))
	enc := &m4vEncoder{res: 1000, base: 3605}
	file := m4vFile(headers, []m4vTestFrame{{data: append(m4vGOVHeader(1, 0, 5), enc.vop(0, 3605_250, true, 3)...)}, {data: enc.vop(1, 3606_500, true, 3)}})
	s, err := OpenM4V(bytes.NewReader(file), 0)
	if err != nil {
		t.Fatal(err)
	}
	got, err := readAllFrames(t, s)
	if err != io.EOF || len(got) != 2 || got[0].Timecode != 3605_250 || got[1].Timecode != 3606_500 {
		t.Fatalf("%+v %v", got, err)
	}
}

// TestM4VEndOfSequence: the end of sequence code after the last VOP stays with it.
func TestM4VEndOfSequence(t *testing.T) {
	headers, frames := m4vGOPStream(4)
	frames[3].data = append(frames[3].data, 0, 0, 1, m4vVOSEnd)
	s, err := OpenM4V(bytes.NewReader(m4vFile(headers, frames)), 0)
	if err != nil {
		t.Fatal(err)
	}
	got, err := readAllFrames(t, s)
	if err != io.EOF || len(got) != 4 || !bytes.Equal(got[3].Data, frames[3].data) {
		t.Fatalf("%d frames, %v", len(got), err)
	}
}

// TestM4VUnreadableVOL: a VOL this reader cannot read leaves the frames to the rate given, in stored order, a B-VOP
// refused; without a rate the stream is refused with ErrNoFrameRate.
func TestM4VUnreadableVOL(t *testing.T) {
	headers := m4vHeaders(m4vVOLHeader(m4vVOLSpec{res: 25, width: 32, height: 32, badMarker: true}))
	enc := &m4vEncoder{res: 25}
	file := m4vFile(headers, []m4vTestFrame{{data: enc.vop(0, 0, true, 5)}, {data: enc.vop(1, 2, true, 5)}, {data: enc.vop(2, 1, true, 5)}})
	if _, err := OpenM4V(bytes.NewReader(file), 0); !errors.Is(err, ErrNoFrameRate) || !strings.Contains(err.Error(), "VOL cannot be read") {
		t.Fatalf("no rate: %v", err)
	}
	s, err := OpenM4V(bytes.NewReader(file), 25)
	if err != nil {
		t.Fatal(err)
	}
	if tr := s.Track(); tr.DefaultDurationNs != 40_000_000 || tr.Width != nil || !bytes.Equal(tr.CodecPrivate, headers) {
		t.Errorf("track %+v", tr)
	}
	got, err := readAllFrames(t, s)
	if len(got) != 2 || got[1].Timecode != 40 || !got[0].Keyframe || got[1].Keyframe || err == nil || !strings.Contains(err.Error(), "B-VOP at byte") {
		t.Fatalf("%+v %v", got, err)
	}
}

// TestM4VTruncated: a cut inside a VOP header, after headers with no VOP, or inside a start code ends the stream on
// ErrTruncated after the complete frames; a cut inside a VOP's data cannot be told from its end.
func TestM4VTruncated(t *testing.T) {
	headers, frames := m4vGOPStream(5)
	file := m4vFile(headers, frames)
	lastAt := len(file) - len(frames[4].data)
	for _, c := range []struct {
		file   []byte
		frames int
		cut    bool
	}{
		{file[: lastAt+5 : lastAt+5], 4, true},                            // inside the VOP header
		{append(file[:lastAt:lastAt], m4vGOVHeader(0, 0, 1)...), 4, true}, // a GOV and no VOP
		{append(file[:lastAt:lastAt], 0, 0, 1), 3, true},                  // a start code without its value
		{append(file[:lastAt-1:lastAt-1], 0, 0, 1), 3, true},              // a frame ending on a start code prefix
		{file[:len(file)-3], 5, false},                                    // inside the data: the frame is shorter
	} {
		s, err := OpenM4V(bytes.NewReader(c.file), 0)
		if err != nil {
			t.Fatal(err)
		}
		got, err := readAllFrames(t, s)
		if c.cut && (!errors.Is(err, ErrTruncated) || len(got) != c.frames) || !c.cut && (err != io.EOF || len(got) != c.frames) {
			t.Errorf("%d bytes: %d frames, %v", len(c.file), len(got), err)
		}
		if _, again := s.Next(); !errors.Is(again, err) {
			t.Errorf("%d bytes: then %v", len(c.file), again)
		}
	}
	_, err := readAllFrames(t, mustM4V(t, file[:lastAt+5]))
	if want := fmt.Sprintf("frame at byte %d ", lastAt); !strings.Contains(err.Error(), want) {
		t.Errorf("%v, want %q", err, want)
	}
}

func mustM4V(t *testing.T, b []byte) Stream {
	t.Helper()
	s, err := OpenM4V(bytes.NewReader(b), 0)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// TestM4VPackedRefused: a DivX packed bitstream is refused, from the headers at open or from a frame's user data.
func TestM4VPackedRefused(t *testing.T) {
	headers, frames := m4vGOPStream(4)
	for _, ud := range []string{"DivX503b1393p", "DivX501Build413p"} {
		withUD := append(append([]byte{}, headers...), m4vCode(m4vUserData, []byte(ud))...)
		if _, err := OpenM4V(bytes.NewReader(m4vFile(withUD, frames)), 0); err == nil || !strings.Contains(err.Error(), "unpack the B-frames") {
			t.Errorf("%s: %v", ud, err)
		}
	}
	for _, ud := range []string{"DivX503b1393", "DivX999Build1234", "XviD0050", "DivXb12p", "DivX5b1393p"[:7]} {
		withUD := append(append([]byte{}, headers...), m4vCode(m4vUserData, []byte(ud))...)
		if _, err := OpenM4V(bytes.NewReader(m4vFile(withUD, frames)), 0); err != nil {
			t.Errorf("%s: %v", ud, err)
		}
	}
	frames[2].data = append(m4vCode(m4vUserData, []byte("DivX503b1393p")), frames[2].data...)
	got, err := readAllFrames(t, mustM4V(t, m4vFile(headers, frames)))
	if len(got) != 2 || err == nil || !strings.Contains(err.Error(), "packed") {
		t.Errorf("%d frames, %v", len(got), err)
	}
}

// TestM4VRefusals: what does not open on MPEG-4 Part 2 headers, or whose headers never end, is refused.
func TestM4VRefusals(t *testing.T) {
	headers, frames := m4vGOPStream(2)
	for name, c := range map[string]struct {
		file []byte
		want string
	}{
		"empty":     {nil, "not an MPEG-4 Part 2 stream"},
		"VOP first": {frames[1].data, "not an MPEG-4 Part 2 stream"},
		"MPEG-2":    {[]byte{0, 0, 1, 0xB3, 0x2D, 0x01, 0xE0, 0x24}, "not an MPEG-4 Part 2 stream"},
		"no prefix": {append([]byte{0}, headers...), "not an MPEG-4 Part 2 stream"},
		"endless":   {append(append([]byte{}, headers...), m4vCode(m4vUserData, bytes.Repeat([]byte{'a'}, maxM4VHeaders+2*m4vReadChunk))...), "headers run past"},
	} {
		if _, err := OpenM4V(bytes.NewReader(c.file), 25); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v", name, err)
		}
	}
	// headers alone are a stream of no frames
	s, err := OpenM4V(bytes.NewReader(headers), 0)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := readAllFrames(t, s); len(got) != 0 || err != io.EOF {
		t.Errorf("%d frames, %v", len(got), err)
	}
}

// TestM4VLargeFrame: a frame longer than a read chunk is found whole, its start codes past the chunk boundaries.
func TestM4VLargeFrame(t *testing.T) {
	headers := m4vHeaders(m4vVOLHeader(m4vVOLSpec{res: 25, fixed: 1, width: 64, height: 64}))
	enc := &m4vEncoder{res: 25}
	var frames []m4vTestFrame
	for i, n := range []int{3*m4vReadChunk + 7, m4vReadChunk - 5, 2*m4vReadChunk - 1, 10} {
		frames = append(frames, m4vTestFrame{enc.vop(min(i, 1), int64(i), true, n), int64(i) * 40, i == 0})
	}
	got, err := readAllFrames(t, mustM4V(t, m4vFile(headers, frames)))
	if err != io.EOF || len(got) != len(frames) {
		t.Fatalf("%d frames, %v", len(got), err)
	}
	for i, b := range got {
		if !bytes.Equal(b.Data, frames[i].data) || b.Timecode != frames[i].ms || b.Keyframe != frames[i].key {
			t.Errorf("frame %d: %d bytes at %d", i, len(b.Data), b.Timecode)
		}
	}
}

// TestSniffM4V: header start codes first, a VOL that reads with its marker bits right, nothing else before it.
func TestSniffM4V(t *testing.T) {
	headers, frames := m4vGOPStream(2)
	vol := m4vVOLHeader(m4vVOLSpec{res: 30000, fixed: 1001, width: 720, height: 480})
	for name, c := range map[string]struct {
		head []byte
		want bool
	}{
		"stream":       {m4vFile(headers, frames), true},
		"VOL first":    {append(append([]byte{}, vol...), frames[0].data...), true},
		"VO then VOL":  {append(m4vCode(0x01, nil), vol...), true},
		"cut VOL":      {headers[:len(headers)-len(vol)+4], false},
		"no VOL":       {m4vCode(m4vVOS, []byte{0xF5}), false},
		"VOP first":    {frames[1].data, false},
		"GOV first":    {append(m4vGOVHeader(0, 0, 0), vol...), false},
		"bad markers":  {m4vHeaders(m4vVOLHeader(m4vVOLSpec{res: 25, width: 32, height: 32, badMarker: true})), false},
		"MPEG-2":       {[]byte{0, 0, 1, 0xB3, 0x2D, 0x01, 0xE0, 0x24, 0x13, 0x88, 0x2B, 0xE0}, false},
		"H.264":        {[]byte{0, 0, 0, 1, 0x67, 0x64, 0x00, 0x1F, 0xAC, 0xD9, 0x40, 0x50, 0x05, 0xBB, 0x01, 0x10}, false},
		"H.264 3-byte": {[]byte{0, 0, 1, 0x27, 0x4D, 0x40, 0x1F, 0xE9, 0x02, 0xC1, 0x2C, 0x80, 0, 0, 1, 0x28, 0xCE, 0x06, 0xE2}, false},
		"zeros":        {make([]byte, 32), false},
	} {
		if got := sniffM4V(c.head); got != c.want {
			t.Errorf("%s: %v", name, got)
		}
	}
}
