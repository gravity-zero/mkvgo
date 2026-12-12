package elementary

import (
	"fmt"
	"reflect"
	"testing"

	"github.com/gravity-zero/mkvgo/internal/codec/h26x"
	"github.com/gravity-zero/mkvgo/internal/codec/h26x/h26xtest"
)

// TestAVCSPSMatchesOracle: every SPS of the fixtures, each bit of it flipped and each truncation of it, reads to the
// same SPS and the same error through the shared parser as through the reader it replaced.
func TestAVCSPSMatchesOracle(t *testing.T) {
	sets := h26xtest.SPS(t, "../testdata", false)
	if len(sets) == 0 {
		t.Fatal("no H.264 SPS in the fixtures")
	}
	inputs, bad := 0, 0
	for _, nal := range sets {
		for _, rbsp := range h26xtest.Mutations(h26x.RBSP(nal[1:])) {
			inputs++
			want, werr := oracleParseAVCSPS(rbsp)
			got, gerr := parseAVCSPS(rbsp)
			if fmt.Sprint(werr) != fmt.Sprint(gerr) || !reflect.DeepEqual(want, got) {
				if bad++; bad <= 5 {
					t.Errorf("rbsp % x:\n old %s, %v\n new %s, %v", rbsp, dumpAVCSPS(want), werr, dumpAVCSPS(got), gerr)
				}
			}
		}
	}
	t.Logf("%d SPS, %d inputs, %d diverge", len(sets), inputs, bad)
}

// dumpAVCSPS spells every field of s, which String does not.
func dumpAVCSPS(s *avcSPS) string {
	if s == nil {
		return "<nil>"
	}
	type plain avcSPS
	return fmt.Sprintf("%+v", plain(*s))
}

// TestHEVCSPSMatchesOracle is TestAVCSPSMatchesOracle for HEVC.
func TestHEVCSPSMatchesOracle(t *testing.T) {
	sets := h26xtest.SPS(t, "../testdata", true)
	if len(sets) == 0 {
		t.Fatal("no HEVC SPS in the fixtures")
	}
	inputs, bad := 0, 0
	for _, nal := range sets {
		for _, rbsp := range h26xtest.Mutations(h26x.RBSP(nal[2:])) {
			inputs++
			want, werr := oracleParseHEVCSPS(rbsp)
			got, gerr := parseHEVCSPS(rbsp)
			if fmt.Sprint(werr) != fmt.Sprint(gerr) || !reflect.DeepEqual(want, got) {
				if bad++; bad <= 5 {
					t.Errorf("rbsp % x:\n old %s, %v\n new %s, %v", rbsp, dumpHEVCSPS(want), werr, dumpHEVCSPS(got), gerr)
				}
			}
		}
	}
	t.Logf("%d SPS, %d inputs, %d diverge", len(sets), inputs, bad)
}

// dumpHEVCSPS spells every field of s, which String does not.
func dumpHEVCSPS(s *hevcSPS) string {
	if s == nil {
		return "<nil>"
	}
	type plain hevcSPS
	return fmt.Sprintf("%+v", plain(*s))
}
