package mp4

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/gravity-zero/mkvgo/mkv"
	"github.com/gravity-zero/mkvgo/mkv/reader"
)

// walked is what WalkBlocks reads of a file: its tracks and, per track ID, its blocks.
type walked struct {
	tracks []mkv.Track
	blocks map[uint64][]mkv.Block
}

func walkFile(t *testing.T, path string) walked {
	t.Helper()
	w := walked{blocks: map[uint64][]mkv.Block{}}
	err := WalkBlocks(context.Background(), path, func(c *mkv.Container) error {
		w.tracks = slices.Clone(c.Tracks)
		return nil
	}, func(b mkv.Block) error {
		w.blocks[b.TrackNumber] = append(w.blocks[b.TrackNumber], mkv.Block{Timecode: b.Timecode, Keyframe: b.Keyframe, Data: bytes.Clone(b.Data)})
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return w
}

// sameBlocks fails unless two block lists hold the same frames at the same times.
func sameBlocks(t *testing.T, what string, got, want []mkv.Block) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("%s: %d blocks, want %d", what, len(got), len(want))
	}
	for i := range got {
		g, w := got[i], want[i]
		if g.Timecode != w.Timecode || g.Keyframe != w.Keyframe || !bytes.Equal(g.Data, w.Data) {
			t.Fatalf("%s: block %d at %d ms (key %v, %d bytes), want %d ms (key %v, %d bytes)",
				what, i, g.Timecode, g.Keyframe, len(g.Data), w.Timecode, w.Keyframe, len(w.Data))
		}
	}
}

// mkvTracks is the tracks of a Matroska fixture.
func mkvTracks(t *testing.T, path string) []mkv.Track {
	t.Helper()
	c, err := reader.Open(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	return c.Tracks
}

// mkvFrames is the frames of track id of a Matroska file, in the order the file stores them.
func mkvFrames(t *testing.T, path string, id uint64) []mkv.Block {
	t.Helper()
	c, err := reader.Open(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	br, err := reader.NewBlockReader(f, c.Info.TimecodeScale)
	if err != nil {
		t.Fatal(err)
	}
	var out []mkv.Block
	for {
		b, err := br.Next()
		if errors.Is(err, io.EOF) {
			return out
		}
		if err != nil {
			t.Fatal(err)
		}
		if b.TrackNumber == id {
			out = append(out, mkv.Block{Timecode: b.Timecode, Keyframe: b.Keyframe, Data: bytes.Clone(b.Data)})
		}
	}
}

// trackOfType is the first track of kind in tracks.
func trackOfType(t *testing.T, tracks []mkv.Track, kind mkv.TrackType) mkv.Track {
	t.Helper()
	for _, tr := range tracks {
		if tr.Type == kind {
			return tr
		}
	}
	t.Fatalf("no %s track", kind)
	return mkv.Track{}
}

// onlyFiles fails unless dir holds exactly names: a temporary file left behind shows here.
func onlyFiles(t *testing.T, dir string, names ...string) {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, e := range entries {
		got = append(got, e.Name())
	}
	slices.Sort(got)
	slices.Sort(names)
	if !slices.Equal(got, names) {
		t.Fatalf("%s holds %v, want %v", dir, got, names)
	}
}

// TestMuxOfAMatroskaSourceWritesWhatRemuxToMP4Writes: every track of a Matroska file muxed to an MP4 comes out with
// the tracks and the blocks its remux to MP4 writes.
func TestMuxOfAMatroskaSourceWritesWhatRemuxToMP4Writes(t *testing.T) {
	ctx := context.Background()
	for _, name := range []string{"sample.mkv", "gop2s_aac.mkv"} {
		t.Run(name, func(t *testing.T) {
			src := realFixture(name)
			dir := t.TempDir()
			remuxed, muxed := filepath.Join(dir, "remuxed.mp4"), filepath.Join(dir, "muxed.mp4")
			if err := RemuxToMP4(ctx, src, remuxed); err != nil {
				t.Fatal(err)
			}
			var inputs []mkv.TrackInput
			for _, tr := range mkvTracks(t, src) {
				inputs = append(inputs, mkv.TrackInput{SourcePath: src, TrackID: tr.ID, IsDefault: tr.IsDefault})
			}
			if err := Mux(ctx, mkv.MuxOptions{OutputPath: muxed, Tracks: inputs}); err != nil {
				t.Fatal(err)
			}
			onlyFiles(t, dir, "remuxed.mp4", "muxed.mp4")
			want, got := walkFile(t, remuxed), walkFile(t, muxed)
			if len(got.tracks) != len(want.tracks) || len(got.tracks) == 0 {
				t.Fatalf("%d tracks, want %d", len(got.tracks), len(want.tracks))
			}
			for i, g := range got.tracks {
				w := want.tracks[i]
				if g.Type != w.Type || g.Codec != w.Codec || !bytes.Equal(g.CodecPrivate, w.CodecPrivate) {
					t.Fatalf("track %d: %s %s, want %s %s with the same private data", i+1, g.Type, g.Codec, w.Type, w.Codec)
				}
				sameBlocks(t, "track "+g.Codec, got.blocks[g.ID], want.blocks[w.ID])
			}
		})
	}
}

// trakEntries is, per handler type, the stsd payload of each trak of the MP4 at path, in the file's order.
func trakEntries(t *testing.T, path string) map[string][]byte {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		t.Fatal(err)
	}
	moov, err := readMoov(f, fi.Size())
	if err != nil {
		t.Fatal(err)
	}
	child := func(payload []byte, typ string) []byte {
		boxes, err := iterBoxes(payload)
		if err != nil {
			t.Fatal(err)
		}
		for _, b := range boxes {
			if b.typ == typ {
				return b.payload
			}
		}
		return nil
	}
	out := map[string][]byte{}
	boxes, err := iterBoxes(moov)
	if err != nil {
		t.Fatal(err)
	}
	for _, b := range boxes {
		if b.typ != "trak" {
			continue
		}
		mdia := child(b.payload, "mdia")
		hdlr := child(mdia, "hdlr")
		stsd := child(child(child(mdia, "minf"), "stbl"), "stsd")
		if len(hdlr) < 12 || stsd == nil {
			t.Fatalf("%s: a trak without hdlr or stsd", path)
		}
		out[string(hdlr[8:12])] = stsd
	}
	return out
}

// TestMuxMixesAnMP4TrackWithAMatroskaOne: the MP4 audio keeps its sample entry byte for byte and its samples, the
// Matroska video arrives with its frames, and no temporary file stays behind.
func TestMuxMixesAnMP4TrackWithAMatroskaOne(t *testing.T) {
	ctx := context.Background()
	mkvSrc, mp4Src := realFixture("gop2s_aac.mkv"), realFixture("bframes_aac.mp4")
	video := trackOfType(t, mkvTracks(t, mkvSrc), mkv.VideoTrack)
	meta, _, err := OpenMeta(ctx, mp4Src)
	if err != nil {
		t.Fatal(err)
	}
	audio := trackOfType(t, meta.Tracks, mkv.AudioTrack)
	dir := t.TempDir()
	dst := filepath.Join(dir, "mixed.mp4")
	err = Mux(ctx, mkv.MuxOptions{OutputPath: dst, Title: "Mixed", Tracks: []mkv.TrackInput{
		{SourcePath: mkvSrc, TrackID: video.ID, Language: "eng", IsDefault: true},
		{SourcePath: mp4Src, TrackID: audio.ID, Language: "fre", Name: "Dub"},
	}})
	if err != nil {
		t.Fatal(err)
	}
	onlyFiles(t, dir, "mixed.mp4")
	if got, want := trakEntries(t, dst)["soun"], trakEntries(t, mp4Src)["soun"]; !bytes.Equal(got, want) {
		t.Fatalf("the audio sample entry changed: %x, want %x", got, want)
	}
	out, _, err := OpenMeta(ctx, dst)
	if err != nil {
		t.Fatal(err)
	}
	if len(out.Tracks) != 2 || out.Tracks[0].Type != mkv.VideoTrack || out.Tracks[1].Language != "fre" || out.Tracks[1].Name != "Dub" || out.Info.Title != "Mixed" {
		t.Fatalf("output tracks %+v, title %q: want the video then the French audio named Dub, titled Mixed", out.Tracks, out.Info.Title)
	}
	got, from := walkFile(t, dst), walkFile(t, mp4Src)
	sameBlocks(t, "audio", got.blocks[got.tracks[1].ID], from.blocks[audio.ID])
	sameBlocks(t, "video", got.blocks[got.tracks[0].ID], mkvFrames(t, mkvSrc, video.ID))
}

// adts frames the AAC track id of a Matroska file as an ADTS stream, the file its elementary reader takes.
func adts(t *testing.T, path string, id uint64) []byte {
	t.Helper()
	var tr mkv.Track
	for _, c := range mkvTracks(t, path) {
		if c.ID == id {
			tr = c
		}
	}
	asc := tr.CodecPrivate
	if len(asc) < 2 {
		t.Fatal("no AudioSpecificConfig")
	}
	profile := int(asc[0]>>3) - 1
	sf := int(asc[0]&7)<<1 | int(asc[1]>>7)
	ch := int(asc[1]>>3) & 15
	var out []byte
	for _, b := range mkvFrames(t, path, id) {
		n := len(b.Data) + 7
		out = append(out, 0xFF, 0xF1, byte(profile<<6|sf<<2|ch>>2), byte((ch&3)<<6|n>>11), byte(n>>3), byte((n&7)<<5|0x1F), 0xFC)
		out = append(out, b.Data...)
	}
	return out
}

// TestMuxTakesAnElementaryStream: an ADTS file muxes to an MP4 holding its frames as an AAC track.
func TestMuxTakesAnElementaryStream(t *testing.T) {
	ctx := context.Background()
	src := realFixture("gop2s_aac.mkv")
	audio := trackOfType(t, mkvTracks(t, src), mkv.AudioTrack)
	dir := t.TempDir()
	aac := filepath.Join(dir, "audio.aac")
	if err := os.WriteFile(aac, adts(t, src, audio.ID), 0o644); err != nil {
		t.Fatal(err)
	}
	dst := filepath.Join(dir, "out.mp4")
	if err := Mux(ctx, mkv.MuxOptions{OutputPath: dst, Tracks: []mkv.TrackInput{{SourcePath: aac, Language: "eng"}}}); err != nil {
		t.Fatal(err)
	}
	onlyFiles(t, dir, "audio.aac", "out.mp4")
	got := walkFile(t, dst)
	if len(got.tracks) != 1 || got.tracks[0].Codec != audio.Codec || got.tracks[0].Language != "eng" {
		t.Fatalf("tracks %+v, want one English %s track", got.tracks, audio.Codec)
	}
	want := mkvFrames(t, src, audio.ID)
	gotFrames := got.blocks[got.tracks[0].ID]
	if len(gotFrames) != len(want) {
		t.Fatalf("%d frames, want %d", len(gotFrames), len(want))
	}
	for i := range want {
		if !bytes.Equal(gotFrames[i].Data, want[i].Data) {
			t.Fatalf("frame %d differs", i)
		}
	}
}

// TestMuxRefusesAStyledSubtitleBesideAMatroskaSource: on the block path too, an ASS file is refused naming
// FlattenStyledSubs, and carried under it.
func TestMuxRefusesAStyledSubtitleBesideAMatroskaSource(t *testing.T) {
	ctx := context.Background()
	src := realFixture("gop2s_aac.mkv")
	video := trackOfType(t, mkvTracks(t, src), mkv.VideoTrack)
	dir := t.TempDir()
	ass := subtitleSource(t, dir, "subs.ass", sourceASS)
	dst := filepath.Join(dir, "out.mp4")
	opts := mkv.MuxOptions{OutputPath: dst, Tracks: []mkv.TrackInput{{SourcePath: src, TrackID: video.ID}, {SourcePath: ass}}}
	err := Mux(ctx, opts)
	if err == nil || !strings.Contains(err.Error(), "FlattenStyledSubs") {
		t.Fatalf("got %v, want a refusal naming FlattenStyledSubs", err)
	}
	onlyFiles(t, dir, "subs.ass")
	var dropped []DroppedTrack
	if err := Mux(ctx, opts, Options{SkipUnsupported: true, OnDrop: func(d DroppedTrack) { dropped = append(dropped, d) }}); err != nil {
		t.Fatal(err)
	}
	if len(dropped) != 1 || dropped[0].ID != 2 {
		t.Fatalf("dropped %+v, want track 2 of the output reported", dropped)
	}
	if err := Mux(ctx, opts, Options{FlattenStyledSubs: true}); err != nil {
		t.Fatal(err)
	}
	got := walkFile(t, dst)
	if len(got.tracks) != 2 || got.tracks[1].Type != mkv.SubtitleTrack {
		t.Fatalf("tracks %+v, want the video and the flattened subtitle", got.tracks)
	}
	var cues []string
	for _, b := range got.blocks[got.tracks[1].ID] {
		cues = append(cues, string(b.Data))
	}
	if strings.Join(cues, "|") != "Hello|World" {
		t.Fatalf("cues %q, want Hello and World as plain text", cues)
	}
	onlyFiles(t, dir, "subs.ass", "out.mp4")
}

// cancellingFS cancels when a file whose name ends in suffix is created or opened: the mux is then midway.
func cancellingFS(cancel context.CancelFunc, suffix string) *mkv.FS {
	return &mkv.FS{
		Create: func(p string) (mkv.WriteSeekCloser, error) {
			if strings.HasSuffix(p, suffix) {
				cancel()
			}
			return os.Create(p)
		},
		Open: func(p string) (mkv.ReadSeekCloser, error) {
			if strings.HasSuffix(p, suffix) {
				cancel()
			}
			return os.Open(p)
		},
	}
}

// TestMuxLeavesNoTemporaryFile: whether the mux succeeds, is refused once its temporary file is written, or is
// cancelled midway, nothing but the output (on success) stays beside it.
func TestMuxLeavesNoTemporaryFile(t *testing.T) {
	mkvSrc, mp4Src := realFixture("gop2s_aac.mkv"), realFixture("bframes_aac.mp4")
	video := trackOfType(t, mkvTracks(t, mkvSrc), mkv.VideoTrack)
	meta, _, err := OpenMeta(context.Background(), mp4Src)
	if err != nil {
		t.Fatal(err)
	}
	audio := trackOfType(t, meta.Tracks, mkv.AudioTrack)
	mixed := func(dst string) mkv.MuxOptions {
		return mkv.MuxOptions{OutputPath: dst, Tracks: []mkv.TrackInput{{SourcePath: mkvSrc, TrackID: video.ID}, {SourcePath: mp4Src, TrackID: audio.ID}}}
	}
	blocks := func(dst string) mkv.MuxOptions {
		return mkv.MuxOptions{OutputPath: dst, Tracks: []mkv.TrackInput{{SourcePath: mkvSrc, TrackID: video.ID}}}
	}
	for name, build := range map[string]func(string) mkv.MuxOptions{"mixed": mixed, "blocks": blocks} {
		t.Run(name+"/refused", func(t *testing.T) {
			dir := t.TempDir()
			opts := build(filepath.Join(dir, "out.mp4"))
			opts.Edit = func(c *mkv.Container) { c.Tracks[0].Codec = "vp9" }
			if err := Mux(context.Background(), opts); err == nil || !strings.Contains(err.Error(), "matroska.Mux") {
				t.Fatalf("got %v, want the edit refused, pointing to a mux to MKV", err)
			}
			onlyFiles(t, dir)
		})
		for _, suffix := range []string{".tmp", "out.mp4"} {
			if name == "blocks" && suffix == ".tmp" {
				continue // sources that are all local go through no temporary file
			}
			t.Run(name+"/cancelled-at-"+suffix, func(t *testing.T) {
				dir := t.TempDir()
				ctx, cancel := context.WithCancel(context.Background())
				defer cancel()
				err := Mux(ctx, build(filepath.Join(dir, "out.mp4")), Options{FS: cancellingFS(cancel, suffix)})
				if !errors.Is(err, context.Canceled) {
					t.Fatalf("got %v, want the cancellation", err)
				}
				onlyFiles(t, dir)
			})
		}
	}
}

// TestMuxRefusesASourceTrackTakenTwice: the same track of a Matroska source named twice is refused, nothing written.
func TestMuxRefusesASourceTrackTakenTwice(t *testing.T) {
	src := filepath.Join("..", "internal", "testdata", "sample.mkv")
	out := filepath.Join(t.TempDir(), "out.mp4")
	err := Mux(context.Background(), mkv.MuxOptions{OutputPath: out, Tracks: []mkv.TrackInput{{SourcePath: src, TrackID: 1}, {SourcePath: src, TrackID: 1}}})
	if err == nil || !strings.Contains(err.Error(), "twice") {
		t.Fatalf("got %v, want a refusal that says the track is taken twice", err)
	}
	if _, serr := os.Stat(out); !os.IsNotExist(serr) {
		t.Fatal("the refused mux left an output")
	}
}
