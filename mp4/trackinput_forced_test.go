package mp4

import (
	"testing"

	"github.com/gravity-zero/mkvgo/mkv"
)

// TestTrackInputOverrideIsForced: nil keeps the source's forced flag, a value replaces it.
func TestTrackInputOverrideIsForced(t *testing.T) {
	yes, no := true, false
	for _, tc := range []struct {
		source bool
		set    *bool
		want   bool
	}{{true, nil, true}, {false, nil, false}, {true, &no, false}, {false, &yes, true}} {
		tr := mkv.Track{IsForced: tc.source}
		trackInputOverride(mkv.TrackInput{IsForced: tc.set})(&tr)
		if tr.IsForced != tc.want {
			t.Fatalf("source %v, set %v: forced = %v, want %v", tc.source, tc.set, tr.IsForced, tc.want)
		}
	}
}
