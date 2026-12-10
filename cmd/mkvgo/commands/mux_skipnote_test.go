package commands

import (
	"strings"
	"testing"

	"github.com/gravity-zero/mkvgo/matroska"
)

// TestSkipNoteTellsAHeadFromASpanPastIt: a span left out past the head of a raw video is not worded as its head.
func TestSkipNoteTellsAHeadFromASpanPastIt(t *testing.T) {
	head := skipNote(matroska.DamagedRange{StartOffset: 0, EndOffset: 300})
	if !strings.Contains(head, "its first 300 bytes") {
		t.Errorf("head: %q", head)
	}
	mid := skipNote(matroska.DamagedRange{StartOffset: 1000, EndOffset: 1300})
	if strings.Contains(mid, "first") || !strings.Contains(mid, "before byte 1000") || !strings.Contains(mid, "300 bytes") || !strings.Contains(mid, "byte 1300") || !strings.Contains(mid, "advanced by the duration that is missing") {
		t.Errorf("past the head: %q", mid)
	}
}
