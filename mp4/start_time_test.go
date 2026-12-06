package mp4

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

// TestStartTimeReadsTheEditLists: the start is the smallest leading empty edit among the video and audio tracks,
// read from the moov alone.
func TestStartTimeReadsTheEditLists(t *testing.T) {
	ctx := context.Background()
	path := editShiftFixture(t, false)
	got, known, err := StartTimeMs(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	if !known || got != 0 {
		t.Fatalf("aligned file: StartTimeMs = %d, %v, want 0, true", got, known)
	}
	// One track late leaves the start where the other one is; both late move it to the earlier of the two.
	if err := RetimeTracks(ctx, path, map[uint64]int64{2: 300_000_000}); err != nil {
		t.Fatal(err)
	}
	if got, known, err = StartTimeMs(ctx, path); err != nil || !known || got != 0 {
		t.Fatalf("audio late: StartTimeMs = %d, %v, %v, want 0, true", got, known, err)
	}
	if err := RetimeTracks(ctx, path, map[uint64]int64{1: 200_000_000}); err != nil {
		t.Fatal(err)
	}
	var tally readTally
	got, known, err = StartTimeMs(ctx, path, Options{FS: countingFS(&tally)})
	if err != nil || !known || got != 200 {
		t.Fatalf("both late: StartTimeMs = %d, %v, %v, want 200, true", got, known, err)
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

// TestStartTimeLeavesAFragmentedFileUnmeasured: a fragmented file's timeline lives in its fragments - unknown, not 0.
func TestStartTimeLeavesAFragmentedFileUnmeasured(t *testing.T) {
	data, _ := makeFragmentedMP4(t)
	path := filepath.Join(t.TempDir(), "frag.mp4")
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
	got, known, err := StartTimeMs(context.Background(), path)
	if err != nil || known || got != 0 {
		t.Fatalf("StartTimeMs = %d, %v, %v, want 0, false", got, known, err)
	}
}
