package ops

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/gravity-zero/mkvgo/mkv"
	"github.com/gravity-zero/mkvgo/mp4"
)

var landingAVCC = []byte{1, 100, 0, 31, 0xFF, 0xE1, 0, 4, 0x67, 100, 0, 31, 1, 0, 2, 0x68, 0xEF}

// landingMKV is seconds of 25 fps video, a keyframe and a cluster each second, with audio between the frames.
// reordered stores each second as I P B B P B B ...: decode order, the B-frames after the P they precede on screen.
func landingMKV(t *testing.T, dir, name string, seconds int, reordered bool) string {
	t.Helper()
	video := videoTrack(1)
	video.CodecPrivate = landingAVCC
	video.FrameRate = f64(25)
	video.DefaultDurationNs = 40_000_000
	audio := audioTrack(2)
	audio.CodecPrivate = []byte{0x11, 0x90}
	var sets [][]mkv.Block
	for s := 0; s < seconds; s++ {
		base := int64(s) * 1000
		order := make([]int64, 0, 25)
		if reordered {
			order = append(order, 0)
			for p := int64(3); p < 25; p += 3 {
				order = append(order, p, p-2, p-1)
			}
		} else {
			for i := int64(0); i < 25; i++ {
				order = append(order, i)
			}
		}
		var blocks []mkv.Block
		for i, fr := range order {
			blocks = append(blocks, mkv.Block{TrackNumber: 1, Timecode: base + fr*40, Keyframe: i == 0, Data: []byte{0, 0, 0, 60, 0x65, byte(fr)}})
			blocks[len(blocks)-1].Data = append(blocks[len(blocks)-1].Data, make([]byte, 58)...)
			blocks = append(blocks, mkv.Block{TrackNumber: 2, Timecode: base + int64(i)*40, Keyframe: true, Data: make([]byte, 20)})
		}
		sets = append(sets, blocks)
	}
	return buildMultiClusterMKV(t, dir, name, []mkv.Track{video, audio}, sets, int64(seconds)*1000)
}

func landingAt(t *testing.T, path string, atMs int64) *VideoFrameTime {
	t.Helper()
	ft, err := FirstVideoFrameAtOrAfter(context.Background(), path, atMs)
	if err != nil {
		t.Fatalf("at %d ms: %v", atMs, err)
	}
	return ft
}

// TestFirstVideoFrameAtOrAfter: the frame kept is the earliest presented at or after the instant, on Matroska and
// on MP4, with the track and the frame rate the file declares.
func TestFirstVideoFrameAtOrAfter(t *testing.T) {
	dir := t.TempDir()
	src := landingMKV(t, dir, "closed.mkv", 6, false)
	m4 := filepath.Join(dir, "closed.mp4")
	mustNil(t, mp4.RemuxToMP4(context.Background(), src, m4))
	for _, path := range []string{src, m4} {
		for at, want := range map[int64]int64{0: 0, 1: 40, 1200: 1200, 1234: 1240, 2961: 3000, 3000: 3000, 5959: 5960, 5960: 5960} {
			ft := landingAt(t, path, at)
			if ft.PtsMs != want || ft.TrackID != 1 || ft.FrameRate != 25 {
				t.Errorf("%s at %d ms: %+v, want pts %d on track 1 at 25 fps", filepath.Base(path), at, *ft, want)
			}
		}
	}
}

// TestFirstVideoFrameAtOrAfterReadsPastTheFirstCandidate: with B-frames the first block at or after the instant
// in the file is not the earliest on screen; the frames stored after it are read too.
func TestFirstVideoFrameAtOrAfterReadsPastTheFirstCandidate(t *testing.T) {
	dir := t.TempDir()
	src := landingMKV(t, dir, "reordered.mkv", 6, true)
	// Stored I0 P120 B40 B80 P240 B160 B200: at 30 ms the first stored block at or after it is P120, the frame is B40.
	for at, want := range map[int64]int64{30: 40, 150: 160, 1041: 1080, 1130: 1160, 2000: 2000, 2001: 2040} {
		if ft := landingAt(t, src, at); ft.PtsMs != want {
			t.Errorf("at %d ms: pts %d, want %d", at, ft.PtsMs, want)
		}
	}
}

// TestFirstVideoFrameAtOrAfterRefusals: each case it cannot answer has an error a caller can test for.
func TestFirstVideoFrameAtOrAfterRefusals(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()

	noCues := buildMinimalMKV(t, dir, "nocues.mkv", []mkv.Track{videoTrack(1)}, []mkv.Block{
		{TrackNumber: 1, Timecode: 0, Data: []byte("p0")}, {TrackNumber: 1, Timecode: 40, Data: []byte("p1")},
	}, 80)
	if _, err := FirstVideoFrameAtOrAfter(ctx, noCues, 0); !errors.Is(err, ErrNoKeyframeIndex) {
		t.Errorf("no Cues: err = %v, want ErrNoKeyframeIndex", err)
	}

	audioOnly := buildMinimalMKV(t, dir, "audio.mkv", []mkv.Track{audioTrack(1)}, testBlocks(1), 300)
	if _, err := FirstVideoFrameAtOrAfter(ctx, audioOnly, 0); !errors.Is(err, ErrNoVideo) {
		t.Errorf("audio only: err = %v, want ErrNoVideo", err)
	}

	src := landingMKV(t, dir, "closed.mkv", 3, false)
	m4 := filepath.Join(dir, "closed.mp4")
	mustNil(t, mp4.RemuxToMP4(ctx, src, m4))
	for _, path := range []string{src, m4} {
		if _, err := FirstVideoFrameAtOrAfter(ctx, path, 2961); !errors.Is(err, ErrNoFrameAtOrAfter) {
			t.Errorf("%s past the last frame: err = %v, want ErrNoFrameAtOrAfter", filepath.Base(path), err)
		}
	}
}

// TestFirstVideoFrameAtOrAfterReadsAWindow: a seek deep into the file reads its head, its index and the stretch
// from the keyframe before the instant, not the file.
func TestFirstVideoFrameAtOrAfterReadsAWindow(t *testing.T) {
	src := landingMKV(t, t.TempDir(), "long.mkv", 600, true)
	st, err := os.Stat(src)
	mustNil(t, err)
	var read int64
	fs := &mkv.FS{Open: func(path string) (mkv.ReadSeekCloser, error) {
		f, err := os.Open(path)
		if err != nil {
			return nil, err
		}
		return &landingTallyFile{File: f, n: &read}, nil
	}}
	ft, err := FirstVideoFrameAtOrAfter(context.Background(), src, 431_130, mkv.Options{FS: fs})
	mustNil(t, err)
	if ft.PtsMs != 431_160 {
		t.Fatalf("pts %d, want 431160", ft.PtsMs)
	}
	t.Logf("read %d of %d bytes", read, st.Size())
	if read > st.Size()/5 {
		t.Fatalf("read %d of %d bytes for one landing", read, st.Size())
	}
}

type landingTallyFile struct {
	*os.File
	n *int64
}

func (f *landingTallyFile) Read(p []byte) (int, error) {
	n, err := f.File.Read(p)
	*f.n += int64(n)
	return n, err
}
