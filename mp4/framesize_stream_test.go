package mp4

import (
	"bytes"
	"context"
	"encoding/binary"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/gravity-zero/mkvgo/internal/codec/flac"
)

// flacFrame4096 opens on a frame header stating blocks of 4096 samples, each its own size when variable.
func flacFrame4096(number int, variable bool) []byte {
	h := []byte{0xFF, 0xF8, 0xC0, 0x18, byte(number % 128)}
	if variable {
		h[1] = 0xF9
	}
	return append(h, flac.CRC8(h), 1, 2, 3)
}

// flacOpenConfig is a STREAMINFO whose block sizes differ: the configuration states no frame size.
var flacOpenConfig = append([]byte("fLaC"), append([]byte{0x80, 0, 0, 34, 0x00, 0x10, 0x10, 0x00, 0, 0, 0, 0, 0, 0, 0x0B, 0xB8, 0x02, 0xF0, 0, 0, 0, 0}, make([]byte, 16)...)...)

// An Opus packet and a FLAC frame of a fixed-size stream state their own length: the full pass, PlanHLS and a growing
// plan time them on it, where two millisecond timecodes measure another.
func TestOpusAndFLACFramesStateTheirSize(t *testing.T) {
	at := func(samples int) func(int) int64 {
		return func(block int) int64 { return (int64(block)*int64(samples)*1000 + 24000) / 48000 }
	}
	for _, tc := range []struct {
		name  string
		audio lacedAudio
		want  int64
		size  int64
	}{
		{"opus 2.5 ms", lacedAudio{codec: "opus", private: opusTestHead, perLace: 3, blockPts: at(3 * 120),
			frame: func(b, i int) []byte { return []byte{0xE4, byte(b), byte(i)} }}, gridOwn, 120},
		{"flac 4096", lacedAudio{codec: "flac", private: flacOpenConfig, perLace: 2, blockPts: at(2 * 4096),
			frame: func(b, i int) []byte { return flacFrame4096(2*b+i, false) }}, gridOwn, 4096},
		{"flac varying under a fixed strategy bit", lacedAudio{codec: "flac", private: flacOpenConfig, perLace: 2, blockPts: at(4096 + 1152),
			frame: func(b, i int) []byte {
				h := []byte{0xFF, 0xF8, 0xC0, 0x18, byte(b % 128)}
				if i == 1 {
					h[2] = 0x30 // 1152
				}
				return append(h, flac.CRC8(h), 1, 2, 3)
			}}, gridOwn, (4096 + 1152) / 2},
		{"flac variable", lacedAudio{codec: "flac", private: flacOpenConfig, perLace: 2, blockPts: at(2 * 4096),
			frame: func(b, i int) []byte { return flacFrame4096(2*b+i, true) }}, gridOwn, 4096},
	} {
		t.Run(tc.name, func(t *testing.T) {
			src, frames := buildLacedAudioFixture(t, tc.audio, 20_000, 0)
			if grid := assertGrowingMatchesPlanHLS(t, src); grid != tc.want {
				t.Errorf("gridTS = %d, want %d", grid, tc.want)
			}
			out := filepath.Join(t.TempDir(), "hls")
			if err := RemuxToHLS(context.Background(), src, out, Options{SegmentMs: 2000}); err != nil {
				t.Fatal(err)
			}
			full, err := os.ReadFile(filepath.Join(out, "init_a1.mp4"))
			if err != nil {
				t.Fatal(err)
			}
			plan, err := PlanHLS(context.Background(), src, Options{SegmentMs: 2000})
			if err != nil {
				t.Fatal(err)
			}
			init, _, err := plan.Resource(context.Background(), "init_a1.mp4")
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(init, full) {
				t.Error("the plan's init differs from the full pass's")
			}
			if got, want := mdhdDuration(t, full), int64(frames)*tc.size; max(got-want, want-got) > 49 { // a FLAC block is placed to the millisecond
				t.Errorf("duration %d ticks, want %d (%d frames of %d)", got, want, frames, tc.size)
			}
			assertNoDriftBothModes(t, src, 2000)
		})
	}
}

// opusTestHead is an OpusHead of two channels.
var opusTestHead = []byte{'O', 'p', 'u', 's', 'H', 'e', 'a', 'd', 1, 2, 0, 0, 0x80, 0xBB, 0, 0, 0, 0, 0}

// flacFrameOf is a header-only FLAC frame of a variable-size stream, 20 bytes long.
func flacFrameOf(first, size int) []byte {
	n := []byte{byte(first)}
	switch {
	case first >= 0x10000:
		n = []byte{0xF0 | byte(first>>18), 0x80 | byte(first>>12&63), 0x80 | byte(first>>6&63), 0x80 | byte(first&63)}
	case first >= 0x800:
		n = []byte{0xE0 | byte(first>>12), 0x80 | byte(first>>6&63), 0x80 | byte(first&63)}
	case first >= 0x80:
		n = []byte{0xC0 | byte(first>>6), 0x80 | byte(first&63)}
	}
	h := append([]byte{0xFF, 0xF9, 0x70, 0x18}, n...)
	h = append(h, byte((size-1)>>8), byte(size-1))
	h = append(h, flac.CRC8(h))
	return append(h, make([]byte, 20-len(h))...)
}

// Laced frames that state each its own length last exactly that in every output, the block's millisecond timecode
// placing only the block: RFC 9559 10.3.5 (a lace's frames are contiguous), Opus in ISOBMFF 4.3.4, FLAC in ISOBMFF 3.3.4.
func TestLacedFramesLastWhatTheyState(t *testing.T) {
	ms := func(samples int64) int64 { return (samples*1000 + 24000) / 48000 }
	opusLens := []int64{960, 480, 120, 2880, 240, 960, 1920, 480} // 8040 samples a block, 167.5 ms
	opusTOC := map[int64]byte{120: 0xE4, 240: 0xEC, 480: 0xF4, 960: 0xFC, 1920: 0x10, 2880: 0x18}
	flacLens := []int64{4096, 1152, 1000, 2304}
	sum := func(l []int64) (n int64) {
		for _, v := range l {
			n += v
		}
		return n
	}
	for name, tc := range map[string]struct {
		audio lacedAudio
		lens  []int64
		gap   int64 // samples the source leaves out after its tenth block
		slack int64 // what the clock may move a block by: nothing when every length is a multiple of 2.5 ms
	}{
		"opus":                      {audio: lacedAudio{codec: "opus", frame: func(b, i int) []byte { return []byte{opusTOC[opusLens[i]], byte(b), byte(i)} }}, lens: opusLens},
		"opus declared at 44.1 kHz": {audio: lacedAudio{codec: "opus", rate: 44100, frame: func(b, i int) []byte { return []byte{opusTOC[opusLens[i]], byte(b), byte(i)} }}, lens: opusLens},
		"opus with a gap":           {audio: lacedAudio{codec: "opus", frame: func(b, i int) []byte { return []byte{opusTOC[opusLens[i]], byte(b), byte(i)} }}, lens: opusLens, gap: 4800},
		"flac": {audio: lacedAudio{codec: "flac", private: flacOpenConfig, frame: func(b, i int) []byte {
			return flacFrameOf(b*int(sum(flacLens))+int(sum(flacLens[:i])), int(flacLens[i]))
		}}, lens: flacLens, slack: 49},
	} {
		t.Run(name, func(t *testing.T) {
			if tc.audio.codec == "opus" {
				tc.audio.private = opusTestHead
			}
			start := func(b int) int64 {
				if b >= 10 {
					return int64(b)*sum(tc.lens) + tc.gap
				}
				return int64(b) * sum(tc.lens)
			}
			tc.audio.perLace = len(tc.lens)
			tc.audio.blockPts = func(b int) int64 { return ms(start(b)) }
			src, frames := buildLacedAudioFixture(t, tc.audio, 20_000, 0)
			if grid := assertGrowingMatchesPlanHLS(t, src); grid != gridOwn {
				t.Errorf("gridTS = %d, want gridOwn", grid)
			}
			for mode, got := range lacedOutputs(t, src) {
				if len(got) != frames {
					t.Fatalf("%s: %d samples, want %d", mode, len(got), frames)
				}
				for x, s := range got {
					b, i := x/len(tc.lens), x%len(tc.lens)
					want := start(b) + sum(tc.lens[:i])
					if d := s[0] - want; max(d, -d) > tc.slack {
						t.Fatalf("%s: block %d frame %d decodes at %d, want %d", mode, b, i, s[0], want)
					}
					if i < len(tc.lens)-1 && s[1] != tc.lens[i] {
						t.Fatalf("%s: block %d frame %d lasts %d, want %d", mode, b, i, s[1], tc.lens[i])
					}
				}
			}
		})
	}
}

// lacedOutputs is the decode time and duration of every audio sample of src in the MP4, the full HLS pass and the plan,
// the last two checked byte for byte against each other.
func lacedOutputs(t *testing.T, src string) map[string][][2]int64 {
	t.Helper()
	ctx := context.Background()
	dir := t.TempDir()
	if err := RemuxToMP4(ctx, src, filepath.Join(dir, "o.mp4")); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(filepath.Join(dir, "o.mp4"))
	if err != nil {
		t.Fatal(err)
	}
	out := map[string][][2]int64{}
	at := int64(0)
	stts := b[bytes.LastIndex(b, []byte("stts"))+4:] // the audio track is the last
	for e := range binary.BigEndian.Uint32(stts[4:]) {
		n, d := binary.BigEndian.Uint32(stts[8+8*e:]), int64(binary.BigEndian.Uint32(stts[12+8*e:]))
		for range n {
			out["mp4"] = append(out["mp4"], [2]int64{at, d})
			at += d
		}
	}
	if err := RemuxToHLS(ctx, src, filepath.Join(dir, "hls"), Options{SegmentMs: 2000}); err != nil {
		t.Fatal(err)
	}
	plan, err := PlanHLS(ctx, src, Options{SegmentMs: 2000})
	if err != nil {
		t.Fatal(err)
	}
	for n := 0; n <= plan.NumSegments(); n++ {
		name := "init_a1.mp4"
		if n > 0 {
			name = fmt.Sprintf("seg_a1_%05d.m4s", n)
		}
		full, err := os.ReadFile(filepath.Join(dir, "hls", name))
		if err != nil {
			t.Fatal(err)
		}
		if got, _, err := plan.Resource(ctx, name); err != nil || !bytes.Equal(got, full) {
			t.Errorf("%s differs between PlanHLS and the full pass (%v)", name, err)
		}
		if n == 0 {
			continue
		}
		tfdt := bytes.Index(full, []byte("tfdt"))
		at := int64(binary.BigEndian.Uint64(full[tfdt+8:]))
		if k := len(out["hls"]); k > 0 && out["hls"][k-1][0]+out["hls"][k-1][1] != at {
			t.Errorf("%s opens at %d, the segment before ends at %d", name, at, out["hls"][k-1][0]+out["hls"][k-1][1])
		}
		for _, d := range trunDurations(t, full) {
			out["hls"] = append(out["hls"], [2]int64{at, int64(d)})
			at += int64(d)
		}
	}
	return out
}

// A FLAC stream of one block size ends on a shorter frame, which lasts what it holds in every output.
func TestLastFLACFrameLastsWhatItHolds(t *testing.T) {
	fixed := append([]byte(nil), flacOpenConfig...)
	fixed[8], fixed[9] = fixed[10], fixed[11] // min block size = max block size
	const blocks = 50
	for name, private := range map[string][]byte{"size in the configuration": fixed, "size in the frames": flacOpenConfig} {
		t.Run(name, func(t *testing.T) {
			src, frames := buildLacedAudioFixture(t, lacedAudio{codec: "flac", private: private, perLace: 1,
				blockPts: func(b int) int64 {
					if b > blocks {
						return 1 << 40
					}
					return (int64(b)*4096*1000 + 24000) / 48000
				},
				frame: func(b, i int) []byte {
					if b == blocks-1 {
						return flacFrameOf(b*4096, 1000)
					}
					return flacFrameOf(b*4096, 4096)
				}}, 10_000, 0)
			assertGrowingMatchesPlanHLS(t, src)
			for mode, got := range lacedOutputs(t, src) {
				if last := got[len(got)-1]; len(got) != frames || last != [2]int64{(blocks - 1) * 4096, 1000} {
					t.Errorf("%s: %d frames, the last %v, want %d and [%d 1000]", mode, len(got), last, frames, (blocks-1)*4096)
				}
			}
		})
	}
}

// The last sample of an audio track alone in its segment lasts as the one before it did, in the plan as in the full pass.
func TestLastAudioSampleAloneInItsSegment(t *testing.T) {
	src, _ := buildLacedAudioFixture(t, lacedAudio{codec: "aac", private: []byte{0x11, 0x90}, perLace: 1,
		blockPts: func(b int) int64 {
			if b > 101 {
				return 1 << 40
			}
			return int64(b) * 40
		},
		frame: func(b, i int) []byte { return []byte{1, byte(b), byte(i)} }}, 10_000, 0)
	assertGrowingMatchesPlanHLS(t, src)
	for mode, got := range lacedOutputs(t, src) {
		if last := got[len(got)-1]; last != [2]int64{100 * 1920, 1920} {
			t.Errorf("%s: last sample %v, want [192000 1920]", mode, last)
		}
	}
}
