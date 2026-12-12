package elementary

import (
	"bytes"
	"encoding/binary"
	"errors"
	"io"
	"strings"
	"testing"
)

// apeTag is an APE tag of the items given as key, value pairs: version 2 with its header, version 1 the footer
// alone.
func apeTag(version uint32, items ...string) []byte {
	var body []byte
	for i := 0; i+1 < len(items); i += 2 {
		body = binary.LittleEndian.AppendUint32(body, uint32(len(items[i+1])))
		body = binary.LittleEndian.AppendUint32(body, 0)
		body = append(append(append(body, items[i]...), 0), items[i+1]...)
	}
	end := func(flags uint32) []byte {
		b := append([]byte("APETAGEX"), make([]byte, 24)...)
		binary.LittleEndian.PutUint32(b[8:], version)
		binary.LittleEndian.PutUint32(b[12:], uint32(len(body)+32))
		binary.LittleEndian.PutUint32(b[16:], uint32(len(items)/2))
		binary.LittleEndian.PutUint32(b[20:], flags)
		return b
	}
	if version == 1000 {
		return append(body, end(0)...)
	}
	return append(append(end(1<<31|1<<29), body...), end(1<<31)...)
}

// TestWavPackEndsAtItsTags: the tags a WavPack file carries after its last block, an APE tag of either version
// and an ID3v1 tag, end the stream as the end of the file does; anything else there, a tag that is damaged or that
// audio follows included, is still the loss of sync it was.
func TestWavPackEndsAtItsTags(t *testing.T) {
	audio := append(wvBlock(0, 22050, wvInitial|wvFinal, 1, 2, 3), wvBlock(22050, 100, wvInitial|wvFinal, 4)...)
	id3 := append([]byte("TAG"), make([]byte, 125)...)
	v2 := apeTag(2000, "Artist", "Test", "Title", "A title")
	frames := func(file []byte) (int, error) {
		s, err := Open("wv", bytes.NewReader(file), 0)
		if err != nil {
			return 0, err
		}
		for n := 0; ; n++ {
			if _, err := s.Next(); err != nil {
				return n, err
			}
		}
	}
	tagged := map[string][]byte{
		"an APEv2 tag":               v2,
		"an APEv2 tag without items": apeTag(2000),
		"an APEv1 tag":               apeTag(1000, "Artist", "Test"),
		"an ID3v1 tag":               id3,
		"an APEv2 then an ID3v1 tag": append(append([]byte(nil), v2...), id3...),
		"an APEv2 tag whose value ends as an ID3v1 tag starts": apeTag(2000, "Comment", "TAG"+strings.Repeat("x", 128-32-3)),
	}
	for name, tag := range tagged {
		if n, err := frames(append(append([]byte(nil), audio...), tag...)); n != 2 || err != io.EOF {
			t.Errorf("%s: %d frames, then %v; want 2 and the end", name, n, err)
		}
	}
	cut := func(p []byte, n int) []byte { return append([]byte(nil), p[:len(p)-n]...) }
	flip := func(p []byte, at int) []byte {
		out := append([]byte(nil), p...)
		out[at] ^= 0x40
		return out
	}
	control := func(p []byte, at int) []byte {
		out := append([]byte(nil), p...)
		out[at] = 0x01
		return out
	}
	damaged := map[string][]byte{
		"bytes that are no tag":                          bytes.Repeat([]byte{0x55}, 200),
		"an APEv2 tag and a byte more":                   append(append([]byte(nil), v2...), 0),
		"an APEv2 tag that audio follows":                append(append([]byte(nil), v2...), audio...),
		"an APEv2 tag whose footer states a longer tag":  flip(v2, len(v2)-32+13),
		"an APEv2 tag whose footer states one more item": flip(v2, len(v2)-32+16+3),
		"an APEv2 tag whose header is not one":           flip(v2, 0),
		"an APEv2 tag with a control byte in a key":      control(v2, 32+8+1),
		"an ID3v1 tag after bytes that are no tag":       append(bytes.Repeat([]byte{0x55}, 64), id3...),
	}
	for name, tail := range damaged {
		n, err := frames(append(append([]byte(nil), audio...), tail...))
		if n != 2 || err == nil || err == io.EOF || !strings.Contains(err.Error(), "loses its sync at byte") {
			t.Errorf("%s: %d frames, then %v; want 2 and a loss of sync", name, n, err)
		}
	}
	// A tag cut short of its footer is a file cut short, or a loss of sync: never a clean end.
	if n, err := frames(append(append([]byte(nil), audio...), cut(v2, 10)...)); n != 2 || err == nil || err == io.EOF {
		t.Errorf("a tag cut short: %d frames, then %v", n, err)
	}
	if _, err := frames(append(append([]byte(nil), audio...), cut(id3, 100)...)); !errors.Is(err, ErrTruncated) {
		t.Errorf("28 bytes after the last block: %v, want a truncation", err)
	}
}
