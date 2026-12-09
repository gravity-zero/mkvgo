package subtitle

import (
	"bytes"
	"errors"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/gravity-zero/mkvgo/internal/costguard"
	"github.com/gravity-zero/mkvgo/mkv"
)

// vttFixture covers what a WebVTT file holds before and between its cues, with three blocks that are not cues.
const vttFixture = "WEBVTT - Test file\nKind: captions\n\n" +
	"STYLE\n::cue { color: yellow }\n\n" +
	"REGION\nid:fred width:40%\n\n" +
	"NOTE header comment\n\n" +
	"intro\n00:01.000 --> 00:02.500 line:0 position:20% align:start\n<v Roger>Hello <i>there</i>\n<c.yellow>second line</c> <00:01.500>karaoke\n\n" +
	"NOTE before the late cue\nover two lines\n\n" +
	"NOTE and a second one\n\n" +
	"01:00:05.000 --> 01:00:06.000\nLate\n\n" +
	"bad\n00:03.000 -> 00:04.000\nno arrow\n\n" +
	"00:03.000 --> 00:0x.000\nbroken end\n\n" +
	"00:05.000 --> 00:04.000\nends before it starts\n\n" +
	"00:00:03.500 --> 00:00:04.000\nEarly\n\n" +
	"100:00:00.000 --> 100:00:01.000\nHundred hours\n\n" +
	"NOTE after the last cue\n"

var vttFixtureWant = WebVTTFile{
	Header: "WEBVTT - Test file\nKind: captions\n\nSTYLE\n::cue { color: yellow }\n\nREGION\nid:fred width:40%\n\nNOTE header comment",
	Cues: []WebVTTCue{
		{ID: "intro", StartMs: 1000, EndMs: 2500, Settings: "line:0 position:20% align:start",
			Text: "<v Roger>Hello <i>there</i>\n<c.yellow>second line</c> <00:01.500>karaoke"},
		{StartMs: 3_605_000, EndMs: 3_606_000, Comments: "NOTE before the late cue\nover two lines\n\nNOTE and a second one", Text: "Late"},
		{StartMs: 3500, EndMs: 4000, Text: "Early"},
		{StartMs: 360_000_000, EndMs: 360_001_000, Text: "Hundred hours"},
	},
	Skipped: 3,
}

// TestParseWebVTTReaderFixture: the header, the cues with their ids, settings, comments and verbatim text, whatever
// the line ends and with or without a byte order mark.
func TestParseWebVTTReaderFixture(t *testing.T) {
	for name, src := range map[string]string{
		"LF":       vttFixture,
		"CRLF":     strings.ReplaceAll(vttFixture, "\n", "\r\n"),
		"CR":       strings.ReplaceAll(vttFixture, "\n", "\r"),
		"BOM CRLF": "\xef\xbb\xbf" + strings.ReplaceAll(vttFixture, "\n", "\r\n"),
	} {
		t.Run(name, func(t *testing.T) {
			f, err := ParseWebVTTReader(strings.NewReader(src))
			if err != nil {
				t.Fatal(err)
			}
			if f.Header != vttFixtureWant.Header {
				t.Errorf("Header = %q, want %q", f.Header, vttFixtureWant.Header)
			}
			if !reflect.DeepEqual(f.Cues, vttFixtureWant.Cues) {
				t.Errorf("Cues =\n%+v\nwant\n%+v", f.Cues, vttFixtureWant.Cues)
			}
			if f.Skipped != vttFixtureWant.Skipped {
				t.Errorf("Skipped = %d, want %d", f.Skipped, vttFixtureWant.Skipped)
			}
		})
	}
}

// TestParseWebVTTMatchesReader: ParseWebVTT reads a file as ParseWebVTTReader reads a reader.
func TestParseWebVTTMatchesReader(t *testing.T) {
	path := filepath.Join(t.TempDir(), "a.vtt")
	if err := os.WriteFile(path, []byte(vttFixture), 0o644); err != nil {
		t.Fatal(err)
	}
	fromFile, err := ParseWebVTT(path)
	if err != nil {
		t.Fatal(err)
	}
	fromReader, err := ParseWebVTTReader(strings.NewReader(vttFixture))
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(fromFile, fromReader) {
		t.Errorf("ParseWebVTT %+v, ParseWebVTTReader %+v", fromFile, fromReader)
	}
}

// TestParseWebVTTTimingRules: the timing line forms a cue takes and the ones it is skipped for.
func TestParseWebVTTTimingRules(t *testing.T) {
	cases := []struct {
		line       string
		start, end int64
		settings   string
		ok         bool
	}{
		{"00:01.000 --> 00:02.000", 1000, 2000, "", true},
		{"00:01.000-->00:02.000", 1000, 2000, "", true},
		{"00:00:01.000\t-->\t00:00:02.000\tsize:50%  align:end ", 1000, 2000, "size:50%  align:end", true},
		{"1:00:00.000 --> 1:00:00.001", 3_600_000, 3_600_001, "", true},
		{"00:01.000 --> 00:02.000 a-->b vertical:rl", 1000, 2000, "vertical:rl", true},
		{"60:00.000 --> 61:00.000", 0, 0, "", false},
		{"00:60.000 --> 00:61.000", 0, 0, "", false},
		{"00:01.00 --> 00:02.000", 0, 0, "", false},
		{"00:01.0000 --> 00:02.000", 0, 0, "", false},
		{"00:01,000 --> 00:02,000", 0, 0, "", false},
		{"00:02.000 --> 00:02.000", 0, 0, "", false},
		{"00:01.000 --> 00:02.000x", 0, 0, "", false},
		{"99999999999:00:00.000 --> 99999999999:00:01.000", 0, 0, "", false},
	}
	for _, c := range cases {
		f, err := ParseWebVTTReader(strings.NewReader("WEBVTT\n\n" + c.line + "\ntext\n\n00:10.000 --> 00:11.000\nanchor\n"))
		if err != nil {
			t.Fatalf("%q: %v", c.line, err)
		}
		got := len(f.Cues) == 2
		if got != c.ok {
			t.Errorf("%q: parsed %v, want %v (%+v)", c.line, got, c.ok, f.Cues)
			continue
		}
		if c.ok && (f.Cues[0].StartMs != c.start || f.Cues[0].EndMs != c.end || f.Cues[0].Settings != c.settings) {
			t.Errorf("%q: got %+v, want %d-%d %q", c.line, f.Cues[0], c.start, c.end, c.settings)
		}
	}
}

// TestParseWebVTTArrowLineStartsACue: a timing line inside a cue's text starts the next cue, as a blank line would.
func TestParseWebVTTArrowLineStartsACue(t *testing.T) {
	f, err := ParseWebVTTReader(strings.NewReader("WEBVTT\n00:01.000 --> 00:02.000\none\n00:03.000 --> 00:04.000\ntwo\n"))
	if err != nil {
		t.Fatal(err)
	}
	want := []WebVTTCue{{StartMs: 1000, EndMs: 2000, Text: "one"}, {StartMs: 3000, EndMs: 4000, Text: "two"}}
	if !reflect.DeepEqual(f.Cues, want) || f.Header != "WEBVTT" {
		t.Errorf("got %q %+v, want WEBVTT %+v", f.Header, f.Cues, want)
	}
}

// TestParseWebVTTRefusals: what is not a UTF-8 WebVTT file is refused, saying so; a header alone is an empty file;
// blocks of which none is a cue are ErrNoCues.
func TestParseWebVTTRefusals(t *testing.T) {
	for name, c := range map[string]struct {
		src  string
		is   error
		want string
	}{
		"empty":           {"", ErrNotWebVTT, "empty"},
		"not WebVTT":      {"1\n00:00:01,000 --> 00:00:02,000\nHi\n", ErrNotWebVTT, "WEBVTT"},
		"WEBVTT glued":    {"WEBVTTX\n\n00:01.000 --> 00:02.000\nHi\n", ErrNotWebVTT, "WEBVTT"},
		"UTF-16 LE":       {"\xff\xfeW\x00E\x00B\x00V\x00T\x00T\x00\n\x00", nil, "UTF-8"},
		"UTF-16 BE":       {"\xfe\xff\x00W\x00E\x00B\x00V\x00T\x00T\x00\n", nil, "UTF-8"},
		"no cue parses":   {"WEBVTT\n\n00:01.000 -> 00:02.000\nHi\n\n00:03 --> 00:04\nHo\n", ErrNoCues, "2 blocks"},
		"line over cap":   {"WEBVTT\n\n00:01.000 --> 00:02.000\n" + strings.Repeat("a", maxVTTLineBytes+1) + "\n", nil, "KiB"},
		"block over cap":  {"WEBVTT\n\n00:01.000 --> 00:02.000\n" + strings.Repeat(strings.Repeat("a", 1000)+"\n", maxVTTBlockBytes/1000+1), nil, "blank line"},
		"header over cap": {"WEBVTT\n\n" + strings.Repeat("NOTE "+strings.Repeat("a", 1000)+"\n\n", maxVTTHeaderBytes/1000+1), nil, "header"},
	} {
		t.Run(name, func(t *testing.T) {
			f, err := ParseWebVTTReader(strings.NewReader(c.src))
			if err == nil {
				t.Fatalf("parsed %+v, want an error", f)
			}
			if c.is != nil && !errors.Is(err, c.is) {
				t.Errorf("error %v is not %v", err, c.is)
			}
			if !strings.Contains(err.Error(), c.want) {
				t.Errorf("error %q does not say %q", err, c.want)
			}
		})
	}
	for name, src := range map[string]string{"header only": "WEBVTT\n", "header and NOTE": "\xef\xbb\xbfWEBVTT\tfile\r\n\r\nNOTE nothing yet\r\n"} {
		f, err := ParseWebVTTReader(strings.NewReader(src))
		if err != nil || len(f.Cues) != 0 || !strings.HasPrefix(f.Header, "WEBVTT") {
			t.Errorf("%s: %+v, %v; want a header and no cue", name, f, err)
		}
	}
}

// endless repeats unit forever: a source with no end, to show the parser stops on its caps.
type endless struct {
	unit string
	off  int
}

func (e *endless) Read(p []byte) (int, error) {
	for i := range p {
		p[i] = e.unit[e.off]
		e.off = (e.off + 1) % len(e.unit)
	}
	return len(p), nil
}

// TestParseWebVTTEndlessInputsStop: a line, a cue or a header with no end is refused at its cap, not read forever.
func TestParseWebVTTEndlessInputsStop(t *testing.T) {
	for name, r := range map[string]io.Reader{
		"line":     io.MultiReader(strings.NewReader("WEBVTT\n\n00:01.000 --> 00:02.000\n"), &endless{unit: "a"}),
		"cue":      io.MultiReader(strings.NewReader("WEBVTT\n\n00:01.000 --> 00:02.000\n"), &endless{unit: "text\n"}),
		"comments": io.MultiReader(strings.NewReader("WEBVTT\n\n00:01.000 --> 00:02.000\nx\n\n"), &endless{unit: "NOTE x\n\n"}),
		"header":   io.MultiReader(strings.NewReader("WEBVTT\n\n"), &endless{unit: "NOTE x\n\n"}),
	} {
		if _, err := ParseWebVTTReader(r); err == nil {
			t.Errorf("%s: an endless input parsed", name)
		}
	}
}

// TestWebVTTWriteRoundTrip: the cues WriteWebVTT writes from a parsed file read back with the same times, settings
// and text.
func TestWebVTTWriteRoundTrip(t *testing.T) {
	f, err := ParseWebVTTReader(strings.NewReader(vttFixture))
	if err != nil {
		t.Fatal(err)
	}
	cues := WebVTTToCues(f.Cues)
	var b bytes.Buffer
	if err := WriteWebVTT(&b, cues); err != nil {
		t.Fatal(err)
	}
	again, err := ParseWebVTTReader(&b)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(WebVTTToCues(again.Cues), cues) {
		t.Errorf("re-parsed %+v, want %+v", WebVTTToCues(again.Cues), cues)
	}
}

// TestWebVTTTrackAndBlocks: the track carries the header as its CodecPrivate; the blocks go out in time order,
// timed by the cue, with the settings, id and comments in BlockAddition 1 as WebVTTAddition reads them back.
func TestWebVTTTrackAndBlocks(t *testing.T) {
	f, err := ParseWebVTTReader(strings.NewReader(vttFixture))
	if err != nil {
		t.Fatal(err)
	}
	tr := f.Track()
	if tr.Type != mkv.SubtitleTrack || tr.Codec != "webvtt" || string(tr.CodecPrivate) != vttFixtureWant.Header {
		t.Errorf("Track() = %+v", tr)
	}
	blocks := f.Blocks(7)
	if len(blocks) != len(f.Cues) {
		t.Fatalf("%d blocks for %d cues", len(blocks), len(f.Cues))
	}
	order := []int{0, 2, 1, 3}
	for i, b := range blocks {
		c := f.Cues[order[i]]
		if b.TrackNumber != 7 || b.Timecode != c.StartMs || b.Duration != c.EndMs-c.StartMs || !b.Keyframe || string(b.Data) != c.Text {
			t.Errorf("block %d = %+v, want cue %+v", i, b, c)
		}
		settings, id := WebVTTAddition(b.Additions)
		if settings != c.Settings || id != c.ID {
			t.Errorf("block %d addition gives %q %q, want %q %q", i, settings, id, c.Settings, c.ID)
		}
		if (len(b.Additions) == 0) != (c.Settings == "" && c.ID == "" && c.Comments == "") {
			t.Errorf("block %d additions %+v for cue %+v", i, b.Additions, c)
		}
	}
	if got := string(blocks[2].Additions[0].Data); got != "\n\nNOTE before the late cue\nover two lines\n\nNOTE and a second one" {
		t.Errorf("comment addition = %q", got)
	}
	if got := string(blocks[0].Additions[0].Data); got != "line:0 position:20% align:start\nintro" {
		t.Errorf("settings and id addition = %q", got)
	}
}

// TestWebVTTBlocksKeepAdditionOneLine: a cue built by a caller with a line end in its settings or id still gives
// blocks WebVTTAddition reads back, the line cut where it ends.
func TestWebVTTBlocksKeepAdditionOneLine(t *testing.T) {
	f := &WebVTTFile{Header: "WEBVTT", Cues: []WebVTTCue{{ID: "a\nb", StartMs: 0, EndMs: 1, Settings: "line:1\r\nx", Text: "t"}}}
	b := f.Blocks(1)
	settings, id := WebVTTAddition(b[0].Additions)
	if settings != "line:1" || id != "a" {
		t.Errorf("addition gives %q %q, want line:1 a", settings, id)
	}
}

// TestParseWebVTTCostsGrowLinearly: a header of many NOTE blocks, or many cues, is read in one pass, not copied whole
// for each block it gains.
func TestParseWebVTTCostsGrowLinearly(t *testing.T) {
	for _, c := range []struct {
		name, unit string
		n          int // 4n units stay within the caps
	}{{"header NOTE blocks", "NOTE\n\n", 40_000}, {"cues", "00:01.000 --> 00:02.000\nx\n\n", 100_000}} {
		t.Run(c.name, func(t *testing.T) {
			costguard.Linear(t, c.n, func(n int) time.Duration {
				src := "WEBVTT\n\n" + strings.Repeat(c.unit, n)
				start := time.Now()
				if _, err := ParseWebVTTReader(strings.NewReader(src)); err != nil {
					t.Fatal(err)
				}
				return costguard.Since(start)
			})
		})
	}
}
