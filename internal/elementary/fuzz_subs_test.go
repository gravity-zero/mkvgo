package elementary

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"io"
	"testing"
)

// FuzzOpenSUP: any input read as a .sup gives display sets and an end, never a panic, within its allocation bound.
func FuzzOpenSUP(f *testing.F) {
	set := append(supSeg(9000, 0x16, []byte{1, 2, 3}), supSeg(9000, 0x80, nil)...)
	f.Add(append(append([]byte{}, set...), supSeg(18000, 0x15, bytes.Repeat([]byte{9}, 40))...))
	f.Add(append(append([]byte{}, set...), set[:20]...))
	f.Add(append(supSeg(0, 0x16, nil), supSeg(1<<31, 0x16, nil)...))
	f.Add(append(supSeg(0, 0x14, nil), 'P', 'G', 0, 0, 0, 0, 0, 0, 0, 0, 0x15, 0xFF, 0xFF))
	f.Fuzz(func(t *testing.T, data []byte) { fuzzStream(t, data, OpenSUP, false) }) // a .sup may step back in time
}

// FuzzOpenVobSub: any .sub read with a .idx naming entries in it gives blocks and an end, never a panic, within its
// allocation bound; the input's first two bytes pick the .idx's split from the .sub.
func FuzzOpenVobSub(f *testing.F) {
	sub := append(vobPacks(0x20, vobUnit(2500, 1)), vobPack(0x21, vobUnit(30, 2))...)
	idx := vobTestHeader + "id: en, index: 0\ntimestamp: 00:00:01:000, filepos: 0\ntimestamp: 00:00:00:500, filepos: 800\n" +
		fmt.Sprintf("timestamp: 00:00:03:000, filepos: %x\nid: fr, index: 1\ntimestamp: 00:00:01:000, filepos: 1000\n", len(sub))
	f.Add(vobFuzzInput(idx, sub))
	f.Add(vobFuzzInput(idx, sub[:3000]))
	f.Add(vobFuzzInput("id: en, index: 0\ndelay: -00:00:05:000\ntimestamp: 00:00:01:000, filepos: 0\n", vobPack(0x20, []byte{0, 1})))
	f.Add(vobFuzzInput("id: en, index: 31\ntimestamp: 00:00:01:000, filepos: 0\n", []byte{0, 0, 1, 0xbd, 0, 4, 0x80, 0, 0, 0x3f}))
	f.Fuzz(func(t *testing.T, data []byte) {
		open := func(r io.Reader) (Stream, error) {
			b, _ := io.ReadAll(r)
			if len(b) < 2 {
				return nil, io.EOF
			}
			n := min(int(binary.BigEndian.Uint16(b)), len(b)-2)
			idx, sub := b[2:2+n], b[2+n:]
			langs, err := VobSubLanguages(bytes.NewReader(idx))
			if err != nil {
				return nil, err
			}
			return OpenVobSub(bytes.NewReader(idx), bytes.NewReader(sub), len(langs)-1)
		}
		fuzzStream(t, data, open, true)
	})
}

// vobFuzzInput is a FuzzOpenVobSub input: the .idx's length, the .idx, the .sub.
func vobFuzzInput(idx string, sub []byte) []byte {
	return append(append([]byte{byte(len(idx) >> 8), byte(len(idx))}, idx...), sub...)
}
