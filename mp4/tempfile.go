package mp4

import (
	"errors"
	"fmt"
	"io/fs"
	"math/rand/v2"
	"os"

	"github.com/gravity-zero/mkvgo/mkv"
)

// createTemp creates a temporary file next to dst, named dst.kind-<random>.tmp, which no file held: a file a
// user or another run keeps beside the output is neither written over nor removed. On the OS, and through an FS
// that opens files with flags, the file is created exclusively; an FS that only creates is asked for a name it
// holds no file under.
func createTemp(fsys *mkv.FS, dst, kind string) (mkv.WriteSeekCloser, string, error) {
	var last error
	for try := 0; try < 64; try++ {
		name := fmt.Sprintf("%s.%s-%016x.tmp", dst, kind, rand.Uint64())
		if fsys != nil && fsys.Create != nil && fsys.OpenFile == nil {
			if _, err := fsys.DoStat(name); err == nil {
				continue
			}
			f, err := fsys.DoCreate(name)
			return f, name, err
		}
		f, err := fsys.DoOpenFile(name, os.O_RDWR|os.O_CREATE|os.O_EXCL, 0o600)
		if err == nil {
			return f, name, nil
		}
		if last = err; !errors.Is(err, fs.ErrExist) {
			return nil, "", err
		}
	}
	return nil, "", last
}
