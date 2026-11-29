package mp4

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"encoding/binary"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gravity-zero/mkvgo/internal/dovi/dovitest"
	"github.com/gravity-zero/mkvgo/mkv"
)

// fragmentMdat walks the top-level boxes of a media segment, or of a single-file rendition, and checks every
// moof + mdat pair, reading the bytes itself rather than through the package's parsers: the mdat header in its
// 32-bit size form (8 bytes) unless wantLarge, and every trun's data_offset (from the moof, default-base-is-moof)
// landing inside that mdat's payload with its samples. It returns the number of pairs checked.
func fragmentMdat(t *testing.T, name string, seg []byte, wantLarge bool) int {
	t.Helper()
	pairs := 0
	moofAt, moofEnd := int64(-1), int64(0)
	for p := int64(0); p+8 <= int64(len(seg)); {
		size, typ := int64(binary.BigEndian.Uint32(seg[p:])), string(seg[p+4:p+8])
		hdr := int64(8)
		if size == 1 {
			size, hdr = int64(binary.BigEndian.Uint64(seg[p+8:])), 16
		}
		if size < hdr || p+size > int64(len(seg)) {
			t.Fatalf("%s: box %q at %d declares %d bytes, %d remain", name, typ, p, size, int64(len(seg))-p)
		}
		switch typ {
		case "moof":
			moofAt, moofEnd = p, p+size
		case "mdat":
			if moofAt < 0 {
				t.Fatalf("%s: mdat at %d without a moof before it", name, p)
			}
			if large := hdr == 16; large != wantLarge {
				t.Errorf("%s: mdat at %d has a %d-byte header, want the %s form", name, p, hdr, map[bool]string{false: "32-bit", true: "64-bit"}[wantLarge])
			}
			payload, end := p+hdr-moofAt, p+size-moofAt
			for _, run := range trunRuns(t, name, seg[moofAt:moofEnd]) {
				if run[0] < payload || run[1] > end {
					t.Errorf("%s: a trun's samples [%d, %d) from the moof fall outside its mdat payload [%d, %d)", name, run[0], run[1], payload, end)
				}
			}
			pairs++
			moofAt = -1
		}
		p += size
	}
	if pairs == 0 {
		t.Fatalf("%s: no moof + mdat pair", name)
	}
	return pairs
}

// trunRuns returns, for every trun of a moof, the byte span its samples cover from the moof's first byte.
func trunRuns(t *testing.T, name string, moof []byte) [][2]int64 {
	t.Helper()
	var runs [][2]int64
	var walk func(b []byte)
	walk = func(b []byte) {
		for p := 0; p+8 <= len(b); {
			size, typ := int(binary.BigEndian.Uint32(b[p:])), string(b[p+4:p+8])
			if size < 8 || p+size > len(b) {
				t.Fatalf("%s: moof child %q at %d declares %d bytes", name, typ, p, size)
			}
			body := b[p+8 : p+size]
			switch typ {
			case "moof", "traf":
				walk(body)
			case "trun":
				flags := binary.BigEndian.Uint32(body) & 0xFFFFFF
				n := int(binary.BigEndian.Uint32(body[4:]))
				if flags&1 == 0 {
					t.Fatalf("%s: a trun without a data_offset", name)
				}
				off := int64(int32(binary.BigEndian.Uint32(body[8:])))
				q := 12
				if flags&4 != 0 {
					q += 4
				}
				var total int64
				for i := 0; i < n; i++ {
					if flags&0x100 != 0 {
						q += 4
					}
					if flags&0x200 != 0 {
						total += int64(binary.BigEndian.Uint32(body[q:]))
						q += 4
					}
					if flags&0x400 != 0 {
						q += 4
					}
					if flags&0x800 != 0 {
						q += 4
					}
				}
				runs = append(runs, [2]int64{off, off + total})
			}
			p += size
		}
	}
	walk(moof[8:])
	return runs
}

// mdatSource writes the H.264-free fixture the codec tests use: an HEVC track beside an AAC one.
func mdatSource(t *testing.T) string {
	t.Helper()
	sr, ch := 48000.0, uint8(2)
	return codecsSource(t, false, mkv.Track{Codec: "aac", CodecPrivate: fakeASC, SampleRate: &sr, Channels: &ch}, []byte{0xAA, 0x01}, 20)
}

// segmentsOf returns the media segments and single-file renditions of an output tree.
func segmentsOf(tree map[string][]byte) map[string][]byte {
	out := map[string][]byte{}
	for name, b := range tree {
		if strings.HasSuffix(name, ".m4s") || strings.HasPrefix(filepath.Base(name), "stream") && strings.HasSuffix(name, ".mp4") {
			out[name] = b
		}
	}
	return out
}

// TestSegmentMdatHeaderOnEveryPath: AVPlayer refuses a media segment whose mdat uses the 64-bit largesize header
// (measured on macOS: mkvgo's AAC HLS failed with CoreMediaErrorDomain -16172 and played once that header alone was
// rewritten in its 32-bit form). Every way a segment is written must give an ordinary segment the 8-byte header,
// with the trun offsets pointing at the samples.
func TestSegmentMdatHeaderOnEveryPath(t *testing.T) {
	ctx := context.Background()
	src := mdatSource(t)
	plan := func(t *testing.T, path string, o Options) *HLSPlan {
		t.Helper()
		p, err := PlanHLS(ctx, path, o)
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	resources := func(t *testing.T, label string, names []string, get func(string) ([]byte, error)) {
		t.Helper()
		n := 0
		for _, name := range names {
			if !strings.HasSuffix(name, ".m4s") {
				continue
			}
			b, err := get(name)
			if err != nil {
				t.Fatalf("%s %s: %v", label, name, err)
			}
			n += fragmentMdat(t, label+" "+name, b, false)
		}
		if n == 0 {
			t.Fatalf("%s: no segment served", label)
		}
	}

	t.Run("to-hls, written to a directory", func(t *testing.T) {
		dir := t.TempDir()
		if err := RemuxToHLS(ctx, src, dir, Options{SegmentMs: 2000}); err != nil {
			t.Fatal(err)
		}
		segs := segmentsOf(readTree(t, dir))
		if len(segs) == 0 {
			t.Fatal("no segment written")
		}
		for name, b := range segs {
			fragmentMdat(t, name, b, false)
		}
	})
	t.Run("single file, the DASH on-demand form", func(t *testing.T) {
		dir := t.TempDir()
		if err := RemuxToHLS(ctx, src, dir, Options{SegmentMs: 2000, SingleFile: true}); err != nil {
			t.Fatal(err)
		}
		segs := segmentsOf(readTree(t, dir))
		if len(segs) == 0 {
			t.Fatal("no single-file rendition written")
		}
		for name, b := range segs {
			fragmentMdat(t, name, b, false)
		}
	})
	t.Run("ABR ladder, written to a directory", func(t *testing.T) {
		dir := t.TempDir()
		if err := RemuxToABR(ctx, []string{src, src}, dir, Options{SegmentMs: 2000}); err != nil {
			t.Fatal(err)
		}
		for name, b := range segmentsOf(readTree(t, dir)) {
			fragmentMdat(t, name, b, false)
		}
	})
	t.Run("on-demand plan, Resource", func(t *testing.T) {
		p := plan(t, src, Options{SegmentMs: 2000})
		resources(t, "Resource", p.Resources(), func(n string) ([]byte, error) { b, _, err := p.Resource(ctx, n); return b, err })
	})
	t.Run("on-demand plan, Open streams the segment", func(t *testing.T) {
		p := plan(t, src, Options{SegmentMs: 2000})
		if !p.streams() {
			t.Fatal("the plan does not stream: this case would test Resource again")
		}
		resources(t, "Open", p.Resources(), func(n string) ([]byte, error) {
			h, err := p.Open(ctx, n)
			if err != nil {
				return nil, err
			}
			defer h.Close()
			var buf bytes.Buffer
			if _, err = h.WriteTo(ctx, &buf); err != nil {
				return nil, err
			}
			if size, _, _, ok, err := p.Stat(ctx, n); err != nil || ok && size != int64(buf.Len()) {
				t.Errorf("Stat %s: size %d (ok %v, err %v), Open served %d bytes", n, size, ok, err, buf.Len())
			}
			return buf.Bytes(), nil
		})
	})
	t.Run("ABR plan", func(t *testing.T) {
		a, err := PlanABR(ctx, []string{src, src}, Options{SegmentMs: 2000})
		if err != nil {
			t.Fatal(err)
		}
		resources(t, "ABR", a.Resources(), func(n string) ([]byte, error) { b, _, err := a.Resource(ctx, n); return b, err })
	})
	t.Run("growing plan", func(t *testing.T) {
		g, err := PlanGrowingHLS(ctx, src, Options{SegmentMs: 2000})
		if err != nil {
			t.Fatal(err)
		}
		if err := g.Complete(); err != nil {
			t.Fatal(err)
		}
		resources(t, "growing", g.Resources(), func(n string) ([]byte, error) { b, _, err := g.Resource(ctx, n); return b, err })
	})
	t.Run("plan of an MP4 source", func(t *testing.T) {
		mp4Path := filepath.Join(t.TempDir(), "in.mp4")
		if err := RemuxToMP4(ctx, src, mp4Path); err != nil {
			t.Fatal(err)
		}
		p := plan(t, mp4Path, Options{SegmentMs: 2000})
		resources(t, "MP4 source", p.Resources(), func(n string) ([]byte, error) { b, _, err := p.Resource(ctx, n); return b, err })
	})
	t.Run("Dolby Vision converted, built in memory", func(t *testing.T) {
		fx := dovitest.Build(t, t.TempDir(), dovitest.Spec{Full: true, HDR: true})
		for _, mode := range []mkv.DolbyVisionConversion{mkv.DolbyVisionToProfile81, mkv.DolbyVisionToBaseLayer} {
			p := plan(t, fx.Path, Options{SegmentMs: 2000, DolbyVision: mode})
			if p.streams() {
				t.Fatal("a converted plan streams: it would not build the window in memory")
			}
			resources(t, "converted", p.Resources(), func(n string) ([]byte, error) { b, _, err := p.Resource(ctx, n); return b, err })
		}
	})
	t.Run("CENC", func(t *testing.T) {
		for _, scheme := range []string{"cenc", "cbcs"} {
			p := plan(t, src, Options{SegmentMs: 2000, CENC: &CENCOptions{Scheme: scheme, Key: cencKey, KeyID: cencKID, IV: cencIVFor(scheme), InlineKey: true}})
			resources(t, scheme, p.Resources(), func(n string) ([]byte, error) { b, _, err := p.Resource(ctx, n); return b, err })
		}
	})
	t.Run("AES-128, decrypted", func(t *testing.T) {
		enc := &HLSEncryption{Key: cencKey, KeyURI: "https://example.test/key"}
		dir := t.TempDir()
		if err := RemuxToHLS(ctx, src, dir, Options{SegmentMs: 2000, Encrypt: enc}); err != nil {
			t.Fatal(err)
		}
		for _, name := range []string{"seg00001.m4s", "seg_a1_00001.m4s"} {
			ct, err := os.ReadFile(filepath.Join(dir, name))
			if err != nil {
				t.Fatal(err)
			}
			seq := 0
			k := enc.periodKey(seq)
			block, _ := aes.NewCipher(k.Key)
			pt := make([]byte, len(ct))
			cipher.NewCBCDecrypter(block, segmentIV(k, uint32(seq))).CryptBlocks(pt, ct)
			pt = pt[:len(pt)-int(pt[len(pt)-1])]
			fragmentMdat(t, name, pt, false)
		}
	})
}

// TestSegmentMdatHeaderPastFourGiB: the 32-bit size form holds a box of up to 4 GiB - 1 bytes; past it the header is
// the 64-bit largesize form, the trun offsets move with it and the head length a plan computes without building the
// head stays the built one's. Every path above builds its head here.
func TestSegmentMdatHeaderPastFourGiB(t *testing.T) {
	for _, tc := range []struct {
		name    string
		dataLen int64
		large   bool
	}{
		{"ordinary", 1000, false},
		{"largest 32-bit box", math.MaxUint32 - 8, false},
		{"one byte more", math.MaxUint32 - 7, true},
		{"5 GiB", 5 << 30, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			seg := trackSegment{trackID: 1, samples: []fragSample{{size: uint32(tc.dataLen / 2), durTS: 1024, sync: true}, {size: uint32(tc.dataLen - tc.dataLen/2), durTS: 1024}}, dataLen: tc.dataLen}
			head := buildSegmentFile(1, seg)
			if got := segmentFileLen(seg); got != int64(len(head)) {
				t.Errorf("segmentFileLen %d, the built head is %d bytes", got, len(head))
			}
			hdr := int64(8)
			if tc.large {
				hdr = 16
			}
			at := int64(len(head)) - hdr
			mdat := head[at:]
			if string(mdat[4:8]) != "mdat" {
				t.Fatalf("the head does not end with an mdat header: % x", mdat)
			}
			if tc.large {
				if binary.BigEndian.Uint32(mdat) != 1 || int64(binary.BigEndian.Uint64(mdat[8:])) != 16+tc.dataLen {
					t.Errorf("mdat header % x, want size 1 and largesize %d", mdat, 16+tc.dataLen)
				}
			} else if binary.BigEndian.Uint32(mdat) == 1 || int64(binary.BigEndian.Uint32(mdat)) != 8+tc.dataLen {
				t.Errorf("mdat header % x, want the 32-bit size %d", mdat, 8+tc.dataLen)
			}
			moofAt := bytes.Index(head, []byte("moof")) - 4
			runs := trunRuns(t, tc.name, head[moofAt:at])
			if len(runs) != 1 || runs[0][0] != at+hdr-int64(moofAt) || runs[0][1]-runs[0][0] != tc.dataLen {
				t.Errorf("trun covers %v from the moof, want [%d, %d)", runs, at+hdr-int64(moofAt), at+hdr-int64(moofAt)+tc.dataLen)
			}
		})
	}
}
