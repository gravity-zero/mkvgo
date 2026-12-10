package ops

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/gravity-zero/mkvgo/mkv"
	"github.com/gravity-zero/mkvgo/mkv/reader"
)

// readsOfExt counts the bytes read from the files whose name ends in suffix.
func readsOfExt(suffix string, read *int64) *mkv.FS {
	return &mkv.FS{Open: func(p string) (mkv.ReadSeekCloser, error) {
		f, err := os.Open(p)
		if err != nil || filepath.Ext(p) != suffix {
			return f, err
		}
		return countedFile{File: f, n: read}, nil
	}}
}

// repeated writes the elementary stream at path n times over, one after the other: a stream n times as long.
func repeated(t *testing.T, path string, n int) string {
	t.Helper()
	data, err := os.ReadFile(path)
	mustNil(t, err)
	out := filepath.Join(filepath.Dir(path), "long"+filepath.Ext(path))
	mustNil(t, os.WriteFile(out, bytes.Repeat(data, n), 0o644))
	return out
}

// endsWithItsLastFrame is whether the file at path declares a duration that ends with the last frame of track id.
func endsWithItsLastFrame(t *testing.T, path string, id uint64) (int64, bool) {
	t.Helper()
	c, err := reader.Open(context.Background(), path)
	mustNil(t, err)
	frames := framesOfTrack(t, path, id)
	last := frames[len(frames)-1].Timecode
	return c.DurationMs, c.DurationMs > last && c.DurationMs <= last+100
}

// TestMuxReadsAnElementaryStreamOnce: a Matroska mux learns where an elementary stream ends as it writes it, and
// states the duration once the last block is written, instead of reading the file through beforehand. The same
// goes for a track AddTrack adds.
func TestMuxReadsAnElementaryStreamOnce(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	src := filepath.Join("..", "..", "internal", "testdata", "gop2s_aac.mkv")
	mustNil(t, Demux(ctx, mkv.DemuxOptions{SourcePath: src, OutputDir: dir}))
	short := filepath.Join(dir, "2.aac")
	aac, h264 := repeated(t, short, 20), repeated(t, filepath.Join(dir, "1.h264"), 20)
	size := func(p string) int64 {
		st, err := os.Stat(p)
		mustNil(t, err)
		return st.Size()
	}

	var read int64
	out := filepath.Join(dir, "out.mkv")
	mustNil(t, Mux(ctx, mkv.MuxOptions{OutputPath: out, Tracks: []mkv.TrackInput{{SourcePath: aac}}}, mkv.Options{FS: readsOfExt(".aac", &read)}))
	if read > size(aac)*3/2 {
		t.Errorf("mux: %d bytes read of a %d-byte source: it was read through more than once", read, size(aac))
	}
	if d, ok := endsWithItsLastFrame(t, out, 1); !ok {
		t.Errorf("mux: duration %d ms, want the end of the last frame", d)
	}

	// The added track outlasts the file it is added to: the duration is the added track's.
	base := filepath.Join(dir, "base.mkv")
	mustNil(t, Mux(ctx, mkv.MuxOptions{OutputPath: base, Tracks: []mkv.TrackInput{{SourcePath: short}}}))
	read = 0
	added := filepath.Join(dir, "added.mkv")
	mustNil(t, AddTrack(ctx, base, added, mkv.TrackInput{SourcePath: h264}, mkv.Options{FS: readsOfExt(".h264", &read)}))
	if read > size(h264)*3/2 {
		t.Errorf("add-track: %d bytes read of a %d-byte source: it was read through more than once", read, size(h264))
	}
	if d, ok := endsWithItsLastFrame(t, added, 2); !ok {
		t.Errorf("add-track: duration %d ms, want the end of the added track's last frame", d)
	}
	// The added track is the shorter one: the file keeps its length.
	kept := filepath.Join(dir, "kept.mkv")
	mustNil(t, AddTrack(ctx, out, kept, mkv.TrackInput{SourcePath: filepath.Join(dir, "1.h264")}))
	if d, ok := endsWithItsLastFrame(t, kept, 1); !ok {
		t.Errorf("add-track of a shorter track: duration %d ms, want the file's own", d)
	}
}
