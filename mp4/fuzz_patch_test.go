package mp4

import (
	"bytes"
	"context"
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/gravity-zero/mkvgo/mkv"
)

// patchSeedsMP4 are small files with what a moov rewrite touches: edit lists, a chapter track, 64-bit offsets.
func patchSeedsMP4(f *testing.F) [][]byte {
	f.Helper()
	seeds := [][]byte{sampleMP4(f)}
	for _, name := range []string{"offset_ts48k.mp4", "negative_cts.mp4", "fps30.mp4"} {
		data, err := os.ReadFile("../internal/testdata/" + name)
		if err != nil {
			f.Fatal(err)
		}
		seeds = append(seeds, data)
	}
	path := filepath.Join(f.TempDir(), "chapters.mp4")
	if err := os.WriteFile(path, seeds[0], 0o644); err != nil {
		f.Fatal(err)
	}
	if err := EditInPlace(context.Background(), path, func(c *mkv.Container) { c.Chapters = []mkv.Chapter{{Title: "A"}, {Title: "B", StartMs: 40}} }); err != nil {
		f.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		f.Fatal(err)
	}
	return append(seeds, data)
}

// storedSample is a sample as its file holds it: its composition time, edit list not applied, and where its bytes are.
type storedSample struct {
	ticks, durMs, offset int64
	size                 uint32
	sync                 bool
}

// storedSamples reads every track's samples, false when the file does not parse.
func storedSamples(data []byte) ([][]storedSample, *movie, bool) {
	mv, err := parseMP4Limit(bytes.NewReader(data), int64(len(data)), sampleFull, DefaultMaxMoovBytes)
	if err != nil {
		return nil, nil, false
	}
	out := make([][]storedSample, len(mv.tracks))
	for i := range mv.tracks {
		for _, s := range mv.tracks[i].samples {
			out[i] = append(out[i], storedSample{ticks: s.ctsTicks, durMs: s.durMs, offset: s.offset, size: s.size, sync: s.sync})
		}
	}
	return out, mv, true
}

// liveMedia fails the test when a byte of the samples, held before the patch, changed or left the file's mdat boxes.
func liveMedia(t *testing.T, before, after []byte, samples [][]storedSample) {
	t.Helper()
	was, err := scanTopLevelLayout(memFile{bytes.NewReader(before)})
	if err != nil {
		t.Fatalf("patched a file whose layout does not scan: %v", err)
	}
	now, err := scanTopLevelLayout(memFile{bytes.NewReader(after)})
	if err != nil {
		t.Fatalf("the patched file's layout no longer scans: %v", err)
	}
	if len(now.strayMoovs) > 0 {
		t.Fatalf("%d moov boxes beside the live one", len(now.strayMoovs))
	}
	in := func(lay *topLayout, off, end int64) bool {
		for _, m := range lay.mdats {
			if off >= m[1] && end <= m[2] {
				return true
			}
		}
		return false
	}
	for ti, tr := range samples {
		for i, s := range tr {
			end := s.offset + int64(s.size)
			if s.offset < 0 || end > int64(len(before)) || !in(was, s.offset, end) {
				continue // not media to begin with
			}
			if !in(now, s.offset, end) {
				t.Fatalf("track %d sample %d is no longer in an mdat", ti+1, i)
			}
			if !bytes.Equal(before[s.offset:end], after[s.offset:end]) {
				t.Fatalf("track %d sample %d changed", ti+1, i)
			}
		}
	}
}

// memFile is a read-only file over a byte slice, for the layout scan.
type memFile struct{ *bytes.Reader }

func (memFile) Write([]byte) (int, error) { return 0, io.ErrClosedPipe }
func (memFile) Close() error              { return nil }

// FuzzMP4EditInPlace pins the in-place contract: the edit is refused with the file as it was, or it lands and the file
// opens with the new title and chapters, and every sample it had at the same time.
func FuzzMP4EditInPlace(f *testing.F) {
	for _, s := range patchSeedsMP4(f) {
		f.Add(s, true, uint8(0))
		f.Add(s, false, uint8(1))
		f.Add(s, true, uint8(2))
	}
	f.Fuzz(func(t *testing.T, data []byte, retitle bool, chapters uint8) {
		path := filepath.Join(t.TempDir(), "f.mp4")
		if err := os.WriteFile(path, data, 0o644); err != nil {
			t.Fatal(err)
		}
		before, mv, parsed := storedSamples(data)
		err := EditInPlace(context.Background(), path, func(c *mkv.Container) {
			if retitle {
				c.Info.Title = "a new title"
			}
			switch chapters % 3 {
			case 1:
				c.Chapters = []mkv.Chapter{{Title: "one"}, {Title: "two", StartMs: 40}}
			case 2:
				c.Chapters = nil
			}
		})
		now, rerr := os.ReadFile(path)
		if rerr != nil {
			t.Fatal(rerr)
		}
		if err != nil {
			if !bytes.Equal(data, now) {
				t.Fatalf("refused (%v) but the file changed", err)
			}
			return
		}
		if bytes.Equal(data, now) || !parsed {
			return
		}
		after, mvAfter, ok := storedSamples(now)
		if !ok {
			t.Fatal("the edited file no longer parses")
		}
		if retitle && mvAfter.title != "a new title" {
			t.Fatalf("title %q after the edit", mvAfter.title)
		}
		c, _, err := OpenMeta(context.Background(), path)
		if err != nil {
			t.Fatalf("the edited file no longer opens: %v", err)
		}
		if n := int(chapters % 3); n > 0 && len(c.Chapters) != []int{0, 2, 0}[n] {
			t.Fatalf("%d chapters after edit %d", len(c.Chapters), n)
		}
		if len(after) != len(before) || len(mvAfter.dropped) != len(mv.dropped) {
			t.Fatalf("%d tracks and %d dropped after the edit, had %d and %d", len(after), len(mvAfter.dropped), len(before), len(mv.dropped))
		}
		for ti := range before {
			sameSamples(t, ti, before[ti], after[ti])
			if a, b := mvAfter.tracks[ti], mv.tracks[ti]; a.editShiftMs != b.editShiftMs || a.codecDelayNs != b.codecDelayNs {
				t.Fatalf("track %d: edit list moved it from %d ms to %d ms", ti+1, b.editShiftMs, a.editShiftMs)
			}
		}
		liveMedia(t, data, now, before)
	})
}

// sameSamples fails the test unless got is want.
func sameSamples(t *testing.T, ti int, want, got []storedSample) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("track %d: %d samples, had %d", ti+1, len(got), len(want))
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("track %d sample %d: %+v, want %+v", ti+1, i, got[i], want[i])
		}
	}
}

// FuzzMP4RetimeInPlace pins the in-place contract: the retime is refused with the file as it was, or every sample of
// the shifted track is presented that much later and nothing else moves.
func FuzzMP4RetimeInPlace(f *testing.F) {
	for _, s := range patchSeedsMP4(f) {
		f.Add(s, uint8(1), int32(500))
		f.Add(s, uint8(2), int32(-20))
	}
	f.Fuzz(func(t *testing.T, data []byte, track uint8, shiftMs int32) {
		path := filepath.Join(t.TempDir(), "f.mp4")
		if err := os.WriteFile(path, data, 0o644); err != nil {
			t.Fatal(err)
		}
		before, mv, parsed := storedSamples(data)
		err := RetimeTracks(context.Background(), path, map[uint64]int64{uint64(track): int64(shiftMs) * 1_000_000})
		now, rerr := os.ReadFile(path)
		if rerr != nil {
			t.Fatal(rerr)
		}
		if err != nil {
			if !bytes.Equal(data, now) {
				t.Fatalf("refused (%v) but the file changed", err)
			}
			return
		}
		if !parsed {
			return
		}
		after, mvAfter, ok := storedSamples(now)
		if !ok {
			t.Fatal("the retimed file no longer parses")
		}
		if len(after) != len(before) {
			t.Fatalf("%d tracks after the retime, had %d", len(after), len(before))
		}
		liveMedia(t, data, now, before)
		moov, err := readMoovLimit(bytes.NewReader(data), int64(len(data)), DefaultMaxMoovBytes)
		if err != nil {
			t.Fatal(err)
		}
		boxes, err := iterBoxes(moov)
		if err != nil {
			t.Fatal(err)
		}
		mvhd, _ := findMemBox(boxes, "mvhd")
		ts, _ := parseMovieHeader(mvhd.payload)
		slack := 1000/int64(ts) + 2 // a tick of the movie timescale, and the rounding to the millisecond
		for ti := range before {
			sameSamples(t, ti, before[ti], after[ti])
			a, b, want, off := mvAfter.tracks[ti], mv.tracks[ti], int64(0), int64(0)
			if ti+1 == int(track) {
				want, off = int64(shiftMs), slack
			}
			if d := a.editShiftMs - b.editShiftMs - want; d < -off || d > off || a.codecDelayNs != b.codecDelayNs {
				t.Fatalf("track %d went from %d ms to %d ms, want a shift of %d ms", ti+1, b.editShiftMs, a.editShiftMs, want)
			}
		}
	})
}
