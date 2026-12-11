package elementary

import (
	"bytes"
	"errors"
	"fmt"
	"io"

	"github.com/gravity-zero/mkvgo/mkv"
)

// mjpeg.go - Motion JPEG streams (.mjpeg, .mjpg): JPEG images one after the other. An image is followed segment by
// segment, each by the length it states, so one embedded in another (the thumbnail of an EXIF segment) is not
// taken for the next.

const maxMJPEGFrame = 64 << 20

type mjpegStream struct {
	sc    m4vStream // the scanner: its input, its pending bytes and their offset
	track mkv.Track
	clock frameClock
	n     int64
	err   error
}

func sniffMJPEG(head []byte) bool {
	return len(head) >= 4 && head[0] == 0xFF && head[1] == 0xD8 && head[2] == 0xFF && head[3] >= 0xC0
}

// OpenMJPEG reads a Motion JPEG stream, a block an image, all keyframes. The stream states no times: frameRate times
// the images, and without one the stream is refused.
func OpenMJPEG(r io.Reader, frameRate float64) (Stream, error) {
	s := &mjpegStream{sc: m4vStream{src: newSource(r)}}
	if err := s.sc.fill(4); err != nil {
		return nil, err
	}
	if !sniffMJPEG(s.sc.pend) {
		return nil, errors.New("not a Motion JPEG stream: it does not open on a JPEG image; give a .mjpeg file")
	}
	clock, err := newFrameClock(0, 0, frameRate)
	if err != nil {
		if errors.Is(err, ErrNoFrameRate) {
			return nil, fmt.Errorf("MJPEG images carry no times: %w", err)
		}
		return nil, err
	}
	end, w, h, err := s.image()
	if err != nil {
		return nil, err
	}
	if end < 0 || w == 0 || h == 0 {
		return nil, errors.New("the Motion JPEG stream's first image is cut short or states no size; re-create the file")
	}
	s.clock = clock
	s.track = mkv.Track{ID: 1, Type: mkv.VideoTrack, Codec: "V_MJPEG", Width: &w, Height: &h}
	clock.describe(&s.track)
	return s, nil
}

func (s *mjpegStream) Track() mkv.Track { return s.track }

// FrameClock is the clock the frames are timed by, see Clocked.
func (s *mjpegStream) FrameClock() (num, den uint64, rate float64) {
	return s.clock.num, s.clock.den, s.clock.rate
}

func (s *mjpegStream) Next() (mkv.Block, error) {
	if s.err != nil {
		return mkv.Block{}, s.err
	}
	b, err := s.next()
	s.err = err
	return b, err
}

func (s *mjpegStream) next() (mkv.Block, error) {
	sc := &s.sc
	for { // the fill bytes between two images
		if err := sc.fill(2); err != nil {
			return mkv.Block{}, err
		}
		if len(sc.pend) == 0 {
			return mkv.Block{}, io.EOF
		}
		if len(sc.pend) >= 2 && sc.pend[0] == 0xFF && sc.pend[1] == 0xD8 {
			break
		}
		if sc.pend[0] != 0xFF && sc.pend[0] != 0x00 {
			return mkv.Block{}, fmt.Errorf("MJPEG stream holds no image at byte %d: what follows the last one is not a JPEG; the images before it were read", sc.pos)
		}
		sc.take(1)
	}
	start := sc.pos
	end, _, _, err := s.image()
	if err != nil {
		return mkv.Block{}, err
	}
	if end < 0 {
		sc.pos += int64(len(sc.pend))
		sc.pend = sc.pend[:0]
		return mkv.Block{}, fmt.Errorf("%w: the image at byte %d stops at byte %d before its end marker; the images before it are complete", ErrTruncated, start, sc.src.off)
	}
	tc, ok := s.clock.ms(s.n)
	if !ok {
		return mkv.Block{}, errors.New("MJPEG stream runs past what a millisecond count holds; give a frame rate the stream plays at")
	}
	s.n++
	return frameBlock(tc, true, sc.take(end)), nil
}

// need reads until pend holds n bytes: false when the input ends first.
func (s *mjpegStream) need(n int) (bool, error) {
	if n > maxMJPEGFrame {
		return false, fmt.Errorf("MJPEG image at byte %d runs past %d bytes, more than an image may hold; the stream is damaged from there", s.sc.pos, maxMJPEGFrame)
	}
	if err := s.sc.fill(n); err != nil {
		return false, err
	}
	return len(s.sc.pend) >= n, nil
}

// image follows the image pend opens on to its end marker: where it ends in pend (-1 when the input ends first) and
// the size its frame header states.
func (s *mjpegStream) image() (end int, w, h uint32, err error) {
	at := 2 // past the start marker
	for {
		ok, err := s.need(at + 2)
		if err != nil || !ok {
			return -1, 0, 0, err
		}
		p := s.sc.pend
		if p[at] != 0xFF {
			return -1, 0, 0, fmt.Errorf("MJPEG image at byte %d holds no marker at byte %d; the stream is damaged from there", s.sc.pos, s.sc.pos+int64(at))
		}
		m := p[at+1]
		switch {
		case m == 0xFF: // a fill byte ahead of a marker
			at++
			continue
		case m == 0xD9:
			return at + 2, w, h, nil
		case m == 0x01 || m >= 0xD0 && m <= 0xD8: // markers that stand alone
			at += 2
			continue
		}
		if ok, err := s.need(at + 4); err != nil || !ok {
			return -1, 0, 0, err
		}
		p = s.sc.pend
		size := int(p[at+2])<<8 | int(p[at+3])
		if size < 2 {
			return -1, 0, 0, fmt.Errorf("MJPEG image at byte %d holds a segment of no length at byte %d; the stream is damaged from there", s.sc.pos, s.sc.pos+int64(at))
		}
		if ok, err := s.need(at + 2 + size); err != nil || !ok {
			return -1, 0, 0, err
		}
		p = s.sc.pend
		if m >= 0xC0 && m <= 0xCF && m != 0xC4 && m != 0xC8 && m != 0xCC && size >= 7 && w == 0 { // a frame header
			h, w = uint32(p[at+5])<<8|uint32(p[at+6]), uint32(p[at+7])<<8|uint32(p[at+8])
		}
		at += 2 + size
		if m != 0xDA {
			continue
		}
		// The scan's coded bytes run to the next marker: 0xFF 0x00 is a coded 0xFF, a restart marker stays inside.
		for {
			i := bytes.IndexByte(s.sc.pend[min(at, len(s.sc.pend)):], 0xFF)
			if i < 0 {
				at = len(s.sc.pend)
			} else {
				at += i
			}
			if ok, err := s.need(at + 2); err != nil || !ok {
				return -1, 0, 0, err
			}
			if i < 0 {
				continue
			}
			if c := s.sc.pend[at+1]; c == 0x00 || c >= 0xD0 && c <= 0xD7 {
				at += 2
				continue
			} else if c == 0xFF {
				at++
				continue
			}
			break
		}
	}
}
