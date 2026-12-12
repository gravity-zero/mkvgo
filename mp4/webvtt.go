package mp4

import (
	"strings"

	"github.com/gravity-zero/mkvgo/mkv"
	"github.com/gravity-zero/mkvgo/mkv/subtitle"
)

// webvtt.go - native WebVTT carriage in MP4 (wvtt, ISO/IEC 14496-30). The ASS/SSA
// flattening Options.FlattenStyledSubs applies is internal/asstext, shared with the
// WebM mux.
//
// Unlike ASS, WebVTT has a standard, lossless MP4 representation, so by default
// a WebVTT track round-trips as wvtt rather than being flattened: the sample
// entry carries a WebVTTConfigurationBox (vttC) with the file header, and each
// cue is a VTTCueBox (vttc) wrapping a CuePayloadBox (payl).

// wvttEntry builds a WVTTSampleEntry: a PlainTextSampleEntry ('wvtt') carrying a
// vttC config box. The config is the WebVTT file header; when the track has a
// CodecPrivate (Matroska stores the header there) it is preserved verbatim,
// otherwise the minimal valid header "WEBVTT" is emitted.
func wvttEntry(t *mkv.Track, _ []byte) ([]byte, error) {
	config := "WEBVTT"
	if t != nil && len(t.CodecPrivate) > 0 {
		if cp := string(t.CodecPrivate); strings.HasPrefix(cp, "WEBVTT") {
			config = cp
		} else {
			config = "WEBVTT\n" + cp
		}
	}
	vttC := boxf("vttC", func(w *bw) { w.bytes([]byte(config)) })
	return boxf("wvtt", func(w *bw) {
		w.zeros(6) // SampleEntry reserved
		w.u16(1)   // data_reference_index
		w.bytes(vttC)
	}), nil
}

// encodeWVTTCue builds one wvtt sample: a single VTTCueBox (vttc) with a
// CuePayloadBox (payl) holding the cue text and its inline markup verbatim.
func encodeWVTTCue(payload []byte) []byte { return encodeWVTTCueWith(payload, nil) }

// encodeWVTTCueWith is encodeWVTTCue carrying the cue identifier (iden) and settings (sttg) a Matroska block stores
// in its BlockAddition, in the order ISO/IEC 14496-30 places them before the payload.
func encodeWVTTCueWith(payload []byte, adds []mkv.BlockAddition) []byte {
	settings, id := subtitle.WebVTTAddition(adds)
	return boxf("vttc", func(w *bw) {
		if id != "" {
			w.bytes(boxf("iden", func(b *bw) { b.bytes([]byte(id)) }))
		}
		if settings != "" {
			w.bytes(boxf("sttg", func(b *bw) { b.bytes([]byte(settings)) }))
		}
		w.bytes(boxf("payl", func(b *bw) { b.bytes(payload) }))
	})
}

// wvttEmptyCue is a VTTEmptyCueBox (vtte): the sample filling the gaps between
// cues so the wvtt track is continuous, as players expect.
var wvttEmptyCue = boxf("vtte", func(_ *bw) {})

// decodeWVTT extracts the cue text from a wvtt sample by reading the payl box of
// each vttc. It returns ok=false for an empty (vtte-only) sample. Multiple cues
// in one sample are joined with newlines.
func decodeWVTT(data []byte) ([]byte, bool) {
	boxes, err := iterBoxes(data)
	if err != nil {
		return nil, false
	}
	var out []byte
	for _, b := range boxes {
		if b.typ != "vttc" {
			continue
		}
		children, err := iterBoxes(b.payload)
		if err != nil {
			continue
		}
		for _, c := range children {
			if c.typ == "payl" {
				if len(out) > 0 {
					out = append(out, '\n')
				}
				out = append(out, c.payload...)
			}
		}
	}
	if len(out) == 0 {
		return nil, false
	}
	return out, true
}

// extractWVTTConfig reads the vttC (WebVTTConfigurationBox) from a wvtt sample
// entry and stores the WebVTT file header as the track's CodecPrivate, so the
// header round-trips back into Matroska. A missing vttC leaves CodecPrivate nil.
func extractWVTTConfig(tr *inTrack, payload []byte) {
	const plainTextHdr = 8 // 6 reserved + 2 data_reference_index
	if len(payload) < plainTextHdr {
		return
	}
	children, err := iterBoxes(payload[plainTextHdr:])
	if err != nil {
		return
	}
	for _, b := range children {
		if b.typ == "vttC" {
			tr.codecPrivate = append([]byte(nil), b.payload...)
			return
		}
	}
}

// decodeSubtitleSample turns one MP4 subtitle sample back into its Matroska cue
// payload, dispatching on the reconstructed codec. ok=false means the sample is
// an empty/gap filler with no Matroska block.
func decodeSubtitleSample(codec string, data []byte) ([]byte, bool) {
	if codec == "webvtt" {
		return decodeWVTT(data)
	}
	return decodeTx3g(data)
}
