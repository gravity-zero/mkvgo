package writer

import (
	"bytes"
	"fmt"
	"testing"

	"github.com/gravity-zero/mkvgo/mkv"
	"github.com/gravity-zero/mkvgo/mkv/reader"
)

// A block written at a millisecond reads back at that millisecond, whatever the timebase: without it every rewrite of a
// file on a fine timebase moves each timestamp back by one.
func TestBlockTimesSurviveTheTimebase(t *testing.T) {
	for _, scale := range []int64{20832, 500_000, 999_999, 1_000_000, 1_500_000, 7_000_000} {
		t.Run(fmt.Sprint(scale), func(t *testing.T) {
			const clusterTS = 21
			var blocks []mkv.Block
			for ms := int64(clusterTS); ms < clusterTS+60; ms++ {
				blocks = append(blocks,
					mkv.Block{TrackNumber: 1, Timecode: ms, Keyframe: true, Data: []byte{1}},
					mkv.Block{TrackNumber: 2, Timecode: ms, Keyframe: true, Duration: ms - clusterTS + 1, Data: []byte{2}},
				)
			}
			if scale > 1_000_000 {
				// A coarser timebase holds only the milliseconds its units fall on.
				blocks = blocks[:0]
				for tick := int64(3); tick < 40; tick++ {
					ms := tick * scale / 1_000_000
					blocks = append(blocks,
						mkv.Block{TrackNumber: 1, Timecode: ms, Keyframe: true, Data: []byte{1}},
						mkv.Block{TrackNumber: 2, Timecode: ms, Keyframe: true, Duration: ms, Data: []byte{2}},
					)
				}
			}
			var buf seekBuffer
			m := NewMKVWriter(&buf)
			if err := m.WriteStart(); err != nil {
				t.Fatal(err)
			}
			c := &mkv.Container{
				Info: mkv.SegmentInfo{TimecodeScale: scale, MuxingApp: "test", WritingApp: "test"},
				Tracks: []mkv.Track{
					{ID: 1, Type: mkv.VideoTrack, Codec: "h264", Language: "eng"},
					{ID: 2, Type: mkv.SubtitleTrack, Codec: "srt", Language: "eng"},
				},
			}
			if err := m.WriteMetadata(c, c.Tracks, 0); err != nil {
				t.Fatal(err)
			}
			if err := WriteCluster(m.W, blocks[0].Timecode, scale, blocks); err != nil {
				t.Fatal(err)
			}
			br, err := reader.NewBlockReader(bytes.NewReader(buf.buf), scale)
			if err != nil {
				t.Fatal(err)
			}
			for i, want := range blocks {
				got, err := br.Next()
				if err != nil {
					t.Fatalf("block %d: %v", i, err)
				}
				if got.Timecode != want.Timecode || got.Duration != want.Duration {
					t.Fatalf("block %d: read back at %d ms for %d ms, written at %d ms for %d ms",
						i, got.Timecode, got.Duration, want.Timecode, want.Duration)
				}
			}
		})
	}
}

// The stream writer holds the same promise as WriteCluster.
func TestStreamWriterBlockTimesSurviveTheTimebase(t *testing.T) {
	const scale = 20832
	var buf bytes.Buffer
	sw, err := NewStreamWriter(&buf, mkv.SegmentInfo{TimecodeScale: scale}, []mkv.Track{{ID: 1, Type: mkv.VideoTrack, Codec: "h264"}})
	if err != nil {
		t.Fatal(err)
	}
	var want []int64
	for ms := int64(7); ms < 400; ms += 13 {
		want = append(want, ms)
		if err := sw.WriteBlock(mkv.Block{TrackNumber: 1, Timecode: ms, Keyframe: ms%3 == 0, Data: []byte{1}}); err != nil {
			t.Fatal(err)
		}
	}
	br, err := reader.NewBlockReader(bytes.NewReader(buf.Bytes()), scale)
	if err != nil {
		t.Fatal(err)
	}
	for i, ms := range want {
		got, err := br.Next()
		if err != nil {
			t.Fatalf("block %d: %v", i, err)
		}
		if got.Timecode != ms {
			t.Fatalf("block %d: read back at %d ms, written at %d ms", i, got.Timecode, ms)
		}
	}
}
