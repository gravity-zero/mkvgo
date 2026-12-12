package elementary

import (
	"bytes"
	"errors"
	"io"
	"testing"
)

// ac3Frame is a syncframe of AC-3 at 48 kHz, 192 kb/s (768 bytes), 3/2 with LFE, its payload filled with fill.
func ac3Frame(fill byte) []byte {
	f := bytes.Repeat([]byte{fill}, 768)
	copy(f, []byte{0x0B, 0x77, 0, 0, 0x14 /* fscod 0, frmsizecod 20 */, 8 << 3 /* bsid 8, bsmod 0 */, 7<<5 | 1 /* acmod 7, both mix levels 0, lfeon */})
	return f
}

// eac3Frame is a syncframe of E-AC-3 at 48 kHz, 6 blocks, size bytes, stream type strmtyp and substream id, 3/2 with LFE.
func eac3Frame(strmtyp, id byte, size int, fill byte) []byte {
	f := bytes.Repeat([]byte{fill}, size)
	frmsiz := size/2 - 1
	copy(f, []byte{0x0B, 0x77, strmtyp<<6 | id<<3 | byte(frmsiz>>8), byte(frmsiz), 3<<4 | 7<<1 | 1 /* fscod 0, numblkscod 3, acmod 7, lfeon */, 16 << 3 /* bsid 16 */})
	return f
}

func timesAndSizes(t *testing.T, s Stream) []int64 {
	t.Helper()
	var times []int64
	for {
		b, err := s.Next()
		if errors.Is(err, io.EOF) {
			return times
		}
		if err != nil {
			t.Fatal(err)
		}
		times = append(times, b.Timecode, int64(len(b.Data)))
	}
}

// TestAC3ReadsSyncframes: an .ac3 file is a block a syncframe, 32 ms apart at 48 kHz, six channels.
func TestAC3ReadsSyncframes(t *testing.T) {
	data := append(append(ac3Frame(1), ac3Frame(2)...), ac3Frame(3)...)
	if got := SniffNamed(data[:min(len(data), SniffLen)], "a.bin"); got != "ac3" {
		t.Fatalf("sniffed %q, want ac3", got)
	}
	s, err := Open("ac3", bytes.NewReader(data), 0)
	if err != nil {
		t.Fatal(err)
	}
	tr := s.Track()
	if tr.Codec != "ac3" || *tr.SampleRate != 48000 || *tr.Channels != 6 || tr.DefaultDurationNs != 32_000_000 {
		t.Fatalf("track %s %v Hz %d ch %d ns, want ac3 48000 6 32000000", tr.Codec, *tr.SampleRate, *tr.Channels, tr.DefaultDurationNs)
	}
	if got, want := timesAndSizes(t, s), []int64{0, 768, 32, 768, 64, 768}; !equalInt64s(got, want) {
		t.Fatalf("frames %v, want %v", got, want)
	}
	cut, _ := Open("ac3", bytes.NewReader(data[:len(data)-5]), 0)
	for {
		if _, err := cut.Next(); err != nil {
			if !errors.Is(err, ErrTruncated) {
				t.Fatalf("a file cut inside a frame: %v, want ErrTruncated", err)
			}
			break
		}
	}
}

// TestEAC3KeepsDependentSubstreamsWithTheirFrame: a block is an independent frame of substream 0 with the frames
// that follow it up to the next, so a 7.1 stream's dependent substream stays with its 5.1 core.
func TestEAC3KeepsDependentSubstreamsWithTheirFrame(t *testing.T) {
	var data []byte
	for i := byte(0); i < 3; i++ {
		data = append(append(data, eac3Frame(0, 0, 512, i)...), eac3Frame(1, 0, 128, i)...)
	}
	if got := SniffNamed(data[:min(len(data), SniffLen)], "a.bin"); got != "eac3" {
		t.Fatalf("sniffed %q, want eac3", got)
	}
	s, err := Open("eac3", bytes.NewReader(data), 0)
	if err != nil {
		t.Fatal(err)
	}
	if tr := s.Track(); tr.Codec != "eac3" || *tr.SampleRate != 48000 || *tr.Channels != 6 {
		t.Fatalf("track %s %v Hz %d ch, want eac3 48000 6", tr.Codec, *tr.SampleRate, *tr.Channels)
	}
	if got, want := timesAndSizes(t, s), []int64{0, 640, 32, 640, 64, 640}; !equalInt64s(got, want) {
		t.Fatalf("frames %v, want %v", got, want)
	}
}

func equalInt64s(a, b []int64) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func FuzzOpenAC3(f *testing.F) {
	f.Add(append(ac3Frame(1), ac3Frame(2)...))
	f.Add(append(eac3Frame(0, 0, 512, 1), eac3Frame(1, 0, 128, 1)...))
	f.Fuzz(func(t *testing.T, data []byte) {
		for _, format := range []string{"ac3", "eac3"} {
			s, err := Open(format, bytes.NewReader(data), 0)
			if err != nil {
				continue
			}
			var total int
			for {
				b, err := s.Next()
				if err != nil {
					break
				}
				if total += len(b.Data); total > len(data) {
					t.Fatalf("%d bytes handed out of a %d-byte file", total, len(data))
				}
			}
		}
	})
}
