package ops

import (
	"github.com/gravity-zero/mkvgo/internal/outfile"
	"github.com/gravity-zero/mkvgo/internal/outguard"
	"github.com/gravity-zero/mkvgo/mkv"
)

// output is an operation's output file (internal/outfile): on the OS it is written to dst+tempSuffix and moved
// onto dst once complete, so a failed operation leaves the file dst already named as it was.
type output struct{ *outfile.File }

// createOutput creates the output for dst, refusing a dst that is one of the inputs, every file the operation
// reads, or whose temporary file is: writing either would destroy what the operation is about to read. With sync (Options.SyncOutput) the output reaches the disk before it is
// renamed. The operation defers finish right after.
func createOutput(fsys *mkv.FS, sync bool, dst string, inputs ...string) (*output, error) {
	if err := refuseInput(fsys, dst, inputs...); err != nil {
		return nil, err
	}
	f, err := outfile.Create(fsys, sync, dst, inputs)
	if err != nil {
		return nil, err
	}
	return &output{f}, nil
}

// tempSuffix names an output's temporary file, dst+tempSuffix, so a leftover of a killed run is recognisable.
const tempSuffix = outfile.TempSuffix

// busy is err with tmplock's refusals said for the user (outfile.Busy).
func busy(dst, tmp string, err error) error { return outfile.Busy(dst, tmp, err) }

// finish ends the output: it closes it and, when *err is nil, puts the complete file under dst; otherwise it
// removes what was written. A close or move error is surfaced through *err.
func (o *output) finish(err *error) { o.Finish(err) }

// close closes the output, flushing a temporary file to disk first under sync.
func (o *output) close(err *error) { o.End(err) }

// commit moves a closed output onto dst when *err is nil, and removes it otherwise.
func (o *output) commit(err *error) { o.Commit(err) }

// refuseInput refuses a dst that is one of the inputs, before anything is written to it (internal/outguard).
func refuseInput(fs *mkv.FS, dst string, inputs ...string) error {
	return outguard.Distinct(fs.DoStat, dst, inputs...)
}

// tempIsInput refuses an output whose temporary file is one of inputs (outfile.TempIsInput), on the OS, where an
// output is written through one.
func tempIsInput(fs *mkv.FS, dst string, inputs []string) error {
	if fs != nil && fs.Create != nil {
		return nil
	}
	return outfile.TempIsInput(fs, dst, inputs)
}

// sameFile reports whether a and b name one file (internal/outguard).
func sameFile(fs *mkv.FS, a, b string) bool { return outguard.SameFile(fs.DoStat, a, b) }

// attachmentPaths are the files lazy attachments are copied from at write time: inputs like any source.
func attachmentPaths(attachments []mkv.Attachment) []string {
	var paths []string
	for _, a := range attachments {
		if a.DataPath != "" {
			paths = append(paths, a.DataPath)
		}
	}
	return paths
}
