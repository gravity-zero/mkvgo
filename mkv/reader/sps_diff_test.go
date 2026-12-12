package reader

import (
	"fmt"
	"reflect"
	"testing"

	"github.com/gravity-zero/mkvgo/internal/codec/h26x"
	"github.com/gravity-zero/mkvgo/internal/codec/h26x/h26xtest"
)

// dumpColour spells every field of bc, its pointers followed.
func dumpColour(bc *bitstreamColour) string {
	if bc == nil {
		return "<nil>"
	}
	p := func(v *uint16) string {
		if v == nil {
			return "-"
		}
		return fmt.Sprint(*v)
	}
	c := *bc
	c.primaries, c.transfer, c.matrix, c.rng, c.bitDepth, c.level, c.chroma = nil, nil, nil, nil, nil, nil, nil
	return fmt.Sprintf("colour %s/%s/%s range %s depth %s level %s chroma %s %+v", p(bc.primaries), p(bc.transfer), p(bc.matrix),
		p(bc.rng), p(bc.bitDepth), p(bc.level), p(bc.chroma), c)
}

// TestAVCSPSMatchesOracle: over every H.264 SPS of the fixtures, each of its single-bit flips and each of its
// truncations, the SPS read through the shared parser is the one the parser this package had read, field for
// field. The HRD delay widths are compared where a picture timing SEI reads them: under cpbDpbDelays.
func TestAVCSPSMatchesOracle(t *testing.T) {
	sets := h26xtest.SPS(t, "../../internal/testdata", false)
	if len(sets) == 0 {
		t.Fatal("no H.264 SPS in the fixtures")
	}
	inputs, kept, bad := 0, 0, 0
	for _, nal := range sets {
		for _, rbsp := range h26xtest.Mutations(h26x.RBSP(nal[1:])) {
			inputs++
			want, got := oracleParseAVCSPS(rbsp), parseAVCSPS(rbsp)
			if want != nil {
				kept++
				if !want.avc.cpbDpbDelays {
					want.avc.cpbLen, want.avc.dpbLen = 0, 0
				}
			}
			if !reflect.DeepEqual(want, got) {
				if bad++; bad <= 5 {
					t.Errorf("rbsp % x:\n old %s\n new %s", rbsp, dumpColour(want), dumpColour(got))
				}
			}
		}
	}
	t.Logf("%d SPS, %d inputs, %d read, %d diverge", len(sets), inputs, kept, bad)
}

// TestHEVCSPSMatchesOracle: over every HEVC SPS of the fixtures, each single-bit flip and each truncation, what
// the shared parser gives the track is what the parser this package had gave it whenever that one read the SPS
// without failing and the shared one, which holds a set to the 16 pictures and the 32 long-term pictures of the
// syntax where the old one let 1024 and 64 through, did not refuse it. An SPS as the fixtures hold it never differs.
func TestHEVCSPSMatchesOracle(t *testing.T) {
	sets := h26xtest.SPS(t, "../../internal/testdata", true)
	if len(sets) == 0 {
		t.Fatal("no HEVC SPS in the fixtures")
	}
	inputs, failed, apart, stricter, bad := 0, 0, 0, 0, 0
	for _, nal := range sets {
		for i, rbsp := range h26xtest.Mutations(h26x.RBSP(nal[2:])) {
			inputs++
			want, got := &bitstreamColour{}, &bitstreamColour{}
			oldFailed := oracleParseHEVCSPS(rbsp, want)
			parseHEVCSPS(rbsp, got)
			p := h26x.ParseHEVCSPS(rbsp, false)
			same := reflect.DeepEqual(want, got)
			switch {
			case same:
			case i == 0, !oldFailed && p.Failed == 0:
				if bad++; bad <= 5 {
					t.Errorf("rbsp % x:\n old %s\n new %s", rbsp, dumpColour(want), dumpColour(got))
				}
			case oldFailed:
				apart++
			default:
				stricter++
			}
			if oldFailed {
				failed++
			}
		}
	}
	t.Logf("%d SPS, %d inputs: the old parser failed on %d (%d read apart), the shared one alone refused %d, %d diverge",
		len(sets), inputs, failed, apart, stricter, bad)
}
