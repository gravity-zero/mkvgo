package commands_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/gravity-zero/mkvgo/cmd/mkvgo/commands"
)

// A command that fails leaves no rollback delta: an empty one refused the next run under the same name.
func TestFailedRunLeavesNoRollbackDelta(t *testing.T) {
	src := sampleMKV(t)
	dir := t.TempDir()
	for name, run := range map[string]func(delta string){
		"retime": func(d string) { commands.CmdRetime([]string{src, "--shift", "9=100", "--rollback-delta", d}) },
		"reindex": func(d string) {
			commands.CmdReindex([]string{src, filepath.Join(dir, "no", "out.mkv"), "--rollback-delta", d})
		},
		"reindex-inplace": func(d string) {
			commands.CmdReindexInPlace([]string{filepath.Join(dir, "absent.mkv"), "--rollback-delta", d})
		},
		"salvage": func(d string) {
			commands.CmdSalvage([]string{src, filepath.Join(dir, "no", "out.mkv"), "--rollback-delta", d})
		},
	} {
		t.Run(name, func(t *testing.T) {
			delta := filepath.Join(dir, name+".rbd")
			fatalMessage(t, 1, func() { run(delta) })
			if _, err := os.Stat(delta); !os.IsNotExist(err) {
				t.Fatalf("the failed run left %s (stat: %v)", delta, err)
			}
		})
	}
}
