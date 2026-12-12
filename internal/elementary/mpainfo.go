package elementary

import "encoding/binary"

// mpainfo.go - the index frame ahead of an MPEG audio layer 3 stream, written: the counterpart of mpaInfoFrame.

// mpaInfoCounts is the Info tag (name, flags, frame and byte counts), mpaInfoExt the encoder extension behind it.
const (
	mpaInfoCounts = 16
	mpaInfoExt    = 36
)

// mpaSideLen is the side information between a layer 3 frame's header and its data: by version and channel count.
func mpaSideLen(h mpaHeader) int {
	switch {
	case h.version == 3 && h.channels == 2:
		return 32
	case h.version != 3 && h.channels == 1:
		return 9
	}
	return 17
}

// HoldsMPAInfo reports a layer 3 frame that holds no audio but an encoder's index of the stream (Xing, Info, VBRI).
func HoldsMPAInfo(frame []byte) bool {
	h, ok := parseMPAHeader(frame)
	if !ok || len(frame) < h.size {
		return false
	}
	info, _, _ := mpaInfoFrame(h, frame)
	return info
}

// NewMPAInfo builds, from the first frame of a layer 3 stream, the frame that goes ahead of it: one of the stream's
// own format that holds no audio but an Info tag, its counts at zero until FillMPAInfo. Nil when first is no layer 3
// frame.
func NewMPAInfo(first []byte) []byte {
	h, ok := parseMPAHeader(first)
	if !ok || h.layer != 3 {
		return nil
	}
	need := mpaHeaderLen + mpaSideLen(h) + mpaInfoCounts + mpaInfoExt
	head := [mpaHeaderLen]byte{first[0], first[1] | 1, first[2] &^ 0xF2, first[3]} // no CRC, no padding
	for br := byte(1); br < 15; br++ {
		head[2] = head[2]&0x0F | br<<4
		if ih, _ := parseMPAHeader(head[:]); ih.size >= need {
			frame := make([]byte, ih.size)
			copy(frame, head[:])
			at := mpaHeaderLen + mpaSideLen(h)
			copy(frame[at:], "Info")
			frame[at+7] = 3 // the frame count and the byte count follow
			return frame
		}
	}
	return nil
}

// FillMPAInfo states, in a frame of NewMPAInfo, the stream's audio frames and its bytes, the tag's frame among
// them, and, when either is set, the time of the samples a decoder skips ahead of the audio (primingNs, the
// decoder's own delay among them) and drops from its end (trimNs), in the encoder's extension OpenMPA reads.
func FillMPAInfo(frame []byte, frames, bytes uint32, primingNs, trimNs int64) {
	h, ok := parseMPAHeader(frame)
	if !ok {
		return
	}
	at := mpaHeaderLen + mpaSideLen(h) + 8
	binary.BigEndian.PutUint32(frame[at:], frames)
	binary.BigEndian.PutUint32(frame[at+4:], bytes)
	if primingNs <= 0 && trimNs <= 0 {
		return
	}
	samples := func(ns int64) int64 { return (ns*h.rate + 500_000_000) / 1_000_000_000 }
	delay := min(max(samples(primingNs)-mpaDecoderDelay, 0), 0xFFF)
	padding := int64(0)
	if trimNs > 0 {
		padding = min(samples(trimNs)+mpaDecoderDelay, 0xFFF)
	}
	ext := frame[at+8:]
	copy(ext, "LAME") // names the extension's layout, which readers know by it
	ext[21], ext[22], ext[23] = byte(delay>>4), byte(delay<<4)|byte(padding>>8), byte(padding)
}
