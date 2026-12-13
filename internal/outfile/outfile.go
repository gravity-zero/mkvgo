// Package outfile writes an operation's output so that a failure leaves the file already under its name as it
// was: on the OS the output is written to a locked temporary file next to it and moved into place once complete.
package outfile

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"

	"github.com/gravity-zero/mkvgo/internal/outguard"
	"github.com/gravity-zero/mkvgo/internal/shown"
	"github.com/gravity-zero/mkvgo/internal/tmplock"
	"github.com/gravity-zero/mkvgo/mkv"
)

// File is an operation's output file. On the OS it is written to dst+TempSuffix and moved
// onto dst once complete, so a failed operation leaves the file dst already named as it was.
type File struct {
	mkv.WriteSeekCloser
	fs  *mkv.FS
	dst string
	// tmp is the temporary file; "" when the output is written to dst itself (a custom FS, a dst that is not
	// a regular file, a directory nothing can be created in), removed on failure when removeDst.
	tmp       string
	lock      *tmplock.Lock // held on tmp until it is renamed or removed
	removeDst bool
	sync      bool // Options.SyncOutput
}

// SyncFile flushes a file to disk; a test counts the calls.
var SyncFile = (*os.File).Sync

// Create creates the output for dst, which the caller checked is none of inputs, every file the operation reads.
// The temporary file is none of them either, or the output is refused before anything is removed (TempIsInput).
// With sync (Options.SyncOutput) the output reaches the disk before it is renamed. The operation defers Finish
// right after.
func Create(fsys *mkv.FS, sync bool, dst string, inputs []string) (*File, error) {
	if fsys != nil && fsys.Create != nil {
		w, err := fsys.DoCreate(dst)
		if err != nil {
			return nil, err
		}
		return &File{WriteSeekCloser: w, fs: fsys, dst: dst, removeDst: true}, nil
	}
	st, err := os.Lstat(dst)
	if err == nil && !st.Mode().IsRegular() {
		// A device, a pipe or a link is written through, as before, and never removed.
		return createInPlace(fsys, dst, false)
	}
	if err := TempIsInput(fsys, dst, inputs); err != nil {
		return nil, err
	}
	f, tmp, lock, terr := createTemp(dst)
	if errors.Is(terr, fs.ErrPermission) {
		return createInPlace(fsys, dst, true)
	}
	if terr != nil {
		return nil, terr
	}
	if err == nil {
		_ = f.Chmod(st.Mode().Perm())
	}
	return &File{WriteSeekCloser: f, fs: fsys, dst: dst, tmp: tmp, lock: lock, sync: sync}, nil
}

// createInPlace creates the output as dst itself.
func createInPlace(fsys *mkv.FS, dst string, removeDst bool) (*File, error) {
	f, err := os.Create(dst)
	if err != nil {
		return nil, err
	}
	return &File{WriteSeekCloser: f, fs: fsys, dst: dst, removeDst: removeDst}, nil
}

// TempSuffix names an output's temporary file, dst+TempSuffix, so a leftover of a killed run is recognisable.
const TempSuffix = ".mkvgo.tmp"

// TempIsInput refuses an operation whose temporary file, dst+TempSuffix, is one of the files it reads, by path or
// by file (a link, a path written two ways): readying that name removes what a killed run left there, which would
// be the input. Each input is looked up through fsys, where the operation reads it, and on the OS, where the
// temporary file is.
func TempIsInput(fsys *mkv.FS, dst string, inputs []string) error {
	tmp := dst + TempSuffix
	for _, in := range inputs {
		if in == "" || (!outguard.SameFile(fsys.DoStat, tmp, in) && !outguard.SameFile(os.Stat, tmp, in)) {
			continue
		}
		return fmt.Errorf("%s is the file the output %s is written to before it is moved into place: rename this input, or write the output to another file", shown.Path(in), shown.Path(dst))
	}
	return nil
}

// createTemp creates dst's temporary file and locks it, replacing a regular file a killed run left there and
// refusing one a live run holds (internal/tmplock). Anything else under that name is refused: the output is never
// written through a link.
func createTemp(dst string) (*os.File, string, *tmplock.Lock, error) {
	tmp := dst + TempSuffix
	if st, err := os.Lstat(tmp); err == nil {
		if !st.Mode().IsRegular() {
			return nil, "", nil, tempInTheWay(tmp, dst)
		}
		if err := tmplock.Clear(tmp); err != nil {
			return nil, "", nil, Busy(dst, tmp, err)
		}
	}
	f, err := os.OpenFile(tmp, os.O_RDWR|os.O_CREATE|os.O_EXCL, 0o666)
	if errors.Is(err, fs.ErrExist) {
		if st, serr := os.Lstat(tmp); serr == nil && st.Mode().IsRegular() {
			return nil, "", nil, Busy(dst, tmp, tmplock.ErrBusy)
		}
		return nil, "", nil, tempInTheWay(tmp, dst)
	}
	if err != nil {
		return nil, "", nil, err
	}
	lock, err := tmplock.Take(tmp, f)
	if err != nil {
		_ = f.Close()
		return nil, "", nil, Busy(dst, tmp, err)
	}
	return f, tmp, lock, nil
}

// Busy is err with tmplock's refusals said for the user: mkv.ErrOutputBusy naming the file two runs aimed at, and
// a temporary file that cannot be checked. Neither wraps fs.ErrPermission, which would write over dst instead.
func Busy(dst, tmp string, err error) error {
	switch {
	case errors.Is(err, tmplock.ErrBusy):
		return fmt.Errorf("%s: %w", dst, mkv.ErrOutputBusy)
	case errors.Is(err, tmplock.ErrUnchecked):
		return fmt.Errorf("%s, where %s is written before it is moved into place, belongs to another user or cannot be read: remove it if no other run is writing %s", tmp, dst, dst)
	}
	return err
}

func tempInTheWay(tmp, dst string) error {
	return fmt.Errorf("%s, where the output is written before it is moved onto %s, is not a regular file: remove it and try again", tmp, dst)
}

// Finish ends the output: it closes it and, when *err is nil, puts the complete file under dst; otherwise it
// removes what was written. A close or move error is surfaced through *err.
func (o *File) Finish(err *error) {
	o.End(err)
	o.Commit(err)
}

// End closes the output, flushing a temporary file to disk first under sync.
func (o *File) End(err *error) {
	if f, ok := o.WriteSeekCloser.(*os.File); ok && o.tmp != "" && o.sync && *err == nil {
		if serr := SyncFile(f); serr != nil && !errors.Is(serr, errors.ErrUnsupported) {
			*err = serr
		}
	}
	if cerr := o.Close(); cerr != nil && *err == nil {
		*err = cerr
	}
}

// Commit moves a closed output onto dst when *err is nil, and removes it otherwise.
func (o *File) Commit(err *error) {
	if o.tmp == "" {
		if *err != nil && o.removeDst {
			_ = o.fs.DoRemove(o.dst)
		}
		return
	}
	defer o.lock.Release()
	if *err == nil {
		*err = os.Rename(o.tmp, o.dst)
	}
	if *err != nil {
		_ = os.Remove(o.tmp)
		return
	}
	if o.sync {
		flushDir(filepath.Dir(o.dst))
	}
}

// flushDir flushes dir's entries to disk so a completed move survives a crash; Windows has no such call.
func flushDir(dir string) {
	if runtime.GOOS == "windows" {
		return
	}
	if d, err := os.Open(dir); err == nil {
		_ = SyncFile(d)
		_ = d.Close()
	}
}
