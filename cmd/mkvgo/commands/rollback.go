package commands

import (
	"fmt"
	"os"

	"github.com/gravity-zero/mkvgo/internal/outfile"
	"github.com/gravity-zero/mkvgo/internal/outguard"
	"github.com/gravity-zero/mkvgo/matroska"
)

const rollbackUsage = "usage: mkvgo rollback <repaired.mkv> <delta.rbd> <restored.mkv>"

// CmdRollback reconstructs the pre-repair original from a repaired file and
// the rollback delta a repair wrote via --rollback-delta. The reconstruction
// is refused when the repaired file changed since the repair, and never
// delivered unless it hashes back to the original exactly.
func CmdRollback(args []string) {
	rest := newFlags("CmdRollback").Parse(args)
	if len(rest) != 3 {
		FatalUsage(rollbackUsage)
	}
	repaired, deltaPath, out := rest[0], rest[1], rest[2]
	guardOutput(out, repaired, deltaPath)

	delta, err := os.Open(deltaPath)
	if err != nil {
		FatalErr(err)
	}
	defer delta.Close()

	if err := matroska.ApplyRollback(cliCtx, repaired, delta, out, matroska.Options{SyncOutput: SyncOutput}); err != nil {
		FatalErr(err)
	}
	fmt.Printf("restored %s from %s + %s (verified against the original's sha256)\n", out, repaired, deltaPath)
}

// armPreexisting wires the deep-verify diff's preexisting-issue reporting
// into opts and returns the printer to call after ClearProgress on success:
// defects the file already carried do not block a correct operation, but the
// operator must see them (they have their own remedy).
func armPreexisting(opts *matroska.Options, rep *rewriteReport) (printPreexisting func()) {
	opts.OnPreexisting = func(is matroska.Issue) { rep.Preexisting = append(rep.Preexisting, is) }
	return func() {
		for _, is := range rep.Preexisting {
			fmt.Printf("  preexisting issue (not from this operation): %s\n", is.Message)
		}
	}
}

// armRollbackDelta wires a --rollback-delta flag into opts: the delta file is
// created up front and the repair is made to FAIL if the delta cannot be
// written (a user asking for the file must not get a silent empty one).
// files are the command's own files, which the delta must not be.
// printSummary reports the written entry (call it after ClearProgress, on the
// success path); closeFn closes the delta file and must be called when the
// command is done writing.
func armRollbackDelta(opts *matroska.Options, written **rollbackDelta, path string, files ...string) (printSummary, closeFn func()) {
	guardOutput(path, files...) // the delta is created before the repair reads anything: never over one of its files
	for _, f := range files {
		// Nor where one of them is written before it is moved into place: readying that name would remove the delta.
		if outguard.SameFile(os.Stat, path, f+outfile.TempSuffix) {
			Fatal(fmt.Sprintf("%s is the file %s is written to before it is moved into place: write the rollback delta to another file", path, f))
		}
	}
	f, err := os.Create(path)
	if err != nil {
		FatalErr(err)
	}
	opts.RollbackSink = f
	opts.RollbackRequired = true
	opts.OnRollback = func(i matroska.RollbackInfo) { *written = &rollbackDelta{Path: path, Bytes: i.Bytes} }
	printSummary = func() {
		if *written != nil {
			fmt.Printf("  rollback delta: %s (%s) - restore with: mkvgo rollback <repaired> %s <restored>\n",
				path, FormatBytes((*written).Bytes), path)
		}
	}
	closed := false
	// A run that wrote no delta leaves none: an empty one refused the next run under this name, and restores nothing.
	onFatal = append(onFatal, func() {
		if closed {
			return
		}
		closed = true
		_ = f.Close()
		if *written == nil {
			_ = os.Remove(path)
		}
	})
	closeFn = func() {
		if closed {
			return
		}
		closed = true
		if err := f.Close(); err != nil {
			Fatal(fmt.Sprintf("close rollback delta %s: %v", path, err))
		}
		if *written == nil {
			_ = os.Remove(path)
		}
	}
	return printSummary, closeFn
}
