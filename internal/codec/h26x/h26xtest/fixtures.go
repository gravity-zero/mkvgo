// Package h26xtest gathers the H.264 and HEVC sequence parameter sets the test fixtures hold, and their mutations,
// for the tests that hold a parser to the one it replaced.
package h26xtest

import (
	"io"
	"os"
	"path/filepath"
	"sort"
	"testing"
)

// maxSPS is the longest SPS NAL unit looked for: a real one is far shorter.
const maxSPS = 512

// chunk is how much of a file is scanned at a time.
const chunk = 64 << 10

// avcProfiles are the profile_idc values an H.264 SPS may state.
var avcProfiles = map[byte]bool{66: true, 77: true, 88: true, 100: true, 110: true, 122: true, 244: true, 44: true,
	83: true, 86: true, 118: true, 128: true, 138: true, 139: true, 134: true, 135: true}

// SPS returns each distinct SPS NAL unit, header included, found behind a 16-bit or 32-bit length in the files of
// dir: the ones of an avcC or hvcC record and of length-prefixed samples alike. hevc picks the codec.
func SPS(tb testing.TB, dir string, hevc bool) [][]byte {
	tb.Helper()
	names, err := filepath.Glob(filepath.Join(dir, "*"))
	if err != nil {
		tb.Fatal(err)
	}
	sort.Strings(names)
	seen := map[string]bool{}
	var out [][]byte
	for _, name := range names {
		if st, err := os.Stat(name); err != nil || !st.Mode().IsRegular() {
			continue
		}
		for _, nal := range scanFile(tb, name, hevc) {
			if !seen[string(nal)] {
				seen[string(nal)] = true
				out = append(out, nal)
			}
		}
	}
	return out
}

// scanFile reads name a chunk at a time, each window overlapping the next by the longest NAL unit looked for.
func scanFile(tb testing.TB, name string, hevc bool) [][]byte {
	f, err := os.Open(name)
	if err != nil {
		tb.Fatal(err)
	}
	defer f.Close()
	var out [][]byte
	buf := make([]byte, 0, chunk+maxSPS+2)
	for eof := false; !eof; {
		n, err := io.ReadFull(f, buf[len(buf):cap(buf)])
		buf = buf[:len(buf)+n]
		if err == io.EOF || err == io.ErrUnexpectedEOF {
			eof = true
		} else if err != nil {
			tb.Fatal(err)
		}
		end := len(buf) - (maxSPS + 2)
		if eof {
			end = len(buf)
		}
		for i := 0; i < end; i++ {
			if nal := candidate(buf[i:], hevc); nal != nil {
				out = append(out, append([]byte(nil), nal...))
			}
		}
		if end > 0 {
			buf = append(buf[:0], buf[end:]...)
		}
	}
	return out
}

// candidate is the SPS NAL unit behind the 16-bit length at the start of b, nil when there is none.
func candidate(b []byte, hevc bool) []byte {
	if len(b) < 2 {
		return nil
	}
	n := int(b[0])<<8 | int(b[1])
	if n < 4 || n > maxSPS || 2+n > len(b) {
		return nil
	}
	nal := b[2 : 2+n]
	if hevc {
		if nal[0] != 0x42 || nal[1] != 0x01 {
			return nil
		}
		return nal
	}
	if nal[0]&0x9F != 0x07 || !avcProfiles[nal[1]] {
		return nil
	}
	return nal
}

// Mutations returns b, then b with each single bit flipped in turn, then each truncation of b from empty to one
// byte short.
func Mutations(b []byte) [][]byte {
	out := [][]byte{b}
	for i := 0; i < len(b)*8; i++ {
		m := append([]byte(nil), b...)
		m[i/8] ^= 0x80 >> (i % 8)
		out = append(out, m)
	}
	for n := 0; n < len(b); n++ {
		out = append(out, b[:n:n])
	}
	return out
}
