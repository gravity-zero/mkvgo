package reader

import (
	"bytes"
	"errors"
	"io"
	"slices"
	"testing"

	"github.com/gravity-zero/mkvgo/mkv"
)

// TestDamagedTracksLeaveTheClustersWhole: a TrackEntry whose last bytes are no element, or an element header running
// past it, ends there: the walk read on into the first Cluster and lost its blocks.
func TestDamagedTracksLeaveTheClustersWhole(t *testing.T) {
	cluster := func(ts, frame byte) []byte {
		return el([]byte{0x1F, 0x43, 0xB6, 0x75}, el([]byte{0xE7}, []byte{ts}), el([]byte{0xA3}, []byte{0x81, 0, 0, 0x80, frame}))
	}
	for name, tail := range map[string][]byte{
		"whole":                 nil,
		"header past the entry": {0x82, 0x04, 0x38}, // a six-byte size
		"no element":            {0x00, 0x00, 0x00},
		"wide number":           el([]byte{0xD7}, make([]byte, 9)),
	} {
		entry := el([]byte{0xAE}, el([]byte{0xD7}, []byte{1}), el([]byte{0x83}, []byte{1}), tail)
		segment := slices.Concat(el([]byte{0x16, 0x54, 0xAE, 0x6B}, entry), cluster(0, 'a'), cluster(1, 'b'))
		file := slices.Concat(el([]byte{0x1A, 0x45, 0xDF, 0xA3}, el([]byte{0x42, 0x82}, []byte("matroska"))), el([]byte{0x18, 0x53, 0x80, 0x67}, segment))
		br, err := NewBlockReader(bytes.NewReader(file), mkv.DefaultTimecodeScale)
		if err != nil {
			t.Fatal(err)
		}
		var got []byte
		for {
			b, err := br.Next()
			if err != nil {
				if !errors.Is(err, io.EOF) {
					t.Errorf("%s: %v", name, err)
				}
				break
			}
			got = append(got, b.Data...)
		}
		if string(got) != "ab" {
			t.Errorf("%s: frames %q, want both, \"ab\"", name, got)
		}
	}
}
