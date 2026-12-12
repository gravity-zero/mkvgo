// Package ac3 holds the tables an AC-3 or E-AC-3 syncframe header is read with.
package ac3

// Bitrates is the nominal bit rate (kbit/s) of each AC-3 frmsizecod>>1.
var Bitrates = [19]int{32, 40, 48, 56, 64, 80, 96, 112, 128, 160, 192, 224, 256, 320, 384, 448, 512, 576, 640}

// SampleRates is the sample rate of each fscod; fscod 3 is reserved.
var SampleRates = [3]int{48000, 44100, 32000}

// AcmodChannels is the full-bandwidth channels of each acmod (1+1 dual mono counts 2), the LFE apart.
var AcmodChannels = [8]uint8{2, 1, 2, 3, 3, 4, 4, 5}

// EAC3Blocks is the audio blocks of each E-AC-3 numblkscod, 256 samples each.
var EAC3Blocks = [4]int{1, 2, 3, 6}

// FrameBytes is an AC-3 syncframe's size from its fscod and frmsizecod, 0 when either is invalid; at 44.1 kHz the
// 1536 samples are rounded down to 16-bit words, an odd frmsizecod one word more.
func FrameBytes(fscod, frmsizecod int) int {
	if fscod < 0 || fscod > 2 || frmsizecod < 0 || frmsizecod>>1 >= len(Bitrates) {
		return 0
	}
	kbps := Bitrates[frmsizecod>>1]
	switch fscod {
	case 0:
		return 4 * kbps
	case 1:
		return 2 * (kbps*96000/44100 + frmsizecod&1)
	}
	return 6 * kbps
}
