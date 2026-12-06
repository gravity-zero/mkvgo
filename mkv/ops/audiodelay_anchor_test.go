package ops

import (
	"context"
	"testing"

	"github.com/gravity-zero/mkvgo/mkv"
)

// TestAudioStartDelaysAnchorIsTheFirstVideoKeyframe: a video that opens on frames ahead of its first keyframe is
// anchored on that keyframe, not on its first block - an audio starting with the first video block reads early
// by the lead.
func TestAudioStartDelaysAnchorIsTheFirstVideoKeyframe(t *testing.T) {
	path := buildMinimalMKV(t, t.TempDir(), "lead.mkv", []mkv.Track{videoTrack(1), audioTrack(2)}, []mkv.Block{
		{TrackNumber: 1, Timecode: 0, Data: []byte("lead0")},
		{TrackNumber: 2, Timecode: 0, Keyframe: true, Data: []byte("audio0")},
		{TrackNumber: 1, Timecode: 500, Keyframe: true, Data: []byte("key")},
		{TrackNumber: 2, Timecode: 500, Keyframe: true, Data: []byte("audio1")},
	}, 1000)
	delays, err := AudioStartDelays(context.Background(), path)
	mustNil(t, err)
	if delays[2] != -500_000_000 {
		t.Fatalf("delay = %d ns, want -500 ms: the anchor is the keyframe at 500 ms", delays[2])
	}
}
