package elementary

import (
	"bytes"
	"encoding/binary"
	"errors"
	"io"
	"math"
	"strings"
	"testing"
)

// alacConfig is a 24-byte ALACSpecificConfig: frames per packet, bit depth, channels, rate.
func alacConfig(fpp uint32, bits, channels byte, rate uint32) []byte {
	b := binary.BigEndian.AppendUint32(nil, fpp)
	b = append(b, 0, bits, 40, 10, 14, channels, 0, 0)
	b = binary.BigEndian.AppendUint32(b, 0)
	b = binary.BigEndian.AppendUint32(b, 0)
	return binary.BigEndian.AppendUint32(b, rate)
}

type cafSpec struct {
	format      string
	cookie      []byte
	packets     [][]byte
	paktFirst   bool   // the packet table before the data, as a file written in one pass with sizes known
	extra       string // an unknown chunk between kuki and the data
	sizeUnknown bool   // the data chunk's size left at -1 and no packet table: a writer that could not seek
	remainder   uint32
}

func cafBytes(c cafSpec) []byte {
	chunk := func(b []byte, typ string, size int64) []byte {
		return binary.BigEndian.AppendUint64(append(b, typ...), uint64(size))
	}
	cfg := c.cookie
	if len(cfg) > 36 && string(cfg[4:8]) == "frma" {
		cfg = cfg[24:]
	}
	b := []byte("caff\x00\x01\x00\x00")
	b = chunk(b, "desc", 32)
	b = binary.BigEndian.AppendUint64(b, math.Float64bits(float64(binary.BigEndian.Uint32(cfg[20:24]))))
	b = append(b, c.format...)
	b = binary.BigEndian.AppendUint32(b, 0)
	b = binary.BigEndian.AppendUint32(b, 0)
	b = binary.BigEndian.AppendUint32(b, binary.BigEndian.Uint32(cfg[0:4]))
	b = binary.BigEndian.AppendUint32(b, uint32(cfg[9]))
	b = binary.BigEndian.AppendUint32(b, uint32(cfg[5]))
	b = append(chunk(b, "kuki", int64(len(c.cookie))), c.cookie...)
	if c.extra != "" {
		b = append(chunk(b, c.extra, 5), "hello"...)
	}
	var table []byte
	total := 0
	for _, p := range c.packets {
		n := len(p)
		var v []byte
		for v = []byte{byte(n & 0x7F)}; n >= 0x80; {
			n >>= 7
			v = append([]byte{0x80 | byte(n&0x7F)}, v...)
		}
		table = append(table, v...)
		total += len(p)
	}
	fpp := binary.BigEndian.Uint32(cfg[0:4])
	pakt := chunk(nil, "pakt", int64(24+len(table)))
	pakt = binary.BigEndian.AppendUint64(pakt, uint64(len(c.packets)))
	pakt = binary.BigEndian.AppendUint64(pakt, uint64(len(c.packets))*uint64(fpp)-uint64(c.remainder))
	pakt = binary.BigEndian.AppendUint32(pakt, 0)
	pakt = binary.BigEndian.AppendUint32(pakt, c.remainder)
	pakt = append(pakt, table...)
	if c.paktFirst {
		b = append(b, pakt...)
	}
	if c.sizeUnknown {
		b = chunk(b, "data", -1)
	} else {
		b = chunk(b, "data", int64(4+total))
	}
	b = append(b, 0, 0, 0, 0)
	for _, p := range c.packets {
		b = append(b, p...)
	}
	if !c.paktFirst && !c.sizeUnknown {
		b = append(b, pakt...)
	}
	return b
}

func TestOpenCAF(t *testing.T) {
	cfg := alacConfig(4096, 16, 2, 44100)
	packets := [][]byte{bytes.Repeat([]byte{1}, 300), {2, 2}, bytes.Repeat([]byte{3}, 20000)}
	for name, spec := range map[string]cafSpec{
		"pakt after data":     {format: "alac", cookie: cfg, packets: packets},
		"pakt before data":    {format: "alac", cookie: cfg, packets: packets, paktFirst: true},
		"unknown chunk":       {format: "alac", cookie: cfg, packets: packets, extra: "info"},
		"wrapped cookie":      {format: "alac", cookie: append(append([]byte("\x00\x00\x00\x0cfrmaalac\x00\x00\x00\x24alac\x00\x00\x00\x00"), cfg...), 0, 0, 0, 8, 0, 0, 0, 0), packets: packets},
		"remainder in last":   {format: "alac", cookie: cfg, packets: packets, remainder: 4096 - 1000},
		"pakt first, unknown": {format: "alac", cookie: cfg, packets: packets, paktFirst: true, extra: "free"},
	} {
		s, err := OpenCAF(bytes.NewReader(cafBytes(spec)))
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		tr := s.Track()
		if tr.Codec != "A_ALAC" || !bytes.Equal(tr.CodecPrivate, cfg) || *tr.SampleRate != 44100 || *tr.Channels != 2 || *tr.BitDepth != 16 {
			t.Fatalf("%s: track %+v", name, tr)
		}
		got, err := framesOf(t, s)
		if err != io.EOF || len(got) != 3 {
			t.Fatalf("%s: %d frames, %v", name, len(got), err)
		}
		lastDur := int64(93)
		if spec.remainder > 0 {
			lastDur = 208 - 186 // 9192 samples end at 208.4 ms
		}
		for i, w := range []struct{ tc, dur int64 }{{0, 93}, {93, 93}, {186, lastDur}} {
			if b := got[i]; !bytes.Equal(b.Data, packets[i]) || b.Timecode != w.tc || b.Duration != w.dur || !b.Keyframe {
				t.Errorf("%s: packet %d: tc %d dur %d len %d", name, i, b.Timecode, b.Duration, len(b.Data))
			}
		}
	}
}

func TestOpenCAFRefusals(t *testing.T) {
	cfg := alacConfig(4096, 16, 2, 44100)
	packets := [][]byte{{1}, {2}}
	for name, c := range map[string]struct {
		file []byte
		want string
	}{
		"not alac":   {cafBytes(cafSpec{format: "lpcm", cookie: cfg, packets: packets}), `"lpcm"`},
		"no table":   {cafBytes(cafSpec{format: "alac", cookie: cfg, packets: packets, sizeUnknown: true}), "packet table"},
		"not caf":    {[]byte("RIFF\x00\x00\x00\x00WAVEfmt "), "not a CAF"},
		"cut header": {[]byte("caff\x00\x01"), "CAF"},
		"short kuki": {cafBytes(cafSpec{format: "alac", cookie: cfg[:20], packets: packets}), "cookie"},
	} {
		_, err := OpenCAF(bytes.NewReader(c.file))
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// TestCAFTruncated: with the packet table first, a data chunk cut short delivers the packets before the cut.
func TestCAFTruncated(t *testing.T) {
	file := cafBytes(cafSpec{format: "alac", cookie: alacConfig(4096, 16, 2, 44100), packets: [][]byte{{1, 1}, {2, 2, 2}}, paktFirst: true})
	s, err := OpenCAF(bytes.NewReader(file[:len(file)-1]))
	if err != nil {
		t.Fatal(err)
	}
	got, err := framesOf(t, s)
	if len(got) != 1 || !errors.Is(err, ErrTruncated) {
		t.Fatalf("%d frames, %v", len(got), err)
	}
	// the packet table last, as the demux writes it, cut inside: the packets it still sizes are delivered
	file = cafBytes(cafSpec{format: "alac", cookie: alacConfig(4096, 16, 2, 44100), packets: [][]byte{{1, 1}, {2, 2, 2}}})
	if s, err = OpenCAF(bytes.NewReader(file[:len(file)-1])); err != nil {
		t.Fatal(err)
	}
	got, err = framesOf(t, s)
	if len(got) != 1 || !errors.Is(err, ErrTruncated) {
		t.Fatalf("table cut: %d frames, %v", len(got), err)
	}
}

// TestCAFHostileSizes: chunk and packet sizes past the caps are refused before anything that size is allocated.
func TestCAFHostileSizes(t *testing.T) {
	cfg := alacConfig(4096, 16, 2, 44100)
	file := cafBytes(cafSpec{format: "alac", cookie: cfg, packets: [][]byte{{1}}, paktFirst: true})
	kuki := bytes.Index(file, []byte("kuki"))
	huge := append([]byte(nil), file...)
	binary.BigEndian.PutUint64(huge[kuki+4:], 1<<40)
	if _, err := OpenCAF(bytes.NewReader(huge)); err == nil {
		t.Error("a 1 TiB cookie accepted")
	}
	pakt := bytes.Index(file, []byte("pakt"))
	bigPacket := append([]byte(nil), file[:pakt+12+24]...)
	bigPacket = append(bigPacket, 0xFF, 0xFF, 0xFF, 0x7F) // one packet of 256 MiB
	bigPacket = append(bigPacket, file[pakt+12+24+1:]...)
	binary.BigEndian.PutUint64(bigPacket[pakt+4:], 24+4)
	s, err := OpenCAF(bytes.NewReader(bigPacket))
	if err == nil {
		_, err = s.Next()
	}
	if err == nil || errors.Is(err, ErrTruncated) {
		t.Errorf("a 256 MiB packet: %v", err)
	}
}

func TestSniffCAF(t *testing.T) {
	if !sniffCAF(cafBytes(cafSpec{format: "alac", cookie: alacConfig(4096, 16, 2, 44100), packets: [][]byte{{1}}})) {
		t.Error("CAF not recognised")
	}
	for _, b := range [][]byte{nil, []byte("caff"), []byte("caff\x00\x02\x00\x00desc"), []byte("RIFF\x00\x00\x00\x00")} {
		if sniffCAF(b) {
			t.Errorf("% x taken for CAF", b)
		}
	}
}
