package commands_test

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/gravity-zero/mkvgo/cmd/mkvgo/commands"
	"github.com/gravity-zero/mkvgo/matroska"
)

// TestCmdEditStructuralPatch: one patch removes a track, adds a subtitle file and an MP4 track, attaches a file,
// renames the title and flags a kept track by its source ID, in one write.
func TestCmdEditStructuralPatch(t *testing.T) {
	ctx := context.Background()
	data := filepath.Join("..", "..", "..", "internal", "testdata")
	src := filepath.Join(data, "sample.mkv")
	ref, err := matroska.Open(ctx, src)
	if err != nil {
		t.Fatal(err)
	}
	if len(ref.Tracks) < 2 {
		t.Skip("the fixture holds fewer than 2 tracks")
	}
	dir := t.TempDir()
	ass := filepath.Join(dir, "subs.ass")
	if err := os.WriteFile(ass, []byte("[Script Info]\n\n[Events]\nFormat: Layer, Start, End, Style, Name, MarginL, MarginR, MarginV, Effect, Text\nDialogue: 0,0:00:00.10,0:00:00.30,Default,,0,0,0,,Hi\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	cover := filepath.Join(dir, "cover.png")
	if err := os.WriteFile(cover, []byte("\x89PNG\r\n\x1a\nnot really a picture"), 0o644); err != nil {
		t.Fatal(err)
	}
	dst := filepath.Join(dir, "out.mkv")
	patch := `{"title":"Patched","remove":[1],"tracks":[{"id":2,"name":"Kept","is_default":false}],` +
		`"add_tracks":[{"file":` + jsonString(ass) + `,"language":"fre"},{"file":` + jsonString(filepath.Join(data, "bframes_aac.mp4")) + `,"track":2,"name":"From MP4"}],` +
		`"attachments":{"add":[` + jsonString(cover) + `]}}`
	capture(t, func() { commands.CmdEdit([]string{src, "-o", dst, patch}) })

	c, err := matroska.Open(ctx, dst)
	if err != nil {
		t.Fatal(err)
	}
	want := len(ref.Tracks) - 1 + 2
	if len(c.Tracks) != want || c.Info.Title != "Patched" {
		t.Fatalf("%d tracks titled %q, want %d titled Patched", len(c.Tracks), c.Info.Title, want)
	}
	if c.Tracks[0].Codec != ref.Tracks[1].Codec || c.Tracks[0].Name != "Kept" || c.Tracks[0].IsDefault {
		t.Fatalf("first track %+v, want the source's track 2 named Kept, not default", c.Tracks[0])
	}
	sub, added := c.Tracks[want-2], c.Tracks[want-1]
	if sub.Codec != "ass" || sub.Language != "fre" || added.Name != "From MP4" || added.Type != matroska.AudioTrack {
		t.Fatalf("added tracks %+v and %+v, want the ASS file in French and the MP4's audio track", sub, added)
	}
	if len(c.Attachments) != len(ref.Attachments)+1 || c.Attachments[len(c.Attachments)-1].MIMEType != "image/png" {
		t.Fatalf("attachments %+v, want the cover added as image/png", c.Attachments)
	}
}

// TestCmdEditOrdersTracks: order puts the named tracks first and leaves the rest as the file has them.
func TestCmdEditOrdersTracks(t *testing.T) {
	ctx := context.Background()
	src := filepath.Join("..", "..", "..", "internal", "testdata", "sample.mkv")
	ref, err := matroska.Open(ctx, src)
	if err != nil {
		t.Fatal(err)
	}
	if len(ref.Tracks) < 2 {
		t.Skip("the fixture holds fewer than 2 tracks")
	}
	dst := filepath.Join(t.TempDir(), "out.mkv")
	capture(t, func() { commands.CmdEdit([]string{src, "-o", dst, `{"order":[2]}`}) })
	c, err := matroska.Open(ctx, dst)
	if err != nil {
		t.Fatal(err)
	}
	if len(c.Tracks) != len(ref.Tracks) || c.Tracks[0].Codec != ref.Tracks[1].Codec || c.Tracks[1].Codec != ref.Tracks[0].Codec {
		t.Fatalf("tracks %+v, want the source's track 2 first, then track 1", c.Tracks)
	}
}

// TestCmdEditRefusesAnUnknownTrackInAStructuralPatch: a track the file does not have is an error, nothing written.
func TestCmdEditRefusesAnUnknownTrackInAStructuralPatch(t *testing.T) {
	src := filepath.Join("..", "..", "..", "internal", "testdata", "sample.mkv")
	dst := filepath.Join(t.TempDir(), "out.mkv")
	for _, patch := range []string{`{"remove":[99]}`, `{"order":[99]}`, `{"remove":[1],"tracks":[{"id":1,"name":"x"}]}`, `{"remove":[1],"order":[1]}`} {
		mustFatal(t, func() { commands.CmdEdit([]string{src, "-o", dst, patch}) })
		if _, err := os.Stat(dst); !os.IsNotExist(err) {
			t.Fatalf("%s left an output", patch)
		}
	}
}

// jsonString is s as a JSON string literal.
func jsonString(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}
