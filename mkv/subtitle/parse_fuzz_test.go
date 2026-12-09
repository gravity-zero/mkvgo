package subtitle

import (
	"bytes"
	"testing"

	"github.com/gravity-zero/mkvgo/internal/costguard"
)

// FuzzParseSRT: any text read as SRT gives entries or an error, never a panic, within the input's time budget.
func FuzzParseSRT(f *testing.F) {
	f.Add([]byte("1\n00:00:01,000 --> 00:00:02,500\nHello\n\n2\n00:00:03,000 --> 00:00:04,000\nWorld\n"))
	f.Add([]byte("\xef\xbb\xbf1\r\n00:00:00,000 --> 99:59:59,999\r\n\r\n"))
	f.Add([]byte("x\n--> \n"))
	f.Fuzz(func(t *testing.T, data []byte) {
		costguard.Fuzz(t, len(data), func() {
			entries, err := ParseSRTReader(bytes.NewReader(data))
			if err != nil {
				return
			}
			cues := SRTToCues(entries)
			ResolveCueEnds(cues, 2000)
			SettleCueEnds(cues, 1<<40)
			_ = WriteWebVTT(&bytes.Buffer{}, ShiftCues(cues, -1000))
		})
	})
}

// FuzzParseASS: any text read as ASS gives events or an error, never a panic, within the input's time budget, and
// converts to WebVTT the same way.
func FuzzParseASS(f *testing.F) {
	f.Add([]byte("[Script Info]\nTitle: t\n\n[Events]\nFormat: Layer, Start, End, Style, Name, MarginL, MarginR, MarginV, Effect, Text\nDialogue: 0,0:00:01.00,0:00:02.50,Default,,0,0,0,,{\\i1}Hello{\\i0}\\Nworld\n"))
	f.Add([]byte("\xef\xbb\xbf[events]\r\nFormat:\r\nDialogue: ,9:59:59.99,0:00:00.00,,,,,,,\r\nDialogue:\r\n"))
	f.Add([]byte("Dialogue: 0,0:00:01.00,0:00:02.00,Default,,0,0,0,,before any section\n \u00a0\n"))
	f.Fuzz(func(t *testing.T, data []byte) {
		costguard.Fuzz(t, len(data), func() {
			ass, err := ParseASSReader(bytes.NewReader(data))
			if err != nil {
				return
			}
			cues := ASSToCues(ass.Events)
			SettleCueEnds(cues, 1<<40)
			_ = WriteWebVTT(&bytes.Buffer{}, ShiftCues(cues, -1000))
			_ = ReaderToWebVTT(bytes.NewReader(data), ".ass", &bytes.Buffer{})
		})
	})
}

// FuzzParseWebVTTReader: any text read as WebVTT gives a file or an error, never a panic, within the input's time
// budget; every cue ends after it starts, its blocks give back its settings and id, and it writes as WebVTT.
func FuzzParseWebVTTReader(f *testing.F) {
	f.Add([]byte("WEBVTT\n\n00:01.000 --> 00:02.500 line:0 align:start\n<v A>Hello <i>there</i>\n"))
	f.Add([]byte("\xef\xbb\xbfWEBVTT title\r\nKind: captions\r\n\r\nSTYLE\r\n::cue { color: red }\r\n\r\nREGION\r\nid:r\r\n\r\nid1\r\n01:00:00.000 --> 01:00:01.000 region:r\r\ntext\r\n"))
	f.Add([]byte("WEBVTT\r\rNOTE a\rb\r\r00:00.000 --> 00:00.001\rx\r00:00.002 --> 00:00.003\ry\r"))
	f.Add([]byte("WEBVTT\n00:02.000 --> 00:01.000\nback\n\n00:01.000 -> 00:02.000\nno\n\nNOTE x\n\n100:00:00.000-->100:00:00.001 a-->b\nz\n"))
	f.Add([]byte("WEBVTT\n\nNOTE\n00:01.000 --> 00:02.000\nnote as id\n\n\t\n00:03.000 --> 00:04.000\n"))
	f.Add([]byte("\xff\xfeW\x00E\x00B\x00"))
	f.Add([]byte("WEBVTTX\n"))
	f.Fuzz(func(t *testing.T, data []byte) {
		costguard.Fuzz(t, len(data), func() {
			vtt, err := ParseWebVTTReader(bytes.NewReader(data))
			if err != nil {
				return
			}
			byStart := map[int64][]WebVTTCue{}
			for _, c := range vtt.Cues {
				if c.StartMs < 0 || c.EndMs <= c.StartMs {
					t.Fatalf("cue %+v does not end after it starts", c)
				}
				byStart[c.StartMs] = append(byStart[c.StartMs], c)
			}
			for _, b := range vtt.Blocks(1) {
				c := byStart[b.Timecode][0]
				byStart[b.Timecode] = byStart[b.Timecode][1:]
				if settings, id := WebVTTAddition(b.Additions); settings != c.Settings || id != c.ID || string(b.Data) != c.Text {
					t.Fatalf("block %+v gives %q %q, cue %+v", b, settings, id, c)
				}
			}
			_ = WriteWebVTT(&bytes.Buffer{}, WebVTTToCues(vtt.Cues))
		})
	})
}

// FuzzASSBlock: any Matroska ASS block flattens to text, never a panic.
func FuzzASSBlock(f *testing.F) {
	f.Add([]byte("0,0,Default,,0,0,0,,{\\i1}Hello{\\i0}\\Nworld"))
	f.Add([]byte(",,,,,,,,,"))
	f.Add([]byte("{"))
	f.Fuzz(func(t *testing.T, data []byte) {
		costguard.Fuzz(t, len(data), func() {
			_ = FlattenASSBlock(data)
			_, _ = parseASSDialogue(string(data))
		})
	})
}

// FuzzPGSDecode: any bytes handed to a PGS decoder, in one block or split in two, give display sets or an error,
// never a panic, within the input's time budget.
func FuzzPGSDecode(f *testing.F) {
	f.Add([]byte{0x16, 0x00, 0x13, 0x07, 0x80, 0x04, 0x38, 0x10, 0x00, 0x00, 0x80, 0x00, 0x00, 0x01, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x80, 0x00, 0x00}, 5)
	f.Add([]byte{0x14, 0x00, 0x07, 0x00, 0x00, 0x00, 0x10, 0x80, 0x80, 0x80}, 3)
	f.Add([]byte{0x80, 0x00, 0x00}, 0)
	f.Fuzz(func(t *testing.T, data []byte, cut int) {
		costguard.Fuzz(t, len(data), func() {
			d := NewPGSDecoder()
			if cut > 0 && cut < len(data) {
				_, _ = d.Decode(data[:cut])
				_, _ = d.Decode(data[cut:])
				return
			}
			_, _ = d.Decode(data)
		})
	})
}

// FuzzVobSubDecode: any bytes handed to a VobSub decoder, in one block or split in two, give display sets or an
// error, never a panic, within the input's time budget.
func FuzzVobSubDecode(f *testing.F) {
	f.Add(vobsubSPU(spuTop4x2, spuBottom4x2, spuSeq{cmds: spuShow4x2(spuStart)}, spuSeq{date: 300, cmds: []byte{spuStop}}), 7)
	f.Add(vobsubSPU(nil, nil, spuSeq{date: 45, cmds: []byte{spuStop}}), 0)
	f.Add([]byte{0x00, 0x08, 0x00, 0x04, 0x00, 0x00, 0x00, 0x04}, 0)
	f.Fuzz(func(t *testing.T, data []byte, cut int) {
		costguard.Fuzz(t, len(data), func() {
			d, err := NewVobSubDecoder([]byte(vobsubIdx))
			if err != nil {
				t.Fatal(err)
			}
			if cut > 0 && cut < len(data) {
				_, _ = d.Decode(data[:cut])
				_, _ = d.Decode(data[cut:])
				return
			}
			_, _ = d.Decode(data)
		})
	})
}

// FuzzVobSubHeader: any CodecPrivate gives a decoder or an error, never a panic.
func FuzzVobSubHeader(f *testing.F) {
	f.Add([]byte(vobsubIdx))
	f.Add([]byte("size: 0x0\npalette: ,\n"))
	f.Fuzz(func(t *testing.T, data []byte) {
		costguard.Fuzz(t, len(data), func() { _, _ = NewVobSubDecoder(data) })
	})
}

// FuzzDVBSubDecode: any bytes handed to a DVB subtitle decoder, in one block or split in two, with or without the
// page filter, give display sets or an error, never a panic, within the input's time budget.
func FuzzDVBSubDecode(f *testing.F) {
	f.Add(dvbShow4x2(), 0, true)
	f.Add(concat(dvbShow4x2(), dvbPCS(0), dvbEDS()), len(dvbShow4x2()), false)
	f.Add(concat(dvbPCS(2, dvbPlacement{}), dvbRCS(0, true, 720, 36, 3, 0, 1, dvbObjectRef{id: 1}),
		dvbODS(1, true, []byte{dvbMap2To8, 1, 2, 3, 4, dvbData2Bit, 0x6c, 0x00, dvbDataEndRow, dvbData8Bit, 0x41, 0x00, 0x00}, nil)), 9, true)
	f.Fuzz(func(t *testing.T, data []byte, cut int, filter bool) {
		costguard.Fuzz(t, len(data), func() {
			var private []byte
			if filter {
				private = dvbTestPrivate
			}
			d := NewDVBSubDecoder(private)
			if cut > 0 && cut < len(data) {
				_, _ = d.Decode(data[:cut])
				_, _ = d.Decode(data[cut:])
				return
			}
			_, _ = d.Decode(data)
		})
	})
}

// FuzzVobSubFiles: any .idx and any .sub give units or an error, never a panic, within the input's time budget.
func FuzzVobSubFiles(f *testing.F) {
	unit := vobsubSPU(spuTop4x2, spuBottom4x2, spuSeq{cmds: spuShow4x2(spuStart)})
	f.Add([]byte(vobsubIdxFile), concat(subPack(0x20, true, unit[:9]), subPadding(5), subPack(0x20, false, unit[9:])))
	f.Add([]byte("id: en, index: 0\ntimestamp: 00:00:00:000, filepos: 0\n"), []byte{0, 0, 1, 0xbd, 0, 4, 0x80, 0, 0, 0x20})
	f.Fuzz(func(t *testing.T, idx, sub []byte) {
		costguard.Fuzz(t, len(idx)+len(sub), func() {
			ix, err := ParseVobSubIndex(bytes.NewReader(idx))
			if err != nil {
				return
			}
			for i := range ix.Streams {
				_ = ix.ForEachUnit(bytes.NewReader(sub), i, func(int64, []byte) error { return nil })
			}
		})
	})
}

// FuzzSUPFile: any bytes read as a .sup give display sets or an error, never a panic.
func FuzzSUPFile(f *testing.F) {
	f.Add(supFile(concat(pgsPCS(1920, 1080, pgsEpochStart, 0), pgsEND()), pgsPCS(1920, 1080, 0, 0)))
	f.Add([]byte("PG"))
	f.Fuzz(func(t *testing.T, data []byte) {
		costguard.Fuzz(t, len(data), func() {
			d := NewPGSDecoder()
			_ = ForEachSUPDisplaySet(bytes.NewReader(data), func(_ int64, set []byte) error {
				_, _ = d.Decode(set)
				return nil
			})
		})
	})
}
