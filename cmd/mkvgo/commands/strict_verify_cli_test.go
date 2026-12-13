package commands_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gravity-zero/mkvgo/cmd/mkvgo/commands"
	"github.com/gravity-zero/mkvgo/matroska"
)

// asTyped is a command's arguments as main hands them over: the global flags taken out first.
func asTyped(t *testing.T, args ...string) []string {
	t.Helper()
	t.Cleanup(func() { commands.Strict = false })
	rest, _ := commands.TakeGlobalFlags(args)
	return rest
}

// codeclessMKV is a real file with one error a rewrite keeps: a track that names no codec.
func codeclessMKV(t *testing.T) string {
	t.Helper()
	bad := filepath.Join(t.TempDir(), "bad.mkv")
	err := matroska.EditMetadata(context.Background(), sampleMKV(t), bad, func(c *matroska.Container) { c.Tracks[1].Codec = "" })
	if err != nil {
		t.Fatal(err)
	}
	return bad
}

// TestStrictOfACommandIsSeen: the --strict validate, reindex, reindex-inplace and retime document reaches them.
// The global flag pass took it out of the arguments before the command parsed them, so it never applied.
func TestStrictOfACommandIsSeen(t *testing.T) {
	t.Run("validate", func(t *testing.T) {
		path := richMKV(t) // warnings only
		for _, flag := range []string{"-strict", "--strict"} {
			exitCode := recordExit(t)
			capture(t, func() { commands.CmdValidate(asTyped(t, flag, path)) })
			if *exitCode != 1 {
				t.Errorf("validate %s on warnings: exit %d, want 1", flag, *exitCode)
			}
		}
	})
	const refusal = "track 2: no codec"
	t.Run("reindex", func(t *testing.T) {
		bad, out := codeclessMKV(t), filepath.Join(t.TempDir(), "out.mkv")
		msg := fatalMessage(t, 1, func() { commands.CmdReindex(asTyped(t, bad, out, "--deep-verify", "--strict")) })
		if !strings.Contains(msg, refusal) {
			t.Errorf("reindex --strict: %q, want a refusal naming %q", msg, refusal)
		}
	})
	t.Run("reindex-inplace", func(t *testing.T) {
		bad := codeclessMKV(t)
		msg := fatalMessage(t, 1, func() { commands.CmdReindexInPlace(asTyped(t, bad, "--deep-verify", "--strict")) })
		if !strings.Contains(msg, refusal) {
			t.Errorf("reindex-inplace --strict: %q, want a refusal naming %q", msg, refusal)
		}
	})
	t.Run("retime", func(t *testing.T) {
		bad := codeclessMKV(t)
		msg := fatalMessage(t, 1, func() { commands.CmdRetime(asTyped(t, bad, "--shift", "2=100", "--deep-verify", "--strict")) })
		if !strings.Contains(msg, refusal) {
			t.Errorf("retime --strict: %q, want a refusal naming %q", msg, refusal)
		}
	})
	t.Run("retime of an MP4", func(t *testing.T) {
		src, err := os.ReadFile(filepath.Join("..", "..", "..", "internal", "testdata", "bframes_aac.mp4"))
		if err != nil {
			t.Fatal(err)
		}
		mp4Path := filepath.Join(t.TempDir(), "a.mp4")
		if err := os.WriteFile(mp4Path, src, 0o600); err != nil {
			t.Fatal(err)
		}
		msg := fatalMessage(t, 1, func() { commands.CmdRetime(asTyped(t, mp4Path, "--shift", "2=100", "--strict")) })
		if !strings.Contains(msg, "--strict") || !strings.Contains(msg, "do not apply") {
			t.Errorf("retime --strict of an MP4: %q, want the flag refused as not applying", msg)
		}
	})
}
