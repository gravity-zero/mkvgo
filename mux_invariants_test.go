package mkvgo

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"testing"

	"github.com/gravity-zero/mkvgo/matroska"
	"github.com/gravity-zero/mkvgo/mkv"
	"github.com/gravity-zero/mkvgo/mp4"
)

// countedFile counts its close under the path it was opened by.
type countedFile struct {
	*os.File
	fs   *countingFS
	path string
	once sync.Once
}

func (f *countedFile) Close() error {
	f.once.Do(func() { f.fs.note(f.path, -1) })
	return f.File.Close()
}

// remoteFile is a countedFile read as a remote FS serves one, which the head sniff keeps open for the engine.
type remoteFile struct{ *countedFile }

func (remoteFile) Pin(string)               {}
func (remoteFile) HintRange(off, end int64) {}
func (remoteFile) Free(off, n int64) bool   { return false }

// countingFS opens files of the OS and keeps, by path, how many readers are still open and which paths were read.
type countingFS struct {
	mu     sync.Mutex
	open   map[string]int
	read   map[string]bool
	remote bool
}

func (c *countingFS) note(path string, d int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.open[path] += d
	c.read[path] = true
}

func (c *countingFS) fs() *matroska.FS {
	return &matroska.FS{Open: func(p string) (mkv.ReadSeekCloser, error) {
		f, err := os.Open(p)
		if err != nil {
			return nil, err
		}
		c.note(p, 1)
		cf := &countedFile{File: f, fs: c, path: p}
		if c.remote {
			return remoteFile{cf}, nil
		}
		return cf, nil
	}}
}

// left lists the paths with a reader still open.
func (c *countingFS) left() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	var out []string
	for p, n := range c.open {
		if n != 0 {
			out = append(out, fmt.Sprintf("%s (%d)", filepath.Base(p), n))
		}
	}
	sort.Strings(out)
	return out
}

func newCountingFS(remote bool) *countingFS {
	return &countingFS{open: map[string]int{}, read: map[string]bool{}, remote: remote}
}

// muxEngines are the two writers of a mux, each reading through the FS it is given.
var muxEngines = map[string]struct {
	ext string
	mux func(ctx context.Context, opts matroska.MuxOptions, fs *matroska.FS) error
}{
	"to Matroska": {".mkv", func(ctx context.Context, opts matroska.MuxOptions, fs *matroska.FS) error {
		return matroska.Mux(ctx, opts, matroska.Options{FS: fs})
	}},
	"to MP4": {".mp4", func(ctx context.Context, opts matroska.MuxOptions, fs *matroska.FS) error {
		return mp4.Mux(ctx, opts, mp4.Options{FS: fs, SkipUnsupported: true})
	}},
	"to MP4, fast start": {".mp4", func(ctx context.Context, opts matroska.MuxOptions, fs *matroska.FS) error {
		return mp4.Mux(ctx, opts, mp4.Options{FS: fs, SkipUnsupported: true, FastStart: true})
	}},
}

// muxSources are the sources of every kind the fixtures give: each container, each stream a demux of one writes
// (raw audio and video, subtitle files, a VobSub .idx with its .sub), by the path a mux is given. Each stands in
// a directory of its own with the files it is read with.
func muxSources(t *testing.T) []string {
	t.Helper()
	ctx := context.Background()
	data := filepath.Join("internal", "testdata")
	entries, err := os.ReadDir(data)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	root := t.TempDir()
	place := func(from string) string {
		dir, err := os.MkdirTemp(root, "s")
		if err != nil {
			t.Fatal(err)
		}
		b, err := os.ReadFile(from)
		if err != nil {
			t.Fatal(err)
		}
		to := filepath.Join(dir, filepath.Base(from))
		if err := os.WriteFile(to, b, 0o644); err != nil {
			t.Fatal(err)
		}
		return to
	}
	for _, e := range entries {
		name := e.Name()
		switch strings.ToLower(filepath.Ext(name)) {
		case ".mkv", ".webm", ".mp4", ".mov", ".sup":
			out = append(out, place(filepath.Join(data, name)))
		case ".idx":
			p := place(filepath.Join(data, name))
			sub := place(filepath.Join(data, strings.TrimSuffix(name, ".idx")+".sub"))
			if err := os.Rename(sub, strings.TrimSuffix(p, ".idx")+".sub"); err != nil {
				t.Fatal(err)
			}
			out = append(out, p)
		}
		if ext := filepath.Ext(name); ext != ".mkv" && ext != ".webm" {
			continue
		}
		dir, err := os.MkdirTemp(root, "d")
		if err != nil {
			t.Fatal(err)
		}
		if err := matroska.Demux(ctx, matroska.DemuxOptions{SourcePath: filepath.Join(data, name), OutputDir: dir}); err != nil {
			continue // a fixture a demux does not take gives no stream
		}
		streams, _ := os.ReadDir(dir)
		for _, s := range streams {
			if ext := strings.ToLower(filepath.Ext(s.Name())); ext == ".sub" || ext == ".json" || ext == ".xml" || ext == ".txt" {
				continue // read with its .idx, or no source
			}
			from := filepath.Join(dir, s.Name())
			p := place(from)
			if strings.ToLower(filepath.Ext(p)) == ".idx" {
				b, err := os.ReadFile(strings.TrimSuffix(from, filepath.Ext(from)) + ".sub")
				if err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(strings.TrimSuffix(p, filepath.Ext(p))+".sub", b, 0o644); err != nil {
					t.Fatal(err)
				}
			}
			out = append(out, p)
		}
	}
	return out
}

// tracksOf are the tracks a mux takes from the source at path: all of them, or the file as one track.
func tracksOf(path string) []matroska.TrackInput {
	if o, err := MuxOptionsFrom(context.Background(), path); err == nil && len(o.Tracks) > 0 {
		return o.Tracks
	}
	return []matroska.TrackInput{{SourcePath: path}}
}

// sourceLabel names a source in a subtest: its file, after the fixture directory it was placed in.
func sourceLabel(i int, path string) string { return fmt.Sprintf("%02d_%s", i, filepath.Base(path)) }

// filesOf are the files of dir by name, with their bytes.
func filesOf(t *testing.T, dir string) map[string][]byte {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string][]byte{}
	for _, e := range entries {
		if e.Type().IsRegular() {
			b, err := os.ReadFile(filepath.Join(dir, e.Name()))
			if err != nil {
				t.Fatal(err)
			}
			out[e.Name()] = b
		}
	}
	return out
}

// TestMuxNeverDestroysWhatItReads: whatever file a mux reads, the source it is given or one it reads beside it (the
// .sub of a VobSub .idx), is whole after a mux whose output, or the temporary file of its output, is that file: by
// its path, a hard link or a symbolic link. Every source of every kind, both engines. A mux of a .idx to the name of
// its .sub wrote over it.
func TestMuxNeverDestroysWhatItReads(t *testing.T) {
	ctx := context.Background()
	for i, src := range muxSources(t) {
		dir := filepath.Dir(src)
		tracks := tracksOf(src)
		// What the mux reads: every path it opens while it succeeds or fails on its own.
		reads := newCountingFS(false)
		_ = muxEngines["to Matroska"].mux(ctx, matroska.MuxOptions{OutputPath: filepath.Join(t.TempDir(), "probe.mkv"), Tracks: tracks}, reads.fs())
		var read []string
		for p := range reads.read {
			if filepath.Dir(p) == dir {
				read = append(read, p)
			}
		}
		sort.Strings(read)
		if len(read) == 0 {
			t.Errorf("%s: the mux opened no file of its source", filepath.Base(src))
		}
		want := filesOf(t, dir)
		for engine, e := range muxEngines {
			for _, p := range read {
				collisions := map[string]func() (dst string, undo func()){
					"the output is the file": func() (string, func()) { return p, func() {} },
					"the output is a hard link to the file": func() (string, func()) {
						dst := filepath.Join(dir, "out"+e.ext)
						if err := os.Link(p, dst); err != nil {
							t.Skip(err)
						}
						return dst, func() { _ = os.Remove(dst) }
					},
					"the output is a symbolic link to the file": func() (string, func()) {
						dst := filepath.Join(dir, "out"+e.ext)
						if err := os.Symlink(p, dst); err != nil {
							t.Skip(err)
						}
						return dst, func() { _ = os.Remove(dst) }
					},
					"the temporary file is a hard link to the file": func() (string, func()) {
						dst := filepath.Join(dir, "out"+e.ext)
						if err := os.Link(p, dst+".mkvgo.tmp"); err != nil {
							t.Skip(err)
						}
						return dst, func() { _ = os.Remove(dst + ".mkvgo.tmp"); _ = os.Remove(dst) }
					},
				}
				for how, collide := range collisions {
					t.Run(sourceLabel(i, src)+"/"+engine+"/"+filepath.Base(p)+"/"+how, func(t *testing.T) {
						dst, undo := collide()
						err := e.mux(ctx, matroska.MuxOptions{OutputPath: dst, Tracks: tracks}, nil)
						undo()
						got := filesOf(t, dir)
						for name, b := range want {
							if !bytes.Equal(got[name], b) {
								t.Errorf("after the mux (%v), %s holds %d bytes: want its %d bytes, unchanged", err, name, len(got[name]), len(b))
								if werr := os.WriteFile(filepath.Join(dir, name), b, 0o644); werr != nil {
									t.Fatal(werr)
								}
							}
						}
						if err == nil {
							t.Errorf("the mux succeeded")
						}
					})
				}
			}
		}
	}
}

// TestMuxClosesItsReadersOnDamage: a mux closes every reader it opened, whether it writes its output or gives up on
// a source damaged anywhere: cut short, its first bytes or its middle written over, in the source it is given or in
// a file it reads beside it. Every source of every kind, both engines, files read as local and as remote ones. A
// VobSub whose first packet is damaged left the readers of its .sub open.
func TestMuxClosesItsReadersOnDamage(t *testing.T) {
	ctx := context.Background()
	out := t.TempDir()
	for i, src := range muxSources(t) {
		dir := filepath.Dir(src)
		tracks := tracksOf(src)
		whole := filesOf(t, dir)
		for name, b := range whole {
			for damage, apply := range damages {
				t.Run(sourceLabel(i, src)+"/"+name+"/"+damage, func(t *testing.T) {
					if err := os.WriteFile(filepath.Join(dir, name), apply(append([]byte(nil), b...)), 0o644); err != nil {
						t.Fatal(err)
					}
					defer func() {
						if err := os.WriteFile(filepath.Join(dir, name), b, 0o644); err != nil {
							t.Fatal(err)
						}
					}()
					for engine, e := range muxEngines {
						for _, remote := range []bool{false, true} {
							c := newCountingFS(remote)
							err := e.mux(ctx, matroska.MuxOptions{OutputPath: filepath.Join(out, "out"+e.ext), Tracks: tracks}, c.fs())
							if left := c.left(); len(left) != 0 {
								t.Errorf("%s, remote %v: after the mux (%v), readers still open: %v", engine, remote, err, left)
							}
						}
					}
				})
			}
		}
	}
}

// damages are the ways a file is damaged for the tests below, "whole" leaving it as it is.
var damages = map[string]func(b []byte) []byte{
	"whole":                     func(b []byte) []byte { return b },
	"cut at a third":            func(b []byte) []byte { return b[:len(b)/3] },
	"cut at two thirds":         func(b []byte) []byte { return b[:len(b)*2/3] },
	"first bytes written over":  func(b []byte) []byte { return writeOver(b, 0, 64) },
	"first packet written over": func(b []byte) []byte { return writeOver(b, 64, 256) },
	"middle written over":       func(b []byte) []byte { return writeOver(b, len(b)/2, 256) },
	"empty":                     func(b []byte) []byte { return nil },
}

// TestOperationsCloseTheirReadersOnDamage: every operation that writes a file from a container closes each reader
// it opened, whether it writes its output or gives up on a source damaged anywhere, or of the other engine's
// format. Every container fixture, both engines, files read as local and as remote ones.
func TestOperationsCloseTheirReadersOnDamage(t *testing.T) {
	ctx := context.Background()
	data := filepath.Join("internal", "testdata")
	entries, err := os.ReadDir(data)
	if err != nil {
		t.Fatal(err)
	}
	type run func(src, out string, fs *mkv.FS) error
	mo := func(fs *mkv.FS) matroska.Options { return matroska.Options{FS: fs} }
	po := func(fs *mkv.FS) mp4.Options { return mp4.Options{FS: fs, SkipUnsupported: true} }
	title := func(c *matroska.Container) { c.Info.Title = "t" }
	ops := map[string]run{
		"matroska reindex":      func(src, out string, fs *mkv.FS) error { return matroska.Reindex(ctx, src, out, mo(fs)) },
		"matroska salvage":      func(src, out string, fs *mkv.FS) error { _, err := matroska.Salvage(ctx, src, out, mo(fs)); return err },
		"matroska edit":         func(src, out string, fs *mkv.FS) error { return matroska.EditMetadata(ctx, src, out, title, mo(fs)) },
		"matroska reinterleave": func(src, out string, fs *mkv.FS) error { return matroska.Reinterleave(ctx, src, out, mo(fs)) },
		"matroska remove track": func(src, out string, fs *mkv.FS) error {
			return matroska.RemoveTrack(ctx, src, out, []uint64{2}, mo(fs))
		},
		"matroska join":    func(src, out string, fs *mkv.FS) error { return matroska.Join(ctx, []string{src, src}, out, mo(fs)) },
		"matroska to WebM": func(src, out string, fs *mkv.FS) error { return matroska.RemuxToWebM(ctx, src, out+".webm", mo(fs)) },
		"matroska add track": func(src, out string, fs *mkv.FS) error {
			return matroska.AddTrack(ctx, src, out, matroska.TrackInput{SourcePath: src, TrackID: 1}, mo(fs))
		},
		"matroska merge": func(src, out string, fs *mkv.FS) error {
			return matroska.Merge(ctx, matroska.MergeOptions{OutputPath: out, Inputs: []matroska.MergeInput{{SourcePath: src}, {SourcePath: src}}}, mo(fs))
		},
		"matroska split": func(src, out string, fs *mkv.FS) error {
			_, err := matroska.Split(ctx, matroska.SplitOptions{SourcePath: src, OutputDir: out + ".d", EveryMs: 1000}, mo(fs))
			return err
		},
		"matroska demux": func(src, out string, fs *mkv.FS) error {
			return matroska.Demux(ctx, matroska.DemuxOptions{SourcePath: src, OutputDir: out + ".d"}, mo(fs))
		},
		"mp4 remux to MP4":   func(src, out string, fs *mkv.FS) error { return mp4.RemuxToMP4(ctx, src, out+".mp4", po(fs)) },
		"mp4 remux from MP4": func(src, out string, fs *mkv.FS) error { return mp4.RemuxFromMP4(ctx, src, out, po(fs)) },
		"mp4 to HLS":         func(src, out string, fs *mkv.FS) error { return mp4.RemuxToHLS(ctx, src, out+".d", po(fs)) },
		"mp4 edit":           func(src, out string, fs *mkv.FS) error { return mp4.EditMetadata(ctx, src, out+".mp4", title, po(fs)) },
		"mp4 join":           func(src, out string, fs *mkv.FS) error { return mp4.Join(ctx, []string{src, src}, out+".mp4", po(fs)) },
		"mp4 add track": func(src, out string, fs *mkv.FS) error {
			return mp4.AddTrack(ctx, src, out+".mp4", matroska.TrackInput{SourcePath: src, TrackID: 1}, po(fs))
		},
		"mp4 merge": func(src, out string, fs *mkv.FS) error {
			return mp4.Merge(ctx, matroska.MergeOptions{OutputPath: out + ".mp4", Inputs: []matroska.MergeInput{{SourcePath: src}, {SourcePath: src}}}, po(fs))
		},
		"mp4 split": func(src, out string, fs *mkv.FS) error {
			_, err := mp4.Split(ctx, matroska.SplitOptions{SourcePath: src, OutputDir: out + ".d", EveryMs: 1000}, po(fs))
			return err
		},
	}
	for _, e := range entries {
		switch strings.ToLower(filepath.Ext(e.Name())) {
		case ".mkv", ".webm", ".mp4", ".mov":
		default:
			continue
		}
		whole, err := os.ReadFile(filepath.Join(data, e.Name()))
		if err != nil {
			t.Fatal(err)
		}
		for damage, apply := range damages {
			t.Run(e.Name()+"/"+damage, func(t *testing.T) {
				dir := t.TempDir()
				src := filepath.Join(dir, e.Name())
				if err := os.WriteFile(src, apply(append([]byte(nil), whole...)), 0o644); err != nil {
					t.Fatal(err)
				}
				for name, op := range ops {
					for _, remote := range []bool{false, true} {
						c := newCountingFS(remote)
						out := filepath.Join(t.TempDir(), "out.mkv")
						err := op(src, out, c.fs())
						if left := c.left(); len(left) != 0 {
							t.Errorf("%s, remote %v: after the operation (%v), readers still open: %v", name, remote, err, left)
						}
					}
				}
			})
		}
	}
}

// writeOver is b with n bytes from at on replaced by 0xFF, as far as b goes.
func writeOver(b []byte, at, n int) []byte {
	for i := at; i < at+n && i < len(b); i++ {
		b[i] = 0xFF
	}
	return b
}

// TestMuxToMP4KeepsTheSubOfAVobSubItDrops: the .sub of a VobSub .idx is an input of a mux to MP4 too, where the
// track is dropped (SkipUnsupported) and the file never read: an output named as the .sub, or whose temporary file
// is it, is refused and the .sub is whole. Both ways of writing an MP4 from blocks, and the mix with an MP4 source.
func TestMuxToMP4KeepsTheSubOfAVobSubItDrops(t *testing.T) {
	ctx := context.Background()
	data := filepath.Join("internal", "testdata")
	others := map[string]matroska.TrackInput{
		"beside a Matroska source": {SourcePath: filepath.Join(data, "gop2s_aac.mkv"), TrackID: 1},
		"beside an MP4 source":     {SourcePath: filepath.Join(data, "bframes_aac.mp4"), TrackID: 1},
	}
	for name, other := range others {
		for _, fast := range []bool{false, true} {
			for _, how := range []string{"the output is the .sub", "the temporary file is a hard link to the .sub"} {
				t.Run(fmt.Sprintf("%s/fast start %v/%s", name, fast, how), func(t *testing.T) {
					dir := t.TempDir()
					for _, n := range []string{"vobsub.idx", "vobsub.sub"} {
						b, err := os.ReadFile(filepath.Join(data, n))
						if err != nil {
							t.Fatal(err)
						}
						if err := os.WriteFile(filepath.Join(dir, n), b, 0o644); err != nil {
							t.Fatal(err)
						}
					}
					want := filesOf(t, dir)
					sub := filepath.Join(dir, "vobsub.sub")
					dst := sub
					if how != "the output is the .sub" {
						dst = filepath.Join(dir, "out.mp4")
						if err := os.Link(sub, dst+".mkvgo.tmp"); err != nil {
							t.Skip(err)
						}
					}
					tracks := []matroska.TrackInput{other, {SourcePath: filepath.Join(dir, "vobsub.idx"), TrackID: 1}}
					err := mp4.Mux(ctx, matroska.MuxOptions{OutputPath: dst, Tracks: tracks}, mp4.Options{SkipUnsupported: true, FastStart: fast})
					if err == nil {
						t.Errorf("the mux succeeded")
					}
					got := filesOf(t, dir)
					for _, n := range []string{"vobsub.idx", "vobsub.sub"} {
						if !bytes.Equal(got[n], want[n]) {
							t.Errorf("after the mux (%v), %s holds %d bytes: want its %d bytes, unchanged", err, n, len(got[n]), len(want[n]))
						}
					}
				})
			}
		}
	}
}

// TestAddTrackKeepsTheSubOfTheVobSubItAdds: the .sub of a VobSub .idx added as a track is an input of the write like
// the .idx: an output that is this .sub, or whose temporary file is, is refused and the .sub is whole.
func TestAddTrackKeepsTheSubOfTheVobSubItAdds(t *testing.T) {
	ctx := context.Background()
	data := filepath.Join("internal", "testdata")
	for _, how := range []string{"the output is the .sub", "the output is a hard link to the .sub", "the temporary file is a hard link to the .sub"} {
		t.Run(how, func(t *testing.T) {
			dir := t.TempDir()
			for _, n := range []string{"vobsub.idx", "vobsub.sub"} {
				b, err := os.ReadFile(filepath.Join(data, n))
				if err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(dir, n), b, 0o644); err != nil {
					t.Fatal(err)
				}
			}
			want := filesOf(t, dir)
			sub := filepath.Join(dir, "vobsub.sub")
			dst := sub
			switch how {
			case "the output is a hard link to the .sub":
				dst = filepath.Join(dir, "out.mkv")
				if err := os.Link(sub, dst); err != nil {
					t.Skip(err)
				}
			case "the temporary file is a hard link to the .sub":
				dst = filepath.Join(dir, "out.mkv")
				if err := os.Link(sub, dst+".mkvgo.tmp"); err != nil {
					t.Skip(err)
				}
			}
			err := matroska.AddTrack(ctx, filepath.Join(data, "gop2s_aac.mkv"), dst, matroska.TrackInput{SourcePath: filepath.Join(dir, "vobsub.idx"), TrackID: 1})
			if err == nil {
				t.Errorf("the write succeeded")
			}
			got := filesOf(t, dir)
			for _, n := range []string{"vobsub.idx", "vobsub.sub"} {
				if !bytes.Equal(got[n], want[n]) {
					t.Errorf("after the write (%v), %s holds %d bytes: want its %d bytes, unchanged", err, n, len(got[n]), len(want[n]))
				}
			}
		})
	}
}
