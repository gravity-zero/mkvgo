package ops

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gravity-zero/mkvgo/mkv"
	"github.com/gravity-zero/mkvgo/mkv/reader"
	"github.com/gravity-zero/mkvgo/mkv/subtitle"
	"github.com/gravity-zero/mkvgo/mp4"
)

const webmSRT = "1\n00:00:00,050 --> 00:00:00,150\n<i>Hello</i> & <font color=\"red\">goodbye</font>\n\n" +
	"2\n00:00:00,150 --> 00:00:00,400\nLonger -> than\nthe <source>\n"

// webmOutput opens a .webm a mux wrote and fails unless it is a valid WebM.
func webmOutput(t *testing.T, path string) *mkv.Container {
	t.Helper()
	c, err := reader.Open(context.Background(), path)
	mustNil(t, err)
	if c.DocType != "webm" {
		t.Fatalf("DocType %q, want webm", c.DocType)
	}
	mustNil(t, mkv.ValidateWebM(c))
	return c
}

// TestMuxToWebMConvertsAnSRTFileToWebVTT: an SRT file muxed into a .webm lands as a WebVTT track, each cue at the
// SRT's time for the SRT's duration, its text escaped for WebVTT, the video untouched.
func TestMuxToWebMConvertsAnSRTFileToWebVTT(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	src := testdata("vp9.webm")
	sc, err := reader.Open(ctx, src)
	mustNil(t, err)
	video := trackIDOfType(t, sc, mkv.VideoTrack)
	srt := filepath.Join(dir, "subs.srt")
	mustNil(t, os.WriteFile(srt, []byte(webmSRT), 0o644))
	out := filepath.Join(dir, "out.webm")
	mustNil(t, Mux(ctx, mkv.MuxOptions{OutputPath: out, Tracks: []mkv.TrackInput{
		{SourcePath: src, TrackID: video}, {SourcePath: srt, Language: "fre"},
	}}))
	c := webmOutput(t, out)
	sameFrames(t, out, 1, src, video)
	track, blocks := subtitleOf(t, out)
	if track.Codec != "webvtt" || string(track.CodecPrivate) != "WEBVTT" || track.Language != "fre" {
		t.Fatalf("track %s %q private %q, want webvtt fre with the WEBVTT header", track.Codec, track.Language, track.CodecPrivate)
	}
	entries, err := subtitle.ParseSRTReader(strings.NewReader(webmSRT))
	mustNil(t, err)
	want := []string{"<i>Hello</i> &amp; goodbye", "Longer -&gt; than\nthe &lt;source&gt;"}
	if len(blocks) != len(entries) {
		t.Fatalf("%d cues, want %d", len(blocks), len(entries))
	}
	for i, b := range blocks {
		if b.Timecode != entries[i].StartMs || b.Duration != entries[i].EndMs-entries[i].StartMs || string(b.Data) != want[i] {
			t.Fatalf("cue %d: at %d for %d ms %q, want at %d for %d ms %q", i, b.Timecode, b.Duration, b.Data,
				entries[i].StartMs, entries[i].EndMs-entries[i].StartMs, want[i])
		}
	}
	if len(c.Tracks) != 2 {
		t.Fatalf("%d tracks, want the video and the subtitle", len(c.Tracks))
	}
}

// TestMuxToWebMConvertsAMatroskaSRTTrack: the SRT track of a Matroska source goes into a .webm as WebVTT, cue for
// cue at the source's times.
func TestMuxToWebMConvertsAMatroskaSRTTrack(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	video, subs := testdata("vp9.webm"), testdata("sample_subs.mkv")
	sc, err := reader.Open(ctx, subs)
	mustNil(t, err)
	srtID := trackIDOfType(t, sc, mkv.SubtitleTrack)
	if sc.Tracks[srtID-1].Codec != "srt" {
		t.Fatalf("the fixture's subtitle is %s, want srt", sc.Tracks[srtID-1].Codec)
	}
	out := filepath.Join(dir, "out.webm")
	mustNil(t, Mux(ctx, mkv.MuxOptions{OutputPath: out, Tracks: []mkv.TrackInput{
		{SourcePath: video, TrackID: 1}, {SourcePath: subs, TrackID: srtID},
	}}))
	webmOutput(t, out)
	track, got := subtitleOf(t, out)
	if track.Codec != "webvtt" {
		t.Fatalf("codec %s, want webvtt", track.Codec)
	}
	var want []mkv.Block
	for _, b := range collectAllBlocks(t, subs) {
		if b.TrackNumber == srtID {
			want = append(want, b)
		}
	}
	if len(got) != len(want) || len(got) == 0 {
		t.Fatalf("%d cues, want %d", len(got), len(want))
	}
	for i := range got {
		if got[i].Timecode != want[i].Timecode || got[i].Duration != want[i].Duration || string(got[i].Data) != string(webVTTCueText(want[i].Data, true)) {
			t.Fatalf("cue %d: at %d for %d %q, want at %d for %d from %q", i, got[i].Timecode, got[i].Duration, got[i].Data,
				want[i].Timecode, want[i].Duration, want[i].Data)
		}
	}
}

// TestMuxToWebMConvertsAnMP4TextTrack: the timed-text track of an MP4 source, SRT once in Matroska, goes into a
// .webm as WebVTT with the cues the .srt file gives.
func TestMuxToWebMConvertsAnMP4TextTrack(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	srt := filepath.Join(dir, "subs.srt")
	mustNil(t, os.WriteFile(srt, []byte(goldenSRT), 0o644)) // plain text: tx3g keeps no tag-like text
	m4 := filepath.Join(dir, "subs.mp4")
	mustNil(t, mp4.Mux(ctx, mkv.MuxOptions{OutputPath: m4, Tracks: []mkv.TrackInput{{SourcePath: testdata("bframes_aac.mp4"), TrackID: 1}, {SourcePath: srt}}}))
	meta, _, err := mp4.OpenMeta(ctx, m4)
	mustNil(t, err)
	fromMP4, fromFile := filepath.Join(dir, "mp4.webm"), filepath.Join(dir, "file.webm")
	video := mkv.TrackInput{SourcePath: testdata("vp9.webm"), TrackID: 1}
	mustNil(t, Mux(ctx, mkv.MuxOptions{OutputPath: fromMP4, Tracks: []mkv.TrackInput{video, {SourcePath: m4, TrackID: trackIDOfType(t, meta, mkv.SubtitleTrack)}}}))
	mustNil(t, Mux(ctx, mkv.MuxOptions{OutputPath: fromFile, Tracks: []mkv.TrackInput{video, {SourcePath: srt}}}))
	webmOutput(t, fromMP4)
	_, got := subtitleOf(t, fromMP4)
	_, want := subtitleOf(t, fromFile)
	if len(got) != len(want) {
		t.Fatalf("%d cues, want %d", len(got), len(want))
	}
	for i := range got {
		if got[i].Timecode != want[i].Timecode || got[i].Duration != want[i].Duration || !bytes.Equal(got[i].Data, want[i].Data) {
			t.Fatalf("cue %d: got at %d for %d %q, want at %d for %d %q", i, got[i].Timecode, got[i].Duration, got[i].Data, want[i].Timecode, want[i].Duration, want[i].Data)
		}
	}
}

// TestMuxToWebMFlattensASSOnlyWhenAsked: an ASS track to a .webm is refused, naming the option, with no output
// left; under FlattenStyledSubs it lands as plain WebVTT reading as the MP4 flattening of the same cues.
func TestMuxToWebMFlattensASSOnlyWhenAsked(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	video := testdata("vp9.webm")
	ass := filepath.Join(dir, "subs.ass")
	mustNil(t, os.WriteFile(ass, []byte(goldenASS), 0o644))
	out := filepath.Join(dir, "out.webm")
	inputs := []mkv.TrackInput{{SourcePath: video, TrackID: 1}, {SourcePath: ass}}

	err := Mux(ctx, mkv.MuxOptions{OutputPath: out, Tracks: inputs})
	if err == nil || !strings.Contains(err.Error(), "set Options.FlattenStyledSubs") {
		t.Fatalf("an ASS track to WebM without the option: got %v, want a refusal naming Options.FlattenStyledSubs", err)
	}
	if _, serr := os.Stat(out); !os.IsNotExist(serr) {
		t.Fatal("a refused mux left an output")
	}

	mustNil(t, Mux(ctx, mkv.MuxOptions{OutputPath: out, Tracks: inputs}, mkv.Options{FlattenStyledSubs: true}))
	webmOutput(t, out)
	track, blocks := subtitleOf(t, out)
	if track.Codec != "webvtt" || string(track.CodecPrivate) != "WEBVTT" {
		t.Fatalf("track %s private %q, want plain webvtt", track.Codec, track.CodecPrivate)
	}
	if len(blocks) != 2 || string(blocks[0].Data) != "First in time" || string(blocks[1].Data) != "Second in time" ||
		blocks[0].Timecode != 50 || blocks[0].Duration != 100 || blocks[1].Timecode != 150 || blocks[1].Duration != 250 {
		t.Fatalf("cues %+v, want the two flattened cues at their ASS times", blocks)
	}

	m4 := filepath.Join(dir, "out.mp4")
	mustNil(t, mp4.Mux(ctx, mkv.MuxOptions{OutputPath: m4, Tracks: []mkv.TrackInput{{SourcePath: testdata("bframes_aac.mp4"), TrackID: 1}, {SourcePath: ass}}},
		mp4.Options{FlattenStyledSubs: true}))
	meta, _, err := mp4.OpenMeta(ctx, m4)
	mustNil(t, err)
	var fromMP4, fromWebM bytes.Buffer
	mustNil(t, mp4.ExtractSubtitleWebVTT(ctx, m4, trackIDOfType(t, meta, mkv.SubtitleTrack), &fromMP4))
	mustNil(t, ExtractSubtitleWebVTT(ctx, out, track.ID, &fromWebM))
	if fromMP4.String() != fromWebM.String() {
		t.Fatalf("the WebM's cues read\n%s\nthe MP4 flattening's\n%s", fromWebM.String(), fromMP4.String())
	}
}

// TestMuxToWebMKeepsAWebVTTSourceAndRefusesBitmaps: a WebVTT file goes into a .webm as a .mkv mux writes it, and a
// PGS track is refused before the output is created.
func TestMuxToWebMKeepsAWebVTTSourceAndRefusesBitmaps(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	video := testdata("vp9.webm")
	vtt := filepath.Join(dir, "subs.vtt")
	mustNil(t, os.WriteFile(vtt, []byte("WEBVTT\n\nc1\n00:00:00.050 --> 00:00:00.150 line:10%\n<b>A &amp; B</b>\n"), 0o644))
	webm, mk := filepath.Join(dir, "out.webm"), filepath.Join(dir, "out.mkv")
	for _, out := range []string{webm, mk} {
		mustNil(t, Mux(ctx, mkv.MuxOptions{OutputPath: out, Tracks: []mkv.TrackInput{{SourcePath: video, TrackID: 1}, {SourcePath: vtt}}}))
	}
	webmOutput(t, webm)
	sameSubtitle(t, webm, mk)

	pgs := filepath.Join(dir, "pgs.webm")
	err := Mux(ctx, mkv.MuxOptions{OutputPath: pgs, Tracks: []mkv.TrackInput{{SourcePath: video, TrackID: 1}, {SourcePath: testdata("pgs_sub.sup")}}},
		mkv.Options{FlattenStyledSubs: true})
	if err == nil || !strings.Contains(err.Error(), "outside the WebM subset") || !strings.Contains(err.Error(), ".mkv") {
		t.Fatalf("a PGS track to WebM: got %v, want the WebM refusal", err)
	}
	if _, serr := os.Stat(pgs); !os.IsNotExist(serr) {
		t.Fatal("a refused mux left an output")
	}
}

// TestMuxToMKVKeepsSRTAndASS: a .mkv output carries SRT and ASS as they are, the option or not.
func TestMuxToMKVKeepsSRTAndASS(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	srt, ass := filepath.Join(dir, "a.srt"), filepath.Join(dir, "b.ass")
	mustNil(t, os.WriteFile(srt, []byte(webmSRT), 0o644))
	mustNil(t, os.WriteFile(ass, []byte(goldenASS), 0o644))
	plain, flat := filepath.Join(dir, "plain.mkv"), filepath.Join(dir, "flat.mkv")
	inputs := []mkv.TrackInput{{SourcePath: testdata("vp9.webm"), TrackID: 1}, {SourcePath: srt}, {SourcePath: ass}}
	mustNil(t, Mux(ctx, mkv.MuxOptions{OutputPath: plain, Tracks: inputs}))
	mustNil(t, Mux(ctx, mkv.MuxOptions{OutputPath: flat, Tracks: inputs}, mkv.Options{FlattenStyledSubs: true}))
	if !bytes.Equal(readAll(t, plain), readAll(t, flat)) {
		t.Fatal("FlattenStyledSubs changed a .mkv output")
	}
	c, err := reader.Open(ctx, plain)
	mustNil(t, err)
	if c.Tracks[1].Codec != "srt" || c.Tracks[2].Codec != "ass" {
		t.Fatalf("tracks %+v, want srt and ass kept", c.Tracks)
	}
}

// TestWebVTTCueText: SRT markup WebVTT shares is kept, font tags dropped, every other <, > and & escaped, blank
// lines dropped so the cue does not end early, and no arrow left to time another cue.
func TestWebVTTCueText(t *testing.T) {
	for _, tc := range []struct {
		in     string
		markup bool
		want   string
	}{
		{"<i>a</i> <B>b</B> <u>c</u>", true, "<i>a</i> <b>b</b> <u>c</u>"},
		{"<font color=\"#fff\">red</font> <FONT size=2>x</FONT>", true, "red x"},
		{"a & b < c > d", true, "a &amp; b &lt; c &gt; d"},
		{"x --> y", true, "x --&gt; y"},
		{"<span>z</span> <i", true, "&lt;span&gt;z&lt;/span&gt; &lt;i"},
		{"one\r\n\r\n  \r\ntwo\rthree\n", true, "one\ntwo\nthree"},
		{"<i>flat</i> & co", false, "&lt;i&gt;flat&lt;/i&gt; &amp; co"},
		{"", true, ""},
	} {
		if got := string(webVTTCueText([]byte(tc.in), tc.markup)); got != tc.want {
			t.Errorf("webVTTCueText(%q, %v) = %q, want %q", tc.in, tc.markup, got, tc.want)
		}
	}
}

// FuzzWebVTTCueText: whatever the text, the payload holds no arrow, no carriage return and no blank line, and
// without markup no tag at all.
func FuzzWebVTTCueText(f *testing.F) {
	for _, s := range []string{webmSRT, "<i>a</i>\r\n\r\nb --> c", "<font color=x>y</font>", "<<i>>", "&amp;"} {
		f.Add(s, true)
		f.Add(s, false)
	}
	f.Fuzz(func(t *testing.T, s string, markup bool) {
		got := string(webVTTCueText([]byte(s), markup))
		if strings.Contains(got, "-->") || strings.ContainsRune(got, '\r') || strings.HasPrefix(got, "\n") || strings.HasSuffix(got, "\n") {
			t.Fatalf("%q -> %q", s, got)
		}
		for l := range strings.SplitSeq(got, "\n") {
			if strings.TrimSpace(l) == "" && got != "" {
				t.Fatalf("%q -> %q: a blank line", s, got)
			}
		}
		if !markup && strings.ContainsAny(got, "<>") {
			t.Fatalf("%q -> %q: a tag without markup", s, got)
		}
	})
}
