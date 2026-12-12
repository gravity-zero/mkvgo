package mp4

import (
	"bytes"
	"context"
	"encoding/binary"
	"os"
	"path/filepath"
	"testing"

	"github.com/gravity-zero/mkvgo/mkv"
)

// frameCountedPCM is the PCM source name written to an MP4 whose stsz then states the size the QuickTime sound
// descriptions count in, one sample a frame of size 1, as cameras write it, in place of the frame's bytes; plain
// is the same MP4 as written.
func frameCountedPCM(t *testing.T, name string) (path, plain string, want []byte) {
	t.Helper()
	for _, src := range exoticSources(t) {
		if src.name != name {
			continue
		}
		_, blocks := readMKV(t, src.path)
		mov := filepath.Join(t.TempDir(), "frames.mov")
		if err := RemuxToMP4(context.Background(), src.path, mov); err != nil {
			t.Fatal(err)
		}
		data, err := os.ReadFile(mov)
		if err != nil {
			t.Fatal(err)
		}
		at := bytes.Index(data, []byte("stsz"))
		if at < 0 || binary.BigEndian.Uint32(data[at+8:]) < 2 {
			t.Fatalf("no stsz of a constant frame size to rewrite in %s", name)
		}
		plain = filepath.Join(t.TempDir(), "bytes.mov")
		if err := os.WriteFile(plain, data, 0o644); err != nil {
			t.Fatal(err)
		}
		binary.BigEndian.PutUint32(data[at+8:], 1)
		if err := os.WriteFile(mov, data, 0o644); err != nil {
			t.Fatal(err)
		}
		return mov, plain, payloadOf(blocks)
	}
	t.Fatalf("no source %q", name)
	return "", "", nil
}

// TestPCMCountedInFramesKeepsEveryByte: a PCM track whose stsz states a sample size of 1 for frames of several
// bytes is read, copied, edited and joined as the same file stating its sizes in bytes, where three bytes in four
// of 16-bit stereo were left behind.
func TestPCMCountedInFramesKeepsEveryByte(t *testing.T) {
	ctx := context.Background()
	for _, name := range []string{"pcm s16le", "pcm s16be", "pcm s24le 96k"} {
		mov, plain, want := frameCountedPCM(t, name)
		one := []mkv.TrackInput{{SourcePath: mov, TrackID: 1}}
		writers := map[string]func(dst string) error{
			"read": func(dst string) error { return RemuxFromMP4(ctx, mov, dst) },
			"mux":  func(dst string) error { return Mux(ctx, mkv.MuxOptions{OutputPath: dst, Tracks: one}) },
			"mux faststart": func(dst string) error {
				return Mux(ctx, mkv.MuxOptions{OutputPath: dst, Tracks: one}, Options{FastStart: true})
			},
			"edit": func(dst string) error {
				return EditMetadata(ctx, mov, dst, func(c *mkv.Container) { c.Info.Title = "t" })
			},
			"join with itself": func(dst string) error { return Join(ctx, []string{mov, mov}, dst) },
		}
		for how, write := range writers {
			t.Run(name+"/"+how, func(t *testing.T) {
				dir := t.TempDir()
				out, back := filepath.Join(dir, "out.mp4"), filepath.Join(dir, "back.mkv")
				if how == "read" {
					out = back
				}
				if err := write(out); err != nil {
					t.Fatal(err)
				}
				if out != back {
					if err := RemuxFromMP4(ctx, out, back); err != nil {
						t.Fatalf("read back: %v", err)
					}
				}
				expect := want
				if how == "join with itself" { // what the join of the file stating its sizes in bytes holds
					joined, plainBack := filepath.Join(dir, "joined.mp4"), filepath.Join(dir, "joined.mkv")
					if err := Join(ctx, []string{plain, plain}, joined); err != nil {
						t.Fatal(err)
					}
					if err := RemuxFromMP4(ctx, joined, plainBack); err != nil {
						t.Fatal(err)
					}
					_, blocks := readMKV(t, plainBack)
					if expect = payloadOf(blocks); len(expect) < 2*len(want)-len(want)/100 {
						t.Fatalf("the join of the plain file holds %d bytes of %d", len(expect), 2*len(want))
					}
				}
				_, blocks := readMKV(t, back)
				if got := payloadOf(blocks); !bytes.Equal(got, expect) {
					t.Errorf("%d bytes of PCM, want %d (equal: %v)", len(got), len(expect), bytes.Equal(got, expect))
				}
			})
		}
	}
}

// TestStszSizeOfOneIsAFrame: a constant sample size of 1 stands for a frame only on a track whose frames hold
// several bytes; any other size, and a size of 1 on any other track, is the bytes it states.
func TestStszSizeOfOneIsAFrame(t *testing.T) {
	stsz := func(size, count uint32) []byte {
		p := make([]byte, 12)
		binary.BigEndian.PutUint32(p[4:], size)
		binary.BigEndian.PutUint32(p[8:], count)
		return p
	}
	for _, c := range []struct{ size, frame, want uint32 }{{1, 4, 4}, {1, 6, 6}, {1, 1, 1}, {1, 0, 1}, {2, 4, 2}, {4, 4, 4}, {8, 4, 8}} {
		sizes, err := parseStsz(stsz(c.size, 3), 0, c.frame)
		if err != nil || len(sizes) != 3 || sizes[0] != c.want || sizes[2] != c.want {
			t.Errorf("size %d on frames of %d bytes: %v, %v, want %d", c.size, c.frame, sizes, err, c.want)
		}
	}
	// The bound on what a file can hold counts the bytes read, not the size written.
	if _, err := parseStsz(stsz(1, 100), 399, 4); err == nil {
		t.Error("100 frames of 4 bytes accepted in a file of 399")
	}
	if _, err := parseStsz(stsz(1, 100), 400, 4); err != nil {
		t.Errorf("100 frames of 4 bytes in a file of 400: %v", err)
	}
}
