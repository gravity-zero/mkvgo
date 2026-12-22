package reader

import (
	"cmp"
	"io"
	"slices"

	"github.com/gravity-zero/mkvgo/ebml"
	"github.com/gravity-zero/mkvgo/mkv"
)

func (p *parser) parseContentEncodings(size int64, t *mkv.Track) error {
	cur, _ := p.r.Seek(0, io.SeekCurrent)
	end := cur + size
	for {
		pos, _ := p.r.Seek(0, io.SeekCurrent)
		if pos >= end {
			break
		}
		eh, _, err := p.readHeader()
		if err != nil {
			return err
		}
		if p.pastParent(eh, end) {
			break
		}
		if eh.ID == mkv.IDContentEncoding {
			if err := p.parseContentEncoding(eh.Size, t); err != nil {
				return err
			}
		} else {
			if err := p.skip(eh.Size); err != nil {
				return err
			}
		}
	}
	return nil
}

// privateEncoding is one compression of a CodecPrivate and its ContentEncodingOrder.
type privateEncoding struct {
	order uint64
	enc   mkv.Track
}

// decodePrivate undoes the CodecPrivate's compressions, the highest ContentEncodingOrder first (RFC 9559 section
// 5.1.4.1.31.2).
func (p *parser) decodePrivate(private []byte) ([]byte, error) {
	slices.SortStableFunc(p.privateEncodings, func(a, b privateEncoding) int { return cmp.Compare(b.order, a.order) })
	for i := range p.privateEncodings {
		var err error
		if private, err = p.privateEncodings[i].enc.DecodePayload(private); err != nil {
			return nil, err
		}
	}
	return private, nil
}

func (p *parser) parseContentEncoding(size int64, t *mkv.Track) error {
	cur, _ := p.r.Seek(0, io.SeekCurrent)
	end := cur + size
	var encType, order uint64
	scope := uint64(1)
	enc := mkv.Track{ID: t.ID} // what this encoding states, apart from the track's others
	for {
		pos, _ := p.r.Seek(0, io.SeekCurrent)
		if pos >= end {
			break
		}
		eh, _, err := p.readHeader()
		if err != nil {
			return err
		}
		if p.pastParent(eh, end) {
			break
		}
		switch eh.ID {
		case mkv.IDContentCompression:
			err = p.parseContentCompression(eh.Size, &enc)
		case mkv.IDContentEncryption:
			err = p.parseContentEncryption(eh.Size, &enc)
		case mkv.IDContentEncodingType:
			encType, err = readUintOf(p.r, eh)
		case mkv.IDContentEncodingOrder:
			order, err = readUintOf(p.r, eh)
		case mkv.IDContentEncodingScope:
			scope, err = readUintOf(p.r, eh)
		default:
			err = p.skip(eh.Size)
		}
		if err != nil {
			return err
		}
	}
	if encType == 1 && enc.Encryption == "" {
		enc.Encryption = encryptionName(0, 0)
	}
	if t.Encryption == "" {
		t.Encryption = enc.Encryption
	}
	if encType == 0 && enc.Compression != mkv.CompressionNone {
		// The scope says what the compression covers: the blocks, the CodecPrivate, or both.
		if scope&2 != 0 {
			p.privateEncodings = append(p.privateEncodings, privateEncoding{order: order, enc: enc})
		}
		switch {
		case scope&1 == 0:
		case t.Compression == mkv.CompressionNone:
			t.Compression, t.HeaderStripping = enc.Compression, enc.HeaderStripping
		default: // blocks compressed twice: a Track states one compression, and either alone would decode them wrong
			t.Compression, t.HeaderStripping = mkv.CompressionUnknown, nil
		}
	}
	return nil
}

// parseContentEncryption names the track's encryption from ContentEncAlgo and the AES cipher mode.
func (p *parser) parseContentEncryption(size int64, t *mkv.Track) error {
	cur, _ := p.r.Seek(0, io.SeekCurrent)
	end := cur + size
	var algo, mode uint64
	for {
		pos, _ := p.r.Seek(0, io.SeekCurrent)
		if pos >= end {
			break
		}
		eh, _, err := p.readHeader()
		if err != nil {
			return err
		}
		if p.pastParent(eh, end) {
			break
		}
		switch eh.ID {
		case mkv.IDContentEncAlgo:
			algo, err = readUintOf(p.r, eh)
		case mkv.IDContentEncAESSettings:
			mode, err = p.parseAESCipherMode(eh.Size)
		default:
			err = p.skip(eh.Size)
		}
		if err != nil {
			return err
		}
	}
	t.Encryption = encryptionName(algo, mode)
	return nil
}

// parseAESCipherMode reads the AESSettingsCipherMode of a ContentEncAESSettings element.
func (p *parser) parseAESCipherMode(size int64) (uint64, error) {
	cur, _ := p.r.Seek(0, io.SeekCurrent)
	end := cur + size
	var mode uint64
	for {
		pos, _ := p.r.Seek(0, io.SeekCurrent)
		if pos >= end {
			return mode, nil
		}
		eh, _, err := p.readHeader()
		if err != nil {
			return 0, err
		}
		if p.pastParent(eh, end) {
			return mode, nil
		}
		if eh.ID == mkv.IDAESSettingsCipherMode {
			mode, err = readUintOf(p.r, eh)
		} else {
			err = p.skip(eh.Size)
		}
		if err != nil {
			return 0, err
		}
	}
}

func (p *parser) parseContentCompression(size int64, t *mkv.Track) error {
	// ContentCompAlgo defaults to 0 (zlib) when the element is absent, so the
	// presence of ContentCompression is itself the declaration. A common muxer writes
	// a compressed subtitle track as an EMPTY ContentCompression element - no
	// children at all - which is why "no child parsed" must not be read as "no
	// compression": that is how a whole PGS track came back as raw zlib.
	t.Compression = mkv.CompressionZlib
	cur, _ := p.r.Seek(0, io.SeekCurrent)
	end := cur + size
	for {
		pos, _ := p.r.Seek(0, io.SeekCurrent)
		if pos >= end {
			break
		}
		eh, _, err := p.readHeader()
		if err != nil {
			return err
		}
		if p.pastParent(eh, end) {
			break
		}
		switch eh.ID {
		case mkv.IDContentCompAlgo:
			algo, err := readUintOf(p.r, eh)
			if err != nil {
				return err
			}
			t.Compression = mkv.CompressionFromAlgo(algo)
		case mkv.IDContentCompSettings:
			if err := p.chargeMeta(eh.Size); err != nil {
				return err
			}
			v, err := ebml.ReadBytes(p.r, eh.Size)
			if err != nil {
				return err
			}
			t.HeaderStripping = v
		default:
			if err := p.skip(eh.Size); err != nil {
				return err
			}
		}
	}
	return nil
}
