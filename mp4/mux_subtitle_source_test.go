package mp4

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gravity-zero/mkvgo/mkv"
)

const (
	sourceSRT = "1\n00:00:00,100 --> 00:00:00,300\nHello\n\n2\n00:00:00,500 --> 00:00:00,700\nWorld\n"
	sourceVTT = "WEBVTT\n\n00:00:00.100 --> 00:00:00.300 align:start\nHello\n\n00:00:00.500 --> 00:00:00.700\nWorld\n"
	sourceASS = "[Script Info]\nScriptType: v4.00+\n\n[V4+ Styles]\nFormat: Name, Fontname, Fontsize\nStyle: Default,Arial,20\n\n[Events]\n" +
		"Format: Layer, Start, End, Style, Name, MarginL, MarginR, MarginV, Effect, Text\n" +
		"Dialogue: 0,0:00:00.10,0:00:00.30,Default,,0,0,0,,{\\b1}Hello\n" +
		"Dialogue: 0,0:00:00.50,0:00:00.70,Default,,0,0,0,,World\n"
)

// subtitleSource writes text under name and returns its path.
func subtitleSource(t *testing.T, dir, name, text string) string {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

// muxWithSubtitle muxes every track of an MP4 fixture and the subtitle file sub into dst.
func muxWithSubtitle(t *testing.T, sub, dst string, o Options) error {
	t.Helper()
	src := realFixture("bframes_aac.mp4")
	c, _, err := OpenMeta(context.Background(), src)
	if err != nil {
		t.Fatal(err)
	}
	var tracks []mkv.TrackInput
	for _, tr := range c.Tracks {
		tracks = append(tracks, mkv.TrackInput{SourcePath: src, TrackID: tr.ID})
	}
	tracks = append(tracks, mkv.TrackInput{SourcePath: sub, Language: "fre", Name: "Signs"})
	return Mux(context.Background(), mkv.MuxOptions{OutputPath: dst, Tracks: tracks}, o)
}

// TestMuxTakesASubtitleFileAsASource: an SRT, a WebVTT, and an ASS file under FlattenStyledSubs named as a track
// input land as a plain timed-text track with the cues MergeSubtitle carries from the same file.
func TestMuxTakesASubtitleFileAsASource(t *testing.T) {
	for name, tc := range map[string]struct {
		file, text string
		o          Options
	}{
		"srt": {"subs.srt", sourceSRT, Options{}},
		"vtt": {"subs.vtt", sourceVTT, Options{}},
		"ass": {"subs.ass", sourceASS, Options{FlattenStyledSubs: true}},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			sub := subtitleSource(t, dir, tc.file, tc.text)
			muxed, merged := filepath.Join(dir, "muxed.mp4"), filepath.Join(dir, "merged.mp4")
			if err := muxWithSubtitle(t, sub, muxed, tc.o); err != nil {
				t.Fatal(err)
			}
			c, _, err := OpenMeta(context.Background(), muxed)
			if err != nil {
				t.Fatal(err)
			}
			last := c.Tracks[len(c.Tracks)-1]
			if last.Type != mkv.SubtitleTrack || last.Language != "fre" || last.Name != "Signs" {
				t.Fatalf("last track %+v, want the French subtitle track named Signs", last)
			}
			var cues []string
			var subID uint64
			if err := WalkBlocks(context.Background(), muxed, func(wc *mkv.Container) error {
				subID = wc.Tracks[len(wc.Tracks)-1].ID
				return nil
			}, func(b mkv.Block) error {
				if b.TrackNumber == subID {
					cues = append(cues, string(b.Data))
				}
				return nil
			}); err != nil {
				t.Fatal(err)
			}
			if strings.Join(cues, "|") != "Hello|World" {
				t.Fatalf("cues %q, want Hello and World as plain text", cues)
			}
			// MergeSubtitle of the same file carries the same cues: one reading of the file serves both.
			if err := MergeSubtitle(context.Background(), realFixture("bframes_aac.mp4"), sub, merged, "fre", "Signs", tc.o); err != nil {
				t.Fatal(err)
			}
			var mergedCues []string
			if err := WalkBlocks(context.Background(), merged, func(wc *mkv.Container) error {
				subID = wc.Tracks[len(wc.Tracks)-1].ID
				return nil
			}, func(b mkv.Block) error {
				if b.TrackNumber == subID {
					mergedCues = append(mergedCues, string(b.Data))
				}
				return nil
			}); err != nil {
				t.Fatal(err)
			}
			if strings.Join(mergedCues, "|") != "Hello|World" {
				t.Fatalf("merge-subtitle cues %q", mergedCues)
			}
		})
	}
}

// TestMuxRefusesAStyledSubtitleWithoutFlatten: an ASS file is refused, with the option to set, and nothing is written.
func TestMuxRefusesAStyledSubtitleWithoutFlatten(t *testing.T) {
	dir := t.TempDir()
	dst := filepath.Join(dir, "out.mp4")
	err := muxWithSubtitle(t, subtitleSource(t, dir, "subs.ass", sourceASS), dst, Options{})
	if err == nil || !strings.Contains(err.Error(), "FlattenStyledSubs") {
		t.Fatalf("got %v, want a refusal naming FlattenStyledSubs", err)
	}
	if _, statErr := os.Stat(dst); !os.IsNotExist(statErr) {
		t.Fatal("a refused mux left an output")
	}
	merged := filepath.Join(dir, "merged.mp4")
	err = MergeSubtitle(context.Background(), realFixture("bframes_aac.mp4"), filepath.Join(dir, "subs.ass"), merged, "fre", "")
	if err == nil || !strings.Contains(err.Error(), "FlattenStyledSubs") {
		t.Fatalf("merge-subtitle: got %v, want a refusal naming FlattenStyledSubs", err)
	}
}

// TestMuxOfSubtitleFilesAloneIsRefused: an MP4 needs a media track; the refusal says where to go.
func TestMuxOfSubtitleFilesAloneIsRefused(t *testing.T) {
	dir := t.TempDir()
	err := Mux(context.Background(), mkv.MuxOptions{
		OutputPath: filepath.Join(dir, "out.mp4"),
		Tracks:     []mkv.TrackInput{{SourcePath: subtitleSource(t, dir, "subs.srt", sourceSRT)}},
	})
	if err == nil || !strings.Contains(err.Error(), "mux to MKV") {
		t.Fatalf("got %v, want a refusal that points to MKV", err)
	}
}

// TestAddTrackTakesASubtitleFile: AddTrack given an SRT file adds the track MergeSubtitle adds.
func TestAddTrackTakesASubtitleFile(t *testing.T) {
	dir := t.TempDir()
	sub := subtitleSource(t, dir, "subs.srt", sourceSRT)
	added, merged := filepath.Join(dir, "added.mp4"), filepath.Join(dir, "merged.mp4")
	src := realFixture("bframes_aac.mp4")
	if err := AddTrack(context.Background(), src, added, mkv.TrackInput{SourcePath: sub, Language: "fre", Name: "Signs"}); err != nil {
		t.Fatal(err)
	}
	if err := MergeSubtitle(context.Background(), src, sub, merged, "fre", "Signs"); err != nil {
		t.Fatal(err)
	}
	a, _ := os.ReadFile(added)
	b, _ := os.ReadFile(merged)
	if !bytes.Equal(a, b) {
		t.Fatal("add-track and merge-subtitle of the same file write different bytes")
	}
}
