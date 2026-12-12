package elementary

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"

	"github.com/gravity-zero/mkvgo/mkv"
)

const (
	// supHeaderLen is a .sup segment's header: "PG", the presentation and decoding times (90 kHz), type, size.
	supHeaderLen = 13
	// supMaxDisplaySet caps the bytes one block gathers: what a PGS epoch's objects may hold together.
	supMaxDisplaySet = 16 << 20
	// PGS segment types: presentation composition (opens a display set) and end of display set.
	supSegPCS = 0x16
	supSegEND = 0x80
)

// supSegTypes are the segment types a PGS stream holds: palette, object, composition, window, end.
var supSegTypes = map[byte]bool{0x14: true, 0x15: true, supSegPCS: true, 0x17: true, supSegEND: true}

// supStream reads a .sup file a display set at a time.
type supStream struct {
	src  *source
	head [supHeaderLen]byte
	held bool // head holds the next segment's header, read past the end of the set before it
	err  error
}

// OpenSUP reads a PGS stream in a .sup file: each segment behind "PG" and its presentation time on the 90 kHz clock.
// A block is one display set: its segments without their .sup headers, from a composition segment or the first
// segment after an end segment, to the next end segment; its time is its first segment's presentation time,
// truncated to the millisecond. A .sup states no duration, so a block has none.
func OpenSUP(r io.Reader) (Stream, error) {
	s := &supStream{src: newSource(r)}
	n, _ := s.src.readFull(s.head[:])
	if n < 2 || string(s.head[:2]) != "PG" {
		return nil, errors.New("not a PGS .sup file: it does not open on \"PG\"; give a PGS subtitle stream as .sup")
	}
	if n < supHeaderLen {
		return nil, fmt.Errorf("%w: the .sup ends at byte %d inside its first segment header", ErrTruncated, n)
	}
	if !supSegTypes[s.head[10]] {
		return nil, fmt.Errorf("not a PGS .sup file: its first segment has the type 0x%02x, which PGS does not define; give a PGS subtitle stream as .sup", s.head[10])
	}
	s.held = true
	return s, nil
}

func (s *supStream) Track() mkv.Track {
	return mkv.Track{ID: 1, Type: mkv.SubtitleTrack, Codec: "pgs"}
}

func (s *supStream) Next() (mkv.Block, error) {
	if s.err != nil {
		return mkv.Block{}, s.err
	}
	b, err := s.next()
	s.err = err
	return b, err
}

func (s *supStream) next() (mkv.Block, error) {
	var set []byte
	var tc int64
	for {
		start := s.src.off
		if s.held {
			start -= supHeaderLen
			s.held = false
		} else {
			n, err := s.src.readFull(s.head[:])
			if n == 0 && errors.Is(err, io.EOF) {
				if len(set) == 0 {
					return mkv.Block{}, io.EOF
				}
				return frameBlock(tc, true, set), nil // a last display set without its end segment
			}
			if n < supHeaderLen {
				return mkv.Block{}, s.src.readErr(start, err)
			}
		}
		if s.head[0] != 'P' || s.head[1] != 'G' {
			return mkv.Block{}, fmt.Errorf("PGS .sup: the segment at byte %d starts with %q, not \"PG\"; the file is damaged from there", start, s.head[:2])
		}
		typ, size := s.head[10], int(binary.BigEndian.Uint16(s.head[11:13]))
		if typ == supSegPCS && len(set) > 0 { // a composition opens the next display set: the one before had no end
			s.held = true
			return frameBlock(tc, true, set), nil
		}
		if len(set)+3+size > supMaxDisplaySet {
			return mkv.Block{}, fmt.Errorf("PGS .sup: the display set at %d ms holds more than %d bytes by its segment at byte %d; the file is damaged from there", tc, supMaxDisplaySet, start)
		}
		if len(set) == 0 {
			tc = int64(binary.BigEndian.Uint32(s.head[2:6])) / 90
		}
		set = append(set, s.head[10:13]...)
		set = append(set, make([]byte, size)...)
		if n, err := s.src.readFull(set[len(set)-size:]); n < size {
			return mkv.Block{}, s.src.readErr(start, err)
		}
		if typ == supSegEND {
			return frameBlock(tc, true, set), nil
		}
	}
}

// sniffSUP reports a head that opens on a .sup segment header: "PG" and a PGS segment type, and, when head reaches
// the next segment, its "PG" where the first one ends.
func sniffSUP(head []byte) bool {
	if len(head) < supHeaderLen || head[0] != 'P' || head[1] != 'G' || !supSegTypes[head[10]] {
		return false
	}
	next := supHeaderLen + int(binary.BigEndian.Uint16(head[11:13]))
	return len(head) < next+2 || (head[next] == 'P' && head[next+1] == 'G')
}
