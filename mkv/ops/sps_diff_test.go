package ops

import (
	"testing"

	"github.com/gravity-zero/mkvgo/internal/codec/h26x"
	"github.com/gravity-zero/mkvgo/internal/codec/h26x/h26xtest"
)

// TestAVCSPSForPOCMatchesOracle: every SPS of the fixtures, each bit of it flipped and each truncation of it, is
// accepted or refused alike by the shared parser and the reader it replaced, an accepted one with the same id and
// fields; a refused one's fields are not compared, the renumbering dropping them.
func TestAVCSPSForPOCMatchesOracle(t *testing.T) {
	sets := h26xtest.SPS(t, "../../internal/testdata", false)
	if len(sets) == 0 {
		t.Fatal("no H.264 SPS in the fixtures")
	}
	inputs, bad := 0, 0
	for _, nal := range sets {
		for _, rbsp := range h26xtest.Mutations(h26x.RBSP(nal[1:])) {
			inputs++
			wid, ws, wok := oracleParseAVCSPSForPOC(rbsp)
			gid, gs, gok := parseAVCSPSForPOC(rbsp)
			if wok != gok || wok && (wid != gid || ws != gs) {
				if bad++; bad <= 5 {
					t.Errorf("rbsp % x:\n old %d %+v %v\n new %d %+v %v", rbsp, wid, ws, wok, gid, gs, gok)
				}
			}
		}
	}
	t.Logf("%d SPS, %d inputs, %d diverge", len(sets), inputs, bad)
}

// TestHEVCSPSForPOCMatchesOracle is TestAVCSPSForPOCMatchesOracle for HEVC.
func TestHEVCSPSForPOCMatchesOracle(t *testing.T) {
	sets := h26xtest.SPS(t, "../../internal/testdata", true)
	if len(sets) == 0 {
		t.Fatal("no HEVC SPS in the fixtures")
	}
	inputs, bad := 0, 0
	for _, nal := range sets {
		for _, rbsp := range h26xtest.Mutations(h26x.RBSP(nal[2:])) {
			inputs++
			wid, ws, wok := oracleParseHEVCSPSForPOC(rbsp)
			gid, gs, gok := parseHEVCSPSForPOC(rbsp)
			if wok != gok || wok && (wid != gid || ws != gs) {
				if bad++; bad <= 5 {
					t.Errorf("rbsp % x:\n old %d %+v %v\n new %d %+v %v", rbsp, wid, ws, wok, gid, gs, gok)
				}
			}
		}
	}
	t.Logf("%d SPS, %d inputs, %d diverge", len(sets), inputs, bad)
}
