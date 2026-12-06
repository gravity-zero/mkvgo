package ops

import (
	"context"
	"testing"

	"github.com/gravity-zero/mkvgo/mkv"
)

// TestStartTimeIsTheEarliestVideoOrAudioBlock: the start is the earliest first block of a video or audio track,
// whichever track it is, and a subtitle ahead of them does not move it.
func TestStartTimeIsTheEarliestVideoOrAudioBlock(t *testing.T) {
	ctx := context.Background()
	tracks := []mkv.Track{videoTrack(1), audioTrack(2), subtitleTrack(3, "srt")}
	cases := []struct {
		name         string
		video, audio int64
		want         int64
	}{
		{"video first", 400, 700, 400},
		{"audio first", 700, 400, 400},
		{"at the head", 0, 21, 0},
	}
	for _, tc := range cases {
		path := buildMinimalMKV(t, t.TempDir(), "start.mkv", tracks, []mkv.Block{
			{TrackNumber: 3, Timecode: 100, Keyframe: true, Duration: 50, Data: []byte("sub")},
			{TrackNumber: 1, Timecode: tc.video, Keyframe: true, Data: []byte("key")},
			{TrackNumber: 2, Timecode: tc.audio, Keyframe: true, Data: []byte("audio")},
		}, 1000)
		got, known, err := StartTimeMs(ctx, path)
		mustNil(t, err)
		if !known || got != tc.want {
			t.Errorf("%s: StartTimeMs = %d, %v, want %d, true", tc.name, got, known, tc.want)
		}
	}
}

// TestStartTimeIsUnknownWithoutVideoOrAudio: a file of subtitles alone has no start to give - unknown, not zero.
func TestStartTimeIsUnknownWithoutVideoOrAudio(t *testing.T) {
	path := buildMinimalMKV(t, t.TempDir(), "subs.mkv", []mkv.Track{subtitleTrack(3, "srt")}, []mkv.Block{
		{TrackNumber: 3, Timecode: 100, Keyframe: true, Duration: 50, Data: []byte("sub")},
	}, 1000)
	got, known, err := StartTimeMs(context.Background(), path)
	mustNil(t, err)
	if known || got != 0 {
		t.Errorf("StartTimeMs = %d, %v, want 0, false", got, known)
	}
}
