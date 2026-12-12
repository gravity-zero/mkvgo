package commands

import "testing"

// TestMuxFlagsCarryFastStart: --faststart reaches the MP4 engine's options, and only when given.
func TestMuxFlagsCarryFastStart(t *testing.T) {
	for _, on := range []bool{false, true} {
		m := muxFlags{faststart: on}
		if got := m.options().MP4.FastStart; got != on {
			t.Errorf("faststart %v: Options.FastStart is %v", on, got)
		}
	}
}
