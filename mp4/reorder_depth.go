package mp4

// reorder_depth.go - the frame reordering depth a video track's parameter sets declare.

import (
	"sort"

	"github.com/gravity-zero/mkvgo/internal/codec/h26x"
	"github.com/gravity-zero/mkvgo/mkv"
)

// maxReorderDepth is the deepest reordering H.264 and HEVC allow (their decoded picture buffer holds 16 frames).
const maxReorderDepth = 16

// ReorderDepth is how many frames the video track's H.264 or HEVC parameter sets allow to precede a frame in decode
// order and follow it in output order (max_num_reorder_frames, sps_max_num_reorder_pics): the frames a decoder holds
// back before it shows the first one. The track comes from either container (OpenMeta). declared is false when
// nothing states it: another codec, a configuration record that cannot be read, an H.264 stream whose parameter sets
// carry no bitstream restriction - the depth is then unknown, not zero.
func ReorderDepth(t *mkv.Track) (depth int, declared bool) {
	hevc := t.Codec == "hevc"
	if !hevc && t.Codec != "h264" {
		return 0, false
	}
	sets, _, ok := configParameterSets(hevc, t.CodecPrivate)
	if !ok {
		return 0, false
	}
	for _, nal := range sets {
		switch {
		case hevc && len(nal) > 2 && nal[0]>>1&0x3f == 33:
			if _, sps, ok := parseHEVCSPS(newNALReader(nal[2:])); ok {
				depth, declared = max(depth, sps.numReorderPics), true
			}
		case !hevc && len(nal) > 1 && nal[0]&0x1f == 7:
			if n, ok := avcReorderFrames(nal[1:]); ok {
				depth, declared = max(depth, n), true
			}
		}
	}
	return depth, declared
}

// ReorderDepthInBand is ReorderDepth from a frame of the track, for a stream that carries its parameter sets in its
// frames instead of its configuration record: frame is a frame as the container stores it, its NAL units behind
// their length. declared is false when the frame holds no parameter set that states a depth.
func ReorderDepthInBand(t *mkv.Track, frame []byte) (depth int, declared bool) {
	hevc := t.Codec == "hevc"
	if !hevc && t.Codec != "h264" {
		return 0, false
	}
	_, lenSize, ok := configParameterSets(hevc, t.CodecPrivate)
	if !ok || lenSize < 1 || lenSize > 4 {
		lenSize = 4
	}
	for len(frame) >= lenSize {
		n := 0
		for _, b := range frame[:lenSize] {
			n = n<<8 | int(b)
		}
		frame = frame[lenSize:]
		if n <= 0 || n > len(frame) {
			break
		}
		nal := frame[:n]
		frame = frame[n:]
		switch {
		case hevc && len(nal) > 2 && nal[0]>>1&0x3f == 33:
			if _, sps, ok := parseHEVCSPS(newNALReader(nal[2:])); ok {
				depth, declared = max(depth, sps.numReorderPics), true
			}
		case !hevc && len(nal) > 1 && nal[0]&0x1f == 7:
			if d, ok := avcReorderFrames(nal[1:]); ok {
				depth, declared = max(depth, d), true
			}
		}
	}
	return depth, declared
}

// declaredReorderDepth is ReorderDepth with 0 when nothing states it.
func declaredReorderDepth(t *mkv.Track) int {
	depth, _ := ReorderDepth(t)
	return depth
}

// avcReorderFrames reads an H.264 SPS through its VUI to max_num_reorder_frames (ITU-T H.264 E.1.1) from its escaped
// payload; false when the SPS carries no bitstream restriction or cannot be read.
func avcReorderFrames(payload []byte) (int, bool) {
	p := h26x.ParseAVCSPS(h26x.RBSP(payload), false)
	if _, _, ok := avcSPSOf(p); !ok || !p.VUI || !p.BitstreamRestriction {
		return 0, false
	}
	if !p.Through(h26x.AVCReorder) || p.MaxNumReorderFrames > maxReorderDepth {
		return 0, false
	}
	return int(p.MaxNumReorderFrames), true
}

// prefixFrameTS is the longest step between two neighbouring frames of the prefix, once in presentation order. A step
// of two frames or more is a frame the prefix does not hold yet (it decodes later), not a frame duration.
func prefixFrameTS(ptsTS []int64) int64 {
	if len(ptsTS) < 2 {
		return 0
	}
	sorted := make([]int64, len(ptsTS))
	copy(sorted, ptsTS)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i] < sorted[j] })
	var shortest int64
	for i := 1; i < len(sorted); i++ {
		if d := sorted[i] - sorted[i-1]; d > 0 && (shortest == 0 || d < shortest) {
			shortest = d
		}
	}
	var longest int64
	for i := 1; i < len(sorted); i++ {
		if d := sorted[i] - sorted[i-1]; d > longest && d < 2*shortest {
			longest = d
		}
	}
	return longest
}
