// Package mp4source opens an MP4/MOV as a source of a mux: the tracks and blocks its remux to Matroska writes.
package mp4source

import (
	"context"
	"fmt"
	"slices"

	"github.com/gravity-zero/mkvgo/internal/assemble"
	"github.com/gravity-zero/mkvgo/internal/shown"
	"github.com/gravity-zero/mkvgo/mkv"
	"github.com/gravity-zero/mkvgo/mp4"
)

// Open reads the movie header of the MP4/MOV at path, its head in hand (nil, nil for no MP4/MOV), for the tracks and
// the duration its remux to Matroska declares; the mux opens it again for the blocks. A track the remux cannot carry
// is left out and remembered. The tracks answer to the IDs the file's metadata gives them (mp4.OpenMeta,
// `mkvgo tracks`), which count such a track. It is an assemble.MP4Opener.
func Open(ctx context.Context, path string, fs *mkv.FS, head []byte) (*assemble.Opened, error) {
	if !mp4.OpensLikeISOBMFF(head) {
		return nil, nil
	}
	meta, _, err := mp4.OpenMetaWithFS(ctx, path, fs)
	if err != nil {
		return nil, err
	}
	listed := make(map[uint64]uint64, len(meta.Tracks)) // the file's own track ID -> the ID its metadata lists
	for _, t := range meta.Tracks {
		listed[t.FileTrackID] = t.ID
	}
	src := &assemble.Opened{Scale: mkv.DefaultTimecodeScale}
	bs, err := mp4.OpenBlocks(ctx, path, mp4.Options{FS: fs, SkipUnsupported: true,
		OnDrop: func(d mp4.DroppedTrack) {
			src.Dropped = append(src.Dropped, assemble.Dropped{ID: d.ID, Codec: d.Codec, Reason: d.Reason})
		}})
	if err != nil {
		return nil, err
	}
	c := bs.Container()
	src.Tracks, src.DurationMs = slices.Clone(c.Tracks), c.DurationMs
	if err := bs.Close(); err != nil {
		return nil, err
	}
	numbers := make(map[uint64]uint64, len(src.Tracks)) // a block's track number -> the listed ID
	for i := range src.Tracks {
		t := &src.Tracks[i]
		undetermined(t)
		id, ok := listed[t.FileTrackID]
		if !ok {
			return nil, fmt.Errorf("%s: track %d of the file is not among the tracks its metadata lists", shown.Path(path), t.FileTrackID)
		}
		numbers[t.ID], t.ID = id, id
	}
	src.Open = func() (assemble.Source, error) {
		bs, err := mp4.OpenBlocks(ctx, path, mp4.Options{FS: fs, SkipUnsupported: true})
		if err != nil {
			return nil, err
		}
		return &renumbered{Source: bs, numbers: numbers}, nil
	}
	return src, nil
}

// undetermined states "und" for a track of an MP4 that states no language: with no Language element, Matroska
// reads the track as English.
func undetermined(t *mkv.Track) {
	if t.Language == "" && t.LanguageBCP47 == "" {
		t.Language = "und"
	}
}

// renumbered hands out a source's blocks under other track numbers.
type renumbered struct {
	assemble.Source
	numbers map[uint64]uint64
}

func (r *renumbered) Next() (mkv.Block, error) {
	b, err := r.Source.Next()
	b.TrackNumber = r.numbers[b.TrackNumber]
	return b, err
}
