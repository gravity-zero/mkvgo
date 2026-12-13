package commands_test

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"github.com/gravity-zero/mkvgo/cmd/mkvgo/commands"
)

// TestCmdTemporaryIsNeverAFileOfTheCommand: the temporary file an output is written through is none of the files
// the command reads or writes beside it: the chapter file of set-chapters, the delta of rollback, the delta
// --rollback-delta writes. The command is refused and the file is whole; the delta of a reindex was removed while
// it was written, and the command reported it as written.
func TestCmdTemporaryIsNeverAFileOfTheCommand(t *testing.T) {
	data := filepath.Join("..", "..", "..", "internal", "testdata")
	src, err := os.ReadFile(filepath.Join(data, "gop2s_aac.mkv"))
	if err != nil {
		t.Fatal(err)
	}
	chapters := []byte("CHAPTER01=00:00:00.000\nCHAPTER01NAME=Intro\n")
	cases := map[string]func(t *testing.T, dir, in string, link bool) (kept string, run func()){
		"set-chapters, the chapter file": func(t *testing.T, dir, in string, link bool) (string, func()) {
			out := filepath.Join(dir, "out.mkv")
			chap := place(t, filepath.Join(dir, "chapters.txt"), out+".mkvgo.tmp", chapters, link)
			return chap, func() { commands.CmdSetChapters([]string{in, "-o", out, chap}) }
		},
		"rollback, the delta": func(t *testing.T, dir, in string, link bool) (string, func()) {
			repaired, first := filepath.Join(dir, "repaired.mkv"), filepath.Join(dir, "first.rbd")
			capture(t, func() { commands.CmdReindex([]string{in, repaired, "--rollback-delta", first}) })
			entry, err := os.ReadFile(first)
			if err != nil || len(entry) == 0 {
				t.Fatalf("the delta of the reindex: %d bytes, %v", len(entry), err)
			}
			out := filepath.Join(dir, "restored.mkv")
			delta := place(t, filepath.Join(dir, "delta.rbd"), out+".mkvgo.tmp", entry, link)
			return delta, func() { commands.CmdRollback([]string{repaired, delta, out}) }
		},
		"reindex, the delta it writes": func(t *testing.T, dir, in string, link bool) (string, func()) {
			out := filepath.Join(dir, "out.mkv")
			delta := place(t, filepath.Join(dir, "delta.rbd"), out+".mkvgo.tmp", nil, link)
			return "", func() { commands.CmdReindex([]string{in, out, "--rollback-delta", delta}) }
		},
		"reindex --replace, the delta it writes": func(t *testing.T, dir, in string, link bool) (string, func()) {
			delta := place(t, filepath.Join(dir, "delta.rbd"), in+".mkvgo.tmp", nil, link)
			return "", func() { commands.CmdReindex([]string{in, "--replace", "--rollback-delta", delta}) }
		},
	}
	for name, c := range cases {
		for _, link := range []bool{false, true} {
			t.Run(name, func(t *testing.T) {
				dir := t.TempDir()
				in := filepath.Join(dir, "in.mkv")
				if err := os.WriteFile(in, src, 0o644); err != nil {
					t.Fatal(err)
				}
				kept, run := c(t, dir, in, link)
				var want []byte
				if kept != "" {
					if want, err = os.ReadFile(kept); err != nil {
						t.Fatal(err)
					}
				}
				mustFatal(t, func() { capture(t, run) })
				if kept != "" {
					if got, err := os.ReadFile(kept); err != nil || !bytes.Equal(got, want) {
						t.Errorf("link %v: after the command, %s: %d bytes, %v: want its %d bytes", link, filepath.Base(kept), len(got), err, len(want))
					}
				}
				if got, err := os.ReadFile(in); err != nil || !bytes.Equal(got, src) {
					t.Errorf("link %v: after the command, the source: %d bytes, %v: want its %d bytes", link, len(got), err, len(src))
				}
			})
		}
	}
}

// place writes data (when not nil) to the temporary name tmp or, with link, to path with tmp a hard link to it,
// and returns the path a command is given.
func place(t *testing.T, path, tmp string, data []byte, link bool) string {
	t.Helper()
	if !link {
		if data != nil {
			if err := os.WriteFile(tmp, data, 0o644); err != nil {
				t.Fatal(err)
			}
		}
		return tmp
	}
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(path, tmp); err != nil {
		t.Skip(err)
	}
	return path
}
