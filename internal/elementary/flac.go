package elementary

import (
	"errors"
	"fmt"
	"io"

	"github.com/gravity-zero/mkvgo/mkv"
)

const (
	// flacMaxMetadata caps the metadata blocks kept as CodecPrivate; a block past it (a large PICTURE) is dropped.
	flacMaxMetadata = 16 << 20
	// flacMaxFrame bounds a frame when STREAMINFO states no maximum: 65535 samples of 8 channels at 32 bits is under 2.2 MiB.
	flacMaxFrame = 4 << 20
	// flacMaxHeader is the longest frame header: 4 fixed bytes, a 7-byte number, 2+2 optional bytes, the CRC-8.
	flacMaxHeader = 16
	flacReadStep  = 64 << 10
)

// flacStream reads a FLAC file: each frame ends where the next header (CRC-8 valid, numbering continued) begins
// and its own CRC-16 checks, frames having no length field.
type flacStream struct {
	r        *countingReader
	track    mkv.Track
	rate     int64
	bound    int
	buf      []byte // from the current frame's first byte
	off      int64  // file offset of buf[0]
	eof      bool
	started  bool
	variable bool
	next     uint64 // the frame number, or the sample number for a variable block size, the next frame must carry
	samples  int64
	done     bool
}

// OpenFLAC reads a FLAC file's metadata (an ID3v2 tag before it is skipped) and returns its frames as a track; the
// CodecPrivate is the "fLaC" marker and the metadata blocks, as a Matroska FLAC track carries them.
func OpenFLAC(r io.Reader) (Stream, error) {
	cr := &countingReader{r: r}
	var marker [4]byte
	if _, err := io.ReadFull(cr, marker[:]); err != nil {
		return nil, notFLAC(err, cr.off)
	}
	for tags := 0; string(marker[:3]) == "ID3" && tags < 8; tags++ {
		if err := skipID3v2(cr); err != nil {
			return nil, err
		}
		if _, err := io.ReadFull(cr, marker[:]); err != nil {
			return nil, notFLAC(err, cr.off)
		}
	}
	if string(marker[:]) != "fLaC" {
		return nil, errors.New("not a FLAC file: it does not open on the fLaC marker; give a .flac file")
	}
	cp, err := readFLACMetadata(cr)
	if err != nil {
		return nil, err
	}
	si := cp[8:]
	rate := uint32(si[10])<<12 | uint32(si[11])<<4 | uint32(si[12])>>4
	if rate == 0 {
		return nil, errors.New("the FLAC STREAMINFO states no sample rate: the file cannot be timed; re-encode it")
	}
	ch := si[12]>>1&7 + 1
	bits := (si[12]&1)<<4 | si[13]>>4 + 1
	srate := float64(rate)
	s := &flacStream{r: cr, rate: int64(rate), bound: flacMaxFrame, off: cr.off}
	if maxFrame := int(si[7])<<16 | int(si[8])<<8 | int(si[9]); maxFrame > 0 {
		s.bound = maxFrame
	}
	s.track = mkv.Track{ID: 1, Type: mkv.AudioTrack, Codec: "flac", CodecPrivate: cp, SampleRate: &srate, Channels: &ch, BitDepth: &bits}
	return s, nil
}

// notFLAC is the refusal of a file too short to hold a FLAC header.
func notFLAC(err error, off int64) error {
	if err == io.ErrUnexpectedEOF {
		return truncatedAt(off)
	}
	if err == io.EOF {
		return errors.New("the file is empty: give a .flac file")
	}
	return err
}

// skipID3v2 skips an ID3v2 tag whose first 4 bytes were read, by its declared size.
func skipID3v2(r *countingReader) error {
	var rest [6]byte
	if _, err := io.ReadFull(r, rest[:]); err != nil {
		return notFLAC(err, r.off)
	}
	sz := rest[2:]
	if sz[0]|sz[1]|sz[2]|sz[3]&0x80 != 0 {
		return errors.New("the ID3v2 tag before the FLAC stream states an invalid size: the file is damaged; give a .flac file")
	}
	n := int64(sz[0])<<21 | int64(sz[1])<<14 | int64(sz[2])<<7 | int64(sz[3])
	if rest[1]&0x10 != 0 { // a footer follows the tag
		n += 10
	}
	if got, err := io.CopyN(io.Discard, r, n); err != nil || got < n {
		return truncatedAt(r.off)
	}
	return nil
}

// readFLACMetadata reads the metadata blocks after the marker into a CodecPrivate ("fLaC" then the blocks), STREAMINFO
// first; blocks past flacMaxMetadata are dropped, the last-block flag moved to the last one kept.
func readFLACMetadata(r *countingReader) ([]byte, error) {
	cp := []byte("fLaC")
	lastHdr, dropped := -1, false
	for first := true; ; first = false {
		var h [4]byte
		if _, err := io.ReadFull(r, h[:]); err != nil {
			return nil, notFLAC(err, r.off)
		}
		typ, last, n := h[0]&0x7F, h[0]&0x80 != 0, int64(h[1])<<16|int64(h[2])<<8|int64(h[3])
		switch {
		case first && (typ != 0 || n != 34):
			return nil, errors.New("the FLAC file does not open on a STREAMINFO block: it is damaged; re-encode it")
		case typ == 127:
			return nil, fmt.Errorf("invalid FLAC metadata block type at byte %d: the file is damaged; re-encode it", r.off-4)
		}
		if typ != 0 && int64(len(cp))+4+n > flacMaxMetadata {
			if got, err := io.CopyN(io.Discard, r, n); err != nil || got < n {
				return nil, truncatedAt(r.off)
			}
			dropped = true
		} else {
			body, err := readUpTo(r, n)
			if err != nil {
				return nil, truncatedAt(r.off)
			}
			lastHdr = len(cp)
			cp = append(append(cp, h[:]...), body...)
		}
		if last {
			break
		}
	}
	if dropped {
		cp[lastHdr] |= 0x80
	}
	return cp, nil
}

func (s *flacStream) Track() mkv.Track { return s.track }

func (s *flacStream) fill() error {
	if s.eof {
		return nil
	}
	n := len(s.buf)
	s.buf = append(s.buf, make([]byte, flacReadStep)...)
	got, err := io.ReadAtLeast(s.r, s.buf[n:], 1)
	s.buf = s.buf[:n+got]
	if err == io.EOF || err == io.ErrUnexpectedEOF {
		s.eof = true
		return nil
	}
	return err
}

// fillTo reads until buf holds n bytes or the file ends.
func (s *flacStream) fillTo(n int) error {
	for len(s.buf) < n && !s.eof {
		if err := s.fill(); err != nil {
			return err
		}
	}
	return nil
}

func (s *flacStream) Next() (mkv.Block, error) {
	if s.done {
		return mkv.Block{}, io.EOF
	}
	if err := s.fillTo(flacMaxHeader); err != nil {
		return mkv.Block{}, err
	}
	if len(s.buf) == 0 {
		s.done = true
		return mkv.Block{}, io.EOF
	}
	h, n := parseFLACHeader(s.buf)
	switch {
	case n < 0:
		return mkv.Block{}, truncatedAt(s.off + int64(len(s.buf)))
	case n == 0:
		return mkv.Block{}, fmt.Errorf("no FLAC frame at byte %d: the file is damaged there; re-encode it from a clean copy", s.off)
	case !s.started:
		s.started, s.variable, s.next = true, h.variable, h.number
	case h.variable != s.variable || h.number != s.next:
		return mkv.Block{}, fmt.Errorf("the FLAC frame at byte %d breaks the frame numbering: the file is damaged there; re-encode it from a clean copy", s.off)
	}
	next := h.number + 1
	if h.variable {
		next = h.number + uint64(h.blockSize)
	}
	end, err := s.frameEnd(n, next)
	if err != nil {
		return mkv.Block{}, err
	}
	data := append([]byte(nil), s.buf[:end]...)
	s.buf = append(s.buf[:0], s.buf[end:]...)
	s.off += int64(end)
	s.next = next
	start := s.samples
	s.samples += int64(h.blockSize)
	return audioFrame(data, start, s.samples, s.rate), nil
}

// frameEnd finds where the frame opening buf (its header n bytes long) ends: at a sync whose header checks and
// carries next, the bytes before it passing the CRC-16; at the end of the file (or before an ID3v1 tag) for the last.
func (s *flacStream) frameEnd(n int, next uint64) (int, error) {
	crc := flacCRC16(0, s.buf[:n])
	for i := n; ; i++ {
		if i > s.bound {
			return 0, fmt.Errorf("no FLAC frame boundary within %d bytes of the frame at byte %d: the file is damaged there; re-encode it from a clean copy", s.bound, s.off)
		}
		if err := s.fillTo(i + flacMaxHeader); err != nil {
			return 0, err
		}
		if i >= len(s.buf) {
			return s.lastFrameEnd(n, crc)
		}
		if crc == 0 && s.buf[i] == 0xFF && i+1 < len(s.buf) && s.buf[i+1]&0xFE == 0xF8 {
			h, hn := parseFLACHeader(s.buf[i:])
			if hn < 0 || (hn > 0 && h.variable == s.variable && h.number == next) {
				return i, nil
			}
		}
		crc = crc<<8 ^ flacCRC16Table[byte(crc>>8)^s.buf[i]]
	}
}

// lastFrameEnd ends the frame at the end of the file, whose bytes all passed through crc, or before a trailing ID3v1 tag.
func (s *flacStream) lastFrameEnd(n int, crc uint16) (int, error) {
	l := len(s.buf)
	if crc == 0 {
		s.done = true
		return l, nil
	}
	if t := l - 128; t > n && string(s.buf[t:t+3]) == "TAG" && flacCRC16(0, s.buf[:t]) == 0 {
		s.done = true
		return t, nil
	}
	return 0, truncatedAt(s.off + int64(l))
}

// flacHeader is what a frame header says about the frame's place in the stream.
type flacHeader struct {
	variable  bool
	number    uint64
	blockSize int
}

// parseFLACHeader parses the frame header b opens on: its length, 0 when b holds none, -1 when b ends inside one.
func parseFLACHeader(b []byte) (flacHeader, int) {
	var h flacHeader
	if len(b) < 4 {
		if len(b) >= 1 && b[0] != 0xFF || len(b) >= 2 && b[1]&0xFE != 0xF8 {
			return h, 0
		}
		return h, -1
	}
	if b[0] != 0xFF || b[1]&0xFE != 0xF8 {
		return h, 0
	}
	h.variable = b[1]&1 == 1
	bsCode, srCode, chans, size := b[2]>>4, b[2]&0x0F, b[3]>>4, b[3]>>1&7
	if bsCode == 0 || srCode == 15 || chans > 10 || size == 3 || b[3]&1 != 0 {
		return h, 0
	}
	pos := 4
	if len(b) == pos {
		return h, -1
	}
	numLen := 0
	switch c := b[pos]; {
	case c < 0x80:
		numLen = 1
	case c&0xE0 == 0xC0:
		numLen = 2
	case c&0xF0 == 0xE0:
		numLen = 3
	case c&0xF8 == 0xF0:
		numLen = 4
	case c&0xFC == 0xF8:
		numLen = 5
	case c&0xFE == 0xFC:
		numLen = 6
	case c == 0xFE && h.variable:
		numLen = 7
	default:
		return h, 0
	}
	extra := flacCodeBytes(bsCode, 6) + flacCodeBytes(srCode, 12)
	if len(b) < pos+numLen+extra+1 {
		return h, -1
	}
	if numLen == 1 {
		h.number = uint64(b[pos])
	} else {
		h.number = uint64(b[pos] & (0x7F >> numLen))
		for _, c := range b[pos+1 : pos+numLen] {
			if c&0xC0 != 0x80 {
				return h, 0
			}
			h.number = h.number<<6 | uint64(c&0x3F)
		}
	}
	pos += numLen
	switch {
	case bsCode == 1:
		h.blockSize = 192
	case bsCode <= 5:
		h.blockSize = 576 << (bsCode - 2)
	case bsCode == 6:
		h.blockSize = int(b[pos]) + 1
		pos++
	case bsCode == 7:
		h.blockSize = int(b[pos])<<8 | int(b[pos+1]) + 1
		pos += 2
	default:
		h.blockSize = 256 << (bsCode - 8)
	}
	pos += flacCodeBytes(srCode, 12)
	if flacCRC8(b[:pos]) != b[pos] {
		return h, 0
	}
	return h, pos + 1
}

// flacCodeBytes is how many bytes a block size code (base 6) or a sample rate code (base 12) adds to the header.
func flacCodeBytes(code, base byte) int {
	switch {
	case code == base:
		return 1
	case code == base+1 || base == 12 && code == 14:
		return 2
	}
	return 0
}

var flacCRC8Table, flacCRC16Table = func() (t8 [256]byte, t16 [256]uint16) {
	for i := range 256 {
		c8, c16 := byte(i), uint16(i)<<8
		for range 8 {
			c8 = c8<<1 ^ byte(0x07*int(c8>>7))
			c16 = c16<<1 ^ uint16(0x8005*int(c16>>15))
		}
		t8[i], t16[i] = c8, c16
	}
	return
}()

// flacCRC8 is the frame header checksum: polynomial 0x07, initial 0.
func flacCRC8(b []byte) byte {
	var c byte
	for _, x := range b {
		c = flacCRC8Table[c^x]
	}
	return c
}

// flacCRC16 continues the frame checksum (polynomial 0x8005, initial 0) over b; a whole frame, footer included, gives 0.
func flacCRC16(c uint16, b []byte) uint16 {
	for _, x := range b {
		c = c<<8 ^ flacCRC16Table[byte(c>>8)^x]
	}
	return c
}

// sniffFLAC reports whether head opens a FLAC file: the marker, then a STREAMINFO block header.
func sniffFLAC(head []byte) bool {
	return len(head) >= 8 && string(head[:4]) == "fLaC" && head[4]&0x7F == 0 && head[5] == 0 && head[6] == 0 && head[7] == 34
}
