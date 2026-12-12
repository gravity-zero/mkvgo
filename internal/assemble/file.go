package assemble

import (
	"errors"
	"fmt"
	"io"

	"github.com/gravity-zero/mkvgo/internal/poison"
	"github.com/gravity-zero/mkvgo/internal/shown"
	"github.com/gravity-zero/mkvgo/mkv"
	"github.com/gravity-zero/mkvgo/mkv/reader"
)

// File is a Matroska/WebM file read as a source: its blocks in the order the file stores them.
type File struct {
	br   *reader.BlockReader
	f    mkv.ReadSeekCloser
	path string
}

// OpenFile opens path through fs for its blocks, timed on scale; only, when not 0, is the one track delivered.
func OpenFile(fs *mkv.FS, path string, scale int64, only uint64) (*File, error) {
	f, err := fs.DoOpen(path)
	if err != nil {
		return nil, err
	}
	br, err := reader.NewBlockReader(f, scale)
	if err != nil {
		f.Close()
		return nil, err
	}
	if only != 0 {
		br.KeepTracks(only)
	}
	return &File{br: br, f: f, path: path}, nil
}

// Next returns the file's next block.
func (s *File) Next() (mkv.Block, error) {
	b, err := s.br.Next()
	if errors.Is(err, io.ErrUnexpectedEOF) {
		err = fmt.Errorf("%s: %w: it stops inside its media (%w): use it once the file is complete", shown.Path(s.path), mkv.ErrSourceTruncated, err)
	}
	return b, err
}

// HeadersOnly makes the walk deliver the tracks keep alone and, of those in sized, each block by its header: its
// place and size, the payload left unread.
func (s *File) HeadersOnly(keep, sized []uint64) {
	s.br.KeepTracks(keep...)
	s.br.SetHeaderOnly(true)
	s.br.SetHeaderOnlyTracks(sized...)
	s.br.SetSparse(true)
}

// ReuseBuffers makes the walk read the blocks of the tracks reusable names into two buffers used in turn: a block's
// bytes last until the second block read after it, and no longer.
func (s *File) ReuseBuffers(reusable func(track uint64) bool) {
	var bufs [2][]byte
	turn := 0
	s.br.SetBlockBuffer(func(track uint64, size int) []byte {
		if !reusable(track) {
			return nil
		}
		turn ^= 1
		bufs[turn] = poison.Reuse(bufs[turn], size)
		return bufs[turn]
	})
}

// Close closes the file.
func (s *File) Close() error { return s.f.Close() }

// SetProgress reports the bytes read out of total as the file is walked.
func (s *File) SetProgress(fn mkv.ProgressFunc, total int64) { s.br.SetProgress(fn, total) }
