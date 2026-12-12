package sniff

import "testing"

// TestContainerMagic: an EBML header and the boxes an MP4/MOV opens with are told by their first bytes, nothing shorter.
func TestContainerMagic(t *testing.T) {
	cases := []struct {
		head      string
		ebml, iso bool
	}{
		{"\x1a\x45\xdf\xa3", true, false},
		{"\x1a\x45\xdf", false, false},
		{"\x00\x00\x00\x20ftypisom", false, true},
		{"\x00\x00\x00\x08moov", false, true},
		{"\x00\x00\x00\x08moo", false, false},
		{"\x00\x00\x00\x08abcd", false, false},
		{"", false, false},
	}
	for _, c := range cases {
		if got := IsEBML([]byte(c.head)); got != c.ebml {
			t.Errorf("IsEBML(%q) = %v", c.head, got)
		}
		if got := IsISOBMFF([]byte(c.head)); got != c.iso {
			t.Errorf("IsISOBMFF(%q) = %v", c.head, got)
		}
	}
	if !ISOBMFFOpener("moof") || ISOBMFFOpener("trak") {
		t.Error("ISOBMFFOpener: moof opens a file, trak does not")
	}
}
