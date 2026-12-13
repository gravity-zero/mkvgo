package commands

import (
	"bytes"
	"encoding/json"
	"fmt"
	"image"
	"image/png"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/gravity-zero/mkvgo/internal/outguard"
	"github.com/gravity-zero/mkvgo/matroska"
	"github.com/gravity-zero/mkvgo/mkv/subtitle"
	"github.com/gravity-zero/mkvgo/mp4"
)

func CmdExtractAttachment(args []string) {
	if len(args) < 4 {
		FatalUsage("usage: mkvgo extract-attachment <file.mkv> <attachmentID> -o <outfile>")
	}

	var outPath string
	fl := newFlags("extract-attachment")
	fl.String(&outPath, "-o")
	source, ops := fl.ParseSource(args, "mkvgo extract-attachment <file.mkv> <attachmentID> -o <outfile>")
	if len(ops) != 1 {
		FatalUsage("usage: mkvgo extract-attachment <file.mkv> <attachmentID> -o <outfile>")
	}
	attID, err := strconv.ParseUint(ops[0], 10, 64)
	if err != nil {
		FatalUsage(fmt.Sprintf("invalid attachment ID %q", ops[0]))
	}
	if outPath == "" {
		FatalUsage("usage: mkvgo extract-attachment <file.mkv> <attachmentID> -o <outfile>")
	}
	guardOutput(outPath, source)

	err = matroska.ExtractAttachment(cliCtx, source, attID, outPath)
	if err != nil {
		FatalErr(err)
	}
	fmt.Printf("extracted attachment #%d → %s\n", attID, outPath)
}

func CmdExtractSubtitle(args []string) {
	usage := CmdUsage["extract-subtitle"]
	if len(args) < 3 {
		FatalUsage("usage: " + usage)
	}
	var outPath, format, indexPath string
	var trackID uint64
	var damageBytes int64

	fl := newFlags("extract-subtitle")
	fl.String(&outPath, "-o")
	fl.String(&indexPath, "-index")
	fl.Func(damageBytesFlag(&damageBytes), "--damage-bytes")
	fl.Func(func(v string) {
		id, err := strconv.ParseUint(v, 10, 64)
		if err != nil {
			FatalUsage(fmt.Sprintf("invalid track ID %q", v))
		}
		trackID = id
	}, "-t")
	fl.String(&format, "-format")
	source, _ := fl.ParseSource(args, usage)
	if isBitmapSubtitleFile(source) {
		extractBitmapSubtitleFile(source, outPath, format, indexPath, trackID, damageBytes, usage)
		return
	}
	if format == "" {
		format = "srt"
	}
	if outPath == "" || trackID == 0 {
		FatalUsage("usage: " + usage)
	}
	guardOutput(outPath, source, indexPath)
	opts := subtitleReadOptions(damageBytes)
	opts.SyncOutput = SyncOutput

	if indexPath != "" {
		if format != "vtt" && format != "pgs" && format != "png" {
			FatalUsage("-index applies to -format vtt, -format png and -format pgs only")
		}
		if isMP4Content(source) {
			Fatal("-index applies to MKV/WebM only: an MP4 already carries its own sample table")
		}
		n, err := extractFromIndex(source, trackID, format, indexPath, outPath, opts)
		if err != nil {
			FatalErr(err)
		}
		if format == "pgs" {
			fmt.Printf("extracted %d PGS cue(s) from subtitle track %d (from %s) → %s\n", n, trackID, indexPath, outPath)
			return
		}
		if format == "png" {
			fmt.Printf("extracted %d bitmap cue(s) from subtitle track %d (from %s) → %s\n", n, trackID, indexPath, outPath)
			return
		}
		fmt.Printf("extracted subtitle track %d (vtt, from %s) → %s\n", trackID, indexPath, outPath)
		return
	}

	var err error
	switch format {
	case "vtt":
		err = extractWebVTT(source, trackID, outPath, opts)
	case "pgs":
		if isMP4Content(source) {
			Fatal("PGS bitmap subtitles are a Matroska codec: -format pgs applies to MKV/WebM only")
		}
		var n int
		n, err = writePGSDir(outPath, []string{source}, func(fn func(matroska.PGSCue) error) error {
			return matroska.ForEachSubtitlePGS(cliCtx, source, trackID, fn, opts)
		})
		if err == nil {
			fmt.Printf("extracted %d PGS cue(s) from subtitle track %d → %s\n", n, trackID, outPath)
			return
		}
	case "png":
		if isMP4Content(source) {
			Fatal("bitmap subtitles are read from Matroska: -format png applies to MKV/WebM only")
		}
		var n int
		n, err = writePGSDir(outPath, []string{source}, func(fn func(matroska.BitmapCue) error) error {
			return matroska.ForEachSubtitleBitmap(cliCtx, source, trackID, fn, opts)
		})
		if err == nil {
			fmt.Printf("extracted %d bitmap cue(s) from subtitle track %d → %s\n", n, trackID, outPath)
			return
		}
	case "srt":
		if isMP4Content(source) {
			Fatal("MP4 subtitle extraction supports only -format vtt")
		}
		err = matroska.ExtractSubtitle(cliCtx, source, trackID, outPath, opts)
	case "ass", "ssa":
		if isMP4Content(source) {
			Fatal("MP4 subtitle extraction supports only -format vtt")
		}
		err = matroska.ExtractASS(cliCtx, source, trackID, outPath, opts)
	default:
		FatalUsage(fmt.Sprintf("unknown format %q (supported: srt, ass, vtt, png, pgs)", format))
	}
	if err != nil {
		FatalErr(err)
	}
	fmt.Printf("extracted subtitle track %d (%s) → %s\n", trackID, format, outPath)
}

// extractWebVTT writes subtitle track trackID of source (MKV/WebM or MP4) to
// outPath as WebVTT.
func extractWebVTT(source string, trackID uint64, outPath string, opts matroska.Options) error {
	return writeFileFrom(outPath, func(out io.Writer) error {
		if isMP4Content(source) {
			return mp4.ExtractSubtitleWebVTT(cliCtx, source, trackID, out)
		}
		return matroska.ExtractSubtitleWebVTT(cliCtx, source, trackID, out, opts)
	})
}

// extractFromIndex serves one track from an index file written by
// CmdSubtitleIndex, instead of walking the source. It returns the number of PGS
// cues written, which is 0 (and meaningless) for the text formats.
func extractFromIndex(source string, trackID uint64, format, indexPath, outPath string, opts matroska.Options) (int, error) {
	blob, err := os.ReadFile(indexPath)
	if err != nil {
		return 0, err
	}
	var ix matroska.SubtitleIndex
	if err := ix.UnmarshalBinary(blob); err != nil {
		return 0, err
	}
	if format == "pgs" {
		return writePGSDir(outPath, []string{source, indexPath}, func(fn func(matroska.PGSCue) error) error {
			return matroska.ForEachSubtitlePGSFrom(cliCtx, source, trackID, &ix, fn, opts)
		})
	}
	if format == "png" {
		return writePGSDir(outPath, []string{source, indexPath}, func(fn func(matroska.BitmapCue) error) error {
			return matroska.ForEachSubtitleBitmapFrom(cliCtx, source, trackID, &ix, fn, opts)
		})
	}
	return 0, writeFileFrom(outPath, func(out io.Writer) error {
		return matroska.ExtractSubtitleWebVTTFrom(cliCtx, source, trackID, &ix, out, opts)
	})
}

// pgsCueManifest is one line of the manifest written beside the pictures. The
// CLI writes an on-disk form of PGSCue and stops there: turning bitmaps into
// something a player renders (a sprite sheet, an OCR pass) is a packaging
// decision that belongs to the consumer, not to an extractor.
type pgsCueManifest struct {
	Index   int    `json:"index"`
	StartMs int64  `json:"start_ms"`
	EndMs   int64  `json:"end_ms"`
	X       int    `json:"x"`
	Y       int    `json:"y"`
	ScreenW int    `json:"screen_w"`
	ScreenH int    `json:"screen_h"`
	Forced  bool   `json:"forced,omitempty"`
	File    string `json:"file"`
}

// isBitmapSubtitleFile reports a subtitle file that sits beside a video: a PGS .sup, a VobSub .idx or .sub.
func isBitmapSubtitleFile(path string) bool {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".sup", ".idx", ".sub":
		return true
	}
	return false
}

// bitmapFilePair are the files a subtitle file beside the video is read from: itself, and for a VobSub the other
// file of its .idx/.sub pair, in small letters or in capitals as it is named.
func bitmapFilePair(path string) []string {
	ext := filepath.Ext(path)
	base := strings.TrimSuffix(path, ext)
	switch strings.ToLower(ext) {
	case ".idx", ".sub":
		if ext == strings.ToUpper(ext) {
			return []string{base + ".IDX", base + ".SUB"}
		}
		return []string{base + ".idx", base + ".sub"}
	}
	return []string{path}
}

// extractBitmapSubtitleFile writes the cues of a .sup or a .idx/.sub pair as PNGs and a manifest. -t picks the
// language of a .idx by its position in it, from 1; a .sup holds one.
func extractBitmapSubtitleFile(source, outPath, format, indexPath string, stream uint64, damageBytes int64, usage string) {
	if outPath == "" {
		FatalUsage("usage: " + usage)
	}
	pgsOfSup := format == "pgs" && strings.EqualFold(filepath.Ext(source), ".sup")
	if format != "" && format != "png" && !pgsOfSup {
		FatalUsage(fmt.Sprintf("%s holds bitmap subtitles: -format png writes them, -format %s does not apply", filepath.Base(source), format))
	}
	if indexPath != "" {
		FatalUsage("-index applies to a subtitle track of an MKV/WebM, not to a subtitle file beside the video")
	}
	if stream == 0 {
		stream = 1
	}
	guardOutput(outPath, source)
	opts := subtitleReadOptions(damageBytes)
	opts.SyncOutput = SyncOutput
	n, err := writePGSDir(outPath, bitmapFilePair(source), func(fn func(matroska.BitmapCue) error) error {
		return matroska.ForEachSubtitleBitmapFile(cliCtx, source, int(stream-1), fn, opts)
	})
	if err != nil {
		FatalErr(err)
	}
	fmt.Printf("extracted %d bitmap cue(s) from %s (stream %d) → %s\n", n, source, stream, outPath)
}

// writePGSDir writes one PNG per cue into outDir plus a cues.json manifest. It
// drives the streaming extractor, so a two-hour track costs one picture of
// memory rather than the whole track's worth.
func writePGSDir(outDir string, reads []string, each func(func(matroska.PGSCue) error) error) (int, error) {
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		return 0, err
	}
	// A file already under a name written here that is one of the files read, under another name (a link), is
	// refused: writing it would write the file being read.
	write := func(name string, data []byte) error {
		path := filepath.Join(outDir, name)
		for _, in := range reads {
			if outguard.SameFile(os.Stat, path, in) {
				return fmt.Errorf("%s is %s under another name: remove it, or extract into another directory", path, in)
			}
		}
		return os.WriteFile(path, data, 0o644)
	}
	var manifest []pgsCueManifest
	n := 0
	// A picture shown again (the same object composed anew, a few bytes of stream each time) is encoded once.
	var last *image.NRGBA
	var encoded bytes.Buffer
	err := each(func(c matroska.PGSCue) error {
		name := fmt.Sprintf("%05d.png", n)
		if c.Image != last || c.Image == nil {
			// A PGS cue holds at most 256 colours, so truecolour spends four bytes
			// a pixel to say what one can - about a third more on disk for output
			// a consumer will cache. Fall back to the picture as decoded if it
			// somehow does not fit a palette.
			var img image.Image = c.Image
			if p := subtitle.Paletted(c.Image); p != nil {
				img = p
			}
			encoded.Reset()
			if err := png.Encode(&encoded, img); err != nil {
				return err
			}
			last = c.Image
		}
		if err := write(name, encoded.Bytes()); err != nil {
			return err
		}
		manifest = append(manifest, pgsCueManifest{
			Index: n, StartMs: c.StartMs, EndMs: c.EndMs, X: c.X, Y: c.Y,
			ScreenW: c.ScreenW, ScreenH: c.ScreenH, Forced: c.Forced, File: name,
		})
		n++
		return nil
	})
	if err != nil {
		return n, err
	}
	blob, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		return n, err
	}
	return n, write("cues.json", append(blob, '\n'))
}

// CmdSubtitleIndex builds the subtitle block index of an MKV/WebM and writes it
// out. Matroska's Cues index the video track only, so without this every
// subtitle extraction re-walks the whole file; with it, extraction seeks.
func CmdSubtitleIndex(args []string) {
	usage := CmdUsage["subtitle-index"]
	if len(args) < 3 {
		FatalUsage("usage: " + usage)
	}
	var outPath string
	var trackIDs []uint64
	var damageBytes int64
	fromCues := false
	fl := newFlags("subtitle-index")
	fl.Bool(&fromCues, "-from-cues")
	fl.Func(damageBytesFlag(&damageBytes), "--damage-bytes")
	fl.String(&outPath, "-o")
	fl.Func(func(v string) {
		for _, part := range strings.Split(v, ",") {
			id, err := strconv.ParseUint(strings.TrimSpace(part), 10, 64)
			if err != nil {
				FatalUsage(fmt.Sprintf("invalid track ID %q", part))
			}
			trackIDs = append(trackIDs, id)
		}
	}, "-t")
	source, _ := fl.ParseSource(args, usage)
	if outPath == "" {
		FatalUsage("usage: " + usage)
	}
	guardOutput(outPath, source)

	ix, err := buildSubtitleIndex(source, trackIDs, fromCues, subtitleReadOptions(damageBytes))
	if err != nil {
		FatalErr(err)
	}
	blob, err := ix.MarshalBinary()
	if err != nil {
		FatalErr(err)
	}
	if err := os.WriteFile(outPath, blob, 0o644); err != nil {
		FatalErr(err)
	}
	total := 0
	for _, id := range ix.Tracks() {
		total += ix.Blocks(id)
	}
	fmt.Printf("indexed %d blocks over %d subtitle track(s) → %s (%d bytes)\n",
		total, len(ix.Tracks()), outPath, len(blob))
}

// buildSubtitleIndex walks the source, or with fromCues derives the index from
// its Cues alone: the walk is never run then.
func buildSubtitleIndex(source string, trackIDs []uint64, fromCues bool, opts ...matroska.Options) (*matroska.SubtitleIndex, error) {
	if fromCues {
		return subtitleIndexFromCues(source, trackIDs, opts...)
	}
	return matroska.BuildSubtitleIndex(cliCtx, source, trackIDs, opts...)
}

// subtitleIndexFromCues derives the index from the Cues and refuses when a track's completeness cannot be verified.
func subtitleIndexFromCues(source string, trackIDs []uint64, opts ...matroska.Options) (*matroska.SubtitleIndex, error) {
	ctx := cliCtx
	ix, verified, err := matroska.SubtitleIndexFromCues(ctx, source, trackIDs, opts...)
	if err != nil {
		return nil, err
	}
	var unverified []string
	for _, id := range ix.Tracks() {
		if !verified[id] {
			unverified = append(unverified, strconv.FormatUint(id, 10))
		}
	}
	if len(ix.Tracks()) == 0 {
		return nil, fmt.Errorf("the Cues index no subtitle block: build the index without -from-cues")
	}
	if len(unverified) > 0 {
		return nil, fmt.Errorf("the Cues of track(s) %s cannot be verified complete (no trusted NUMBER_OF_FRAMES statistic, or another count): build the index without -from-cues", strings.Join(unverified, ","))
	}
	if err := ix.Resolve(ctx, source, opts...); err != nil {
		return nil, err
	}
	return ix, nil
}

// subtitleReadOptions bounds the damaged region a subtitle read passes over and names each one on stderr.
func subtitleReadOptions(damageBytes int64) matroska.Options {
	return matroska.Options{DamageBytes: damageBytes, OnSkip: func(r matroska.DamagedRange) {
		noteDamage()
		if r.Err != nil && r.StartOffset < 0 { // a unit of a file beside the video: no byte range there
			fmt.Fprintf(os.Stderr, "lost the subtitle at %d ms, which does not decode: %v\n", r.ApproxStartMs, r.Err)
			return
		}
		if r.Err != nil { // a block that was read: its time and what its decoder said
			fmt.Fprintf(os.Stderr, "lost the subtitle block at %d ms (bytes %d to %d), which does not decode: %v\n",
				r.ApproxStartMs, r.StartOffset, r.EndOffset, r.Err)
			return
		}
		fmt.Fprintf(os.Stderr, "skipped a damaged region at bytes %d to %d (about %d to %d ms): the subtitles in it are lost\n",
			r.StartOffset, r.EndOffset, r.ApproxStartMs, r.ApproxEndMs)
	}}
}
