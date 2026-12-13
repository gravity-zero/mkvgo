package commands

import (
	"fmt"
	"math"
	"os"
	"strconv"
	"strings"

	"github.com/gravity-zero/mkvgo"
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
		OnDrop: dropLineOf(source),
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

	var mf muxFlags
	var rate float64
	fl := newFlags("mux")
	fl.String(&outPath, "-o")
	mf.bind(fl)
	fl.Func(func(v string) {
		r, ok := parseFrameRate(v)
		if !ok {
			FatalUsage(fmt.Sprintf("invalid --frame-rate %q: give frames per second, such as 25, 23.976 or 24000/1001", v))
		}
		rate = r
	}, "--frame-rate", "-frame-rate")
	described := map[string][]matroska.TrackInput{}
	for _, spec := range fl.Parse(args) {
		srcPath, id := muxSpec(spec)
		if _, ok := described[srcPath]; !ok {
			described[srcPath] = sourceTracks(srcPath)
		}
		inputs = append(inputs, muxInput(described[srcPath], srcPath, id))
	}
	if outPath == "" {
		FatalUsage("missing -o <out.mkv>")
	}
	if len(inputs) == 0 {
		FatalUsage("no track inputs specified")
	}
	var paths []string
	for _, in := range inputs {
		paths = append(paths, in.SourcePath)
	}
	guardOutput(outPath, paths...)

	for i := range inputs {
		inputs[i].FrameRate = rate // a source that states its frame rate keeps its own
	}
	opts, dropped := mf.options(inputPaths(inputs)...), 0
	tell := opts.MP4.OnDrop
	opts.MP4.OnDrop = func(d mp4.DroppedTrack) { dropped++; tell(d) } // --skip-unsupported: the count is of the tracks written
	err := mkvgo.Mux(cliCtx, matroska.MuxOptions{OutputPath: outPath, Tracks: inputs}, opts)
	ClearProgress()
	if err != nil {
		FatalErr(FlagWords(err))
	}
	fmt.Print(muxedLine(len(inputs)-dropped, outPath))
}

// muxSpec splits a mux input into its file and track ID: file:trackID, or a bare file for its only track (ID 0).
func muxSpec(spec string) (string, uint64) {
	if path, trackID, ok := splitTrackSpec(spec); ok {
		if id, err := strconv.ParseUint(trackID, 10, 64); err == nil {
			return path, id
		}
		if _, err := os.Stat(spec); err != nil {
			FatalUsage(fmt.Sprintf("invalid track ID %q in %q: give file:trackID, or a file that holds one track", trackID, spec))
		}
	}
	return spec, 0
}

// sourceTracks is what a container source says of its tracks, nil for a source that is none (a subtitle file, an
// elementary stream), whose one track the mux describes.
func sourceTracks(path string) []matroska.TrackInput {
	mo, err := mkvgo.MuxOptionsFrom(cliCtx, path)
	if err != nil {
		return nil
	}
	return mo.Tracks
}

// muxInput is the input for track id of path: the source's own language, name and default flag when it states them.
func muxInput(tracks []matroska.TrackInput, path string, id uint64) matroska.TrackInput {
	for _, t := range tracks {
		if t.TrackID == id || (id == 0 && len(tracks) == 1) {
			return matroska.TrackInput{SourcePath: path, TrackID: id, IsDefault: t.IsDefault}
		}
	}
	return matroska.TrackInput{SourcePath: path, TrackID: id, IsDefault: true}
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
		err = mp4.RemoveTrack(cliCtx, source, outPath, trackIDs, mp4Options(source))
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
	refuseMP4("reinterleave", source, "`mkvgo to-mp4` rewrites an MP4 with its media interleaved")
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
		err = mp4.AddTrack(cliCtx, base, outPath, input, mp4Options(base, input.SourcePath))
	} else {
		err = matroska.AddTrack(cliCtx, base, outPath, input, writeOptions())
	}
	ClearProgress()
	if err != nil {
		FatalErr(err)
	}
	fmt.Printf("added track %s:%d → %s\n", input.SourcePath, input.TrackID, outPath)
}

// muxFlags are the flags of a command that muxes: what an MP4 output does with a track it cannot carry, whether
// an ASS/SSA track goes as plain text into an MP4 or a WebM, and whether an MP4 written from blocks opens on its moov.
type muxFlags struct{ skip, flatten, faststart bool }

func (m *muxFlags) bind(fl *cliFlags) {
	fl.Bool(&m.skip, "--skip-unsupported", "-skip-unsupported")
	fl.Bool(&m.flatten, "--flatten-subs", "-flatten-subs")
	fl.Bool(&m.faststart, "--faststart", "-faststart")
}

// tellSkippedHead prints, on stderr, what a mux left out of a raw video source.
func tellSkippedHead(r matroska.DamagedRange) {
	ClearProgress()
	fmt.Fprintln(os.Stderr, skipNote(r))
}

// skipNote words a span of a raw video source left out: its head, or pictures past it that could not be timed.
func skipNote(r matroska.DamagedRange) string {
	if r.StartOffset > 0 {
		return fmt.Sprintf("note: a raw video source lacks pictures before byte %d: its %d bytes from there to the next keyframe, at byte %d, are left out, and the pictures after them are advanced by the duration that is missing", r.StartOffset, r.EndOffset-r.StartOffset, r.EndOffset)
	}
	return fmt.Sprintf("note: a raw video source does not open on a keyframe: its first %d bytes, ahead of the first keyframe, are left out", r.EndOffset-r.StartOffset)
}

// inputPaths are the sources of a mux's inputs.
func inputPaths(inputs []matroska.TrackInput) []string {
	var paths []string
	for _, in := range inputs {
		paths = append(paths, in.SourcePath)
	}
	return paths
}

func (m *muxFlags) options(srcs ...string) mkvgo.Options {
	mo := mp4Options(srcs...)
	mo.OnSkip = tellSkippedHead
	mo.FastStart = m.faststart
	wo := writeOptions()
	wo.OnSkip = tellSkippedHead
	return mkvgo.Options{Matroska: wo, MP4: mo, FlattenStyledSubs: m.flatten, SkipUnsupported: m.skip}
}

// muxedLine is what a mux of n tracks prints once written.
func muxedLine(n int, outPath string) string {
	word := "tracks"
	if n == 1 {
		word = "track"
	}
	return fmt.Sprintf("muxed %d %s → %s\n", n, word, outPath)
}

// parseFrameRate reads a --frame-rate value: a number of frames per second, or a fraction such as 24000/1001.
func parseFrameRate(v string) (float64, bool) {
	num, den, isFraction := strings.Cut(v, "/")
	r, err := strconv.ParseFloat(strings.TrimSpace(num), 64)
	if err == nil && isFraction {
		var d float64
		d, err = strconv.ParseFloat(strings.TrimSpace(den), 64)
		r /= d
	}
	return r, err == nil && r > 0 && !math.IsInf(r, 0)
}
