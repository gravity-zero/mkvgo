package ops

import (
	"context"
	"errors"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/gravity-zero/mkvgo/mkv"
)

// cancelAt is a context cancelled from its left-th check on.
type cancelAt struct {
	context.Context
	left int
}

func (c *cancelAt) Err() error {
	if c.left--; c.left < 0 {
		return context.Canceled
	}
	return nil
}

// TestDiagnoseCancelledIsAnError: wherever the cancellation lands, Diagnose returns it, or the whole report when nothing
// was left to read - never a verdict on the file drawn from a check that was stopped.
func TestDiagnoseCancelledIsAnError(t *testing.T) {
	dir := t.TempDir()
	av := []mkv.Track{videoTrack(1), audioTrack(2)}
	sets := probeSets(audioOnlyCluster)
	hole := buildMKVProbeFixture(t, dir, "hole.mkv", av, sets, 300_000, func(mkv.Block) bool { return true })

	data, _ := streamedFixture(t, dir)
	streamed := filepath.Join(dir, "streamed.mkv")
	writeAll(t, streamed, data)

	zlibbed := buildMKVWithCues(t, dir, "zlib.mkv", []mkv.Track{videoTrack(1), {ID: 2, Type: mkv.SubtitleTrack, Codec: "pgs"}},
		[][]mkv.Block{{
			{TrackNumber: 1, Timecode: 0, Keyframe: true, Data: []byte{0xAA}},
			{TrackNumber: 2, Timecode: 500, Keyframe: true, Data: zlibOf(make([]byte, 31))},
		}}, []mkv.CuePoint{{TimeMs: 0, Track: 1}, {TimeMs: 500, Track: 2}})

	for _, tc := range []struct {
		name, path string
		deep       bool
	}{
		{"cue hole", hole, false},
		{"deep walk", hole, true},
		{"no declared size", streamed, true},
		{"undeclared compression", zlibbed, false},
		{"laced audio", unsizedLacedFixture(t, false, 171, 0xFF, 0), false},
	} {
		opts := mkv.Options{DeepVerify: tc.deep}
		want, err := Diagnose(context.Background(), tc.path, opts)
		if err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		for n := 0; ; n++ {
			ctx := &cancelAt{context.Background(), n}
			got, err := Diagnose(ctx, tc.path, opts)
			if err != nil && !errors.Is(err, context.Canceled) {
				t.Errorf("%s, cancelled at check %d: %v, want context.Canceled", tc.name, n, err)
			}
			if err == nil && !reflect.DeepEqual(got, want) {
				t.Errorf("%s, cancelled at check %d: findings %+v and no error, want context.Canceled", tc.name, n, got.Findings)
				break
			}
			if ctx.left >= 0 {
				if n == 0 {
					t.Errorf("%s: the context is never checked", tc.name)
				}
				break
			}
		}
	}
}
