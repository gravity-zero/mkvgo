package ops

import (
	"fmt"
	"io"

	"github.com/gravity-zero/mkvgo/mkv/reader"
)

// firstMediaCluster is where the Cluster a reader takes its first block from starts, -1 when it reads none. r is left
// at its start.
func firstMediaCluster(r io.ReadSeeker) (int64, error) {
	if _, err := r.Seek(0, io.SeekStart); err != nil {
		return -1, err
	}
	at := int64(-1)
	if br, err := reader.NewBlockReader(r, 1_000_000); err == nil {
		br.SetHeaderOnly(true)
		if _, err := br.Next(); err == nil {
			at = br.ClusterOffset()
		}
	}
	_, err := r.Seek(0, io.SeekStart)
	return at, err
}

// hidesMedia refuses the element at [start, end) when the first Cluster a reader plays, at media, lies inside it: the
// element's size is wrong, and a walk that trusts it passes over media.
func hidesMedia(op string, id uint32, start, end, media int64) error {
	if media <= start || media >= end {
		return nil
	}
	return fmt.Errorf("%s: the media starts at offset %d, inside element 0x%X at offset %d whose size is wrong: rewrite the file with mkvgo reindex --resync (Options.Resync): %w", op, media, id, start, ErrCorruptSource)
}
