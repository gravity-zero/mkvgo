package elementary

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"

	"github.com/gravity-zero/mkvgo/mkv"
)

const (
	// cafMaxCookie caps the magic cookie: an ALAC one is 24 bytes, 60 or so wrapped in its atoms with a channel layout.
	cafMaxCookie = 64 << 10
	// cafMaxTable caps the packet table, kept as its own varints (1 to 3 bytes a packet): days of ALAC audio.
	cafMaxTable = 32 << 20
	// cafMaxPacket caps one packet: 4096 frames of 8 channels at 32 bits is 128 KiB.
	cafMaxPacket = 4 << 20
)

// cafStream reads the ALAC packets of a CAF file, sized by the packet table, timed by the frames each packet holds.
type cafStream struct {
	r         io.Reader
	off       int64 // file offset of the next packet
	track     mkv.Track
	rate      int64
	fpp       int64
	table     []byte // the packet table's varints still to read
	packets   int64  // the packets the table states
	read      int64
	remainder int64
	dataLeft  int64 // bytes of the data chunk left, -1 when it runs to the end of the file
	tableCut  bool
	hasTable  bool
}

// OpenCAF reads a CAF file holding ALAC. It seeks: the packet table that splits the data may follow it, as the
// demux writes it once the packet sizes are known.
func OpenCAF(r io.ReadSeeker) (Stream, error) {
	var h [8]byte
	if _, err := io.ReadFull(r, h[:]); err != nil || string(h[:4]) != "caff" {
		if string(h[:4]) == "caff" {
			return nil, errors.New("the CAF file is cut short inside its header: give a whole .caf file")
		}
		return nil, errors.New("not a CAF file: it does not open on caff; give a .caf file")
	}
	if binary.BigEndian.Uint16(h[4:6]) != 1 {
		return nil, fmt.Errorf("unsupported CAF version %d: only version 1 exists", binary.BigEndian.Uint16(h[4:6]))
	}
	s := &cafStream{r: r, dataLeft: -2}
	var desc, cookie []byte
	var dataAt int64
	pos := int64(8)
	for s.dataLeft != -1 {
		var ch [12]byte
		n, err := io.ReadFull(r, ch[:])
		if err == io.EOF || err == io.ErrUnexpectedEOF && n > 0 {
			break
		}
		if err != nil {
			return nil, err
		}
		typ, size := string(ch[:4]), int64(binary.BigEndian.Uint64(ch[4:]))
		pos += 12
		if size < 0 && (size != -1 || typ != "data") {
			return nil, fmt.Errorf("the CAF %q chunk at byte %d states an invalid size: the file is damaged; re-create it", typ, pos-12)
		}
		switch typ {
		case "desc":
			if desc, err = cafChunkBody(r, size, 32, 32, pos, "audio description"); err != nil {
				return nil, err
			}
		case "kuki":
			if cookie, err = cafChunkBody(r, size, 0, cafMaxCookie, pos, "magic cookie"); err != nil {
				return nil, err
			}
		case "pakt":
			if err := s.readTable(r, size, pos); err != nil {
				return nil, err
			}
		case "data":
			dataAt, s.dataLeft = pos, size
			if size == -1 {
				continue
			}
			if _, err := r.Seek(size, io.SeekCurrent); err != nil {
				return nil, err
			}
		default:
			if _, err := r.Seek(size, io.SeekCurrent); err != nil {
				return nil, err
			}
		}
		pos += size
	}
	if err := s.describe(desc, cookie); err != nil {
		return nil, err
	}
	switch {
	case s.dataLeft == -2:
		return nil, errors.New("the CAF file has no data chunk: it holds no audio")
	case !s.hasTable:
		return nil, errors.New("the CAF file has no packet table: its ALAC packets cannot be told apart without it; the file was cut short or written where it could not be completed, re-create it")
	case s.dataLeft >= 0 && s.dataLeft < 4:
		return nil, errors.New("the CAF data chunk is too short to hold its edit count: the file is damaged; re-create it")
	}
	if _, err := r.Seek(dataAt+4, io.SeekStart); err != nil {
		return nil, err
	}
	s.off = dataAt + 4
	if s.dataLeft > 0 {
		s.dataLeft -= 4
	}
	return s, nil
}

// cafChunkBody reads a chunk of size bytes (between lo and hi) at pos.
func cafChunkBody(r io.Reader, size, lo, hi, pos int64, what string) ([]byte, error) {
	if size < lo || size > hi {
		return nil, fmt.Errorf("the CAF %s at byte %d is %d bytes, not %d to %d: the file is damaged or not ALAC; re-create it", what, pos, size, lo, hi)
	}
	b, err := readUpTo(r, size)
	if err != nil {
		return nil, fmt.Errorf("the CAF %s is cut short at byte %d: give a whole .caf file", what, pos+int64(len(b)))
	}
	return b, nil
}

// readTable reads the packet table chunk: its counts, then the packet sizes kept as the varints they are. A table cut
// short keeps what it holds: the packets it sizes are delivered, then the cut reported.
func (s *cafStream) readTable(r io.Reader, size, pos int64) error {
	if size < 24 || size-24 > cafMaxTable {
		return fmt.Errorf("the CAF packet table at byte %d is %d bytes, outside 24 to %d: the file is damaged; re-create it", pos, size, cafMaxTable+24)
	}
	var h [24]byte
	if _, err := io.ReadFull(r, h[:]); err != nil {
		return fmt.Errorf("the CAF packet table is cut short at byte %d: re-create the file", pos)
	}
	s.packets = int64(binary.BigEndian.Uint64(h[0:8]))
	s.remainder = int64(binary.BigEndian.Uint32(h[20:24]))
	if s.packets < 0 {
		return fmt.Errorf("the CAF packet table at byte %d states a negative packet count: the file is damaged; re-create it", pos)
	}
	table, err := readUpTo(r, size-24)
	if err != nil {
		s.tableCut = true
	}
	s.table, s.hasTable = table, true
	return nil
}

// describe checks the description and the cookie are ALAC's and builds the track from them.
func (s *cafStream) describe(desc, cookie []byte) error {
	if desc == nil {
		return errors.New("the CAF file has no audio description (desc) chunk: it is damaged; re-create it")
	}
	if f := string(desc[8:12]); f != "alac" {
		return fmt.Errorf("the CAF file holds %q audio, not ALAC: only ALAC is read from CAF", f)
	}
	rate := math.Float64frombits(binary.BigEndian.Uint64(desc[0:8]))
	s.fpp = int64(binary.BigEndian.Uint32(desc[20:24]))
	channels, bits := binary.BigEndian.Uint32(desc[24:28]), binary.BigEndian.Uint32(desc[28:32])
	if !(rate >= 1 && rate <= 1<<24) || rate != math.Trunc(rate) || s.fpp == 0 || channels == 0 || channels > 255 {
		return errors.New("the CAF audio description states no usable rate, frames per packet or channel count: the file is damaged; re-create it")
	}
	cfg := alacCookie(cookie)
	if cfg == nil {
		return errors.New("the CAF file lacks the ALAC magic cookie (an ALACSpecificConfig of 24 bytes): it is damaged; re-create it")
	}
	if bits == 0 { // ALAC states its depth in the cookie
		bits = uint32(cfg[5])
	}
	s.rate = int64(rate)
	ch, depth := uint8(channels), uint8(bits)
	s.track = mkv.Track{ID: 1, Type: mkv.AudioTrack, Codec: "A_ALAC", CodecPrivate: cfg, SampleRate: &rate, Channels: &ch}
	if depth > 0 {
		s.track.BitDepth = &depth
	}
	return nil
}

// alacCookie is the ALACSpecificConfig a magic cookie holds: as stored, or out of its frma and alac atoms; nil when it holds none.
func alacCookie(k []byte) []byte {
	if len(k) >= 12 && string(k[4:8]) == "frma" {
		k = k[12:]
	}
	if len(k) >= 36 && string(k[4:8]) == "alac" {
		return append([]byte(nil), k[12:36]...)
	}
	if len(k) < 24 {
		return nil
	}
	return k
}

func (s *cafStream) Track() mkv.Track { return s.track }

func (s *cafStream) Next() (mkv.Block, error) {
	for {
		b, err := s.packet()
		if err != nil || len(b.Data) > 0 {
			return b, err
		}
	}
}

// packet reads the next packet; an empty one comes back with no data, its frames counted.
func (s *cafStream) packet() (mkv.Block, error) {
	if s.read >= s.packets {
		return mkv.Block{}, io.EOF
	}
	size, ok := s.nextSize()
	switch {
	case !ok && s.tableCut:
		return mkv.Block{}, truncatedAt(s.off)
	case !ok:
		return mkv.Block{}, fmt.Errorf("the CAF packet table sizes fewer packets than the %d it states: the file is damaged; re-create it", s.packets)
	case size > cafMaxPacket:
		return mkv.Block{}, fmt.Errorf("the CAF packet table gives packet %d a size of %d bytes, past %d: the file is damaged; re-create it", s.read, size, cafMaxPacket)
	case s.dataLeft >= 0 && size > s.dataLeft:
		return mkv.Block{}, fmt.Errorf("the CAF packet table runs past the data chunk at packet %d: the file is damaged; re-create it", s.read)
	}
	data, err := readUpTo(s.r, size)
	if err != nil {
		return mkv.Block{}, truncatedAt(s.off + int64(len(data)))
	}
	s.off += size
	if s.dataLeft >= 0 {
		s.dataLeft -= size
	}
	start := s.read * s.fpp
	end := start + s.fpp
	if s.read == s.packets-1 && s.remainder > 0 && s.remainder < s.fpp {
		end -= s.remainder
	}
	s.read++
	return audioFrame(data, start, end, s.rate), nil
}

// nextSize decodes the next packet size from the table: 7 bits a byte, the high bit set on all but the last.
func (s *cafStream) nextSize() (int64, bool) {
	var v int64
	for i, c := range s.table {
		if i == 8 {
			return 0, false
		}
		v = v<<7 | int64(c&0x7F)
		if c&0x80 == 0 {
			s.table = s.table[i+1:]
			return v, true
		}
	}
	return 0, false
}

// sniffCAF reports whether head opens a CAF file: the caff marker, version 1, then the desc chunk.
func sniffCAF(head []byte) bool {
	return len(head) >= 12 && string(head[:4]) == "caff" && binary.BigEndian.Uint16(head[4:6]) == 1 && string(head[8:12]) == "desc"
}
