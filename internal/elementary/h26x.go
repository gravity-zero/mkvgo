package elementary

import (
	"bytes"
	"errors"
	"fmt"
	"io"
)

// Shared reading of the Annex-B streams Demux writes for H.264 (.h264) and HEVC (.hevc): NAL units split on their
// start codes, grouped into access units, stored length-prefixed on 4 bytes, timed from their display order.

// The caps, variables so tests can lower them.
var (
	h26xMaxNAL = 64 << 20 // one NAL unit, past any real coded slice
	h26xMaxAU  = 64 << 20 // one access unit, all its NAL units together
	// h26xMaxPending caps the access units held until their display rank is known; a conforming stream holds at
	// most its reorder depth (16 at most) and one more.
	h26xMaxPending      = 64
	h26xMaxPendingBytes = 256 << 20
)

// h26xBits reads an RBSP bit by bit; a read past its end sets err and returns zeros.
type h26xBits struct {
	data []byte
	pos  int
	err  bool
}

func (r *h26xBits) u(n int) uint32 {
	if n < 0 || n > 32 || r.pos+n > len(r.data)*8 {
		r.err = true
		r.pos = len(r.data) * 8
		return 0
	}
	var v uint32
	for i := 0; i < n; i++ {
		v = v<<1 | uint32(r.data[r.pos>>3]>>(7-uint(r.pos&7))&1)
		r.pos++
	}
	return v
}

func (r *h26xBits) flag() bool { return r.u(1) == 1 }

// ue reads an Exp-Golomb code of at most 32 bits.
func (r *h26xBits) ue() uint32 {
	zeros := 0
	for !r.err && r.u(1) == 0 {
		if zeros++; zeros > 31 {
			r.err = true
		}
	}
	if r.err {
		return 0
	}
	return uint32((uint64(1)<<zeros)-1) + r.u(zeros)
}

// ueMax reads a ue(v) a syntax bounds, so a forged count cannot make a loop spin.
func (r *h26xBits) ueMax(max uint32) uint32 {
	v := r.ue()
	if v > max {
		r.err = true
		return 0
	}
	return v
}

func (r *h26xBits) se() int32 {
	k := r.ue()
	if k&1 == 1 {
		return int32(k/2) + 1
	}
	return -int32(k / 2)
}

// h26xRBSP appends a NAL payload to dst less its emulation prevention bytes.
func h26xRBSP(dst, b []byte) []byte {
	zeros := 0
	for _, c := range b {
		if zeros >= 2 && c == 3 {
			zeros = 0
			continue
		}
		if c == 0 {
			zeros++
		} else {
			zeros = 0
		}
		dst = append(dst, c)
	}
	return dst
}

// h26xNALs splits an Annex-B byte stream into NAL units, forward only: bytes up to the next start code, less the
// zero bytes ahead of it (trailing_zero_8bits and a 4-byte start code's first byte).
type h26xNALs struct {
	src  *source
	nal  []byte // the unit last returned, reused
	done bool
}

var h26xStartCode = []byte{0, 0, 1}

// open reads up to the stream's first start code; leading zero bytes are allowed, anything else is not Annex-B.
func (n *h26xNALs) open() bool {
	zeros := 0
	for {
		b, err := n.src.r.ReadByte()
		if err != nil {
			return false
		}
		n.src.off++
		switch {
		case b == 0:
			zeros++
		case b == 1 && zeros >= 2:
			return true
		default:
			return false
		}
	}
}

// next returns the next NAL unit, valid until the following call, and the offset of its first byte; io.EOF after
// the last one.
func (n *h26xNALs) next() ([]byte, int64, error) {
	r := n.src.r
	for {
		if n.done {
			return nil, n.src.off, io.EOF
		}
		start := n.src.off
		n.nal = n.nal[:0]
		for {
			var p []byte
			var err error
			if r.Buffered() >= 3 {
				p, _ = r.Peek(r.Buffered())
			} else {
				p, err = r.Peek(r.Size())
			}
			if i := bytes.Index(p, h26xStartCode); i >= 0 {
				n.nal = append(n.nal, p[:i]...)
				_, _ = r.Discard(i + 3) // bytes Peek returned: cannot fail
				n.src.off += int64(i + 3)
				break
			}
			if err != nil {
				if !errors.Is(err, io.EOF) {
					return nil, start, err
				}
				n.nal = append(n.nal, p...)
				_, _ = r.Discard(len(p))
				n.src.off += int64(len(p))
				n.done = true
				break
			}
			keep := len(p) - 2 // a start code may straddle the next read
			n.nal = append(n.nal, p[:keep]...)
			_, _ = r.Discard(keep)
			n.src.off += int64(keep)
			if len(n.nal) > h26xMaxNAL {
				return nil, start, fmt.Errorf("NAL unit at byte %d runs past %d bytes, more than a NAL unit may hold here; the stream is damaged from there", start, h26xMaxNAL)
			}
		}
		end := len(n.nal)
		for end > 0 && n.nal[end-1] == 0 {
			end--
		}
		n.nal = n.nal[:end]
		if len(n.nal) > h26xMaxNAL {
			return nil, start, fmt.Errorf("NAL unit at byte %d holds %d bytes, more than the %d a NAL unit may hold here; the stream is damaged from there", start, len(n.nal), h26xMaxNAL)
		}
		if len(n.nal) > 0 {
			return n.nal, start, nil
		}
	}
}

// h26xShort is a NAL unit that ends before its syntax does: a cut when it is the stream's last one.
type h26xShort string

func (e h26xShort) Error() string { return string(e) }

// h26xCut reports whether err is a NAL unit ending early.
func h26xCut(err error) bool {
	var sh h26xShort
	return errors.As(err, &sh)
}

// h26xKind is what a NAL unit is to access-unit grouping.
type h26xKind int

const (
	h26xTail   h26xKind = iota // belongs to the access unit in progress (suffix SEI, end of sequence, filler, other layers)
	h26xOpener                 // opens an access unit once the one in progress holds a picture (delimiter, SEI, parameter set)
	h26xSlice                  // a coded slice
)

// h26xNAL is what a codec's parser makes of one NAL unit.
type h26xNAL struct {
	kind      h26xKind
	param     bool   // a parameter set
	paramKey  uint32 // its type and id: a repeat of one key ends the leading run the decoder record came from
	recordSEI bool   // a prefix SEI of the kind a decoder record carries (user data, mastering display, light level)
	newPic    bool   // a slice opening a picture
	key       bool   // the picture is an IDR (H.264) or an IRAP (HEVC)
	intra     bool   // the slice is intra
	poc       int64  // the picture's order count, when newPic
	newPeriod bool   // the order count restarts here: the display order before it is closed
	field     bool   // the picture is one field of a frame (H.264 field_pic_flag), when newPic
	second    bool   // that field is the second of a frame whose first precedes it
}

// h26xCodec parses one codec's NAL units in stream order, keeping the parameter sets and order-count state.
type h26xCodec interface {
	parse(nal []byte) (h26xNAL, error)
	name() string
}
