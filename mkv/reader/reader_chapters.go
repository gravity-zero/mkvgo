package reader

import (
	"bytes"
	"fmt"
	"io"
	"unsafe"

	"github.com/gravity-zero/mkvgo/ebml"
	"github.com/gravity-zero/mkvgo/mkv"
)

func (p *parser) parseChapters(size int64, c *mkv.Container) error {
	cur, _ := p.r.Seek(0, io.SeekCurrent)
	end := cur + size
	var eds []mkv.Edition
	defer func() { placeEditions(c, eds) }()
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
		if eh.ID == mkv.IDEditionEntry {
			ed, err := p.parseEditionEntry(eh.Size)
			if err != nil {
				return err
			}
			if err := p.chargeMeta(int64(unsafe.Sizeof(ed))); err != nil {
				return err
			}
			eds = append(eds, ed)
		} else {
			if err := p.skip(eh.Size); err != nil {
				return err
			}
		}
	}
	return nil
}

func (p *parser) parseEditionEntry(size int64) (mkv.Edition, error) {
	cur, _ := p.r.Seek(0, io.SeekCurrent)
	end := cur + size
	var ed mkv.Edition
	for {
		pos, _ := p.r.Seek(0, io.SeekCurrent)
		if pos >= end {
			break
		}
		eh, _, err := p.readHeader()
		if err != nil {
			return ed, err
		}
		if p.pastParent(eh, end) {
			break
		}
		switch eh.ID {
		case mkv.IDEditionUID:
			if ed.UID, err = readUintOf(p.r, eh); err != nil {
				return ed, err
			}
		case mkv.IDEditionFlagDefault, mkv.IDEditionFlagHidden, mkv.IDEditionFlagOrdered:
			v, err := readUintOf(p.r, eh)
			if err != nil {
				return ed, err
			}
			switch eh.ID {
			case mkv.IDEditionFlagDefault:
				ed.Default = v == 1
			case mkv.IDEditionFlagHidden:
				ed.Hidden = v == 1
			default:
				ed.Ordered = v == 1
			}
		case mkv.IDChapterAtom:
			ch, err := p.parseChapterAtom(eh.Size, 0)
			if err != nil {
				return ed, err
			}
			if err := p.chargeMeta(int64(unsafe.Sizeof(ch))); err != nil {
				return ed, err
			}
			ed.Chapters = append(ed.Chapters, ch)
		default:
			if err := p.keepRaw(&ed.Unmodeled, mkv.IDEditionEntry, eh); err != nil {
				return ed, err
			}
		}
	}
	return ed, nil
}

// placeEditions puts the default edition's chapters (EditionFlagDefault, else the first edition) in Chapters and the others in OtherEditions.
func placeEditions(c *mkv.Container, eds []mkv.Edition) {
	if len(eds) == 0 {
		return
	}
	def := 0
	for i, ed := range eds {
		if ed.Default {
			def = i
			break
		}
	}
	c.Chapters = append(c.Chapters, eds[def].Chapters...)
	c.ChaptersEdition = eds[def]
	c.ChaptersEdition.Chapters = nil
	for i, ed := range eds {
		if i != def {
			c.OtherEditions = append(c.OtherEditions, ed)
		}
	}
}

func (p *parser) parseChapterAtom(size int64, depth int) (mkv.Chapter, error) {
	if depth > maxChapterDepth {
		return mkv.Chapter{}, fmt.Errorf("chapter nesting exceeds %d levels", maxChapterDepth)
	}
	if p.chapterAtoms++; p.chapterAtoms > maxChapterAtoms {
		return mkv.Chapter{}, fmt.Errorf("the Chapters hold more than %d atoms: the file is damaged or forged", maxChapterAtoms)
	}
	cur, _ := p.r.Seek(0, io.SeekCurrent)
	end := cur + size
	ch := mkv.Chapter{}
	titled := false
	for {
		pos, _ := p.r.Seek(0, io.SeekCurrent)
		if pos >= end {
			break
		}
		eh, _, err := p.readHeader()
		if err != nil {
			return ch, err
		}
		if p.pastParent(eh, end) {
			break
		}
		switch eh.ID {
		case mkv.IDChapterUID:
			v, err := readUintOf(p.r, eh)
			if err != nil {
				return ch, err
			}
			ch.ID = v
		case mkv.IDChapterTimeStart:
			v, err := readUintOf(p.r, eh)
			if err != nil {
				return ch, err
			}
			ch.StartMs, ch.StartSubNs = int64(v/1000000), int64(v%1000000)
		case mkv.IDChapterTimeEnd:
			v, err := readUintOf(p.r, eh)
			if err != nil {
				return ch, err
			}
			ch.EndMs, ch.EndSubNs = int64(v/1000000), int64(v%1000000)
		case mkv.IDChapterDisplay:
			if titled { // Title is the last display's: the one before is kept whole
				if err := setAsideTitle(&ch); err != nil {
					return ch, err
				}
			}
			titled = true
			if err := p.parseChapterDisplay(eh.Size, &ch); err != nil {
				return ch, err
			}
		case mkv.IDChapterAtom:
			sub, err := p.parseChapterAtom(eh.Size, depth+1)
			if err != nil {
				return ch, err
			}
			if err := p.chargeMeta(int64(unsafe.Sizeof(sub))); err != nil {
				return ch, err
			}
			ch.SubChapters = append(ch.SubChapters, sub)
		case mkv.IDChapterSegmentUID:
			if err := p.chargeMeta(eh.Size); err != nil {
				return ch, err
			}
			v, err := ebml.ReadBytes(p.r, eh.Size)
			if err != nil {
				return ch, err
			}
			ch.SegmentUID = v
		default:
			if err := p.keepRaw(&ch.Unmodeled, mkv.IDChapterAtom, eh); err != nil {
				return ch, err
			}
		}
	}
	return ch, nil
}

// setAsideTitle moves the title read so far, its languages with it, into a whole ChapterDisplay of ch.Unmodeled.
func setAsideTitle(ch *mkv.Chapter) error {
	var body bytes.Buffer
	put := func(id uint32, data []byte) error {
		if _, err := ebml.WriteElementHeader(&body, id, int64(len(data))); err != nil {
			return err
		}
		body.Write(data)
		return nil
	}
	if err := put(mkv.IDChapString, []byte(ch.Title)); err != nil {
		return err
	}
	var kept []mkv.RawElement
	for _, r := range ch.Unmodeled {
		if r.Parent != mkv.IDChapterDisplay {
			kept = append(kept, r)
		} else if err := put(r.ID, r.Data); err != nil {
			return err
		}
	}
	ch.Title = ""
	ch.Unmodeled = append(kept, mkv.RawElement{Parent: mkv.IDChapterAtom, ID: mkv.IDChapterDisplay, Data: body.Bytes()})
	return nil
}

// keepRaw appends the child eh of parent to dst as read, but a CRC-32 or a Void, which describe the source's bytes.
func (p *parser) keepRaw(dst *[]mkv.RawElement, parent uint32, eh ebml.ElementHeader) error {
	if eh.Size < 0 || eh.ID == ebmlCRC32 || eh.ID == mkv.IDVoid {
		return p.skip(eh.Size)
	}
	if err := p.chargeMeta(eh.Size + int64(unsafe.Sizeof(mkv.RawElement{}))); err != nil {
		return err
	}
	data, err := ebml.ReadBytes(p.r, eh.Size)
	if err != nil {
		return err
	}
	*dst = append(*dst, mkv.RawElement{Parent: parent, ID: eh.ID, Data: data})
	return nil
}

func (p *parser) parseChapterDisplay(size int64, ch *mkv.Chapter) error {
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
		if eh.ID == mkv.IDChapString {
			if err := p.chargeMeta(eh.Size); err != nil {
				return err
			}
			v, err := readStringOf(p.r, eh)
			if err != nil {
				return err
			}
			ch.Title = v
		} else if err := p.keepRaw(&ch.Unmodeled, mkv.IDChapterDisplay, eh); err != nil {
			return err
		}
	}
	return nil
}

const maxChapterDepth = 64

// maxChapterAtoms caps the ChapterAtoms a file yields: an empty atom is 2 bytes of file for a Chapter in memory, a
// million of them a hundred megabytes where the metadata budget alone allowed a gigabyte; a var for tests.
var maxChapterAtoms = 1 << 20
