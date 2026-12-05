package mp4

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/gravity-zero/mkvgo/mkv"
)

// TestAudioStartDelaysReadsTheEditList: the delays are those Diagnose reports, read from the moov alone - the
// media is never read - and a retime shows up in them.
func TestAudioStartDelaysReadsTheEditList(t *testing.T) {
	ctx := context.Background()
	path := editShiftFixture(t, false)

	delays, err := AudioStartDelays(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	if d, ok := delays[2]; !ok || d != 0 {
		t.Fatalf("aligned audio: delays = %v, want track 2 present at 0", delays)
	}
	if err := RetimeTracks(ctx, path, map[uint64]int64{2: 300_000_000}); err != nil {
		t.Fatal(err)
	}
	var tally readTally
	delays, err = AudioStartDelays(ctx, path, Options{FS: countingFS(&tally)})
	if err != nil {
		t.Fatal(err)
	}
	if delays[2] != 300_000_000 {
		t.Fatalf("delays = %v, want track 2 at 300ms", delays)
	}
	d, err := Diagnose(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	if d.AudioDelaysNs[2] != delays[2] {
		t.Fatalf("Diagnose says %d, AudioStartDelays %d", d.AudioDelaysNs[2], delays[2])
	}
	st, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	_, moovSize := moovExtent(t, path)
	if tally.bytes > moovSize+4096 || tally.bytes >= st.Size() {
		t.Fatalf("read %d bytes for a moov of %d in a file of %d: the media was read", tally.bytes, moovSize, st.Size())
	}
}

// TestAudioStartDelaysLeavesAFragmentedFileUnmeasured: a fragmented file's timeline lives in its fragments, so no
// track is in the map - absent, not zero.
func TestAudioStartDelaysLeavesAFragmentedFileUnmeasured(t *testing.T) {
	data, _ := makeFragmentedMP4(t)
	path := filepath.Join(t.TempDir(), "frag.mp4")
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
	delays, err := AudioStartDelays(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	if delays == nil || len(delays) != 0 {
		t.Fatalf("delays = %v, want an empty map", delays)
	}
}

// TestAudioStartDelaysRefusesAFileWithoutMoov: nothing to read the delays from is an error, not an empty map.
func TestAudioStartDelaysRefusesAFileWithoutMoov(t *testing.T) {
	path := filepath.Join(t.TempDir(), "nomoov.mp4")
	if err := os.WriteFile(path, []byte{0, 0, 0, 16, 'f', 't', 'y', 'p', 'i', 's', 'o', 'm', 0, 0, 0, 0}, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := AudioStartDelays(context.Background(), path); err == nil {
		t.Fatal("a file without moov gave delays")
	}
}

func moovExtent(t *testing.T, path string) (off, size int64) {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	var d mkv.Diagnosis
	lay := diagnoseScanBoxes(f, &d)
	return lay.moovOff, lay.moovSize
}
