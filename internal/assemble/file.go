package assemble

import (
	"github.com/gravity-zero/mkvgo/mkv"
	"github.com/gravity-zero/mkvgo/mkv/reader"
)

// File is a Matroska/WebM file read as a source: its blocks in the order the file stores them.
type File struct {
	br *reader.BlockReader
	f  mkv.ReadSeekCloser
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
	return &File{br: br, f: f}, nil
}

// Next returns the file's next block.
func (s *File) Next() (mkv.Block, error) { return s.br.Next() }

// Close closes the file.
func (s *File) Close() error { return s.f.Close() }

// SetProgress reports the bytes read out of total as the file is walked.
func (s *File) SetProgress(fn mkv.ProgressFunc, total int64) { s.br.SetProgress(fn, total) }
