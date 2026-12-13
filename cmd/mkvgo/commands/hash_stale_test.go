package commands

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// hashedThenDamaged is gop2s_aac.mkv hashed, then 64 bytes of one of its frames changed.
func hashedThenDamaged(t *testing.T, fc *fatalCapture) string {
	t.Helper()
	whole, err := os.ReadFile(filepath.Join("..", "..", "..", "internal", "testdata", "gop2s_aac.mkv"))
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "h.mkv")
	if err := os.WriteFile(path, whole, 0o644); err != nil {
		t.Fatal(err)
	}
	if msg := fc.run(func() { CmdHash([]string{path}) }); msg != "" {
		t.Fatalf("hash: %s", msg)
	}
	f, err := os.OpenFile(path, os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteAt(bytes.Repeat([]byte{0xA5}, 64), 130000); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	return path
}

// A file whose content no longer matches its stored hashes is not hashed again as if it were sound: the new
// hashes would vouch for the damage. -f hashes it as it is.
func TestHashRefusesAFileItsHashesNoLongerMatch(t *testing.T) {
	fc := captureFatals(t)
	t.Cleanup(func() { Force = false })
	for _, out := range []bool{false, true} {
		path := hashedThenDamaged(t, fc)
		before, _ := os.ReadFile(path)
		args := []string{path}
		dst := filepath.Join(t.TempDir(), "out.mkv")
		if out {
			args = append(args, "-o", dst)
		}
		msg := fc.run(func() { CmdHash(args) })
		if !strings.Contains(msg, "track 1") || !strings.Contains(msg, "-f") {
			t.Fatalf("hash (output %v) of a file its hashes no longer match: %q, want a refusal naming track 1 and -f", out, msg)
		}
		if after, _ := os.ReadFile(path); !bytes.Equal(before, after) {
			t.Fatalf("the refused hash (output %v) changed the file", out)
		}
		if _, err := os.Stat(dst); out && !os.IsNotExist(err) {
			t.Fatalf("the refused hash left %s", dst)
		}
		Force = true
		if msg := fc.run(func() { CmdHash(args) }); msg != "" {
			t.Fatalf("hash -f: %s", msg)
		}
		Force = false
		verified := dst
		if !out {
			verified = path
		}
		if msg := fc.run(func() { CmdVerify([]string{verified}) }); msg != "" {
			t.Fatalf("verify after hash -f: %s", msg)
		}
	}
}
