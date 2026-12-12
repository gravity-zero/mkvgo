package assemble

import (
	"path/filepath"
	"testing"
)

// TestSourceOfAFileThatFailsToOpenIsNil: a source that fails to open is no source at all, so a caller that tells
// one by a nil check is not handed a file it cannot close.
func TestSourceOfAFileThatFailsToOpenIsNil(t *testing.T) {
	src, err := (&Opened{}).Source(nil, filepath.Join(t.TempDir(), "missing.mkv"))
	if err == nil || src != nil {
		t.Fatalf("source %v, error %v: want no source and the error of the open", src, err)
	}
}
