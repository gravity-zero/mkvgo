package elementary

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
)

// oggMaxPacket caps a packet reassembled across pages: audio packets are kilobytes, a setup header tens of them, a Theora frame
// of a large picture hundreds.
const oggMaxPacket = 4 << 20

// oggPage is the packets completed on one page, with the page's granule position (-1 when none completes on it).
type oggPage struct {
	granule int64
	eos     bool
	packets [][]byte
}

// oggReader reads the pages of a single logical Ogg stream, checking each page's CRC, and reassembles its packets.
type oggReader struct {
	r        *countingReader
	serial   uint32
	started  bool
	ended    bool
	partial  []byte // a packet a later page continues
	open     bool   // partial is in use
	pending  oggPage
	pageBody [255 * 255]byte
}

func newOggReader(r io.Reader) *oggReader { return &oggReader{r: &countingReader{r: r}} }

// page reads the next page: io.EOF after the last one, ErrTruncated when the file stops inside a page or a packet.
func (o *oggReader) page() (oggPage, error) {
	start := o.r.off
	var h [27]byte
	if _, err := io.ReadFull(o.r, h[:]); err != nil {
		if err == io.EOF && !o.open {
			return oggPage{}, io.EOF
		}
		return oggPage{}, o.cut(err)
	}
	if string(h[:4]) != "OggS" {
		if o.ended {
			return oggPage{}, fmt.Errorf("unexpected bytes after the end of the Ogg stream, at byte %d: cut the file there", start)
		}
		return oggPage{}, fmt.Errorf("no Ogg page at byte %d: the file is not Ogg or is damaged there; give an .ogg or .opus file", start)
	}
	if h[4] != 0 {
		return oggPage{}, fmt.Errorf("the Ogg page at byte %d has version %d, which no Ogg file uses: the file is damaged there", start, h[4])
	}
	serial := binary.LittleEndian.Uint32(h[14:])
	switch {
	case !o.started:
		o.serial, o.started = serial, true
	case serial != o.serial || o.ended:
		return oggPage{}, fmt.Errorf("the Ogg file holds more than one stream (serial %d, then %d at byte %d): only a single-stream Ogg file can be read; extract the audio stream into a file of its own first", o.serial, serial, start)
	}
	lacing := make([]byte, h[26])
	if _, err := io.ReadFull(o.r, lacing); err != nil {
		return oggPage{}, o.cut(err)
	}
	size := 0
	for _, l := range lacing {
		size += int(l)
	}
	body := o.pageBody[:size]
	if _, err := io.ReadFull(o.r, body); err != nil {
		return oggPage{}, o.cut(err)
	}
	want := binary.LittleEndian.Uint32(h[22:])
	binary.LittleEndian.PutUint32(h[22:], 0)
	if oggCRC(oggCRC(oggCRC(0, h[:]), lacing), body) != want {
		return oggPage{}, fmt.Errorf("the Ogg page at byte %d fails its checksum: the file is damaged there; re-create it from a clean copy", start)
	}
	flags := h[5]
	p := oggPage{granule: int64(binary.LittleEndian.Uint64(h[6:])), eos: flags&4 != 0}
	skip := flags&1 != 0 && !o.open // continues a packet whose start was lost: drop the rest of it
	if flags&1 == 0 {
		o.partial, o.open = nil, false // a packet the page should have continued is lost
	}
	pos := 0
	for _, l := range lacing {
		piece := body[pos : pos+int(l)]
		pos += int(l)
		if !skip {
			if len(o.partial)+len(piece) > oggMaxPacket {
				return oggPage{}, fmt.Errorf("an Ogg packet runs past %d bytes at byte %d: the file is damaged or holds no audio packets; re-create it", oggMaxPacket, start)
			}
			if need := len(o.partial) + len(piece); need > cap(o.partial) { // doubling: a packet near the cap costs twice its size, not five times
				grown := make([]byte, len(o.partial), min(max(2*cap(o.partial), need), oggMaxPacket))
				copy(grown, o.partial)
				o.partial = grown
			}
			o.partial, o.open = append(o.partial, piece...), true
		}
		if l < 255 {
			if !skip {
				p.packets = append(p.packets, o.partial)
			}
			o.partial, o.open, skip = nil, false, false
		}
	}
	if p.granule < 0 {
		p.granule = -1
	}
	o.ended = p.eos
	return p, nil
}

// cut is the error of a read that stopped short: ErrTruncated at the offset reached, or the read's own error.
func (o *oggReader) cut(err error) error {
	if err == io.EOF || err == io.ErrUnexpectedEOF {
		return truncatedAt(o.r.off)
	}
	return err
}

// nextPage returns what remains of the page headers were taken from, else reads a page that completes a packet.
func (o *oggReader) nextPage() (oggPage, error) {
	if len(o.pending.packets) > 0 {
		p := o.pending
		o.pending = oggPage{}
		return p, nil
	}
	for {
		p, err := o.page()
		if err != nil || len(p.packets) > 0 || p.eos {
			return p, err
		}
	}
}

// headerPacket returns the next packet, a header one: an end of file there means the stream holds no audio.
func (o *oggReader) headerPacket(what string) ([]byte, error) {
	for len(o.pending.packets) == 0 {
		p, err := o.page()
		if err == io.EOF || err == nil && p.eos && len(p.packets) == 0 {
			return nil, fmt.Errorf("the Ogg stream ends before its %s: the file is damaged; re-create it", what)
		}
		if err != nil {
			return nil, err
		}
		o.pending = p
	}
	pkt := o.pending.packets[0]
	o.pending.packets = o.pending.packets[1:]
	return pkt, nil
}

// OpenOgg reads an Ogg file holding one Opus, Vorbis or Theora stream, from its first packet.
func OpenOgg(r io.Reader) (Stream, error) {
	o := newOggReader(r)
	first, err := o.headerPacket("first header")
	if err != nil {
		return nil, err
	}
	switch c := oggCodec(first); c {
	case "opus":
		return openOggOpus(o, first)
	case "vorbis":
		return openOggVorbis(o, first)
	case "theora":
		return openOggTheora(o, first)
	case "unknown":
		return nil, errors.New("the Ogg file holds a codec mkvgo does not know: only Opus, Vorbis and Theora are read from Ogg")
	default:
		return nil, fmt.Errorf("the Ogg file holds %s: only Opus, Vorbis and Theora are read from Ogg", oggCodecName[c])
	}
}

// oggCodecName is how a refusal names the codec oggCodec found.
var oggCodecName = map[string]string{"opus": "Opus", "vorbis": "Vorbis", "flac": "FLAC", "theora": "Theora video", "speex": "Speex", "skeleton": "a Skeleton index", "pcm": "PCM"}

// oggCodec names the codec a stream's first packet announces, "unknown" when it is none known.
func oggCodec(p []byte) string {
	for _, c := range []struct{ magic, name string }{
		{"OpusHead", "opus"}, {"\x01vorbis", "vorbis"}, {"\x7fFLAC", "flac"}, {"\x80theora", "theora"},
		{"Speex   ", "speex"}, {"fishead\x00", "skeleton"}, {"PCM     ", "pcm"},
	} {
		if len(p) >= len(c.magic) && string(p[:len(c.magic)]) == c.magic {
			return c.name
		}
	}
	return "unknown"
}

// sniffOgg reports the codec of the Ogg stream head opens on ("opus", "vorbis", ... or "unknown"), "" when head opens no Ogg stream.
func sniffOgg(head []byte) string {
	if len(head) < 28 || string(head[:4]) != "OggS" || head[4] != 0 || head[5]&2 == 0 {
		return ""
	}
	start := 27 + int(head[26])
	if start >= len(head) {
		return ""
	}
	return oggCodec(head[start:])
}

// oggCRCTable is the Ogg page checksum's table: CRC-32, polynomial 0x04C11DB7, unreflected, initial 0.
var oggCRCTable = func() (t [256]uint32) {
	for i := range t {
		r := uint32(i) << 24
		for range 8 {
			r = r<<1 ^ 0x04C11DB7*(r>>31)
		}
		t[i] = r
	}
	return t
}()

func oggCRC(c uint32, b []byte) uint32 {
	for _, x := range b {
		c = c<<8 ^ oggCRCTable[byte(c>>24)^x]
	}
	return c
}
