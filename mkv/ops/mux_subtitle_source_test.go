package ops

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gravity-zero/mkvgo/internal/assemble"
	"github.com/gravity-zero/mkvgo/mkv"
	"github.com/gravity-zero/mkvgo/mkv/reader"
	"github.com/gravity-zero/mkvgo/mkv/subtitle"
)

// subtitleOf is the last track of path and its blocks: where a merge and a mux both put an added subtitle.
func subtitleOf(t *testing.T, path string) (mkv.Track, []mkv.Block) {
	t.Helper()
	c, err := reader.Open(context.Background(), path)
	mustNil(t, err)
	track := c.Tracks[len(c.Tracks)-1]
	var blocks []mkv.Block
	for _, b := range collectAllBlocks(t, path) {
		if b.TrackNumber == track.ID {
			blocks = append(blocks, mkv.Block{Timecode: b.Timecode, Duration: b.Duration, Keyframe: b.Keyframe, Data: b.Data})
		}
	}
	return track, blocks
}

func sameSubtitle(t *testing.T, got, want string) {
	t.Helper()
	gt, gb := subtitleOf(t, got)
	wt, wb := subtitleOf(t, want)
	if gt.Type != wt.Type || gt.Codec != wt.Codec || gt.Language != wt.Language || gt.Name != wt.Name || !bytes.Equal(gt.CodecPrivate, wt.CodecPrivate) {
		t.Fatalf("track: got %s %q %q private %q, want %s %q %q private %q",
			gt.Codec, gt.Language, gt.Name, gt.CodecPrivate, wt.Codec, wt.Language, wt.Name, wt.CodecPrivate)
	}
	if len(gb) != len(wb) {
		t.Fatalf("%d blocks, want %d", len(gb), len(wb))
	}
	for i := range gb {
		if gb[i].Timecode != wb[i].Timecode || gb[i].Duration != wb[i].Duration || gb[i].Keyframe != wb[i].Keyframe || !bytes.Equal(gb[i].Data, wb[i].Data) {
			t.Fatalf("block %d: got %+v, want %+v", i, gb[i], wb[i])
		}
	}
}

// TestMuxTakesASubtitleFileAsASource: an SRT or an ASS file named as a track input lands as the track MergeSubtitle
// and MergeASS write, in the one write of the mux.
func TestMuxTakesASubtitleFileAsASource(t *testing.T) {
	ctx := context.Background()
	for name, tc := range map[string]struct {
		file, text string
		merge      func(src, sub, dst string) error
	}{
		"srt": {"subs.srt", goldenSRT, func(src, sub, dst string) error {
			return MergeSubtitle(ctx, src, sub, dst, "fre", "Signs")
		}},
		"ass": {"subs.ass", goldenASS, func(src, sub, dst string) error {
			return MergeASS(ctx, src, sub, dst, "fre", "Signs")
		}},
		"ssa": {"subs.ssa", goldenASS, func(src, sub, dst string) error {
			return MergeASS(ctx, src, sub, dst, "fre", "Signs")
		}},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			src := buildTestMKV(t, dir)
			sub := filepath.Join(dir, tc.file)
			mustNil(t, os.WriteFile(sub, []byte(tc.text), 0o644))
			merged, muxed := filepath.Join(dir, "merged.mkv"), filepath.Join(dir, "muxed.mkv")
			mustNil(t, tc.merge(src, sub, merged))

			opts, err := MuxOptionsFrom(ctx, src)
			mustNil(t, err)
			opts.Tracks = append(opts.Tracks, mkv.TrackInput{SourcePath: sub, Language: "fre", Name: "Signs"})
			opts.OutputPath = muxed
			mustNil(t, Mux(ctx, opts))
			sameSubtitle(t, muxed, merged)

			c, err := reader.Open(ctx, muxed)
			mustNil(t, err)
			if len(c.Tracks) != 3 || c.DurationMs != 400 {
				t.Fatalf("%d tracks lasting %d ms, want 3 tracks lasting the last cue's end, 400 ms", len(c.Tracks), c.DurationMs)
			}
		})
	}
}

// TestAddTrackTakesASubtitleFile: AddTrack given a subtitle file adds the track MergeSubtitle adds.
func TestAddTrackTakesASubtitleFile(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	src := buildTestMKV(t, dir)
	sub := filepath.Join(dir, "subs.srt")
	mustNil(t, os.WriteFile(sub, []byte(goldenSRT), 0o644))
	merged, added := filepath.Join(dir, "merged.mkv"), filepath.Join(dir, "added.mkv")
	mustNil(t, MergeSubtitle(ctx, src, sub, merged, "fre", "Signs"))
	mustNil(t, AddTrack(ctx, src, added, mkv.TrackInput{SourcePath: sub, Language: "fre", Name: "Signs"}))
	sameSubtitle(t, added, merged)
}

// TestMuxOfSubtitleFilesAlone: a mux needs no Matroska source; a subtitle file with no language given is undetermined.
func TestMuxOfSubtitleFilesAlone(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	srt, ass := filepath.Join(dir, "a.srt"), filepath.Join(dir, "b.ass")
	mustNil(t, os.WriteFile(srt, []byte(goldenSRT), 0o644))
	mustNil(t, os.WriteFile(ass, []byte(goldenASS), 0o644))
	out := filepath.Join(dir, "subs.mks")
	mustNil(t, Mux(ctx, mkv.MuxOptions{OutputPath: out, Tracks: []mkv.TrackInput{
		{SourcePath: srt}, {SourcePath: ass, TrackID: 1, Language: "jpn"},
	}}))
	c, err := reader.Open(ctx, out)
	mustNil(t, err)
	if len(c.Tracks) != 2 || c.Tracks[0].Codec != "srt" || c.Tracks[0].Language != "und" || c.Tracks[1].Codec != "ass" || c.Tracks[1].Language != "jpn" {
		t.Fatalf("tracks %+v", c.Tracks)
	}
	if n := len(collectAllBlocks(t, out)); n != 4 {
		t.Fatalf("%d blocks, want the 2 cues of each file", n)
	}
}

// TestMergeSubtitleReadsAnASSFile: MergeSubtitle tells an ASS script by its content and writes what MergeASS writes.
func TestMergeSubtitleReadsAnASSFile(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	src := buildTestMKV(t, dir)
	ass := filepath.Join(dir, "subs.ass")
	mustNil(t, os.WriteFile(ass, []byte(goldenASS), 0o644))
	byASS, bySubtitle := filepath.Join(dir, "ass.mkv"), filepath.Join(dir, "sub.mkv")
	mustNil(t, MergeASS(ctx, src, ass, byASS, "eng", "Styled"))
	mustNil(t, MergeSubtitle(ctx, src, ass, bySubtitle, "eng", "Styled"))
	if !bytes.Equal(readAll(t, bySubtitle), readAll(t, byASS)) {
		t.Fatal("MergeSubtitle of an ASS file does not write the bytes MergeASS writes")
	}
}

// TestMuxTrackZeroIsTheOnlyTrack: track 0 takes the one track of a source that holds one, and is refused, with the
// way out, on a source that holds several.
func TestMuxTrackZeroIsTheOnlyTrack(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	one := filepath.Join(dir, "one.mkv")
	writeTrackMKV(t, one, "vp9", goldenStep(5, 40))
	out := filepath.Join(dir, "out.mkv")
	mustNil(t, Mux(ctx, mkv.MuxOptions{OutputPath: out, Tracks: []mkv.TrackInput{{SourcePath: one}}}))
	if n := len(collectAllBlocks(t, out)); n != 5 {
		t.Fatalf("%d blocks, want 5", n)
	}

	refused := filepath.Join(dir, "refused.mkv")
	err := Mux(ctx, mkv.MuxOptions{OutputPath: refused, Tracks: []mkv.TrackInput{{SourcePath: buildTestMKV(t, dir)}}})
	if err == nil || !strings.Contains(err.Error(), "holds 2 tracks: name the one to take by its track ID") {
		t.Fatalf("got %v, want a refusal that says to name the track", err)
	}
	if _, statErr := os.Stat(refused); !os.IsNotExist(statErr) {
		t.Fatal("a refused mux left an output")
	}
}

// TestMuxRefusesAnUnknownSourceByName: a source of no kind a mux reads is refused as such, with the formats it
// reads; an MP4, which it reads, is taken.
func TestMuxRefusesAnUnknownSourceByName(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	out := filepath.Join(dir, "out.mkv")
	mux := func(src string) error {
		return Mux(ctx, mkv.MuxOptions{OutputPath: out, Tracks: []mkv.TrackInput{{SourcePath: src, TrackID: 1}}})
	}
	junk := filepath.Join(dir, "junk.bin")
	mustNil(t, os.WriteFile(junk, append([]byte{'P', 'K', 3, 4}, make([]byte, 64)...), 0o644))
	if err := mux(junk); !errors.Is(err, assemble.ErrUnknownFormat) || !strings.Contains(err.Error(), "junk.bin") {
		t.Fatalf("a binary file of no known kind: got %v, want it named as of no format a mux reads", err)
	}
	if err := mux("../../internal/testdata/bframes_aac.mp4"); err != nil {
		t.Fatalf("an MP4 source: %v", err)
	}
	text := filepath.Join(dir, "notes.txt")
	mustNil(t, os.WriteFile(text, []byte("no cue in here\njust lines\n"), 0o644))
	if err := mux(text); err == nil || !strings.Contains(err.Error(), "open ") || errors.Is(err, os.ErrNotExist) {
		t.Fatalf("a text file with no cue: got %v, want the reader's refusal", err)
	}
	if err := mux(filepath.Join(dir, "missing.srt")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("a missing file: got %v, want a not-exist error", err)
	}
}

const sourceVTT = "WEBVTT\n\nSTYLE\n::cue { color: lime }\n\nintro\n00:00:00.100 --> 00:00:00.200 align:start\nHello\n\n00:00:00.300 --> 00:00:00.400\nWorld\n"

// TestWebVTTFileAsASource: a .vtt file muxed or merged lands as a WebVTT track whose cues read back with their
// times, text, settings and identifier, and whose header keeps the file's style block.
func TestWebVTTFileAsASource(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	src := buildTestMKV(t, dir)
	vtt := filepath.Join(dir, "subs.vtt")
	mustNil(t, os.WriteFile(vtt, []byte(sourceVTT), 0o644))
	muxed, merged := filepath.Join(dir, "muxed.mkv"), filepath.Join(dir, "merged.mkv")
	opts, err := MuxOptionsFrom(ctx, src)
	mustNil(t, err)
	opts.Tracks = append(opts.Tracks, mkv.TrackInput{SourcePath: vtt, Language: "eng", Name: "Subs"})
	opts.OutputPath = muxed
	mustNil(t, Mux(ctx, opts))
	mustNil(t, MergeSubtitle(ctx, src, vtt, merged, "eng", "Subs"))
	sameSubtitle(t, merged, muxed)

	track, _ := subtitleOf(t, muxed)
	if track.Codec != "webvtt" || !strings.Contains(string(track.CodecPrivate), "::cue { color: lime }") {
		t.Fatalf("track %s, private %q", track.Codec, track.CodecPrivate)
	}
	var cues []mkv.Block
	for _, b := range collectAllBlocks(t, muxed) {
		if b.TrackNumber == track.ID {
			cues = append(cues, b)
		}
	}
	if len(cues) != 2 || cues[0].Timecode != 100 || cues[0].Duration != 100 || string(cues[0].Data) != "Hello" || string(cues[1].Data) != "World" {
		t.Fatalf("cues %+v", cues)
	}
	settings, id := subtitle.WebVTTAddition(cues[0].Additions)
	if settings != "align:start" || id != "intro" {
		t.Fatalf("first cue: settings %q id %q, want align:start and intro", settings, id)
	}
}

// TestMergeSubtitleNamesAUTF16File: a UTF-16 file is refused for its encoding, not called empty.
func TestMergeSubtitleNamesAUTF16File(t *testing.T) {
	dir := t.TempDir()
	src := buildTestMKV(t, dir)
	sub := filepath.Join(dir, "subs.srt")
	mustNil(t, os.WriteFile(sub, []byte("\xff\xfe1\x00\n\x00"), 0o644))
	for name, merge := range map[string]func() error{
		"merge-subtitle": func() error {
			return MergeSubtitle(context.Background(), src, sub, filepath.Join(dir, "a.mkv"), "eng", "")
		},
		"merge-ass": func() error { return MergeASS(context.Background(), src, sub, filepath.Join(dir, "b.mkv"), "eng", "") },
	} {
		if err := merge(); err == nil || !strings.Contains(err.Error(), "UTF-16") {
			t.Fatalf("%s: got %v, want the encoding named", name, err)
		}
	}
}
