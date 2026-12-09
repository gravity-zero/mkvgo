package ops

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gravity-zero/mkvgo/internal/elementary"
	"github.com/gravity-zero/mkvgo/mkv"
	"github.com/gravity-zero/mkvgo/mkv/reader"
	"github.com/gravity-zero/mkvgo/mp4"
)

// h26xSourceVideo is a fixture's first H.264 or HEVC track and its blocks, payloads decoded, as Demux reads them.
func h26xSourceVideo(t *testing.T, path string) (mkv.Track, []mkv.Block) {
	t.Helper()
	var tracks []mkv.Track
	var blocks []mkv.Block
	if strings.HasSuffix(path, ".mkv") {
		c, err := reader.Open(context.Background(), path)
		if err != nil {
			t.Fatal(err)
		}
		tracks, blocks = c.Tracks, collectAllBlocks(t, path)
	} else {
		err := mp4.WalkBlocks(context.Background(), path, func(c *mkv.Container) error { tracks = c.Tracks; return nil }, func(b mkv.Block) error {
			b.Data = append([]byte(nil), b.Data...)
			blocks = append(blocks, b)
			return nil
		}, mp4.Options{SkipUnsupported: true})
		if err != nil {
			t.Fatal(err)
		}
	}
	for _, tr := range tracks {
		if tr.Codec != "h264" && tr.Codec != "hevc" {
			continue
		}
		var own []mkv.Block
		for _, b := range blocks {
			if b.TrackNumber == tr.ID {
				data, err := tr.DecodePayload(b.Data)
				if err != nil {
					t.Fatal(err)
				}
				b.Data = append([]byte(nil), data...)
				own = append(own, b)
			}
		}
		return tr, own
	}
	t.Fatalf("%s holds no H.264 or HEVC track", path)
	return mkv.Track{}, nil
}

// h26xLengthPrefixed4 rewrites length-prefixed NAL units on 4 bytes, dropping the empty ones Demux drops.
func h26xLengthPrefixed4(t *testing.T, data []byte, lenSize int) []byte {
	t.Helper()
	var out []byte
	for p := 0; p < len(data); {
		if p+lenSize > len(data) {
			t.Fatalf("NAL length cut at %d", p)
		}
		n := 0
		for i := range lenSize {
			n = n<<8 | int(data[p+i])
		}
		p += lenSize
		if n > len(data)-p {
			t.Fatalf("NAL of %d bytes past the block", n)
		}
		if n > 0 {
			out = binary.BigEndian.AppendUint32(out, uint32(n))
			out = append(out, data[p:p+n]...)
		}
		p += n
	}
	return out
}

// h26xDemuxOpen demuxes the fixture's video track and opens the file it went to.
func h26xDemuxOpen(t *testing.T, path string, tr mkv.Track) (elementary.Stream, error) {
	t.Helper()
	out := filepath.Join(t.TempDir(), "out")
	id := tr.ID
	if tr.FileTrackID != 0 {
		id = tr.FileTrackID
	}
	if err := Demux(context.Background(), mkv.DemuxOptions{SourcePath: path, OutputDir: out, TrackIDs: []uint64{id}}); err != nil {
		t.Fatal(err)
	}
	files, _ := filepath.Glob(filepath.Join(out, "*."+tr.Codec))
	if len(files) != 1 {
		t.Fatalf("demux wrote %v", files)
	}
	f, err := os.Open(files[0])
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { f.Close() })
	open := elementary.OpenH264
	if tr.Codec == "hevc" {
		open = elementary.OpenHEVC
	}
	return open(f, 0)
}

// TestElementaryH264HEVCRoundTrip: a demuxed H.264 or HEVC track reads back, no rate given, as the same codec, size and
// parameter sets, and the same frames: bytes, keyframes, order, presentation times from 0 within 1 ms.
func TestElementaryH264HEVCRoundTrip(t *testing.T) {
	for _, name := range []string{
		"gop2s_aac.mkv", "h264_slices.mkv", "regfix.mkv", "two_video_ass.mkv", "bframes_aac.mp4", "bframes_aac.mov",
		"fps30.mp4", "interleaved.mp4", "negative_cts.mp4", "offset_ts48k.mp4", "slices.mp4", "quicktime.mov", "tmcd.mov",
		"h264_mbaff_tff.mp4", "h264_mbaff_mixed_order.mp4", "h264_fake_interlaced.mp4", "h264_fieldorder_9.mkv",
		"h264_fieldorder_14.mkv", "h264_interlaced_cavlc.mkv", "hevc_slices.mkv", "hevc_opengop.mp4",
	} {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join("..", "..", "internal", "testdata", name)
			tr, blocks := h26xSourceVideo(t, path)
			s, err := h26xDemuxOpen(t, path, tr)
			if err != nil {
				t.Fatal(err)
			}
			got := s.Track()
			if got.Codec != tr.Codec || got.Type != mkv.VideoTrack || got.Width == nil || got.Height == nil || *got.Width != *tr.Width || *got.Height != *tr.Height {
				t.Errorf("track %s %vx%v, want %s %dx%d", got.Codec, got.Width, got.Height, tr.Codec, *tr.Width, *tr.Height)
			}
			lenSize, sets, wantSets := avcNALLengthSize(tr.CodecPrivate), avcParameterSetsAnnexB(got.CodecPrivate), avcParameterSetsAnnexB(tr.CodecPrivate)
			if tr.Codec == "hevc" {
				lenSize, sets, wantSets = hevcNALLengthSize(tr.CodecPrivate), hevcParameterSetsAnnexB(got.CodecPrivate), hevcParameterSetsAnnexB(tr.CodecPrivate)
			}
			if !bytes.Equal(sets, wantSets) {
				t.Errorf("CodecPrivate parameter sets\n% x\nwant\n% x", sets, wantSets)
			}
			frames := readStream(t, s)
			if len(frames) != len(blocks) {
				t.Fatalf("%d frames, want %d", len(frames), len(blocks))
			}
			base := blocks[0].Timecode
			for _, b := range blocks {
				base = min(base, b.Timecode)
			}
			bad := 0
			for i, f := range frames {
				want := h26xLengthPrefixed4(t, blocks[i].Data, lenSize)
				d := f.Timecode - (blocks[i].Timecode - base)
				if !bytes.Equal(f.Data, want) || f.Keyframe != blocks[i].Keyframe || d < -1 || d > 1 {
					if bad++; bad <= 5 {
						t.Errorf("frame %d: tc %d (want %d) key %v (want %v) %d bytes (want %d, same %v)", i, f.Timecode, blocks[i].Timecode-base,
							f.Keyframe, blocks[i].Keyframe, len(f.Data), len(want), bytes.Equal(f.Data, want))
					}
				}
			}
			if bad > 0 {
				t.Errorf("%d of %d frames differ", bad, len(frames))
			}
		})
	}
}

// TestElementaryH264HEVCRefusesFields: an HEVC fixture coding each field as a picture of its own is refused with what
// to do.
func TestElementaryH264HEVCRefusesFields(t *testing.T) {
	for _, name := range []string{"hevc_x265_interlaced_tff.mp4"} {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join("..", "..", "internal", "testdata", name)
			tr, _ := h26xSourceVideo(t, path)
			s, err := h26xDemuxOpen(t, path, tr)
			for err == nil {
				_, err = s.Next()
			}
			if errors.Is(err, io.EOF) || !strings.Contains(err.Error(), "field") || !strings.Contains(err.Error(), "mux the track from the container it came from") {
				t.Fatalf("got %v, want a refusal of field pictures", err)
			}
		})
	}
}

// TestElementaryH264OffGridSource: sample.mkv's B-frames sit 21 ms off its 25 fps grid (0 61 101 141 160); Annex-B keeps
// no timestamps, so the frames come back with the same bytes and keyframes, timed on the grid.
func TestElementaryH264OffGridSource(t *testing.T) {
	path := filepath.Join("..", "..", "internal", "testdata", "sample.mkv")
	tr, blocks := h26xSourceVideo(t, path)
	s, err := h26xDemuxOpen(t, path, tr)
	if err != nil {
		t.Fatal(err)
	}
	frames := readStream(t, s)
	if len(frames) != len(blocks) {
		t.Fatalf("%d frames, want %d", len(frames), len(blocks))
	}
	order := map[int64]bool{}
	for i, f := range frames {
		if !bytes.Equal(f.Data, h26xLengthPrefixed4(t, blocks[i].Data, avcNALLengthSize(tr.CodecPrivate))) || f.Keyframe != blocks[i].Keyframe || f.Timecode%40 != 0 {
			t.Errorf("frame %d: tc %d key %v", i, f.Timecode, f.Keyframe)
		}
		order[f.Timecode] = true
	}
	if len(order) != len(frames) || !order[int64(len(frames)-1)*40] {
		t.Errorf("timecodes are not the %d ranks of a 25 fps grid", len(frames))
	}
}
