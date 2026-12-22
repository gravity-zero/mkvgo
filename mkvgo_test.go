package mkvgo

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gravity-zero/mkvgo/matroska"
	"github.com/gravity-zero/mkvgo/mkv"
	"github.com/gravity-zero/mkvgo/mkv/writer"
	"github.com/gravity-zero/mkvgo/mp4"
)

var (
	testAVCC = []byte{0x01, 0x64, 0x00, 0x1F, 0xFF, 0xE1, 0x00, 0x04, 0x67, 0x42, 0x00, 0x1F, 0x01, 0x00, 0x04, 0x68, 0xCE, 0x3C, 0x80}
	testASC  = []byte{0x12, 0x10} // AAC-LC, 44100, stereo
)

// routerFixtureMKV builds an MKV whose audio (track 2) starts 300ms after
// the video - the defect RetimeTracks cancels.
func routerFixtureMKV(t *testing.T, dir string) string {
	t.Helper()
	w, h := uint32(320), uint32(240)
	sr, ch := 44100.0, uint8(2)
	tracks := []mkv.Track{
		{ID: 1, Type: mkv.VideoTrack, Codec: "h264", CodecPrivate: testAVCC, Width: &w, Height: &h},
		{ID: 2, Type: mkv.AudioTrack, Codec: "aac", CodecPrivate: testASC, SampleRate: &sr, Channels: &ch},
	}
	path := filepath.Join(dir, "in.mkv")
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	mw := writer.NewMKVWriter(f)
	if err := mw.WriteStart(); err != nil {
		t.Fatal(err)
	}
	c := &mkv.Container{Info: mkv.SegmentInfo{TimecodeScale: 1_000_000, MuxingApp: "test", WritingApp: "test"}}
	if err := mw.WriteMetadata(c, tracks, 4000); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 4; i++ {
		ts := int64(i * 1000)
		blocks := []mkv.Block{
			{TrackNumber: 1, Timecode: ts, Keyframe: true, Data: []byte{0x00, 0x00, 0x00, 0x01, 0x65, byte(i)}},
			{TrackNumber: 2, Timecode: ts + 300, Keyframe: true, Data: []byte{0xAA, byte(i)}},
		}
		if err := mw.WriteClusterWithCues(ts, 1_000_000, blocks); err != nil {
			t.Fatal(err)
		}
	}
	if err := mw.Finalize(); err != nil {
		t.Fatal(err)
	}
	return path
}

// TestRetimeTracksRoutesByContent: the router picks the engine from the
// FIRST BYTES, not the extension - the MP4 fixture deliberately wears a
// .mkv name.
func TestRetimeTracksRoutesByContent(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	shift := map[uint64]int64{2: -300_000_000}

	mkvPath := routerFixtureMKV(t, dir)
	mp4Path := filepath.Join(dir, "mislabeled.mkv") // MP4 bytes, MKV name
	if err := mp4.RemuxToMP4(ctx, mkvPath, mp4Path); err != nil {
		t.Fatal(err)
	}

	if err := RetimeTracks(ctx, mkvPath, shift); err != nil {
		t.Fatalf("Matroska route: %v", err)
	}
	if err := RetimeTracks(ctx, mp4Path, shift); err != nil {
		t.Fatalf("MP4 route (mislabeled name): %v", err)
	}

	// Both repaired files still parse with their own reader.
	if _, err := matroska.OpenMeta(ctx, mkvPath); err != nil {
		t.Errorf("repaired MKV does not parse: %v", err)
	}
	if c, _, err := mp4.OpenMeta(ctx, mp4Path); err != nil || len(c.Tracks) != 2 {
		t.Errorf("repaired MP4 does not parse: %v", err)
	}
}

// TestRetimeTracksRefusesMatroskaOnlyOptionsOnMP4: engine-specific options
// must refuse loudly on the MP4 route, never drop silently.
func TestRetimeTracksRefusesMatroskaOnlyOptionsOnMP4(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	mp4Path := filepath.Join(dir, "in.mp4")
	if err := mp4.RemuxToMP4(ctx, routerFixtureMKV(t, dir), mp4Path); err != nil {
		t.Fatal(err)
	}
	err := RetimeTracks(ctx, mp4Path, map[uint64]int64{2: -300_000_000}, matroska.Options{DeepVerify: true})
	if err == nil || !strings.Contains(err.Error(), "Matroska engine") {
		t.Errorf("Matroska-only options on MP4 must refuse with guidance, got %v", err)
	}
	err = RetimeTracks(ctx, mp4Path, map[uint64]int64{2: -300_000_000}, matroska.Options{RollbackRequired: true})
	if err == nil || !strings.Contains(err.Error(), "RollbackRequired") {
		t.Errorf("RollbackRequired on MP4 must be refused by name, got %v", err)
	}
	// The same options ride fine on the Matroska route.
	if err := RetimeTracks(ctx, routerFixtureMKV(t, t.TempDir()), map[uint64]int64{2: -300_000_000}, matroska.Options{DeepVerify: true}); err != nil {
		t.Errorf("DeepVerify on the Matroska route must work: %v", err)
	}
}

// TestDiagnoseRoutesByContent: one Diagnose call covers both containers with
// the same report shape - the audio-delay finding carries the same retime
// remedy either way.
func TestDiagnoseRoutesByContent(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	mkvPath := routerFixtureMKV(t, dir) // audio +300ms
	mp4Path := filepath.Join(dir, "mislabeled.mkv")
	if err := mp4.RemuxToMP4(ctx, mkvPath, mp4Path); err != nil {
		t.Fatal(err)
	}

	for _, path := range []string{mkvPath, mp4Path} {
		d, err := Diagnose(ctx, path)
		if err != nil {
			t.Fatalf("%s: %v", path, err)
		}
		var found bool
		for _, f := range d.Findings {
			if f.Kind == "audio-delay" && f.Track == 2 && strings.Contains(f.Remedy, "retime --shift 2=-300") {
				found = true
			}
		}
		if !found {
			t.Errorf("%s: want the audio-delay finding with the retime remedy, got %+v", path, d.Findings)
		}
		if d.AudioDelaysNs[2] != 300_000_000 {
			t.Errorf("%s: delay = %d, want 300ms", path, d.AudioDelaysNs[2])
		}
	}
}

// TestRetimeTracksUnknownContainer: garbage refuses with the sniffed reason.
func TestRetimeTracksUnknownContainer(t *testing.T) {
	path := filepath.Join(t.TempDir(), "junk.bin")
	if err := os.WriteFile(path, []byte("this is not a media file"), 0o644); err != nil {
		t.Fatal(err)
	}
	err := RetimeTracks(context.Background(), path, map[uint64]int64{1: 100_000_000})
	if err == nil || !strings.Contains(err.Error(), "unrecognised container") {
		t.Errorf("unknown container must refuse, got %v", err)
	}
}

// TestSniffNamesMPEGTS: a transport stream (0x47 sync every 188 bytes) or an M2TS (every 192 after a timecode) is
// refused as MPEG-TS whatever its name, by the dispatch and by the Matroska reader alike, one error for both
// (matroska.ErrMPEGTS is mp4.ErrMPEGTS), not lumped into "unrecognised" or an EBML parse error.
func TestSniffNamesMPEGTS(t *testing.T) {
	packets := func(prefix, stride int) []byte {
		b := make([]byte, 20*stride)
		for i := range 20 {
			b[i*stride+prefix] = 0x47
		}
		return b
	}
	for _, c := range []struct {
		name string
		data []byte
	}{{"ts", packets(0, 188)}, {"m2ts", packets(4, 192)}} {
		for _, ext := range []string{".mp4", ".mkv", ".ts"} {
			path := filepath.Join(t.TempDir(), c.name+ext)
			if err := os.WriteFile(path, c.data, 0o644); err != nil {
				t.Fatal(err)
			}
			_, err := Diagnose(context.Background(), path)
			if !errors.Is(err, mp4.ErrMPEGTS) || !errors.Is(err, matroska.ErrMPEGTS) || !strings.Contains(err.Error(), "MPEG-TS detected") {
				t.Errorf("Diagnose %s%s: %v, want the MPEG-TS refusal", c.name, ext, err)
			}
			if _, err := matroska.Open(context.Background(), path); !errors.Is(err, matroska.ErrMPEGTS) {
				t.Errorf("matroska.Open %s%s: %v, want matroska.ErrMPEGTS", c.name, ext, err)
			}
		}
	}

	// A lone 0x47 with no second sync stays "unrecognised": one byte is not a
	// transport stream, and mislabelling arbitrary data as MPEG-TS would be
	// worse than the generic message.
	lone := make([]byte, 200)
	lone[0] = 0x47
	lonePath := filepath.Join(t.TempDir(), "lone.bin")
	if err := os.WriteFile(lonePath, lone, 0o644); err != nil {
		t.Fatal(err)
	}
	_, err := Diagnose(context.Background(), lonePath)
	if err == nil || !strings.Contains(err.Error(), "unrecognised") {
		t.Errorf("a lone 0x47 must stay unrecognised, got %v", err)
	}
}

// TestSniffRoutesAMOVOpeningOnPnot: a QuickTime movie whose first box is a preview (pnot) routes to the MP4 engine.
func TestSniffRoutesAMOVOpeningOnPnot(t *testing.T) {
	mov, err := os.ReadFile(filepath.Join("internal", "testdata", "bframes_aac.mov"))
	if err != nil {
		t.Fatal(err)
	}
	pnot := append([]byte{0, 0, 0, 20}, append([]byte("pnot"), make([]byte, 12)...)...)
	path := filepath.Join(t.TempDir(), "preview.mov")
	if err := os.WriteFile(path, append(pnot, mov...), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := EditInPlace(context.Background(), path, func(c *mkv.Container) { c.Info.Title = "x" }); err != nil {
		t.Fatalf("a MOV opening on pnot: %v", err)
	}
	c, _, err := mp4.OpenMeta(context.Background(), path)
	if err != nil || c.Info.Title != "x" {
		t.Errorf("title %v, err %v", c, err)
	}
}

// TestAudioStartDelaysRoutesByContent: one entry for both containers, the engine picked from the first bytes, the
// delay keyed by the track number retime takes.
func TestAudioStartDelaysRoutesByContent(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	mkvPath := routerFixtureMKV(t, dir) // audio +300ms
	mp4Path := filepath.Join(dir, "mislabeled.mkv")
	if err := mp4.RemuxToMP4(ctx, mkvPath, mp4Path); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{mkvPath, mp4Path} {
		delays, err := AudioStartDelays(ctx, path)
		if err != nil {
			t.Fatalf("%s: %v", path, err)
		}
		if len(delays) != 1 || delays[2] != 300_000_000 {
			t.Errorf("%s: delays = %v, want track 2 at 300ms", path, delays)
		}
	}
	junk := filepath.Join(dir, "junk.bin")
	if err := os.WriteFile(junk, []byte("this is neither container"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := AudioStartDelays(ctx, junk); err == nil {
		t.Error("a file of neither container gave delays")
	}
}

// TestStartTimeRoutesByContent: the start is read from either container, whatever the file is called.
func TestStartTimeRoutesByContent(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	mkvPath := routerFixtureMKV(t, dir) // video at 0, audio +300ms
	mp4Path := filepath.Join(dir, "mislabeled.mkv")
	if err := mp4.RemuxToMP4(ctx, mkvPath, mp4Path); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{mkvPath, mp4Path} {
		got, known, err := StartTimeMs(ctx, path)
		if err != nil || !known || got != 0 {
			t.Errorf("%s: StartTimeMs = %d, %v, %v, want 0, true", path, got, known, err)
		}
	}
	junk := filepath.Join(dir, "junk.bin")
	if err := os.WriteFile(junk, []byte("this is neither container"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, _, err := StartTimeMs(ctx, junk); err == nil {
		t.Error("a file of neither container gave a start")
	}
}

// TestMuxRoutesByTheOutputsName: one set of options from MuxOptionsFrom muxes an MP4 to an MP4 through the MP4
// engine and to a Matroska through the Matroska engine, the same tracks under the same IDs.
func TestMuxRoutesByTheOutputsName(t *testing.T) {
	ctx := context.Background()
	src := filepath.Join("internal", "testdata", "bframes_aac.mp4")
	opts, err := MuxOptionsFrom(ctx, src)
	if err != nil {
		t.Fatal(err)
	}
	if len(opts.Tracks) != 2 {
		t.Fatalf("%d tracks, want the video and the audio", len(opts.Tracks))
	}
	dir := t.TempDir()
	for _, name := range []string{"out.mp4", "out.mkv"} {
		opts.OutputPath = filepath.Join(dir, name)
		if err := Mux(ctx, opts); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		back, err := MuxOptionsFrom(ctx, opts.OutputPath)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if len(back.Tracks) != 2 {
			t.Fatalf("%s holds %d tracks, want 2", name, len(back.Tracks))
		}
	}
	head := make([]byte, 8)
	for name, isMP4 := range map[string]bool{"out.mp4": true, "out.mkv": false} {
		f, err := os.Open(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		_, err = io.ReadFull(f, head)
		f.Close()
		if err != nil || mp4.OpensLikeISOBMFF(head) != isMP4 {
			t.Fatalf("%s: read %v, opens like an MP4: %v, want %v", name, err, mp4.OpensLikeISOBMFF(head), isMP4)
		}
	}
}

// TestMuxWritesAMatroskaSourceToAnMP4: the options of a Matroska file mux to an MP4 output, every track carried,
// with nothing left beside the output.
func TestMuxWritesAMatroskaSourceToAnMP4(t *testing.T) {
	ctx := context.Background()
	src := filepath.Join("internal", "testdata", "sample.mkv")
	opts, err := MuxOptionsFrom(ctx, src)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	opts.OutputPath = filepath.Join(dir, "out.mp4")
	if err := Mux(ctx, opts); err != nil {
		t.Fatal(err)
	}
	c, _, err := mp4.OpenMeta(ctx, opts.OutputPath)
	if err != nil {
		t.Fatal(err)
	}
	if len(c.Tracks) != len(opts.Tracks) {
		t.Fatalf("the MP4 holds %d tracks, want the %d of %s", len(c.Tracks), len(opts.Tracks), src)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 {
		t.Fatalf("%d files beside the output, want the output alone: %v", len(entries), entries)
	}
}

const styledASS = "[Script Info]\nScriptType: v4.00+\n\n[V4+ Styles]\nFormat: Name, Fontname, Fontsize\nStyle: Default,Arial,20\n\n" +
	"[Events]\nFormat: Layer, Start, End, Style, Name, MarginL, MarginR, MarginV, Effect, Text\n" +
	"Dialogue: 0,0:00:00.10,0:00:00.90,Default,,0,0,0,,{\\i1}one{\\i0}\n"

// TestOptionsSetBothEnginesAtOnce: FlattenStyledSubs and SkipUnsupported set on Options itself reach the engine
// the output's name picks, with neither half filled in.
func TestOptionsSetBothEnginesAtOnce(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	ass := filepath.Join(dir, "subs.ass")
	if err := os.WriteFile(ass, []byte(styledASS), 0o644); err != nil {
		t.Fatal(err)
	}
	tracks := []matroska.TrackInput{{SourcePath: filepath.Join("internal", "testdata", "vp9.webm"), TrackID: 1}, {SourcePath: ass}}
	for _, name := range []string{"out.webm", "out.mp4"} {
		opts := matroska.MuxOptions{OutputPath: filepath.Join(dir, name), Tracks: tracks}
		if err := Mux(ctx, opts); err == nil || !strings.Contains(err.Error(), "FlattenStyledSubs") {
			t.Fatalf("%s with no option: %v, want a refusal naming FlattenStyledSubs", name, err)
		}
		if err := Mux(ctx, opts, Options{FlattenStyledSubs: true}); err != nil {
			t.Fatalf("%s under Options.FlattenStyledSubs: %v", name, err)
		}
		back, err := MuxOptionsFrom(ctx, opts.OutputPath)
		if err != nil || len(back.Tracks) != 2 {
			t.Fatalf("%s: %v, %d tracks, want the video and the flattened subtitle", name, err, len(back.Tracks))
		}
	}
	opts := matroska.MuxOptions{OutputPath: filepath.Join(dir, "skipped.mp4"), Tracks: tracks}
	if err := Mux(ctx, opts, Options{SkipUnsupported: true}); err != nil {
		t.Fatalf("under Options.SkipUnsupported: %v", err)
	}
	if back, err := MuxOptionsFrom(ctx, opts.OutputPath); err != nil || len(back.Tracks) != 1 {
		t.Fatalf("%v, %d tracks, want the video alone", err, len(back.Tracks))
	}
}

// TestSourceGapIsNamedAtTheRoot: the error of a mux that stops at a hole in a raw video source is told from the
// root package, as from each engine's.
func TestSourceGapIsNamedAtTheRoot(t *testing.T) {
	if ErrSourceGap != matroska.ErrSourceGap || !errors.Is(ErrSourceGap, matroska.ErrSourceTruncated) {
		t.Fatalf("ErrSourceGap is not the engines' error, or does not hold ErrSourceTruncated")
	}
}

// TestMuxOptionsFromReadsThroughEitherFS: a source only an FS reaches is read through it from the sniff on,
// whichever half of the options carries the FS and whichever engine the content picks.
func TestMuxOptionsFromReadsThroughEitherFS(t *testing.T) {
	ctx := context.Background()
	real := map[string]string{
		"virtual.mp4": filepath.Join("internal", "testdata", "bframes_aac.mp4"),
		"virtual.mkv": filepath.Join("internal", "testdata", "gop2s_aac.mkv"),
	}
	fs := &matroska.FS{
		Open: func(p string) (mkv.ReadSeekCloser, error) {
			if r, ok := real[p]; ok {
				return os.Open(r)
			}
			return nil, os.ErrNotExist
		},
		Stat: func(p string) (os.FileInfo, error) {
			if r, ok := real[p]; ok {
				return os.Stat(r)
			}
			return nil, os.ErrNotExist
		},
	}
	halves := map[string]Options{"Matroska.FS": {Matroska: matroska.Options{FS: fs}}, "MP4.FS": {MP4: mp4.Options{FS: fs}}}
	for half, o := range halves {
		for src := range real {
			opts, err := MuxOptionsFrom(ctx, src, o)
			if err != nil || len(opts.Tracks) != 2 {
				t.Errorf("%s through %s: %d tracks, %v", src, half, len(opts.Tracks), err)
			}
		}
	}
	// With both set, the sniff reads through Matroska.FS and the engine picked through its own.
	var sniffed, engine []string
	note := func(into *[]string) *matroska.FS {
		return &matroska.FS{Stat: fs.Stat, Open: func(p string) (mkv.ReadSeekCloser, error) {
			*into = append(*into, p)
			return fs.Open(p)
		}}
	}
	if _, err := MuxOptionsFrom(ctx, "virtual.mp4", Options{Matroska: matroska.Options{FS: note(&sniffed)}, MP4: mp4.Options{FS: note(&engine)}}); err != nil {
		t.Fatal(err)
	}
	if len(sniffed) != 1 || len(engine) == 0 {
		t.Errorf("both set: %d opens through Matroska.FS, %d through MP4.FS, want the sniff alone through the first", len(sniffed), len(engine))
	}
}
