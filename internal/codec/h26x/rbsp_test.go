package h26x

import (
	"bytes"
	"testing"
)

// TestRBSPRoundTrip: escaping then unescaping gives the RBSP back, and the escaped form holds no start code.
func TestRBSPRoundTrip(t *testing.T) {
	for _, rbsp := range [][]byte{
		{},
		{1, 2, 3},
		{0, 0, 0},
		{0, 0, 1, 0, 0, 2, 0, 0, 3, 0, 0, 4},
		{9, 0, 0},
		{0, 0, 3, 0, 0, 3},
	} {
		nal := AppendEPB(nil, rbsp, false)
		if bytes.Contains(nal, []byte{0, 0, 1}) || bytes.Contains(nal, []byte{0, 0, 0}) || bytes.Contains(nal, []byte{0, 0, 2}) {
			t.Errorf("% x: escaped % x holds a start code", rbsp, nal)
		}
		if got := RBSP(nal); !bytes.Equal(got, rbsp) {
			t.Errorf("% x: back % x", rbsp, got)
		}
		if got := AppendRBSP([]byte{7}, nal); !bytes.Equal(got, append([]byte{7}, rbsp...)) {
			t.Errorf("% x: appended back % x", rbsp, got)
		}
	}
	if got := RBSP(AppendEPB(nil, []byte{5, 0, 0}, true)); !bytes.Equal(got, []byte{5, 0, 0}) {
		t.Errorf("closed 05 00 00: back % x", got)
	}
}

// TestAppendEPBCloseZero: only closeZero ends an RBSP that ends on a zero byte with 0x03.
func TestAppendEPBCloseZero(t *testing.T) {
	if got := AppendEPB([]byte{0x40}, []byte{5, 0}, true); !bytes.Equal(got, []byte{0x40, 5, 0, 3}) {
		t.Errorf("closed: % x", got)
	}
	if got := AppendEPB([]byte{0x40}, []byte{5, 0}, false); !bytes.Equal(got, []byte{0x40, 5, 0}) {
		t.Errorf("open: % x", got)
	}
	if got := AppendEPB(nil, []byte{0, 0, 2, 0, 0, 0}, true); !bytes.Equal(got, []byte{0, 0, 3, 2, 0, 0, 3, 0, 3}) {
		t.Errorf("escaped: % x", got)
	}
}

// TestAppendRBSPPrefix: the payload is unescaped up to out's capacity and no further.
func TestAppendRBSPPrefix(t *testing.T) {
	nal := []byte{1, 0, 0, 3, 1, 2, 3, 4}
	if got := AppendRBSPPrefix(make([]byte, 0, 4), nal); !bytes.Equal(got, []byte{1, 0, 0, 1}) {
		t.Errorf("4: % x", got)
	}
	if got := AppendRBSPPrefix(make([]byte, 0, 16), nal); !bytes.Equal(got, []byte{1, 0, 0, 1, 2, 3, 4}) {
		t.Errorf("16: % x", got)
	}
	if got := RBSP(nal); cap(got) != len(nal) {
		t.Errorf("RBSP capacity %d, want %d", cap(got), len(nal))
	}
}
