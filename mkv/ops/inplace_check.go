package ops

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"

	"github.com/gravity-zero/mkvgo/ebml"
	"github.com/gravity-zero/mkvgo/mkv"
	"github.com/gravity-zero/mkvgo/mkv/reader"
)

// readsBack runs write over a copy of the file kept as its changes alone, and refuses the edit when that copy does not
// open with the metadata c holds: a damaged file can hide what the edit writes, or stop opening, and an edit in place
// cannot be undone.
func readsBack(ctx context.Context, path string, fs *mkv.FS, c *mkv.Container, write func(mkv.ReadWriteSeekCloser) error) error {
	base, err := fs.DoOpen(path)
	if err != nil {
		return err
	}
	defer base.Close()
	o := &overlay{base: base}
	if o.size, err = base.Seek(0, io.SeekEnd); err != nil {
		return err
	}
	if err := write(o); err != nil {
		return err
	}
	if at, err := o.clusterCovered(); err != nil {
		return err
	} else if at >= 0 {
		return fmt.Errorf("the file is damaged: the metadata to replace declares sizes reaching over the media at byte %d: %w", at, ErrNoRoomInPlace)
	}
	if _, err := o.Seek(0, io.SeekStart); err != nil {
		return err
	}
	got, err := reader.Read(ctx, o, path, reader.WithoutAttachmentData())
	if err != nil {
		if o.failed != nil || ctx.Err() != nil {
			return err
		}
		return fmt.Errorf("the file is damaged, and edited in place would no longer open (%v): %w", err, ErrNoRoomInPlace)
	}
	same := got.Info.Title == c.Info.Title && len(got.Tracks) == len(c.Tracks)
	for _, n := range [][2]int{{len(got.Tags), len(c.Tags)}, {len(got.Chapters), len(c.Chapters)}, {len(got.Attachments), len(c.Attachments)}} {
		same = same && (n[0] > 0) == (n[1] > 0)
	}
	if !same {
		return fmt.Errorf("the file is damaged, and an edit in place would not be read back from it: %w", ErrNoRoomInPlace)
	}
	return nil
}

// overlay is a file with changes over it, none written to it.
type overlay struct {
	base      io.ReadSeeker
	size, pos int64
	changes   []change // in the order written, a later one over an earlier
	failed    error    // the base's own read failure
}

type change struct {
	at   int64
	data []byte
}

// overlayZeros backs every all-zero change, a Void's body above all.
var overlayZeros [64 << 10]byte

func (o *overlay) Write(p []byte) (int, error) {
	ch := change{at: o.pos}
	if len(p) <= len(overlayZeros) && bytes.Equal(p, overlayZeros[:len(p)]) {
		ch.data = overlayZeros[:len(p)]
	} else {
		ch.data = bytes.Clone(p)
	}
	if len(p) > 0 {
		o.changes = append(o.changes, ch)
	}
	o.pos += int64(len(p))
	o.size = max(o.size, o.pos)
	return len(p), nil
}

func (o *overlay) Read(p []byte) (int, error) {
	if o.pos >= o.size {
		return 0, io.EOF
	}
	p = p[:min(int64(len(p)), o.size-o.pos)]
	if _, err := o.base.Seek(o.pos, io.SeekStart); err != nil {
		o.failed = err
		return 0, err
	}
	n, err := io.ReadFull(o.base, p)
	if err != nil && !errors.Is(err, io.EOF) && !errors.Is(err, io.ErrUnexpectedEOF) {
		o.failed = err
		return 0, err
	}
	clear(p[n:]) // past the file's own end: written over below
	for _, ch := range o.changes {
		if from, to := max(ch.at, o.pos), min(ch.at+int64(len(ch.data)), o.pos+int64(len(p))); from < to {
			copy(p[from-o.pos:to-o.pos], ch.data[from-ch.at:])
		}
	}
	o.pos += int64(len(p))
	return len(p), nil
}

func (o *overlay) Seek(off int64, whence int) (int64, error) {
	switch whence {
	case io.SeekCurrent:
		off += o.pos
	case io.SeekEnd:
		off += o.size
	}
	if off < 0 {
		return 0, fmt.Errorf("seek to %d, before the start of the file", off)
	}
	o.pos = off
	return off, nil
}

// clusterCovered returns where a Cluster of the file lies under a change, -1 when none does.
func (o *overlay) clusterCovered() (int64, error) {
	end, err := o.base.Seek(0, io.SeekEnd)
	if err != nil {
		return -1, err
	}
	const head = 4 + 8 + 1 // a Cluster's ID, its widest size, its first child's ID
	buf := make([]byte, 64<<10+head)
	for _, ch := range o.changes {
		to := min(ch.at+int64(len(ch.data)), end)
		for at := ch.at; at < to; at += int64(len(buf) - head) {
			b := buf[:min(int64(len(buf)), end-at)]
			if _, err := o.base.Seek(at, io.SeekStart); err != nil {
				return -1, err
			}
			if _, err := io.ReadFull(o.base, b); err != nil {
				return -1, err
			}
			for i := 0; ; i++ {
				n := bytes.Index(b[i:], []byte{0x1F, 0x43, 0xB6, 0x75})
				if n < 0 || at+int64(i+n) >= to {
					break
				}
				i += n
				if clusterStarts(b[i:]) {
					return at + int64(i), nil
				}
			}
		}
	}
	return -1, nil
}

// clusterStarts reports whether b opens a Cluster holding what one starts with: a Timestamp, a CRC-32, a Void, or its
// Position or PrevSize. A SeekHead or Cues naming the Cluster's ID holds none there.
func clusterStarts(b []byte) bool {
	r := bytes.NewReader(b)
	if h, _, err := ebml.ReadElementHeader(r); err != nil || h.ID != mkv.IDCluster {
		return false
	}
	first, err := r.ReadByte()
	return err == nil && bytes.IndexByte([]byte{mkv.IDTimestamp, idCRC32, mkv.IDVoid, 0xA7, 0xAB}, first) >= 0
}

func (o *overlay) Close() error { return nil }
