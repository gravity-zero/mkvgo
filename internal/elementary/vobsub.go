package elementary

import (
	"bufio"
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/gravity-zero/mkvgo/mkv"
	"github.com/gravity-zero/mkvgo/mkv/subtitle"
)

// vobMaxBlock caps the bytes one block gathers from the .sub: a subpicture unit is at most 64 KiB, and a range
// between two index entries holds one unit or a part of one unless the .idx misses entries.
const vobMaxBlock = 1 << 20

// vobIndexMagic opens every .idx file.
const vobIndexMagic = "# VobSub index file"

// VobSubLanguage is one subtitle stream of a .idx: Index is its position in the file from 0, what OpenVobSub takes.
type VobSubLanguage struct {
	Index    int
	Language string // the id: line's code, as written ("en")
	Name     string // its alt: line, when it has one
}

// VobSubLanguages lists the subtitle streams of a .idx in file order.
func VobSubLanguages(idx io.Reader) ([]VobSubLanguage, error) {
	ix, err := subtitle.ParseVobSubIndex(idx)
	if err != nil {
		return nil, err
	}
	out := make([]VobSubLanguage, len(ix.Streams))
	for i, st := range ix.Streams {
		out[i] = VobSubLanguage{Index: i, Language: st.Language, Name: st.Name}
	}
	return out, nil
}

// vobStream reads one language of a .idx/.sub pair an index entry at a time.
type vobStream struct {
	sub     io.ReadSeeker
	br      *bufio.Reader
	pos     int64 // the .sub position br reads at
	size    int64
	track   mkv.Track
	entries []subtitle.VobSubEntry
	i       int
	lastTC  int64
	substrm byte
	rest    int // bytes the unit the last payload belongs to still needs, to tell a .sub cut inside a unit
	err     error
}

// OpenVobSub reads the stream at langIndex (VobSubLanguages' Index) of a .idx and its .sub. The track's CodecPrivate is
// the .idx header without its comments, blank lines and langidx: and time offset: lines, its Language the stream's id.
// A block is what the stream's packets carry between its index entry's position and the next entry's (to the end of
// the .sub for the last): one subpicture unit, or the part of one an entry splits. Its time is the entry's, with the
// delay: and time offset: applied, raised to the previous block's when it is earlier; a .idx states no duration, so a
// block has none. An entry at or past the end of the .sub, or whose range holds none of the stream's bytes, gives no
// block.
func OpenVobSub(idx io.Reader, sub io.ReadSeeker, langIndex int) (Stream, error) {
	ix, err := subtitle.ParseVobSubIndex(idx)
	if err != nil {
		return nil, err
	}
	if langIndex < 0 || langIndex >= len(ix.Streams) {
		return nil, fmt.Errorf("the VobSub .idx holds %d subtitle stream(s), from 0: no stream %d; pick one of those VobSubLanguages lists", len(ix.Streams), langIndex)
	}
	st := ix.Streams[langIndex]
	for k := 1; k < len(st.Entries); k++ {
		if st.Entries[k].Pos < st.Entries[k-1].Pos {
			return nil, fmt.Errorf("the VobSub .idx places entry %d of stream %d at byte %d of the .sub, before entry %d at byte %d; regenerate the .idx so its entries follow the .sub", k, langIndex, st.Entries[k].Pos, k-1, st.Entries[k-1].Pos)
		}
	}
	size, err := sub.Seek(0, io.SeekEnd)
	if err != nil {
		return nil, fmt.Errorf("VobSub .sub: %w", err)
	}
	t := mkv.Track{ID: 1, Type: mkv.SubtitleTrack, Codec: "vobsub", CodecPrivate: vobCodecPrivate(ix.Header), Language: st.Language}
	return &vobStream{sub: sub, size: size, pos: -1, track: t, entries: st.Entries, substrm: byte(0x20 + st.Index), lastTC: -1 << 63}, nil
}

// vobCodecPrivate keeps the lines of a .idx header a decoder reads: the comments, blank lines, the language in use and
// the time offset (already in the entries' times) go.
func vobCodecPrivate(header []byte) []byte {
	var out []byte
	for line := range strings.SplitSeq(string(header), "\n") {
		line = strings.TrimSpace(strings.TrimPrefix(line, "\xef\xbb\xbf"))
		key, _, _ := strings.Cut(strings.ToLower(line), ":")
		key = strings.TrimSpace(key)
		if line == "" || strings.HasPrefix(line, "#") || key == "langidx" || key == "time offset" {
			continue
		}
		out = append(append(out, line...), '\n')
	}
	return out
}

func (s *vobStream) Track() mkv.Track { return s.track }

func (s *vobStream) Next() (mkv.Block, error) {
	if s.err != nil {
		return mkv.Block{}, s.err
	}
	b, err := s.next()
	s.err = err
	return b, err
}

func (s *vobStream) next() (mkv.Block, error) {
	for s.i < len(s.entries) {
		e := s.entries[s.i]
		s.i++
		if e.Pos >= s.size {
			continue // some tools index a last entry at the end of the .sub
		}
		end, last := s.size, s.i == len(s.entries)
		if !last {
			end = min(s.entries[s.i].Pos, s.size)
		}
		data, err := s.gather(e.Pos, end, last)
		if err == nil && s.rest > 0 && s.pos >= s.size {
			err = fmt.Errorf("%w: the .sub ends %d bytes short of the unit's end", ErrTruncated, s.rest)
		}
		if err != nil {
			return mkv.Block{}, fmt.Errorf("VobSub: the entry at %d ms (byte %d of the .sub): %w", e.TimeMs, e.Pos, err)
		}
		if len(data) == 0 {
			continue
		}
		tc := max(e.TimeMs, s.lastTC)
		s.lastTC = tc
		return frameBlock(tc, true, data), nil
	}
	return mkv.Block{}, io.EOF
}

// seek places the buffered reader at pos, reusing it when it already reads there.
func (s *vobStream) seek(pos int64) error {
	if s.pos == pos && s.br != nil {
		return nil
	}
	if _, err := s.sub.Seek(pos, io.SeekStart); err != nil {
		return err
	}
	if s.br == nil {
		s.br = bufio.NewReaderSize(s.sub, 32<<10)
	} else {
		s.br.Reset(s.sub)
	}
	s.pos = pos
	return nil
}

// read fills p from the .sub; a short read is a file cut short.
func (s *vobStream) read(p []byte) error {
	n, err := io.ReadFull(s.br, p)
	s.pos += int64(n)
	if err != nil {
		if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
			return fmt.Errorf("%w: the .sub stops at byte %d inside a packet", ErrTruncated, s.pos)
		}
		return err
	}
	return nil
}

// gather collects the payloads of the stream's packets that start in [pos, end) of the .sub. last stops at the end of
// the unit the range opens on, past which the stream has no more entries.
func (s *vobStream) gather(pos, end int64, last bool) ([]byte, error) {
	if err := s.seek(pos); err != nil {
		return nil, err
	}
	var data []byte
	var head [14]byte
	for s.pos < end && (!last || len(data) == 0 || s.rest != 0) {
		at := s.pos
		if err := s.read(head[:6]); err != nil {
			return nil, err
		}
		if head[0] != 0 || head[1] != 0 || head[2] != 1 {
			return nil, fmt.Errorf("byte %d does not start an MPEG packet; the .sub is damaged there", at)
		}
		switch head[3] {
		case 0xba: // pack header: 14 bytes and the stuffing its last byte counts
			if err := s.read(head[6:]); err != nil {
				return nil, err
			}
			if head[4]>>6 != 1 {
				return nil, fmt.Errorf("the pack at byte %d is not an MPEG-2 program stream pack; give a DVD VobSub .sub", at)
			}
			if err := s.skip(int64(head[13] & 7)); err != nil {
				return nil, err
			}
		case 0xb9: // program end
			return data, nil
		case 0xbd: // private stream 1: the subpictures
			size := int(binary.BigEndian.Uint16(head[4:6]))
			pkt := make([]byte, size)
			if err := s.read(pkt); err != nil {
				return nil, err
			}
			if size < 4 || 3+int(pkt[2]) >= size {
				return nil, fmt.Errorf("the packet at byte %d holds no payload; the .sub is damaged there", at)
			}
			if pkt[3+int(pkt[2])] != s.substrm {
				continue // another language
			}
			if len(data)+size > vobMaxBlock {
				return nil, fmt.Errorf("the entry gathers more than %d bytes by the packet at byte %d; the .idx misses entries or the .sub is damaged", vobMaxBlock, at)
			}
			payload := pkt[4+int(pkt[2]):]
			s.account(payload)
			data = append(data, payload...)
		default: // system header, padding, any other stream
			if err := s.skip(int64(binary.BigEndian.Uint16(head[4:6]))); err != nil {
				return nil, err
			}
		}
	}
	return data, nil
}

// account follows the units' declared sizes through payload: a unit opens on its 16-bit size, one under 4 bytes
// leaves the rest of the payload untracked.
func (s *vobStream) account(payload []byte) {
	for len(payload) > 0 {
		if s.rest == 0 {
			if len(payload) < 2 {
				return
			}
			if s.rest = int(binary.BigEndian.Uint16(payload)); s.rest < 4 {
				s.rest = 0
				return
			}
		}
		n := min(s.rest, len(payload))
		s.rest -= n
		payload = payload[n:]
	}
}

// skip passes n bytes of the .sub.
func (s *vobStream) skip(n int64) error {
	m, err := s.br.Discard(int(n))
	s.pos += int64(m)
	if m < int(n) {
		if errors.Is(err, io.EOF) {
			return fmt.Errorf("%w: the .sub stops at byte %d inside a packet", ErrTruncated, s.pos)
		}
		return err
	}
	return nil
}

// sniffVobSubIndex reports a head that opens on the line every .idx opens on.
func sniffVobSubIndex(head []byte) bool {
	return bytes.HasPrefix(bytes.TrimPrefix(head, []byte("\xef\xbb\xbf")), []byte(vobIndexMagic))
}
