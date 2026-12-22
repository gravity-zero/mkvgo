package mp4

import "testing"

// Audio ending before the video: a growing plan serves its last frame and the empty windows past it as PlanHLS does.
func TestGrowingHLSAudioEndsBeforeTheVideo(t *testing.T) {
	const stop = 60 // blocks
	until := func(samples int64) func(int) int64 {
		return func(b int) int64 {
			if b > stop {
				return 1 << 40
			}
			return (int64(b)*samples*1000 + 24000) / 48000
		}
	}
	for name, a := range map[string]lacedAudio{
		"laced opus":  {codec: "opus", private: opusTestHead, perLace: 4, blockPts: until(4 * 960), frame: func(b, i int) []byte { return []byte{0xFC, byte(b), byte(i)} }},
		"unlaced aac": {codec: "aac", private: []byte{0x11, 0x90}, perLace: 1, blockPts: until(4 * 1024), frame: func(b, i int) []byte { return []byte{1, byte(b), byte(i)} }},
	} {
		t.Run(name, func(t *testing.T) {
			src, _ := buildLacedAudioFixture(t, a, 20_000, 0)
			assertGrowingMatchesPlanHLS(t, src)
		})
	}
}

// Audio written behind the video, silent across a segment's end: the segment waits for the block that closes it.
func TestGrowingHLSWaitsForTheAudioThatClosesASegment(t *testing.T) {
	gap := func(samples int64) func(int) int64 {
		return func(b int) int64 {
			ms := (int64(b)*samples*1000 + 24000) / 48000
			if ms >= 5700 {
				ms += 400
			}
			return ms
		}
	}
	for name, a := range map[string]lacedAudio{
		"laced opus":  {codec: "opus", private: opusTestHead, perLace: 4, blockPts: gap(4 * 960), frame: func(b, i int) []byte { return []byte{0xFC, byte(b), byte(i)} }},
		"flac":        {codec: "flac", private: flacOpenConfig, perLace: 1, blockPts: gap(4096), frame: func(b, i int) []byte { return flacFrameOf(b*4096, 4096) }},
		"unlaced aac": {codec: "aac", private: []byte{0x11, 0x90}, perLace: 1, blockPts: gap(1024), frame: func(b, i int) []byte { return []byte{1, byte(b), byte(i)} }},
	} {
		t.Run(name, func(t *testing.T) {
			a.lateMs = 1000
			src, _ := buildLacedAudioFixture(t, a, 20_000, 0)
			assertGrowingMatchesPlanHLS(t, src)
		})
	}
}
