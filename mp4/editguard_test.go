package mp4

import (
	"bytes"
	"context"
	"encoding/binary"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gravity-zero/mkvgo/mkv"
)

// cutTable returns an MP4 whose moov is ahead of its media, with the last bytes of the media missing and the mdat
// closed over what is left: its tables point past the end of the file.
func cutTable(t *testing.T) []byte {
	t.Helper()
	data, err := os.ReadFile(editShiftFixture(t, true))
	if err != nil {
		t.Fatal(err)
	}
	lay, err := scanTopLevelLayout(memFile{bytes.NewReader(data)})
	if err != nil {
		t.Fatal(err)
	}
	m := lay.mdats[len(lay.mdats)-1]
	if m[2] != lay.fileSize || lay.moovOff > m[0] {
		t.Fatal("the fixture's mdat is not its last box")
	}
	data = data[:len(data)-3]
	binary.BigEndian.PutUint32(data[m[0]:], uint32(m[2]-m[0]-3))
	return data
}

// TestInPlaceRefusesTablesPastTheEnd: what an in-place edit appends would sit where a cut file's tables look for the
// missing samples, and be read as media.
func TestInPlaceRefusesTablesPastTheEnd(t *testing.T) {
	data := cutTable(t)
	for name, op := range map[string]func(path string) error{
		"retime": func(path string) error {
			return RetimeTracks(context.Background(), path, map[uint64]int64{2: 500_000_000})
		},
		"edit": func(path string) error {
			return EditInPlace(context.Background(), path, func(c *mkv.Container) { c.Info.Title = "x" })
		},
	} {
		path := filepath.Join(t.TempDir(), "cut.mp4")
		if err := os.WriteFile(path, data, 0o644); err != nil {
			t.Fatal(err)
		}
		if err := op(path); err == nil || !strings.Contains(err.Error(), "past its end") {
			t.Errorf("%s: %v, want a refusal", name, err)
		}
		if now, err := os.ReadFile(path); err != nil || !bytes.Equal(now, data) {
			t.Errorf("%s: the refused file changed (%v)", name, err)
		}
	}
}

// TestEditChaptersWithoutMediaTrack: with no audio or video track to reference it, a chapter track would show up as a
// subtitle track; the chapters are stored in the chapter list alone.
func TestEditChaptersWithoutMediaTrack(t *testing.T) {
	path := editFixture(t)
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, h := range []string{"vide", "soun"} {
		data = bytes.ReplaceAll(data, []byte("\x00\x00\x00\x00"+h+"\x00"), []byte("\x00\x00\x00\x00text\x00"))
	}
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
	before := mustMeta(t, path)
	if err := EditInPlace(context.Background(), path, func(c *mkv.Container) { c.Chapters = []mkv.Chapter{{Title: "one"}, {Title: "two", StartMs: 40}} }); err != nil {
		t.Fatal(err)
	}
	after := mustMeta(t, path)
	if len(after.Tracks) != len(before.Tracks) || len(after.Chapters) != 2 {
		t.Fatalf("%d tracks and %d chapters after the edit, want %d and 2", len(after.Tracks), len(after.Chapters), len(before.Tracks))
	}
}

// TestRoundTicksRange: a shift of days at a fine timescale is past what 64 bits hold on the way.
func TestRoundTicksRange(t *testing.T) {
	for _, c := range []struct {
		ns   int64
		ts   uint32
		want int64
	}{
		{1_500_000, 1000, 2}, {-1_500_000, 1000, -2}, {1_400_000, 1000, 1}, {0, 1000, 0},
		{200_000 * 1_000_000_000, 90_000, 200_000 * 90_000}, {-200_000 * 1_000_000_000, 90_000, -200_000 * 90_000},
	} {
		if got := roundTicks(c.ns, c.ts); got != c.want {
			t.Errorf("roundTicks(%d, %d) = %d, want %d", c.ns, c.ts, got, c.want)
		}
	}
}

// TestRetimeRefusesShiftBelowATick: a shift the movie timescale rounds to nothing is refused, not reported done.
func TestRetimeRefusesShiftBelowATick(t *testing.T) {
	path := editShiftFixture(t, false)
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := RetimeTracks(context.Background(), path, map[uint64]int64{2: 1000}); err == nil {
		t.Error("a 1000 ns shift was reported done")
	}
	if now, err := os.ReadFile(path); err != nil || !bytes.Equal(now, data) {
		t.Errorf("the refused file changed (%v)", err)
	}
}

// TestTrackCountSameForEveryRead: a media track another one references as its chapters keeps its place when its sample
// table is damaged, which a head-only read does not see: track numbers name the same track in both.
func TestTrackCountSameForEveryRead(t *testing.T) {
	data := sampleMP4(t)
	boxes, err := iterBoxes(data)
	if err != nil {
		t.Fatal(err)
	}
	var out []byte
	for _, b := range boxes {
		p := b.payload
		if b.typ == "moov" {
			kids, err := iterBoxes(p)
			if err != nil {
				t.Fatal(err)
			}
			p = nil
			for _, k := range kids {
				kp := k.payload
				if id, _ := trakID(kp); k.typ == "trak" && id == 1 {
					kp = bytes.Replace(kp, []byte("stsc"), []byte("free"), 1)
				} else if k.typ == "trak" {
					if kp, err = patchTrakChapRef(kp, nil, true, 1); err != nil {
						t.Fatal(err)
					}
				}
				p = append(p, box(k.typ, kp)...)
			}
		}
		out = append(out, box(b.typ, p)...)
	}
	var n [2]int
	for i, mode := range []sampleMode{sampleNone, sampleFull} {
		mv, err := parseMP4Limit(bytes.NewReader(out), int64(len(out)), mode, DefaultMaxMoovBytes)
		if err != nil {
			t.Fatal(err)
		}
		n[i] = len(mv.tracks)
	}
	if n[0] != 2 || n[1] != 2 {
		t.Fatalf("%d tracks read head-only, %d with the samples, want 2 and 2", n[0], n[1])
	}
}

// TestSameChapterMarksUntitled: removing chapters without a title, which no list stores, is still a change.
func TestSameChapterMarksUntitled(t *testing.T) {
	if sameChapterMarks([]mkv.Chapter{{StartMs: 0}}, nil) {
		t.Error("removing an untitled chapter reads as no change")
	}
	if !sameChapterMarks(nil, []mkv.Chapter{}) {
		t.Error("no chapters before and after reads as a change")
	}
}
