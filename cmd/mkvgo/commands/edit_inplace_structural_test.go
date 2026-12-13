package commands_test

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gravity-zero/mkvgo/cmd/mkvgo/commands"
)

// TestEditInPlaceRefusesWhatItCannotDo: remove, order, add_tracks and attachments change what the file holds, which
// only a rewrite does. edit-inplace answered "edited in-place" and left the file as it was.
func TestEditInPlaceRefusesWhatItCannotDo(t *testing.T) {
	mp4Src, err := os.ReadFile(filepath.Join("..", "..", "..", "internal", "testdata", "bframes_aac.mp4"))
	if err != nil {
		t.Fatal(err)
	}
	mp4Path := filepath.Join(t.TempDir(), "a.mp4")
	if err := os.WriteFile(mp4Path, mp4Src, 0o600); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{sampleMKV(t), mp4Path} {
		before, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		for key, patch := range map[string]string{
			"remove":      `{"title":"x","remove":[2]}`,
			"order":       `{"order":[2,1]}`,
			"add_tracks":  `{"add_tracks":[{"file":"dub.mkv"}]}`,
			"attachments": `{"attachments":{"add":["cover.jpg"]}}`,
		} {
			msg := fatalMessage(t, 2, func() { commands.CmdEditInPlace([]string{path, patch}) })
			if !strings.Contains(msg, `"`+key+`"`) || !strings.Contains(msg, "mkvgo edit ") {
				t.Errorf("%s, %s: %q, want the key refused and `mkvgo edit` named", filepath.Ext(path), key, msg)
			}
			after, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(before, after) {
				t.Fatalf("%s, %s: the file changed under a refused patch", filepath.Ext(path), key)
			}
		}
	}
}
