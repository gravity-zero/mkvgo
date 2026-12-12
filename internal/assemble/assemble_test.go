package assemble

import (
	"context"
	"errors"
	"io"
	"strings"
	"testing"

	"github.com/gravity-zero/mkvgo/mkv"
)

func timed(track uint64, tcs ...int64) []mkv.Block {
	out := make([]mkv.Block, len(tcs))
	for i, tc := range tcs {
		out[i] = mkv.Block{TrackNumber: track, Timecode: tc}
	}
	return out
}

func drain(t *testing.T, m *Merged) [][2]int64 {
	t.Helper()
	var got [][2]int64
	for {
		b, err := m.Next()
		if err == io.EOF {
			return got
		}
		if err != nil {
			t.Fatal(err)
		}
		got = append(got, [2]int64{int64(b.TrackNumber), b.Timecode})
	}
}

// TestMergeOrder: the block timed first comes first, the earlier input on a tie, and an input keeps its own order
// where its times step back.
func TestMergeOrder(t *testing.T) {
	m, err := Merge([]Input{
		{Source: Blocks(timed(1, 0, 80, 40, 120)), Remap: map[uint64]uint64{1: 10}},
		{Source: Blocks(timed(1, 0, 40, 100)), Remap: map[uint64]uint64{1: 20}},
	})
	if err != nil {
		t.Fatal(err)
	}
	want := [][2]int64{{10, 0}, {20, 0}, {20, 40}, {10, 80}, {10, 40}, {20, 100}, {10, 120}}
	got := drain(t, m)
	if len(got) != len(want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("got %v, want %v", got, want)
		}
	}
}

// TestMergePassesOverTracksNotTaken: a block of a track outside the remap never reaches the stream.
func TestMergePassesOverTracksNotTaken(t *testing.T) {
	blocks := append(timed(1, 0, 10), timed(2, 5, 15)...)
	m, err := Merge([]Input{{Source: Blocks(blocks), Remap: map[uint64]uint64{2: 7}}})
	if err != nil {
		t.Fatal(err)
	}
	got := drain(t, m)
	if len(got) != 2 || got[0] != [2]int64{7, 5} || got[1] != [2]int64{7, 15} {
		t.Fatalf("got %v, want track 2's blocks as 7", got)
	}
}

type failing struct{ err error }

func (f failing) Next() (mkv.Block, error) { return mkv.Block{}, f.err }
func (failing) Close() error               { return nil }

// TestMergeReturnsASourcesError: a source that fails stops the stream with its error, at the first read or later.
func TestMergeReturnsASourcesError(t *testing.T) {
	boom := errors.New("boom")
	if _, err := Merge([]Input{{Source: failing{boom}}}); !errors.Is(err, boom) {
		t.Fatalf("got %v, want the source's error", err)
	}
}

// TestParseTextTellsTheFormatByContent: an ASS script is told by its sections, SRT by its cues, under any extension.
func TestParseTextTellsTheFormatByContent(t *testing.T) {
	ass := "\xef\xbb\xbf[Script Info]\n\n[Events]\nFormat: Layer, Start, End, Style, Name, MarginL, MarginR, MarginV, Effect, Text\n" +
		"Dialogue: 0,0:00:01.00,0:00:02.00,Default,,0,0,0,,Hi\n"
	sub, err := ParseText([]byte(ass), "x.srt")
	if err != nil || sub.Track.Codec != "ass" || len(sub.Blocks) != 1 || string(sub.Blocks[0].Data) != "0,0,Default,,0,0,0,,Hi" {
		t.Fatalf("an ASS script under .srt: %+v, %v", sub, err)
	}
	if sub, err = ParseText([]byte(ass), "x.SSA"); err != nil || sub.Track.Codec != "ssa" {
		t.Fatalf("under .ssa: %+v, %v", sub, err)
	}
	sub, err = ParseText([]byte("1\n00:00:01,000 --> 00:00:02,500\nHi\n"), "x.ass")
	if err != nil || sub.Track.Codec != "srt" || sub.Blocks[0].Timecode != 1000 || sub.Blocks[0].Duration != 1500 || sub.EndMs() != 2500 {
		t.Fatalf("SRT under .ass: %+v, %v", sub, err)
	}
	if _, err = ParseText([]byte("plain text\n"), "x.srt"); !errors.Is(err, ErrNotSubtitle) {
		t.Fatalf("plain text: got %v, want ErrNotSubtitle", err)
	}
	if _, err = ParseText([]byte(strings.Repeat("x", 200<<10)), "x.srt"); !errors.Is(err, ErrNotSubtitle) {
		t.Fatalf("one line too long to hold a cue: got %v, want ErrNotSubtitle", err)
	}
}

type endless struct{}

func (endless) Read(p []byte) (int, error) {
	for i := range p {
		p[i] = 'x'
	}
	return len(p), nil
}
func (endless) Seek(int64, int) (int64, error) { return 0, nil }
func (endless) Close() error                   { return nil }

// TestReadTextRefusesAFilePastTheCap: a subtitle file past the cap is refused, with the way out, not read on.
func TestReadTextRefusesAFilePastTheCap(t *testing.T) {
	fs := &mkv.FS{Open: func(string) (mkv.ReadSeekCloser, error) { return endless{}, nil }}
	_, err := ReadText(context.Background(), fs, "huge.srt")
	if err == nil || !strings.Contains(err.Error(), "64 MiB") || !strings.Contains(err.Error(), "split it into several files") {
		t.Fatalf("got %v, want the cap's refusal", err)
	}
}

// TestReadTextRefusesUTF16: a subtitle file saved as UTF-16 is refused by its encoding, with what to do, in place
// of an empty reading.
func TestReadTextRefusesUTF16(t *testing.T) {
	for name, bom := range map[string]string{"little-endian": "\xff\xfe", "big-endian": "\xfe\xff"} {
		mem := mkv.NewMemFS()
		mem.Put("/subs.srt", []byte(bom+"1\x00\n\x00"))
		_, err := ReadText(context.Background(), mem.FS(), "/subs.srt")
		if err == nil || !strings.Contains(err.Error(), "UTF-16") || !strings.Contains(err.Error(), "UTF-8") {
			t.Fatalf("%s: got %v, want a refusal that says to convert the file to UTF-8", name, err)
		}
	}
}
