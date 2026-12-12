package mp4

import (
	"bytes"
	"context"
	"encoding/binary"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gravity-zero/mkvgo/mkv"
	"github.com/gravity-zero/mkvgo/mkv/reader"
)

// exoticSource is a Matroska source of one track in a codec the MP4 reader carries and the writer now writes too.
type exoticSource struct {
	name  string
	path  string
	track mkv.Track
	// ticks is the media duration the MP4 must state, in the track's sample rate; 0 for video.
	ticks int64
}

// pcmBlocks cuts frames of frameBytes into blocks of the sizes given in turn, each stamped at its first frame.
func pcmBlocks(rate float64, frameBytes int, sizes []int, total int) ([]genBlock, []byte) {
	var blocks []genBlock
	var all []byte
	for at, i := 0, 0; at < total; i++ {
		n := min(sizes[i%len(sizes)], total-at)
		data := make([]byte, n*frameBytes)
		for j := range data {
			data[j] = byte(len(all) + j*7)
		}
		all = append(all, data...)
		blocks = append(blocks, genBlock{track: 1, pts: int64(float64(at)*1000/rate + 0.5), key: true, data: data})
		at += n
	}
	return blocks, all
}

func exoticSources(t *testing.T) []exoticSource {
	t.Helper()
	var out []exoticSource
	pcm := func(name, codec string, channels, bits uint8, rate float64, frames int) {
		tr := mkv.Track{ID: 1, Type: mkv.AudioTrack, Codec: codec, Channels: u8p(channels), SampleRate: f64p(rate), BitDepth: u8p(bits)}
		blocks, _ := pcmBlocks(rate, int(channels)*int(bits)/8, []int{480, 1000, 37, 2048, 441}, frames)
		out = append(out, exoticSource{name: name, path: buildMKV(t, []mkv.Track{tr}, blocks), track: tr, ticks: int64(frames)})
	}
	pcm("pcm s16le", "pcm", 2, 16, 48000, 48000*3/2+17)
	pcm("pcm s24be", "A_PCM/INT/BIG", 1, 24, 44100, 44100+5)
	pcm("pcm f32le", "A_PCM/FLOAT/IEEE", 2, 32, 48000, 24000+3)
	pcm("pcm f64le", "A_PCM/FLOAT/IEEE", 1, 64, 32000, 16000)
	pcm("pcm s16be", "A_PCM/INT/BIG", 2, 16, 44100, 44100+9)
	pcm("pcm u8", "pcm", 1, 8, 8000, 8000+3)
	pcm("pcm s24le 96k", "pcm", 2, 24, 96000, 96000+11)
	pcm("pcm s16le 5.1", "pcm", 6, 16, 48000, 4800+1)

	// ALAC: the 24-byte ALACSpecificConfig, 4096 frames a packet; above 65535 Hz the entry cannot state the rate.
	alac := func(name string, bits, channels uint8, rate uint32) {
		cfg := make([]byte, 24)
		binary.BigEndian.PutUint32(cfg[0:], 4096)
		cfg[5], cfg[6], cfg[7], cfg[8], cfg[9] = bits, 40, 10, 14, channels
		binary.BigEndian.PutUint32(cfg[20:], rate)
		tr := mkv.Track{ID: 1, Type: mkv.AudioTrack, Codec: "A_ALAC", CodecPrivate: cfg, Channels: u8p(channels), SampleRate: f64p(float64(rate))}
		var blocks []genBlock
		for k := range 12 {
			blocks = append(blocks, genBlock{track: 1, pts: int64(float64(k*4096)*1000/float64(rate) + 0.5), key: true, data: bytes.Repeat([]byte{0x20, byte(k)}, 50+k)})
		}
		out = append(out, exoticSource{name: name, path: buildMKV(t, []mkv.Track{tr}, blocks), track: tr, ticks: 12 * 4096})
	}
	alac("alac", 16, 2, 44100)
	alac("alac 96k", 24, 2, 96000)

	// MPEG-4 Part 2: the DecoderSpecificInfo (VOS + VO + VOL headers) as the CodecPrivate.
	dsi := []byte{0x00, 0x00, 0x01, 0xB0, 0xF5, 0x00, 0x00, 0x01, 0xB5, 0x09, 0x00, 0x00, 0x01, 0x00, 0x00, 0x00, 0x01, 0x20, 0x00, 0x84}
	m4v := mkv.Track{ID: 1, Type: mkv.VideoTrack, Codec: "V_MPEG4/ISO/ASP", CodecPrivate: dsi, Width: u32p(320), Height: u32p(240), DefaultDurationNs: 40_000_000}
	var vb []genBlock
	for k := range 10 {
		vb = append(vb, genBlock{track: 1, pts: int64(k * 40), key: k%5 == 0, data: bytes.Repeat([]byte{0x00, 0x00, 0x01, 0xB6, byte(k)}, 3+k)})
	}
	out = append(out, exoticSource{name: "mpeg4", path: buildMKV(t, []mkv.Track{m4v}, vb), track: m4v})

	// TrueHD: a real stream of 480 access units of 40 samples at 48 kHz.
	th := filepath.Join("..", "internal", "testdata", "truehd.mkv")
	c, err := reader.OpenWithFS(context.Background(), th, nil)
	if err != nil {
		t.Fatal(err)
	}
	out = append(out, exoticSource{name: "truehd", path: th, track: c.Tracks[0], ticks: 480 * 40})
	return out
}

// mdhdOf is the timescale and duration the mdhd of the file's first track states.
func mdhdOf(t *testing.T, path string) (timescale uint32, duration uint64) {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	boxes, err := iterBoxes(data)
	if err != nil {
		t.Fatal(err)
	}
	for _, typ := range []string{"moov", "trak", "mdia", "mdhd"} {
		b, ok := findMemBox(boxes, typ)
		if !ok {
			t.Fatalf("no %s box", typ)
		}
		if typ == "mdhd" {
			p := b.payload
			if p[0] == 1 {
				return binary.BigEndian.Uint32(p[20:24]), binary.BigEndian.Uint64(p[24:32])
			}
			return binary.BigEndian.Uint32(p[12:16]), uint64(binary.BigEndian.Uint32(p[16:20]))
		}
		if boxes, err = iterBoxes(b.payload); err != nil {
			t.Fatal(err)
		}
	}
	return 0, 0
}

// payloadOf is the bytes of a track's blocks laid end to end.
func payloadOf(blocks []mkv.Block) []byte {
	var out []byte
	for _, b := range blocks {
		out = append(out, b.Data...)
	}
	return out
}

// TestMP4WriterCarriesTheCodecsItsReaderReads: MPEG-4 Part 2, ALAC, TrueHD and the PCM forms Matroska has go into an
// MP4, through RemuxToMP4 and mp4.Mux in both layouts, and come back through RemuxFromMP4 as they were: the codec,
// its private data, channels, rate and bit depth, every payload byte, and the duration (PCM frame-exact).
func TestMP4WriterCarriesTheCodecsItsReaderReads(t *testing.T) {
	ctx := context.Background()
	for _, src := range exoticSources(t) {
		wantC, wantBlocks := readMKV(t, src.path)
		want := payloadOf(wantBlocks)
		writers := map[string]func(dst string) error{
			"remux": func(dst string) error { return RemuxToMP4(ctx, src.path, dst) },
			"remux faststart": func(dst string) error {
				return RemuxToMP4(ctx, src.path, dst, Options{FastStart: true})
			},
			"mux": func(dst string) error {
				return Mux(ctx, mkv.MuxOptions{OutputPath: dst, Tracks: []mkv.TrackInput{{SourcePath: src.path, TrackID: 1}}})
			},
			"mux faststart": func(dst string) error {
				return Mux(ctx, mkv.MuxOptions{OutputPath: dst, Tracks: []mkv.TrackInput{{SourcePath: src.path, TrackID: 1}}}, Options{FastStart: true})
			},
		}
		for how, write := range writers {
			t.Run(src.name+"/"+how, func(t *testing.T) {
				dir := t.TempDir()
				mid, back := filepath.Join(dir, "mid.mp4"), filepath.Join(dir, "back.mkv")
				if err := write(mid); err != nil {
					t.Fatalf("write MP4: %v", err)
				}
				if err := RemuxFromMP4(ctx, mid, back); err != nil {
					t.Fatalf("RemuxFromMP4: %v", err)
				}
				c, blocks := readMKV(t, back)
				if len(c.Tracks) != 1 {
					t.Fatalf("tracks back = %d, want 1", len(c.Tracks))
				}
				got, w := c.Tracks[0], wantC.Tracks[0]
				if got.Codec != w.Codec || !bytes.Equal(got.CodecPrivate, w.CodecPrivate) {
					t.Errorf("codec %q private % x, want %q % x", got.Codec, got.CodecPrivate, w.Codec, w.CodecPrivate)
				}
				if w.Type == mkv.AudioTrack {
					var ch uint8
					var rate float64
					if got.Channels != nil && got.SampleRate != nil {
						ch, rate = *got.Channels, *got.SampleRate
					}
					if ch != *w.Channels || rate != *w.SampleRate {
						t.Errorf("channels %d rate %v, want %d %v", ch, rate, *w.Channels, *w.SampleRate)
					}
					// A PCM entry states the bit depth; ALAC's is in its config, and TrueHD's the MP4 does not state.
					if pcm := w.BitDepth != nil && w.Codec != "truehd"; pcm && (got.BitDepth == nil || *got.BitDepth != *w.BitDepth) {
						t.Errorf("bit depth %v, want %d", got.BitDepth, *w.BitDepth)
					}
					ts, dur := mdhdOf(t, mid)
					if ts != uint32(*w.SampleRate) || int64(dur) != src.ticks {
						t.Errorf("mdhd %d ticks at %d, want %d at %v", dur, ts, src.ticks, *w.SampleRate)
					}
				} else {
					if got.Width == nil || got.Height == nil || *got.Width != *w.Width || *got.Height != *w.Height {
						t.Errorf("size %d x %d, want %d x %d", derefU32(got.Width), derefU32(got.Height), *w.Width, *w.Height)
					}
					if len(blocks) != len(wantBlocks) || c.DurationMs != wantC.DurationMs {
						t.Errorf("%d blocks over %d ms, want %d over %d", len(blocks), c.DurationMs, len(wantBlocks), wantC.DurationMs)
					}
				}
				if !bytes.Equal(payloadOf(blocks), want) {
					t.Errorf("payload %d bytes differs from the source's %d", len(payloadOf(blocks)), len(want))
				}
			})
		}
	}
}

// TestFragmentedOutputsKeepTheProgressiveOnlyCodecsOut: an HLS/DASH presentation still refuses or drops what it
// refused before, in the same words, while an MP4 now carries it.
func TestFragmentedOutputsKeepTheProgressiveOnlyCodecsOut(t *testing.T) {
	for _, src := range exoticSources(t) {
		c, err := reader.OpenWithFS(context.Background(), src.path, nil)
		if err != nil {
			t.Fatal(err)
		}
		carriage, err := TracksCarriage(c)
		if err != nil {
			t.Fatal(err)
		}
		if carriage[0].MP4 != "" || carriage[0].HLS != "codec not supported for MP4" {
			t.Errorf("%s: carriage %+v, want MP4 carried and HLS refused as before", src.name, carriage[0])
		}
		err = RemuxToHLS(context.Background(), src.path, t.TempDir())
		if err == nil || !strings.Contains(err.Error(), "cannot be remuxed to MP4 (set Options.SkipUnsupported to drop it)") {
			t.Errorf("%s: RemuxToHLS err = %v, want the refusal it gave before", src.name, err)
		}
	}
}

// stblOf is the children of the stbl of the file's first track.
func stblOf(t *testing.T, path string) []memBox {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	boxes, err := iterBoxes(data)
	if err != nil {
		t.Fatal(err)
	}
	for _, typ := range []string{"moov", "trak", "mdia", "minf", "stbl"} {
		b, ok := findMemBox(boxes, typ)
		if !ok {
			t.Fatalf("no %s box", typ)
		}
		if boxes, err = iterBoxes(b.payload); err != nil {
			t.Fatal(err)
		}
	}
	return boxes
}

// TestPCMGoesOutInTheEntriesPlayersRead: PCM is written under the QuickTime sample entries, which players read,
// not the ISO ipcm/fpcm ones: sowt and twos for 16-bit stereo or mono at a rate their 16.16 field states, the
// version 2 lpcm entry for the rest (other depths, float, more channels, a rate above 65535 Hz), and its table
// counts one sample a frame, of a constant size, as those entries are read.
func TestPCMGoesOutInTheEntriesPlayersRead(t *testing.T) {
	want := map[string]string{
		"pcm s16le": "sowt", "pcm s16be": "twos", "pcm s24be": "lpcm", "pcm f32le": "lpcm", "pcm f64le": "lpcm",
		"pcm u8": "lpcm", "pcm s24le 96k": "lpcm", "pcm s16le 5.1": "lpcm",
	}
	seen := 0
	for _, src := range exoticSources(t) {
		entry, isPCM := want[src.name]
		if !isPCM {
			continue
		}
		seen++
		out := filepath.Join(t.TempDir(), "out.mp4")
		if err := RemuxToMP4(context.Background(), src.path, out); err != nil {
			t.Fatalf("%s: %v", src.name, err)
		}
		stbl := stblOf(t, out)
		stsd, _ := findMemBox(stbl, "stsd")
		stsz, _ := findMemBox(stbl, "stsz")
		if len(stsd.payload) < 16 || len(stsz.payload) < 12 {
			t.Fatalf("%s: stsd of %d bytes, stsz of %d", src.name, len(stsd.payload), len(stsz.payload))
		}
		if got := string(stsd.payload[12:16]); got != entry {
			t.Errorf("%s: sample entry %q, want %q", src.name, got, entry)
		}
		frame := uint32(*src.track.Channels) * uint32(*src.track.BitDepth) / 8
		size, count := binary.BigEndian.Uint32(stsz.payload[4:8]), binary.BigEndian.Uint32(stsz.payload[8:12])
		if size != frame || int64(count) != src.ticks {
			t.Errorf("%s: stsz states %d samples of %d bytes, want the %d frames of %d bytes", src.name, count, size, src.ticks, frame)
		}
	}
	if seen != len(want) {
		t.Fatalf("%d PCM sources checked, want %d", seen, len(want))
	}
}

// TestTrueHDEntryIsTheMainstreamOne: the mlpa entry states its rate as a 32-bit integer and its dmlp the major sync's
// format_info and peak data rate, as the mainstream muxer writes them for the same stream (measured on truehd.mkv:
// rate 00 00 bb 80, dmlp 00 50 a0 01 18 fe 00 00 00 00); the reader takes that rate back as 48000.
func TestTrueHDEntryIsTheMainstreamOne(t *testing.T) {
	th := filepath.Join("..", "internal", "testdata", "truehd.mkv")
	out := filepath.Join(t.TempDir(), "out.mp4")
	if err := RemuxToMP4(context.Background(), th, out); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	i := bytes.Index(data, []byte("mlpa"))
	if i < 0 {
		t.Fatal("no mlpa entry")
	}
	entry := data[i+4:]
	if rate := entry[24:28]; !bytes.Equal(rate, []byte{0, 0, 0xBB, 0x80}) {
		t.Errorf("mlpa rate % x, want 00 00 bb 80", rate)
	}
	if !bytes.Equal(entry[28:46], append([]byte{0, 0, 0, 18, 'd', 'm', 'l', 'p'}, 0x00, 0x50, 0xA0, 0x01, 0x18, 0xFE, 0, 0, 0, 0)) {
		t.Errorf("dmlp % x", entry[28:46])
	}
	c, _, err := OpenMeta(context.Background(), out)
	if err != nil {
		t.Fatal(err)
	}
	if r := c.Tracks[0].SampleRate; r == nil || *r != 48000 {
		t.Errorf("rate read back %v, want 48000", r)
	}
}

// TestMLPAEntryRateIsAnInteger: the mainstream muxer states an mlpa entry's rate as a 32-bit integer (measured:
// 00 00 bb 80 for 48 kHz), not in 16.16; the reader takes either.
func TestMLPAEntryRateIsAnInteger(t *testing.T) {
	entry := audioEntryBytes("mlpa", 2, 16, 0, box("dmlp", make([]byte, 10)))
	for _, rate := range []uint32{48000, 96000, 192000} {
		binary.BigEndian.PutUint32(entry[8+24:], rate)
		if tr := parseOneEntry(t, mkv.AudioTrack, entry); tr.sampleRate != float64(rate) || tr.codec != "truehd" {
			t.Errorf("integer form: rate %v codec %q, want %d truehd", tr.sampleRate, tr.codec, rate)
		}
	}
	if tr := parseOneEntry(t, mkv.AudioTrack, audioEntryBytes("mlpa", 2, 16, 44100, box("dmlp", make([]byte, 10)))); tr.sampleRate != 44100 {
		t.Errorf("16.16 form: rate %v, want 44100", tr.sampleRate)
	}
}

// TestMP4WriterRefusesTrueHDWithoutAMajorSync: the dmlp box comes from the first access unit's major sync.
func TestMP4WriterRefusesTrueHDWithoutAMajorSync(t *testing.T) {
	tr := mkv.Track{ID: 1, Type: mkv.AudioTrack, Codec: "truehd", Channels: u8p(2), SampleRate: f64p(48000)}
	src := buildMKV(t, []mkv.Track{tr}, []genBlock{{track: 1, pts: 0, key: true, data: make([]byte, 40)}})
	err := RemuxToMP4(context.Background(), src, filepath.Join(t.TempDir(), "out.mp4"))
	if err == nil || !strings.Contains(err.Error(), "major sync") {
		t.Fatalf("err = %v, want the missing major sync named", err)
	}
}
