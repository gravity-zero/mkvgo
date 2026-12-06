package ops

import "github.com/gravity-zero/mkvgo/mkv"

// cueTimeRoundTripMs returns what a cue time of ms milliseconds reads back as
// in a file indexed by an earlier version: WriteCues truncated milliseconds into the
// file's timecode units, and the reader truncates them back. Under the 1 ms
// default the value is unchanged; under any other timebase the round trip lost
// up to one unit plus one millisecond.
//
// Validate accepts it beside the keyframe's own time, so an index built by an
// earlier version is not reported as stale. WriteCues now rounds up, and a cue
// time reads back as the millisecond it was written from.
func cueTimeRoundTripMs(ms, scale int64) int64 {
	if scale <= 0 {
		scale = mkv.DefaultTimecodeScale
	}
	if scale == mkv.DefaultTimecodeScale || ms < 0 {
		return ms
	}
	return ms * mkv.DefaultTimecodeScale / scale * scale / mkv.DefaultTimecodeScale
}
