package writer

import (
	"bytes"
	"testing"

	"github.com/gravity-zero/mkvgo/mkv"
)

// TestGroupsOfATimedTrackStateTheirDuration: a BlockGroup of a track stating a DefaultDuration has a BlockDuration
// (RFC 9559 section 5.1.3.5.3), and a stream keeps the one a block was given.
func TestGroupsOfATimedTrackStateTheirDuration(t *testing.T) {
	for name, tc := range map[string]struct {
		block   mkv.Block
		frameNs int64
		want    []byte
	}{
		"padded":              {mkv.Block{DiscardPaddingNs: 19_024_943}, 26_122_448, []byte{0x9B, 0x81, 7}},
		"padded at its start": {mkv.Block{DiscardPaddingNs: -19_024_943}, 26_122_448, []byte{0x9B, 0x81, 7}},
		"additions":           {mkv.Block{Additions: []mkv.BlockAddition{{ID: 4, Data: []byte{1}}}}, 41_708_333, []byte{0x9B, 0x81, 42}},
		"its own":             {mkv.Block{Duration: 30}, 41_708_333, []byte{0x9B, 0x81, 30}},
		"its own, no default": {mkv.Block{Duration: 30}, 0, []byte{0x9B, 0x81, 30}},
		"nothing stated":      {mkv.Block{DiscardPaddingNs: 5}, 0, nil},
	} {
		tc.block.TrackNumber, tc.block.Keyframe, tc.block.Data = 1, true, []byte("frame")
		tracks := []mkv.Track{{ID: 1, Type: mkv.AudioTrack, Codec: "mp3", DefaultDurationNs: tc.frameNs}}
		var stream, file bytes.Buffer
		sw, err := NewStreamWriter(&stream, mkv.SegmentInfo{}, tracks)
		if err != nil {
			t.Fatal(err)
		}
		if err := sw.WriteBlock(tc.block); err != nil {
			t.Fatal(err)
		}
		var e ew
		if _, err := writeClusterOffsets(&file, &e, 0, 1_000_000, []mkv.Block{tc.block}, frameDurations(tracks)); err != nil {
			t.Fatal(err)
		}
		for kind, data := range map[string][]byte{"stream": stream.Bytes(), "file": file.Bytes()} {
			if tc.want == nil {
				tc.want = []byte("frame")
				if bytes.Contains(data, []byte{0x9B, 0x81}) {
					t.Errorf("%s, %s: a duration is made up: %x", name, kind, data)
				}
			}
			if !bytes.Contains(data, tc.want) {
				t.Errorf("%s, %s: no %x in %x", name, kind, tc.want, data)
			}
		}
	}
}
