package sniff

import "bytes"

// ebmlMagic is the ID of the EBML header a Matroska/WebM file opens with.
var ebmlMagic = []byte{0x1A, 0x45, 0xDF, 0xA3}

// IsEBML reports whether head opens on an EBML header, as a Matroska/WebM file does.
func IsEBML(head []byte) bool { return bytes.HasPrefix(head, ebmlMagic) }

// isoBMFFOpeners are the box types an ISO base media or QuickTime file - or a fragment of one - opens with.
var isoBMFFOpeners = map[string]bool{
	"ftyp": true, "styp": true, "moov": true, "moof": true, "mdat": true,
	"free": true, "skip": true, "wide": true, "pnot": true, "uuid": true,
	"sidx": true, "emsg": true, "prft": true, "meta": true,
}

// ISOBMFFOpener reports whether a box of type typ may open an MP4/MOV file.
func ISOBMFFOpener(typ string) bool { return isoBMFFOpeners[typ] }

// IsISOBMFF reports whether head's first 8 bytes are the header of a box an MP4/MOV opens with.
func IsISOBMFF(head []byte) bool { return len(head) >= 8 && isoBMFFOpeners[string(head[4:8])] }
