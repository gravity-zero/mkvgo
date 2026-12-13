package commands

import (
	"fmt"
	"strings"

	"github.com/gravity-zero/mkvgo/matroska"
	"github.com/gravity-zero/mkvgo/mp4"
)

// CmdHash stores each track's content SHA-256 as a CONTENT_SHA256 tag, making
// the file self-verifying (`mkvgo verify`). Without -o the tags are written
// in place.
func CmdHash(args []string) {
	requireLocal("hash", args...)
	var outPath string
	var rest []string
	fl := newFlags("hash")
	fl.String(&outPath, "-o")
	rest = fl.Parse(args)
	if len(rest) < 1 {
		FatalUsage("usage: " + CmdUsage["hash"])
	}
	source := rest[0]
	// The content routes, as in diagnose: an MP4 named .mkv gets the MP4 answer, a TS named .mp4 the MPEG-TS refusal.
	if isMP4Content(source) {
		Fatal("mkvgo hashes an MP4 when it writes one, not in place: remux it hashed with mkvgo to-mp4 --hash <in.mkv> <out.mp4>; an edit, split, join or mux of a hashed MP4 stays hashed")
	}
	GuardOverwrite(outPath) // "" (in-place) passes through
	refuseStaleHashes(source)

	err := matroska.WriteContentHashes(cliCtx, source, outPath,
		matroska.Options{Progress: NewProgressBar()})
	ClearProgress()
	if err != nil {
		FatalErr(err)
	}
	if outPath == "" {
		outPath = source
	}
	fmt.Printf("content hashes stored → %s (check them anytime with `mkvgo verify`)\n", outPath)
}

// refuseStaleHashes ends the command on a file whose content no longer matches the hashes it carries: hashing it
// again would vouch for whatever changed it. -f hashes it as it is; a file never hashed passes.
func refuseStaleHashes(source string) {
	if Force {
		return
	}
	c, err := matroska.Open(cliCtx, source, matroska.WithoutAttachmentData())
	if err != nil {
		return // the hash itself reports what it cannot read
	}
	hashed := false
	for _, tag := range c.Tags {
		for _, st := range tag.SimpleTags {
			hashed = hashed || (st.Name == "CONTENT_SHA256" && st.Value != "")
		}
	}
	if !hashed {
		return
	}
	mismatches, err := matroska.VerifyContentHashes(cliCtx, source, matroska.Options{Progress: NewProgressBar()})
	ClearProgress()
	if err != nil || len(mismatches) == 0 {
		return
	}
	lines := make([]string, len(mismatches))
	for i, m := range mismatches {
		lines[i] = m.String()
	}
	Fatal(fmt.Sprintf("%s no longer matches the hashes it carries, so it changed since it was hashed:\n%s\nhashing it again would vouch for that content: restore the file, or pass -f to hash it as it is", source, strings.Join(lines, "\n")))
}

// CmdVerify recomputes the per-track content hashes and compares them with the
// stored hashes (MKV: CONTENT_SHA256 tags; MP4: the freeform atoms written by
// `to-mp4 --hash`). Exits 1 on any mismatch (bit rot, truncation, transfer
// corruption) - scriptable like validate.
func CmdVerify(args []string) {
	requireLocal("verify", args...)
	newFlags("CmdVerify").Parse(args)
	if len(args) < 1 {
		FatalUsage("usage: " + CmdUsage["verify"])
	}
	path := args[0]

	report := func(n int, print func()) {
		if JsonOutput || n > 0 {
			print()
		} else {
			fmt.Printf("%s: content OK\n", path)
		}
		if n > 0 {
			osExit(1)
		}
	}

	if isMP4Content(path) {
		mismatches, err := mp4.VerifyContentHashes(cliCtx, path,
			mp4.Options{Progress: NewProgressBar()})
		ClearProgress()
		if err != nil {
			FatalErr(err)
		}
		report(len(mismatches), func() {
			if JsonOutput {
				PrintJSON(mismatches)
				return
			}
			for _, m := range mismatches {
				fmt.Println(m)
			}
		})
		return
	}

	mismatches, err := matroska.VerifyContentHashes(cliCtx, path,
		matroska.Options{Progress: NewProgressBar()})
	ClearProgress()
	if err != nil {
		FatalErr(err)
	}
	report(len(mismatches), func() {
		if JsonOutput {
			PrintJSON(mismatches)
			return
		}
		for _, m := range mismatches {
			fmt.Println(m)
		}
	})
}
