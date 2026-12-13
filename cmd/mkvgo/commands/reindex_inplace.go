package commands

import (
	"fmt"

	"github.com/gravity-zero/mkvgo/matroska"
)

const reindexInPlaceUsage = "usage: mkvgo reindex-inplace <file.mkv> [--deep-verify] [--rollback] [--strict] [--rollback-delta <file>]"

// CmdReindexInPlace rebuilds the Cues index by patching the file directly
// (crash-safe in-file journal, automatic rollback on any failed check).
// --rollback only restores a file left mid-operation by a crash.
// --rollback-delta persists the journal as an inverse delta so the repair
// stays reversible after it commits (see the rollback command).
func CmdReindexInPlace(args []string) {
	var deepVerify, rollback, strict bool
	var deltaPath string
	var rest []string
	fl := newFlags("reindex-inplace")
	fl.Bool(&deepVerify, "--deep-verify")
	fl.Bool(&strict, "--strict")
	fl.Bool(&rollback, "--rollback")
	fl.String(&deltaPath, "--rollback-delta")
	fl.Missing("--rollback-delta", "--rollback-delta needs a file path")
	rest = fl.Parse(args)
	strict = strict || Strict
	if len(rest) != 1 {
		FatalUsage(reindexInPlaceUsage)
	}
	path := rest[0]

	if rollback {
		if deepVerify || deltaPath != "" {
			FatalUsage("--rollback only restores an interrupted run; it does not reindex, so --deep-verify and --rollback-delta do not apply")
		}
		recovered, err := matroska.RecoverInPlace(cliCtx, path)
		if err != nil {
			FatalErr(err)
		}
		if recovered {
			fmt.Printf("rolled back interrupted in-place reindex of %s (original bytes restored)\n", path)
		} else {
			fmt.Printf("%s carries no journal, nothing to roll back\n", path)
		}
		return
	}

	opts := matroska.Options{Progress: NewProgressBar(), DeepVerify: deepVerify, StrictVerify: strict}
	rep := rewriteReport{Source: path, Output: path}
	printPreexisting := armPreexisting(&opts, &rep)
	printDelta := func() {}
	if deltaPath != "" {
		var closeDelta func()
		printDelta, closeDelta = armRollbackDelta(&opts, &rep.RollbackDelta, deltaPath, rest...)
		defer closeDelta()
	}
	err := matroska.ReindexInPlace(cliCtx, path, opts)
	ClearProgress()
	if err != nil {
		FatalErr(err)
	}
	if JsonOutput {
		PrintJSON(rep)
		return
	}
	fmt.Printf("reindexed %s in place (index patched, clusters untouched)\n", path)
	printPreexisting()
	printDelta()
}
