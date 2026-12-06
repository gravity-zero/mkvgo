package ops

import (
	"context"
	"fmt"

	"github.com/gravity-zero/mkvgo/internal/oneopt"
	"github.com/gravity-zero/mkvgo/mkv"
	"github.com/gravity-zero/mkvgo/mkv/reader"
)

// StartTimeMs returns where the file's content starts, in milliseconds: the earliest first block among its video and
// audio tracks, 0 for a file whose first picture or sound sits at the head of the timeline. The head is read, then
// the clusters just long enough to see every such track's first block, as AudioStartDelays reads them. known is
// false when no video or audio track produced a block within that bounded scan.
func StartTimeMs(ctx context.Context, path string, opts ...mkv.Options) (startMs int64, known bool, err error) {
	if err := oneopt.Check(opts); err != nil {
		return 0, false, err
	}
	fs := mkv.FSFrom(opts)
	meta, err := reader.OpenMetaWithFS(ctx, path, fs)
	if err != nil {
		return 0, false, fmt.Errorf("start time: %w", err)
	}
	scale := meta.Info.TimecodeScale
	if scale <= 0 {
		scale = mkv.DefaultTimecodeScale
	}
	want := make(map[uint64]bool)
	for _, t := range meta.Tracks {
		if t.Type == mkv.VideoTrack || t.Type == mkv.AudioTrack {
			want[t.ID] = true
		}
	}
	if len(want) == 0 {
		return 0, false, nil
	}
	firstTC, _, err := scanFirstBlockTimes(ctx, path, fs, want, nil)
	if err != nil {
		return 0, false, err
	}
	for track, tc := range firstTC {
		if !want[track] {
			continue
		}
		if ms := tc * scale / mkv.DefaultTimecodeScale; !known || ms < startMs {
			startMs, known = ms, true
		}
	}
	return startMs, known, nil
}
