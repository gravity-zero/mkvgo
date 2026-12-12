package mp4

import (
	"reflect"
	"testing"

	"github.com/gravity-zero/mkvgo/internal/codec/h26x/h26xtest"
)

// TestAVCSPSMatchesOracle: every SPS of the fixtures, each bit of its escaped payload flipped and each truncation of
// it, reads alike through the shared parser and the reader it replaced, for the slice headers and the reorder depth.
func TestAVCSPSMatchesOracle(t *testing.T) {
	sets := h26xtest.SPS(t, "../internal/testdata", false)
	if len(sets) == 0 {
		t.Fatal("no H.264 SPS in the fixtures")
	}
	inputs, bad := 0, 0
	for _, nal := range sets {
		for _, payload := range h26xtest.Mutations(nal[1:]) {
			inputs++
			wid, ws, wok := oracleParseAVCSPS(oracleNewNALReader(payload))
			gid, gs, gok := parseAVCSPS(payload)
			wd, wdok := oracleAVCReorderFrames(oracleNewNALReader(payload))
			gd, gdok := avcReorderFrames(payload)
			if wid != gid || wok != gok || !reflect.DeepEqual(ws, gs) || wd != gd || wdok != gdok {
				if bad++; bad <= 5 {
					t.Errorf("payload % x:\n old %d %+v %v, reorder %d %v\n new %d %+v %v, reorder %d %v",
						payload, wid, ws, wok, wd, wdok, gid, gs, gok, gd, gdok)
				}
			}
		}
	}
	t.Logf("%d SPS, %d inputs, %d diverge", len(sets), inputs, bad)
}
