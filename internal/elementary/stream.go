// Package elementary reads the single-track files Demux writes (ADTS AAC, IVF VP8/VP9, WAV PCM) back as a track and
// its frames, streaming: one frame in memory at a time, every length the file states checked before it is allocated.
package elementary

import (
	"bufio"
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"
	"math/bits"
	"path/filepath"
	"strings"

	"github.com/gravity-zero/mkvgo/mkv"
)

// Stream is one elementary-stream file read as a single track: its description, then its frames in file order.
type Stream interface {
	// Track describes the track: Type, Codec, CodecPrivate and the audio or video fields a muxer needs; ID is 1.
	// DefaultDurationNs is the frames' duration, rounded to the nanosecond, when every frame but the last has the same.
	Track() mkv.Track
	// Next returns the next frame: TrackNumber 1, Timecode and BlockTimecode in milliseconds, Duration when the format
	// gives one, Keyframe, and Data the caller owns. io.EOF ends a complete file, ErrTruncated one cut short.
	Next() (mkv.Block, error)
}

// ErrTruncated ends a file cut short inside a frame, after the complete frames before the cut; it comes wrapped with
// the byte offsets of the incomplete frame and of the cut.
var ErrTruncated = errors.New("the file is cut short inside a frame")

// SniffLen is how many leading bytes Sniff needs to confirm an ADTS stream by its second frame's sync word: the
// longest ADTS frame and two bytes. IVF and WAV are told from their first 12 bytes.
const SniffLen = 1<<13 + 2

// RationalRate is a frame rate given as a number, as the fraction it names: whole, a multiple of 1000/1001 (the
// NTSC rates, which 23.976, 23.98 and 29.97 abbreviate to two or three decimals), or thousandths; 0, 0 for any other.
func RationalRate(rate float64) (num, den uint64) {
	if !(rate > 0) || rate > 1e6 {
		return 0, 0
	}
	near := func(n, d, tol float64) bool { return n > 0 && math.Abs(n/d-rate) <= tol }
	if n := math.Round(rate); near(n, 1, rate*1e-9) {
		return uint64(n), 1
	}
	if n := math.Round(rate*1001/1000) * 1000; near(n, 1001, 0.005) { // within the rounding to two decimals
		return uint64(n), 1001
	}
	if n := math.Round(rate * 1000); near(n, 1000, rate*1e-9) {
		return uint64(n), 1000
	}
	return 0, 0
}

// Clocked is a Stream whose frames have no time of their own: the n-th in display order is at n frames of one
// rate, num/den frames per second when the stream states it so, else rate.
type Clocked interface {
	FrameClock() (num, den uint64, rate float64)
}

// Primed is a Stream that opens on samples its encoder says are no audio (an MP3 encoder's delay and its decoder's):
// how long they take, 0 when the file states none. A container with an edit list skips them.
type Primed interface {
	PrimingNs() int64
}

// Open reads r as the format SniffNamed gave. frameRate times a raw video stream that states no frame rate of its
// own (0: none given); the other formats carry their times.
func Open(format string, r io.ReadSeeker, frameRate float64) (Stream, error) {
	switch format {
	case "adts":
		return OpenADTS(r)
	case "ivf":
		return OpenIVF(r)
	case "wav":
		return OpenWAV(r)
	case "flac":
		return OpenFLAC(r)
	case "caf":
		return OpenCAF(r)
	case "ogg":
		return OpenOgg(r)
	case "ac3", "eac3":
		return OpenAC3(r)
	case "mpa":
		return OpenMPA(r)
	case "mpv":
		return OpenMPV(r)
	case "wv":
		return OpenWV(r)
	case "mjpeg":
		return OpenMJPEG(r, frameRate)
	case "dts":
		return OpenDTS(r)
	case "mlp":
		return OpenMLP(r)
	case "sup":
		return OpenSUP(r)
	case "obu":
		return OpenOBU(r, frameRate)
	case "m4v":
		return OpenM4V(r, frameRate)
	case "h264":
		return OpenH264(r, frameRate)
	case "hevc":
		return OpenHEVC(r, frameRate)
	}
	return nil, fmt.Errorf("no reader for the format %q", format)
}

// VobSub is the format SniffNamed gives a .idx: its frames are in the .sub beside it, read by OpenVobSub.
const VobSub = "vobsub"

// SniffNamed names the format of the file called name that opens on head: Sniff's, else "sup", "obu", "m4v", "h264",
// "hevc", "ac3", "eac3", "dts", "mlp", "mpa", "mpv", "wv", "mjpeg" or VobSub, or "" for none. A .sup and a .m4v open on too little to be told by content alone: they are taken
// on their extension, confirmed by the head; the others are told by content, whatever the name.
func SniffNamed(head []byte, name string) string {
	if format := Sniff(head); format != "" {
		return format
	}
	switch strings.ToLower(filepath.Ext(name)) {
	case ".sup":
		if sniffSUP(head) {
			return "sup"
		}
	case ".m4v":
		if sniffM4V(head) {
			return "m4v"
		}
	}
	switch {
	case sniffVobSubIndex(head):
		return VobSub
	case sniffMPV(head):
		return "mpv"
	case sniffWV(head):
		return "wv"
	case sniffMJPEG(head):
		return "mjpeg"
	case sniffH264(head):
		return "h264"
	case sniffHEVC(head):
		return "hevc"
	case sniffOBU(head):
		return "obu"
	}
	if format := sniffAC3(head); format != "" {
		return format
	}
	switch {
	case sniffDTS(head):
		return "dts"
	case sniffMLP(head):
		return "mlp"
	case sniffMPA(head):
		return "mpa"
	}
	// A raw H.264 or HEVC file cut inside a group of pictures opens on no parameter set: its name tells it.
	if bytes.Contains(head, h26xStartCode) {
		switch strings.ToLower(filepath.Ext(name)) {
		case ".h264", ".264", ".avc":
			return "h264"
		case ".hevc", ".h265", ".265":
			return "hevc"
		}
	}
	return ""
}

// Sniff names the elementary format head opens on: "adts", "ivf", "wav", "flac", "caf", "ogg", or "" for none. An ADTS header must
// be legal, and when head reaches past the first frame a second sync word must sit where the first frame ends; an
// ID3v2 tag ahead of it is looked past when head holds the whole tag.
func Sniff(head []byte) string {
	switch {
	case len(head) >= 12 && string(head[:4]) == "DKIF" && binary.LittleEndian.Uint16(head[6:8]) >= ivfHeaderLen && ivfCodec[string(head[8:12])] != "":
		return "ivf"
	case len(head) >= 12 && (string(head[:4]) == "RIFF" || string(head[:4]) == "RF64") && string(head[8:12]) == "WAVE":
		return "wav"
	case sniffFLAC(head):
		return "flac"
	case sniffCAF(head):
		return "caf"
	case sniffOgg(head) != "":
		return "ogg"
	}
	if n, ok := id3Len(head); ok {
		if n > len(head) {
			return ""
		}
		head = head[n:]
	}
	h, err := parseADTSHeader(head)
	if err != nil {
		return ""
	}
	if len(head) >= h.frameLen+2 && (head[h.frameLen] != 0xFF || head[h.frameLen+1]&0xF6 != 0xF0) {
		return ""
	}
	return "adts"
}

// source reads the file forward, counting the bytes it consumed, which the errors name.
type source struct {
	r   *bufio.Reader
	off int64
}

func newSource(r io.Reader) *source { return &source{r: bufio.NewReaderSize(r, 64<<10)} }

// readFull reads len(p) bytes; n tells how many came before an end of input.
func (s *source) readFull(p []byte) (int, error) {
	n, err := io.ReadFull(s.r, p)
	s.off += int64(n)
	return n, err
}

// discard skips n bytes without holding them.
func (s *source) discard(n int64) error {
	m, err := io.CopyN(io.Discard, s.r, n)
	s.off += m
	return err
}

// readChunk is how much readN allocates at a time: a length the file lies about costs at most this past its bytes.
const readChunk = 1 << 20

// readN reads n bytes into a fresh slice, growing it as the bytes arrive; got is how many came before an end of input.
func (s *source) readN(n int) (p []byte, got int, err error) {
	if n <= readChunk {
		p = make([]byte, n)
		got, err = s.readFull(p)
		return p, got, err
	}
	var buf bytes.Buffer
	for buf.Len() < n && err == nil {
		var m int64
		m, err = io.CopyN(&buf, s.r, int64(min(readChunk, n-buf.Len())))
		s.off += m
	}
	return buf.Bytes(), buf.Len(), err
}

// cut is the error for the frame opened at start that the input ends inside.
func (s *source) cut(start int64) error {
	return fmt.Errorf("%w: the frame at byte %d stops at byte %d; the frames before it are complete", ErrTruncated, start, s.off)
}

// readErr is what an incomplete read of the frame opened at start means: a cut when the input ended, else the failure.
func (s *source) readErr(start int64, err error) error {
	if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
		return s.cut(start)
	}
	return err
}

// samplesMs is the time of sample s at rate, in milliseconds rounded to the nearest, from the exact position.
func samplesMs(s, rate int64) int64 {
	return s/rate*1000 + ((s%rate)*2000+rate)/(2*rate)
}

// scaleMs is v*num/den milliseconds, rounded to the nearest, from the exact product; ok false when it overflows.
func scaleMs(v int64, num, den uint32) (int64, bool) {
	neg := v < 0
	mag := uint64(v)
	if neg {
		mag = -mag
	}
	hi, lo := bits.Mul64(mag, uint64(num)*1000)
	lo, carry := bits.Add64(lo, uint64(den)/2, 0)
	hi += carry
	if hi >= uint64(den) {
		return 0, false
	}
	q, _ := bits.Div64(hi, lo, uint64(den))
	if q > 1<<63-1 {
		return 0, false
	}
	if neg {
		return -int64(q), true
	}
	return int64(q), true
}

// frameBlock is the block a reader hands out: track 1, the timecode on both fields.
func frameBlock(tc int64, key bool, data []byte) mkv.Block {
	return mkv.Block{TrackNumber: 1, Timecode: tc, BlockTimecode: tc, Keyframe: key, Data: data, Size: int64(len(data))}
}
