package elementary

import (
	"encoding/binary"
	"errors"
	"io"

	"github.com/gravity-zero/mkvgo/mkv"
)

// oggVorbisStream reads the audio packets of an Ogg Vorbis file. With the block sizes and the modes the headers
// give, a packet's samples are a quarter of its block and of the one before (none for the first), placed from the
// first page's granule; without them every packet completed on a page starts at the granule of the page before.
type oggVorbisStream struct {
	o        *oggReader
	track    mkv.Track
	rate     int64
	vb       vorbisBlocks
	timed    bool // vb holds the modes
	queue    []mkv.Block
	pos      int64 // the end of the last packet, in samples
	prevSize int
	started  bool
}

// OpenOggVorbis reads an Ogg Vorbis file: its three headers become the CodecPrivate, Xiph-laced as Matroska keeps them.
func OpenOggVorbis(r io.Reader) (Stream, error) {
	o := newOggReader(r)
	first, err := o.headerPacket("identification header")
	if err != nil {
		return nil, err
	}
	if c := oggCodec(first); c != "vorbis" {
		return nil, notOggCodec(c, "Vorbis")
	}
	return openOggVorbis(o, first)
}

func openOggVorbis(o *oggReader, ident []byte) (Stream, error) {
	if len(ident) < 30 || binary.LittleEndian.Uint32(ident[7:11]) != 0 || ident[11] == 0 || ident[29]&1 == 0 {
		return nil, errors.New("the Vorbis identification header is malformed: the file is damaged; re-create it")
	}
	rate := int64(binary.LittleEndian.Uint32(ident[12:16]))
	if rate <= 0 {
		return nil, errors.New("the Vorbis identification header states no sample rate: the file is damaged; re-create it")
	}
	comment, err := o.headerPacket("comment header")
	if err != nil {
		return nil, err
	}
	setup, err := o.headerPacket("setup header")
	if err != nil {
		return nil, err
	}
	if len(comment) < 7 || string(comment[:7]) != "\x03vorbis" || len(setup) < 7 || string(setup[:7]) != "\x05vorbis" {
		return nil, errors.New("the Ogg Vorbis file lacks its comment or setup header: the file is damaged; re-create it")
	}
	cp := []byte{2}
	cp = xiphLace(xiphLace(cp, len(ident)), len(comment))
	cp = append(append(append(cp, ident...), comment...), setup...)
	ch, srate := ident[11], float64(rate)
	s := &oggVorbisStream{o: o, rate: rate,
		track: mkv.Track{ID: 1, Type: mkv.AudioTrack, Codec: "vorbis", CodecPrivate: cp, Channels: &ch, SampleRate: &srate}}
	s.vb, s.timed = parseVorbisBlocks(ident, setup)
	return s, nil
}

// xiphLace appends n as a Xiph lacing size: a run of 255s and a final byte below 255.
func xiphLace(b []byte, n int) []byte {
	for ; n >= 255; n -= 255 {
		b = append(b, 255)
	}
	return append(b, byte(n))
}

func (s *oggVorbisStream) Track() mkv.Track { return s.track }

func (s *oggVorbisStream) Next() (mkv.Block, error) {
	for len(s.queue) == 0 {
		p, err := s.o.nextPage()
		if err != nil {
			return mkv.Block{}, err
		}
		if s.timed {
			s.queueTimed(p)
		} else {
			s.queueByGranule(p)
		}
		if p.eos && len(s.queue) == 0 {
			return mkv.Block{}, io.EOF
		}
	}
	b := s.queue[0]
	s.queue = s.queue[1:]
	return b, nil
}

// queueTimed times the page's packets from their block sizes; the last page's granule short of their end is the
// last packet's padding.
func (s *oggVorbisStream) queueTimed(p oggPage) {
	sizes := make([]int, len(p.packets))
	prev, total := s.prevSize, int64(0)
	for i, pkt := range p.packets {
		if cur := s.vb.blockSize(pkt); cur > 0 {
			if prev > 0 {
				total += int64(prev/4 + cur/4)
			}
			prev, sizes[i] = cur, cur
		}
	}
	if !s.started && len(p.packets) > 0 {
		s.started = true
		if p.granule >= 0 && !p.eos {
			s.pos = max(p.granule-total, 0)
		}
	}
	for i, pkt := range p.packets {
		start := s.pos
		if sizes[i] > 0 {
			if s.prevSize > 0 {
				s.pos += int64(s.prevSize/4 + sizes[i]/4)
			}
			s.prevSize = sizes[i]
		}
		if len(pkt) > 0 {
			s.queue = append(s.queue, audioFrame(pkt, start, s.pos, s.rate))
		}
	}
	if p.eos && p.granule >= 0 && p.granule < s.pos && len(s.queue) > 0 {
		trim := s.pos - p.granule
		s.queue[len(s.queue)-1].DiscardPaddingNs = (trim*1_000_000_000 + s.rate/2) / s.rate
	}
}

// queueByGranule starts every packet completed on the page where the page before ended, its duration unknown.
func (s *oggVorbisStream) queueByGranule(p oggPage) {
	for _, pkt := range p.packets {
		if len(pkt) > 0 {
			s.queue = append(s.queue, audioFrame(pkt, s.pos, s.pos, s.rate))
		}
	}
	if p.granule >= s.pos {
		s.pos = p.granule
	}
}

// vorbisBlocks is what a Vorbis audio packet's sample count takes: the two block sizes and each mode's blockflag.
type vorbisBlocks struct {
	size     [2]int
	long     []bool
	modeBits int
}

// blockSize is the block an audio packet codes, 0 for an empty or a header packet or a mode the setup lacks.
func (vb vorbisBlocks) blockSize(p []byte) int {
	if len(p) == 0 || p[0]&1 != 0 {
		return 0
	}
	mode := int(p[0]>>1) & (1<<vb.modeBits - 1)
	if mode >= len(vb.long) {
		return 0
	}
	if vb.long[mode] {
		return vb.size[1]
	}
	return vb.size[0]
}

// parseVorbisBlocks reads the block sizes from the identification header and the modes' blockflags from the end of
// the setup header, read backwards from its framing bit as the modes are the last thing it holds; the codebooks
// before them need no parsing. The mode count is the last one whose 6-bit field agrees with the modes read: the
// same reading as the demux's Ogg Vorbis writer, so the samples it counted are the ones counted back.
func parseVorbisBlocks(ident, setup []byte) (vorbisBlocks, bool) {
	var vb vorbisBlocks
	if len(ident) < 30 || len(setup) < 8 || setup[0] != 5 || string(setup[1:7]) != "vorbis" {
		return vb, false
	}
	e0, e1 := int(ident[28]&0x0F), int(ident[28]>>4)
	if e0 < 6 || e1 > 13 || e0 > e1 {
		return vb, false
	}
	vb.size = [2]int{1 << e0, 1 << e1}
	r := backBits{b: setup, pos: len(setup) * 8}
	for {
		bit, ok := r.read(1)
		if !ok {
			return vb, false
		}
		if bit == 1 {
			break
		}
	}
	var flags []bool
	count := 0
	for len(flags) < 64 && r.pos >= 41+6 {
		mapping, _ := r.read(8)
		transform, _ := r.read(16)
		window, _ := r.read(16)
		if mapping > 63 || transform != 0 || window != 0 {
			break
		}
		flag, _ := r.read(1)
		flags = append(flags, flag == 1)
		if n, _ := r.peek(6); int(n)+1 == len(flags) {
			count = len(flags)
		}
	}
	if count == 0 {
		return vb, false
	}
	for i := range count {
		vb.long = append(vb.long, flags[count-1-i])
	}
	for 1<<vb.modeBits < count {
		vb.modeBits++
	}
	return vb, true
}

// backBits reads an LSB-first bit stream backwards from bit pos, each value most significant bit first: a field
// written last comes back first, its value intact.
type backBits struct {
	b   []byte
	pos int
}

func (r *backBits) read(n int) (uint32, bool) {
	if r.pos < n {
		return 0, false
	}
	var v uint32
	for range n {
		r.pos--
		v = v<<1 | uint32(r.b[r.pos/8]>>(r.pos%8)&1)
	}
	return v, true
}

func (r backBits) peek(n int) (uint32, bool) { return r.read(n) }
