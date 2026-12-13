package commands_test

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"github.com/gravity-zero/mkvgo/cmd/mkvgo/commands"
)

// TestCmdEditKeepsItsSourceWhenEveryTrackIsReplaced: a patch that removes every track of the file and adds others
// still reads the file (its title, chapters, attachments), and the file stays an input of the write: an output
// that is the file, or whose temporary file is, by path or by link, is refused and the file is whole. With no
// track of it left in the mux, the temporary file of the output took its place and the file was removed.
func TestCmdEditKeepsItsSourceWhenEveryTrackIsReplaced(t *testing.T) {
	data := filepath.Join("..", "..", "..", "internal", "testdata")
	want, err := os.ReadFile(filepath.Join(data, "gop2s_aac.mkv"))
	if err != nil {
		t.Fatal(err)
	}
	patch := `{"remove":[1,2],"add_tracks":[{"file":` + jsonString(filepath.Join(data, "bframes_aac.mp4")) + `,"track":2}]}`
	cases := map[string]func(dir string) (src, dst string){
		"the output is the file": func(dir string) (string, string) {
			src := filepath.Join(dir, "src.mkv")
			return src, src
		},
		"the output is a hard link to the file": func(dir string) (string, string) {
			src, dst := filepath.Join(dir, "src.mkv"), filepath.Join(dir, "out.mkv")
			return src, dst
		},
		"the temporary file is the file": func(dir string) (string, string) {
			return filepath.Join(dir, "out.mkv.mkvgo.tmp"), filepath.Join(dir, "out.mkv")
		},
		"the temporary file is a hard link to the file": func(dir string) (string, string) {
			return filepath.Join(dir, "src.mkv"), filepath.Join(dir, "out.mkv")
		},
	}
	for name, place := range cases {
		for _, force := range []bool{false, true} {
			t.Run(name, func(t *testing.T) {
				dir := t.TempDir()
				src, dst := place(dir)
				if err := os.WriteFile(src, want, 0o644); err != nil {
					t.Fatal(err)
				}
				var link string
				switch name {
				case "the output is a hard link to the file":
					link = dst
				case "the temporary file is a hard link to the file":
					link = dst + ".mkvgo.tmp"
				}
				if link != "" {
					if err := os.Link(src, link); err != nil {
						t.Skip(err)
					}
				}
				args := []string{src, "-o", dst, patch}
				if force {
					args = append([]string{"-f"}, args...)
				}
				mustFatal(t, func() { capture(t, func() { commands.CmdEdit(args) }) })
				for _, p := range []string{src, link} {
					if p == "" {
						continue
					}
					if got, err := os.ReadFile(p); err != nil || !bytes.Equal(got, want) {
						t.Errorf("force %v: after the edit, %s holds %d bytes, %v: want its %d bytes", force, filepath.Base(p), len(got), err, len(want))
					}
				}
			})
		}
	}
}
