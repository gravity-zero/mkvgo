package mp4

import (
	"github.com/gravity-zero/mkvgo/internal/outfile"
	"github.com/gravity-zero/mkvgo/mkv"
)

// createOutput creates the file an operation writes dstPath through, as the Matroska engine does
// (internal/outfile): on the OS a temporary file beside it, moved onto dstPath once complete, so a write that
// fails leaves the file already under that name as it was; through an FS that creates files itself, dstPath,
// removed when the write fails. The caller checked dstPath is none of inputs, every file it reads (the temporary
// file is checked here), and defers finishOutput.
func createOutput(fs *mkv.FS, dstPath string, inputs ...string) (*outfile.File, error) {
	return outfile.Create(fs, false, dstPath, inputs)
}

// finishOutput closes dst and, when *err is nil, puts it under its name; otherwise it removes what was written.
func finishOutput(dst *outfile.File, err *error) {
	var cerr error
	if dst.End(&cerr); cerr != nil && *err == nil {
		*err = errf("close output: %w", cerr)
	}
	dst.Commit(err)
}
