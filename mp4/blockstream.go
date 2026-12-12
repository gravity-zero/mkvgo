package mp4

import (
	"context"
	"io"

	"github.com/gravity-zero/mkvgo/internal/dovi"
	"github.com/gravity-zero/mkvgo/internal/oneopt"
	"github.com/gravity-zero/mkvgo/mkv"
)

// BlockStream hands out, one at a time, the blocks RemuxFromMP4 would write for a file: same order, same bytes,
// same times. Only the sample tables and the sample being handed out are held.
type BlockStream struct {
	c         *mkv.Container
	src       io.Closer
	cur       *blockCursor
	layers    map[uint64]*dovi.Track
	cut       Truncation
	isCut     bool
	onCut     func(Truncation)
	exhausted bool
}

// OpenBlocks opens the MP4/MOV file at path as a stream of the blocks its remux to Matroska writes. It refuses what
// RemuxFromMP4 refuses; Options.SkipUnsupported and OnDrop work as they do there. Close releases the file.
func OpenBlocks(ctx context.Context, path string, opts ...Options) (bs *BlockStream, err error) {
	if err := oneopt.Check(opts); err != nil {
		return nil, err
	}
	o := optionsFrom(opts)
	src, err := o.FS.DoOpenContext(ctx, path)
	if err != nil {
		return nil, err
	}
	defer func() {
		if err != nil {
			src.Close()
		}
	}()
	fi, err := o.FS.DoStat(path)
	if err != nil {
		return nil, err
	}
	size := fi.Size()
	mv, err := parseMP4Limit(src, size, sampleFull, o.moovLimit())
	if err != nil {
		return nil, err
	}
	for _, d := range mv.dropped {
		if err := o.drop(d); err != nil {
			return nil, err
		}
	}
	cut, isCut := mv.truncation(size)
	if err := carriableTracks(mv, &o); err != nil {
		return nil, err
	}
	if sampleCount(mv) == 0 {
		return nil, errf("the source holds no samples (an initialisation segment?): nothing to read")
	}
	tracks := buildMKVTracks(mv, o.MP3ContainerDelay)
	layers := map[uint64]*dovi.Track{}
	for i := range tracks {
		if layers[tracks[i].ID], err = dovi.For(&tracks[i], o.DolbyVision); err != nil {
			return nil, err
		}
	}
	c := containerFromMovie(mv)
	c.Tracks = tracks
	c.Path = path
	return &BlockStream{
		c: c, src: src, cur: newBlockCursor(ctx, src, mv, size, o.Progress), layers: layers,
		cut: cut, isCut: isCut, onCut: o.OnTruncated,
	}, nil
}

// Container is the file as its remux describes it: the tracks, their numbering (a block's TrackNumber is a track
// ID of it) and the duration.
func (bs *BlockStream) Container() *mkv.Container { return bs.c }

// Next returns the next block in decode order, io.EOF after the last. Timecode and BlockTimecode are its
// presentation time in milliseconds.
func (bs *BlockStream) Next() (mkv.Block, error) {
	b, _, err := bs.cur.next()
	if err == io.EOF && !bs.exhausted {
		bs.exhausted = true
		if bs.isCut && bs.onCut != nil {
			bs.onCut(bs.cut) // what arrived is all handed out: now the cut is the whole story
		}
	}
	if err != nil {
		return mkv.Block{}, err
	}
	if k := bs.layers[b.TrackNumber]; k != nil {
		if b.Data, err = k.Sample(nil, b.Data, b.Timecode); err != nil {
			return mkv.Block{}, err
		}
	}
	return b, nil
}

// Close releases the file.
func (bs *BlockStream) Close() error { return bs.src.Close() }
