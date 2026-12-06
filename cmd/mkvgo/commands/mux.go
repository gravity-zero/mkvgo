package commands

import (
	"fmt"
	"strconv"

	"github.com/gravity-zero/mkvgo/matroska"
	"github.com/gravity-zero/mkvgo/mp4"
)

func CmdDemux(args []string) {
	if len(args) < 3 {
		FatalUsage("usage: " + CmdUsage["demux"])
	}
	var outDir string
	var trackIDs []uint64
	var raw, skip bool

	fl := newFlags("demux")
	fl.String(&outDir, "-o")
	fl.Bool(&raw, "--raw")
	fl.Bool(&skip, "--skip-unsupported", "-skip-unsupported")
	fl.Func(func(v string) { trackIDs = ParseTrackIDs(v) }, "-t")
	source, _ := fl.ParseSource(args, CmdUsage["demux"])
	if outDir == "" {
		FatalUsage("missing -o <dir>")
	}

	err := matroska.Demux(cliCtx, matroska.DemuxOptions{
		SourcePath: source, OutputDir: outDir, TrackIDs: trackIDs, NoOverwrite: !Force, Raw: raw, SkipUnsupported: skip, Strict: Strict,
		OnDrop: dropLine,
	}, writeOptions())
	ClearProgress()
	if err != nil {
		FatalErr(FlagWords(err))
	}
	tellResynced(source)
	fmt.Printf("demuxed %s → %s\n", source, outDir)
}

func CmdMux(args []string) {
	if len(args) < 3 {
		FatalUsage("usage: " + CmdUsage["mux"])
	}
	var outPath string
	var inputs []matroska.TrackInput

	fl := newFlags("mux")
	fl.String(&outPath, "-o")
	for _, spec := range fl.Parse(args) {
		srcPath, trackID, ok := splitTrackSpec(spec)
		if !ok {
			FatalUsage(fmt.Sprintf("invalid track spec %q, expected file:trackID", spec))
		}
		id, err := strconv.ParseUint(trackID, 10, 64)
		if err != nil {
			FatalUsage(fmt.Sprintf("invalid track ID %q: %v", trackID, err))
		}
		inputs = append(inputs, matroska.TrackInput{
			SourcePath: srcPath, TrackID: id, IsDefault: true,
		})
	}
	if outPath == "" {
		FatalUsage("missing -o <out.mkv>")
	}
	if len(inputs) == 0 {
		FatalUsage("no track inputs specified")
	}
	GuardOverwrite(outPath)

	var paths []string
	for _, in := range inputs {
		paths = append(paths, in.SourcePath)
	}
	mo := matroska.MuxOptions{OutputPath: outPath, Tracks: inputs}
	var err error
	if allMP4(outPath, paths...) {
		err = mp4.Mux(cliCtx, mo, mp4Options())
	} else {
		err = matroska.Mux(cliCtx, mo, writeOptions())
	}
	ClearProgress()
	if err != nil {
		FatalErr(err)
	}
	fmt.Printf("muxed %d tracks → %s\n", len(inputs), outPath)
}

func CmdRemoveTrack(args []string) {
	if len(args) < 5 {
		FatalUsage("usage: " + CmdUsage["remove-track"])
	}
	var outPath string
	var trackIDs []uint64

	fl := newFlags("remove-track")
	fl.String(&outPath, "-o")
	fl.Func(func(v string) { trackIDs = ParseTrackIDs(v) }, "-t")
	source, _ := fl.ParseSource(args, CmdUsage["remove-track"])
	if outPath == "" || len(trackIDs) == 0 {
		FatalUsage("usage: " + CmdUsage["remove-track"])
	}
	GuardOverwrite(outPath)

	guardDistinct(outPath, source)
	var err error
	if isMP4Content(source) {
		guardMP4Output(outPath)
		err = mp4.RemoveTrack(cliCtx, source, outPath, trackIDs, mp4Options())
	} else {
		err = matroska.RemoveTrack(cliCtx, source, outPath, trackIDs, writeOptions())
	}
	ClearProgress()
	if err != nil {
		FatalErr(err)
	}
	tellResynced(source)
	fmt.Printf("removed tracks %v → %s\n", trackIDs, outPath)
}

// CmdReinterleave rewrites a Matroska file with its blocks in the order of time across the tracks.
func CmdReinterleave(args []string) {
	var outPath string
	fl := newFlags("reinterleave")
	fl.String(&outPath, "-o")
	source, _ := fl.ParseSource(args, CmdUsage["reinterleave"])
	if outPath == "" {
		FatalUsage("usage: " + CmdUsage["reinterleave"])
	}
	GuardOverwrite(outPath)
	guardDistinct(outPath, source)
	err := matroska.Reinterleave(cliCtx, source, outPath, writeOptions())
	ClearProgress()
	if err != nil {
		FatalErr(err)
	}
	fmt.Printf("reinterleaved → %s\n", outPath)
}

func CmdAddTrack(args []string) {
	if len(args) < 4 {
		FatalUsage("usage: " + CmdUsage["add-track"])
	}
	var outPath string
	var input matroska.TrackInput

	fl := newFlags("add-track")
	fl.String(&outPath, "-o")
	fl.Func(func(v string) { input.Language = v }, "-lang")
	fl.Func(func(v string) { input.Name = v }, "-name")
	base, ops := fl.ParseSource(args, CmdUsage["add-track"])
	for _, op := range ops {
		if srcPath, trackID, ok := splitTrackSpec(op); ok {
			id, err := strconv.ParseUint(trackID, 10, 64)
			if err != nil {
				FatalUsage(fmt.Sprintf("invalid track ID %q", trackID))
			}
			input.SourcePath = srcPath
			input.TrackID = id
		}
	}
	if outPath == "" || input.SourcePath == "" {
		FatalUsage("usage: " + CmdUsage["add-track"])
	}
	guardOutput(outPath, base, input.SourcePath)

	var err error
	if allMP4(outPath, base, input.SourcePath) {
		err = mp4.AddTrack(cliCtx, base, outPath, input, mp4Options())
	} else {
		err = matroska.AddTrack(cliCtx, base, outPath, input, writeOptions())
	}
	ClearProgress()
	if err != nil {
		FatalErr(err)
	}
	fmt.Printf("added track %s:%d → %s\n", input.SourcePath, input.TrackID, outPath)
}
