package ops

import (
	"context"
	"strings"
	"testing"

	"github.com/gravity-zero/mkvgo/mkv"
)

func issueCount(issues []mkv.Issue, code string) int {
	n := 0
	for _, i := range issues {
		if i.Code == code {
			n++
		}
	}
	return n
}

// TestValidateReportsBlocksOfAnUndeclaredTrack: blocks naming a track the file does not declare are reported, with
// their count and track number; a file whose blocks all have their track is not.
func TestValidateReportsBlocksOfAnUndeclaredTrack(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	const code = "blocks-undeclared-track"

	clean, err := Validate(ctx, buildTestMKV(t, dir))
	mustNil(t, err)
	if n := issueCount(clean, code); n != 0 {
		t.Fatalf("clean file: %d %s issue(s), want none", n, code)
	}

	orphaned := buildMinimalMKV(t, dir, "orphaned.mkv", []mkv.Track{videoTrack(1)}, []mkv.Block{
		{TrackNumber: 1, Timecode: 0, Keyframe: true, Data: []byte("video0")},
		{TrackNumber: 2, Timecode: 0, Keyframe: true, Data: []byte("audio0")},
		{TrackNumber: 1, Timecode: 100, Data: []byte("video1")},
		{TrackNumber: 2, Timecode: 100, Keyframe: true, Data: []byte("audio1")},
	}, 200)
	issues, err := Validate(ctx, orphaned)
	mustNil(t, err)
	if n := issueCount(issues, code); n != 1 {
		t.Fatalf("%d %s issue(s), want 1: %+v", n, code, issues)
	}
	for _, i := range issues {
		if i.Code != code {
			continue
		}
		if i.Severity != mkv.SeverityWarning || i.Track != 2 || !strings.Contains(i.Message, "2 block(s)") {
			t.Fatalf("issue = %+v, want a warning on track 2 counting 2 block(s)", i)
		}
	}
}
