package reader

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"testing"

	"github.com/gravity-zero/mkvgo/ebml"
)

var errDisk = errors.New("the disk fails")

// faultyReader reads data, a read that reaches the byte at fault failing with errDisk.
type faultyReader struct {
	r     *bytes.Reader
	fault int64
	hit   bool
}

func (f *faultyReader) Read(p []byte) (int, error) {
	at, _ := f.r.Seek(0, io.SeekCurrent)
	if at <= f.fault && f.fault < at+int64(len(p)) {
		f.hit = true
		n, _ := f.r.Read(p[:f.fault-at])
		return n, errDisk
	}
	return f.r.Read(p)
}

func (f *faultyReader) Seek(off int64, whence int) (int64, error) { return f.r.Seek(off, whence) }

// TestSegmentWalkReportsAReadThatFails: the walk of a Segment passes over bytes that open no element, damage a
// file can hold, and reads on; a read the source fails is no damage of the file: the error is returned. It was
// taken for damage, and the file opened with the metadata past it silently missing.
func TestSegmentWalkReportsAReadThatFails(t *testing.T) {
	ctx := context.Background()
	for _, name := range []string{"sample.mkv", "meta.mkv", "gop2s_aac.mkv"} {
		data, err := os.ReadFile("../../internal/testdata/" + name)
		if err != nil {
			t.Fatal(err)
		}
		whole, err := Read(ctx, bytes.NewReader(data), name)
		if err != nil {
			t.Fatal(err)
		}
		swallowed := 0
		for fault := int64(0); fault < int64(len(data)); fault += 7 {
			f := &faultyReader{r: bytes.NewReader(data), fault: fault}
			c, err := Read(ctx, f, name)
			if !f.hit {
				continue
			}
			if err == nil {
				// A read that failed where the walk only looks ahead costs nothing; what the file opens with must be whole.
				if len(c.Tracks) == len(whole.Tracks) && len(c.Chapters) == len(whole.Chapters) && len(c.Tags) == len(whole.Tags) &&
					len(c.Attachments) == len(whole.Attachments) && c.Info.Title == whole.Info.Title && c.DurationMs == whole.DurationMs && c.ResyncedBytes == whole.ResyncedBytes {
					continue
				}
				if swallowed++; swallowed <= 3 {
					t.Errorf("%s: the read of byte %d failed and the file opened with %d of its %d tracks, %d of its %d chapters, %d of its %d tags, %d bytes passed over, no error",
						name, fault, len(c.Tracks), len(whole.Tracks), len(c.Chapters), len(whole.Chapters), len(c.Tags), len(whole.Tags), c.ResyncedBytes)
				}
			} else if !errors.Is(err, errDisk) {
				t.Errorf("%s: the read of byte %d failed: err = %v, want the source's error", name, fault, err)
			}
		}
		if swallowed > 3 {
			t.Errorf("%s: %d failed reads in all were passed over without an error", name, swallowed)
		}
	}
}

// TestSegmentWalkKeepsTheSourcesOwnError: the error of a failed read comes out of Read as the source gave it, for
// errors.Is and errors.As to find under whatever names where it happened.
func TestSegmentWalkKeepsTheSourcesOwnError(t *testing.T) {
	data, err := os.ReadFile("../../internal/testdata/sample.mkv")
	if err != nil {
		t.Fatal(err)
	}
	_, err = Read(context.Background(), &faultyReader{r: bytes.NewReader(data), fault: 308}, "sample.mkv")
	if !errors.Is(err, errDisk) || errors.Is(err, ebml.ErrMalformed) {
		t.Errorf("err = %v, want the source's error and no ErrMalformed", err)
	}
}
