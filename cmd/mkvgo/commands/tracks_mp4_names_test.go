package commands_test

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gravity-zero/mkvgo/cmd/mkvgo/commands"
	matroska "github.com/gravity-zero/mkvgo/mkv"
	"github.com/gravity-zero/mkvgo/mp4"
)

// TestTracksOfAnMP4NamesAsOfAMatroska: tracks and probe list an MP4 track that states no language as und and its
// timed text as mov_text, the name a prober gives it, not as srt.
func TestTracksOfAnMP4NamesAsOfAMatroska(t *testing.T) {
	plain := filepath.Join("..", "..", "..", "internal", "testdata", "bframes_aac.mp4")
	subs := filepath.Join(t.TempDir(), "subs.mp4")
	if err := mp4.RemuxToMP4(context.Background(), filepath.Join("..", "..", "..", "internal", "testdata", "sample_subs.mkv"), subs); err != nil {
		t.Fatal(err)
	}
	for name, list := range map[string]func(string){"tracks": commands.CmdTracks, "probe": commands.CmdProbe} {
		if out := capture(t, func() { list(plain) }); !strings.Contains(out, "lang=und") || strings.Contains(out, "lang=  ") {
			t.Errorf("%s of an MP4 that states no language: want lang=und on its tracks:\n%s", name, out)
		}
		if out := capture(t, func() { list(subs) }); !strings.Contains(out, "  mov_text ") || strings.Contains(out, "  srt ") {
			t.Errorf("%s of an MP4 holding timed text: want it named mov_text, not srt:\n%s", name, out)
		}
	}
}

// TestTracksTextGivesTheLanguageItsJSONResolves: a Matroska track that stores no Language element is English by the
// format's default, and one that stores a BCP 47 tag goes by it; the text listings say what the JSON resolves.
func TestTracksTextGivesTheLanguageItsJSONResolves(t *testing.T) {
	path := writeMKV(t, &matroska.Container{Info: matroska.SegmentInfo{TimecodeScale: 1_000_000}, Tracks: []matroska.Track{
		{ID: 1, Type: matroska.AudioTrack, Codec: "aac", SampleRate: ptrF64(48000), Channels: ptrU8(2)},
		{ID: 2, Type: matroska.AudioTrack, Codec: "aac", SampleRate: ptrF64(48000), Channels: ptrU8(2), Language: "fre", LanguageBCP47: "fr-CA"},
	}})
	commands.JsonOutput = true
	var resolved []struct {
		Language string `json:"resolved_language"`
	}
	err := json.Unmarshal([]byte(capture(t, func() { commands.CmdTracks(path) })), &resolved)
	commands.JsonOutput = false
	if err != nil || len(resolved) != 2 || resolved[0].Language != "eng" {
		t.Fatalf("tracks -json: %v, resolved %v, want eng first", err, resolved)
	}
	for name, list := range map[string]func(string){"tracks": commands.CmdTracks, "probe": commands.CmdProbe} {
		out := capture(t, func() { list(path) })
		for _, tr := range resolved {
			if !strings.Contains(out, "lang="+tr.Language+" ") {
				t.Errorf("%s: want lang=%s, the language its JSON resolves:\n%s", name, tr.Language, out)
			}
		}
		if strings.Contains(out, "lang=und") {
			t.Errorf("%s lists a Matroska track as und:\n%s", name, out)
		}
	}
}
