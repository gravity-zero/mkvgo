package mp4

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/gravity-zero/mkvgo/internal/poison"
	"github.com/gravity-zero/mkvgo/mkv"
)

// createdFS records the name of every file created through it; hinted makes its sources take range hints, as a
// remote reader does.
func createdFS(hinted bool) (*mkv.FS, func() []string) {
	var mu sync.Mutex
	var created []string
	fs := &mkv.FS{Create: func(p string) (mkv.WriteSeekCloser, error) {
		mu.Lock()
		created = append(created, filepath.Base(p))
		mu.Unlock()
		return os.Create(p)
	}}
	if hinted {
		fs.Open = hintedFS().Open
	}
	return fs, func() []string { return created }
}

func everyTrackOf(t *testing.T, src string) []mkv.TrackInput {
	t.Helper()
	var inputs []mkv.TrackInput
	for _, tr := range mkvTracks(t, src) {
		inputs = append(inputs, mkv.TrackInput{SourcePath: src, TrackID: tr.ID, IsDefault: tr.IsDefault})
	}
	return inputs
}

// TestMuxOfBlocksFollowsFastStart: a mux no source of which is an MP4 lays its output out as RemuxToMP4 does, moov
// last unless Options.FastStart, and a fast start of local sources reads them twice instead of writing a temporary
// file; a source that takes range hints is read once, its media through the temporary file.
func TestMuxOfBlocksFollowsFastStart(t *testing.T) {
	ctx := context.Background()
	src := realFixture("gop2s_aac.mkv")
	cases := []struct {
		name          string
		fast, hinted  bool
		order, create []string
	}{
		{"default", false, false, []string{"ftyp", "mdat", "moov"}, []string{"muxed.mp4"}},
		{"faststart", true, false, []string{"ftyp", "moov", "mdat"}, []string{"muxed.mp4"}},
		{"faststart-remote", true, true, []string{"ftyp", "moov", "mdat"}, []string{"muxed.mp4", "muxed.mp4.mdat-*.tmp"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			remuxed, muxed := filepath.Join(dir, "remuxed.mp4"), filepath.Join(dir, "muxed.mp4")
			if err := RemuxToMP4(ctx, src, remuxed, Options{FastStart: tc.fast}); err != nil {
				t.Fatal(err)
			}
			fs, created := createdFS(tc.hinted)
			if err := Mux(ctx, mkv.MuxOptions{OutputPath: muxed, Tracks: everyTrackOf(t, src)}, Options{FS: fs, FastStart: tc.fast}); err != nil {
				t.Fatal(err)
			}
			onlyFiles(t, dir, "remuxed.mp4", "muxed.mp4")
			names := created()
			for i, name := range names { // a temporary file is named apart from any file there
				if i < len(tc.create) {
					if ok, _ := filepath.Match(tc.create[i], name); ok {
						names[i] = tc.create[i]
					}
				}
			}
			if !slices.Equal(names, tc.create) {
				t.Errorf("the mux created %v, want %v", names, tc.create)
			}
			if got := topLevelTypes(t, muxed); !slices.Equal(got, tc.order) {
				t.Errorf("boxes %v, want %v", got, tc.order)
			}
			if want := topLevelTypes(t, remuxed); !slices.Equal(want, tc.order) {
				t.Fatalf("the remux lays out %v: the test expects %v of both", want, tc.order)
			}
			want, got := walkFile(t, remuxed), walkFile(t, muxed)
			if len(got.tracks) != len(want.tracks) || len(got.tracks) == 0 {
				t.Fatalf("%d tracks, want %d", len(got.tracks), len(want.tracks))
			}
			for i, g := range got.tracks {
				sameBlocks(t, "track "+g.Codec, got.blocks[g.ID], want.blocks[want.tracks[i].ID])
			}
		})
	}
}

// TestMuxFastStartRunsEditOnce: the second pass of a fast start plans its tracks again without calling the
// caller's Edit a second time, and writes the blocks the one-pass layout holds.
func TestMuxFastStartRunsEditOnce(t *testing.T) {
	ctx := context.Background()
	src := realFixture("gop2s_aac.mkv")
	dir := t.TempDir()
	out := map[bool]string{false: filepath.Join(dir, "last.mp4"), true: filepath.Join(dir, "first.mp4")}
	for fast, path := range out {
		calls := 0
		opts := mkv.MuxOptions{OutputPath: path, Tracks: everyTrackOf(t, src), Title: "one", Edit: func(c *mkv.Container) { calls++ }}
		if err := Mux(ctx, opts, Options{FastStart: fast}); err != nil {
			t.Fatal(err)
		}
		if calls != 1 {
			t.Errorf("fast start %v: Edit called %d times, want once", fast, calls)
		}
	}
	a, b := walkFile(t, out[false]), walkFile(t, out[true])
	for i, g := range b.tracks {
		sameBlocks(t, "track "+g.Codec, b.blocks[g.ID], a.blocks[a.tracks[i].ID])
	}
}

// readCount counts the bytes read from the files opened through its FS.
type readCount struct {
	mkv.ReadSeekCloser
	n *atomic.Int64
}

func (r readCount) Read(p []byte) (int, error) {
	n, err := r.ReadSeekCloser.Read(p)
	r.n.Add(int64(n))
	return n, err
}

// TestFastStartOfARawStreamReadsItTwice: a raw stream states no length, so a mux reads it through to measure it;
// a fast start, whose sizing pass reads it through anyway, takes the measure from that pass: two readings and not
// three, the file byte for byte the one written before, and a stream cut short refused in the same words.
func TestFastStartOfARawStreamReadsItTwice(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	aac := filepath.Join(dir, "audio.aac")
	stream := bytes.Repeat(adts(t, realFixture("gop2s_aac.mkv"), trackOfType(t, mkvTracks(t, realFixture("gop2s_aac.mkv")), mkv.AudioTrack).ID), 40) // long enough for the heads read on opening not to count
	if err := os.WriteFile(aac, stream, 0o644); err != nil {
		t.Fatal(err)
	}
	var read atomic.Int64
	counted := &mkv.FS{Open: func(p string) (mkv.ReadSeekCloser, error) {
		f, err := os.Open(p)
		if err != nil {
			return nil, err
		}
		return readCount{f, &read}, nil
	}}
	mux := func(dst, src string, o Options) error {
		return Mux(ctx, mkv.MuxOptions{OutputPath: dst, Tracks: []mkv.TrackInput{{SourcePath: src}}}, o)
	}
	fast, last := filepath.Join(dir, "fast.mp4"), filepath.Join(dir, "last.mp4")
	if err := mux(fast, aac, Options{FS: counted, FastStart: true}); err != nil {
		t.Fatal(err)
	}
	if got, most := read.Load(), int64(len(stream))*5/2; got > most {
		t.Errorf("the fast start read %d bytes of a %d-byte stream: want two readings, under %d", got, len(stream), most)
	}
	if err := mux(last, aac, Options{}); err != nil {
		t.Fatal(err)
	}
	// Through a temporary file, the layout of a source read once, the stream is measured ahead: the same file.
	viaTemp := filepath.Join(dir, "temp.mp4")
	if err := mux(viaTemp, aac, Options{FS: hintedFS(), FastStart: true}); err != nil {
		t.Fatal(err)
	}
	for _, other := range []string{last, viaTemp} {
		if a, b := topBox(t, fast, "mdat"), topBox(t, other, "mdat"); !bytes.Equal(a, b) {
			t.Errorf("media of %d bytes, %s holds %d: want the same", len(a), filepath.Base(other), len(b))
		}
	}
	if a, b := topBox(t, fast, "moov"), topBox(t, viaTemp, "moov"); !bytes.Equal(a, b) {
		t.Errorf("the moov differs from the one of a stream measured ahead (%d and %d bytes)", len(a), len(b))
	}

	cut := filepath.Join(dir, "cut.aac")
	if err := os.WriteFile(cut, stream[:len(stream)-3], 0o644); err != nil {
		t.Fatal(err)
	}
	errFast, errLast := mux(filepath.Join(dir, "a.mp4"), cut, Options{FastStart: true}), mux(filepath.Join(dir, "b.mp4"), cut, Options{})
	if errFast == nil || errLast == nil || errFast.Error() != errLast.Error() {
		t.Errorf("a stream cut short: fast start says %v, moov last says %v: want the same refusal", errFast, errLast)
	}
	onlyFiles(t, dir, "audio.aac", "cut.aac", "fast.mp4", "last.mp4", "temp.mp4")
}

// topBox is the payload of the first top-level box of type typ in the file.
func topBox(t *testing.T, path, typ string) []byte {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	boxes, err := iterBoxes(data)
	if err != nil {
		t.Fatal(err)
	}
	b, ok := findMemBox(boxes, typ)
	if !ok {
		t.Fatalf("%s: no %s box", path, typ)
	}
	return b.payload
}

// TestMuxOfAMatroskaSourceAllocatesNoBufferPerBlock: a mux reads the blocks of a Matroska source into buffers it
// uses again, as RemuxToMP4 does, where it allocated one per block.
func TestMuxOfAMatroskaSourceAllocatesNoBufferPerBlock(t *testing.T) {
	if poison.On {
		t.Skip("poisoning allocates a buffer per block on purpose")
	}
	ctx := context.Background()
	src := realFixture("gop2s_aac.mkv")
	blocks := 0
	for _, tr := range mkvTracks(t, src) {
		blocks += len(mkvFrames(t, src, tr.ID))
	}
	dir := t.TempDir()
	inputs := everyTrackOf(t, src)
	remux := testing.AllocsPerRun(3, func() {
		if err := RemuxToMP4(ctx, src, filepath.Join(dir, "remux.mp4")); err != nil {
			t.Fatal(err)
		}
	})
	mux := testing.AllocsPerRun(3, func() {
		if err := Mux(ctx, mkv.MuxOptions{OutputPath: filepath.Join(dir, "mux.mp4"), Tracks: inputs}); err != nil {
			t.Fatal(err)
		}
	})
	if mux > remux+float64(blocks)/2 {
		t.Errorf("the mux of %d blocks allocates %.0f times, the remux %.0f: want no buffer per block", blocks, mux, remux)
	}
}
