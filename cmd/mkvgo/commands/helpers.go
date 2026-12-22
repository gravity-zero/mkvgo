package commands

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/gravity-zero/mkvgo/internal/jsonfill"
	"io"
	"math"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gravity-zero/mkvgo/httpfs"
	"github.com/gravity-zero/mkvgo/internal/sniff"
	"github.com/gravity-zero/mkvgo/matroska"
	"github.com/gravity-zero/mkvgo/mkv"
	"github.com/gravity-zero/mkvgo/mp4"
	"github.com/gravity-zero/mkvgo/s3fs"
)

var JsonOutput bool

// InBand is the global -in-band flag: the inspection commands complete a video
// track's description from its first sample where the header leaves it short
// (reader.WithInBandColourFallback / mp4.Options.InBandColour).
var InBand bool

// FrameRateReads is the global -fps-reads flag: the frame-rate estimate of a
// track without DefaultDuration may read the block headers it needs
// (reader.WithFrameRateReads).
var FrameRateReads bool

// Force is the global -f/--force flag: allow overwriting an existing output
// file. Without it, commands that write a new file refuse to clobber one.
var Force bool

// Strict (--strict) fails an operation by name on any track it would leave out (mp4.Options.Strict,
// DemuxOptions.Strict), where the default drops it with a dropped track line. TakeGlobalFlags takes it out of the
// arguments, so validate, reindex, reindex-inplace and retime, which give it their own meaning, read it here.
var Strict bool

// SyncOutput is the global --sync flag: a command writing a new Matroska file
// flushes it to disk before renaming it into place (Options.SyncOutput).
var SyncOutput bool

// ExitDamaged is the global --exit-damaged flag: a command that acted on an incomplete or damaged source, and
// said on stderr what it passed over, exits 3 instead of 0.
var ExitDamaged bool

// sawDamage records that the command passed over damage or a missing tail.
var sawDamage bool

func noteDamage() { sawDamage = true }

// tellResynced warns that the Matroska source at path was read past undecodable bytes between its elements: the
// command's result holds the media, the source stays a file a reader that does not resynchronize stops on. It
// counts for --exit-damaged. Nothing for an MP4, a URL or stdin.
func tellResynced(path string) {
	if path == "-" || isRemoteURL(path) || isMP4Content(path) {
		return
	}
	c, err := matroska.Open(cliCtx, path, matroska.WithoutAttachmentData())
	if err != nil || c.ResyncedBytes == 0 {
		return
	}
	ClearProgress()
	fmt.Fprintf(os.Stderr, "warning: %s holds %d undecodable byte(s) between its elements, passed over to read it: the result holds its media; `mkvgo reindex --resync` rewrites the source without them\n", path, c.ResyncedBytes)
	noteDamage()
}

// DamagedStatus is the exit status of a command that returned: 3 under --exit-damaged when it passed over damage
// or a missing tail, 0 otherwise.
func DamagedStatus() int {
	if ExitDamaged && sawDamage {
		return 3
	}
	return 0
}

// writeOptions are the options of a command that writes a new Matroska file.
func writeOptions() matroska.Options {
	return matroska.Options{Progress: NewProgressBar(), SyncOutput: SyncOutput}
}

// GuardOverwrite refuses to overwrite an existing output file unless the
// global -f/--force flag is set, so a typo cannot silently destroy a file.
func GuardOverwrite(path string) {
	if Force || path == "" || path == "-" {
		return
	}
	if _, err := os.Stat(path); err == nil {
		Fatal(fmt.Sprintf("%s already exists (use -f/--force to overwrite)", path))
	}
}

const (
	progressThrottle = 100 * time.Millisecond
	barWidth         = 30
)

var CmdUsage = map[string]string{
	"info":               "mkvgo info [-json] <file.mkv|.mp4|->",
	"tracks":             "mkvgo tracks [-json] <file.mkv|.mp4|->",
	"chapters":           "mkvgo chapters [-json] <file.mkv|.mp4|->",
	"attachments":        "mkvgo attachments [-json] <file.mkv|.mp4|->",
	"tags":               "mkvgo tags [-json] <file.mkv|.mp4|->",
	"probe":              "mkvgo probe [-json] [-in-band] [-fps-reads] <file.mkv|.mp4|-> (full head-only metadata; -json adds every derived field: aspect ratios, colour names, hdr_format, resolved_language, effective_sample_rate; -in-band reads one sample to complete colour / HDR10 static metadata the header left out)",
	"keyframes":          "mkvgo keyframes [-json] [-walk] <file.mkv|.mp4>",
	"to-vtt":             "mkvgo to-vtt <subtitle.srt|.ass|.vtt> -o <out.vtt>",
	"validate":           "mkvgo validate [-json] [-strict] <file.mkv> (exit 1 on errors; -strict: warnings fail too)",
	"hash":               "mkvgo hash <file.mkv> [-o <out.mkv>] (stores per-track CONTENT_SHA256 tags; in-place without -o)",
	"verify":             "mkvgo verify [-json] <file.mkv|.mp4> (recompute content hashes, exit 1 on mismatch)",
	"compare":            "mkvgo compare [-json] [-blocks] <a.mkv|.mp4> <b.mkv|.mp4> [part2.mkv ...] (-blocks: per-track content hashes, MKV/WebM only; several files on the right = compare against their concatenation)",
	"demux":              "mkvgo demux <file.mkv|.mp4> -o <dir> [-t trackID,... (default: all tracks)] [--raw] [--skip-unsupported] [--strict]",
	"mux":                "mkvgo mux [--frame-rate <fps>] [--skip-unsupported] [--flatten-subs] [--faststart] -o <out.mkv|.webm|.mp4> <file[:trackID]> [<file[:trackID]> ...] (the output's name picks the container; a bare file gives its only track)",
	"merge":              "mkvgo merge -o <out.mkv|.mp4> <file1> [<file2> ...] (all MKV/WebM or all MP4/MOV)",
	"merge-subtitle":     "mkvgo merge-subtitle <file.mkv|.mp4> -o <out> <subtitle> [-format srt|ass (default: from extension; MP4: srt only)] [-lang code (default: und)] [-name text]",
	"reinterleave":       "mkvgo reinterleave <file.mkv> -o <out.mkv>",
	"remove-track":       "mkvgo remove-track <file.mkv|.mp4> -o <out> -t <trackID,...>",
	"add-track":          "mkvgo add-track <file.mkv|.mp4> -o <out> <source:trackID> [-lang code] [-name text]",
	"edit":               "mkvgo edit [--skip-unsupported] [--flatten-subs] [--faststart] <file.mkv|.mp4> -o <out> '<json>' (or - for stdin)",
	"edit-title":         "mkvgo edit-title <file.mkv|.mp4> -o <out> <title>",
	"edit-track":         "mkvgo edit-track <file.mkv|.mp4> -o <out> -t <id> [-lang x] [-name x] [-default|-no-default] [-forced|-no-forced]",
	"edit-inplace":       "mkvgo edit-inplace <file.mkv|.mp4> '<json>' (instant, no rewrite; DESTRUCTIVE: modifies the file itself)",
	"extract-attachment": "mkvgo extract-attachment <file.mkv> <attachmentID> -o <outfile>",
	"add-attachment":     "mkvgo add-attachment <file.mkv> -o <out.mkv> <attachment file> [-name text] [-mime type (default: sniffed)]",
	"set-chapters":       "mkvgo set-chapters <file.mkv|.mp4> -o <out> <chapters.txt> (OGM format: CHAPTER01=00:00:00.000 / CHAPTER01NAME=Intro)",
	"extract-chapters":   "mkvgo extract-chapters <file.mkv|.mp4> [-o <chapters.txt>] (OGM format, stdout by default)",
	"remove-attachment":  "mkvgo remove-attachment <file.mkv> -o <out.mkv> <attachmentID|name>",
	"extract-subtitle":   "mkvgo extract-subtitle <file.mkv|.mp4|.sup|.idx|.sub> -t <trackID> -o <out> [-format srt|ass|vtt|png|pgs (default: srt; png writes a bitmap track - PGS, VobSub, DVB - as a directory of PNGs + cues.json, pgs the same for a PGS track only; a .sup or a .idx/.sub pair beside the video is read as png, -t picking a .idx's language from 1)] [-index <index.mkvsix> (vtt/png/pgs, MKV only)] [--damage-bytes n (MKV: pass over a damaged region within n bytes, its cues lost; default 64 MiB)]",
	"subtitle-index":     "mkvgo subtitle-index <file.mkv> -o <index.mkvsix> [-t 4,5 (default: every subtitle track)] [-from-cues] [--damage-bytes n]",
	"split":              "mkvgo split <file.mkv|.mp4> -o <dir> [-chapters | -range 0-5:00,5:00-0 | -every 6:00] [-pattern part_%03d.mkv|.mp4 ({title} = chapter title)]",
	"join":               "mkvgo join -o <out.mkv|.mp4> <file1> <file2> ... (all MKV/WebM or all MP4/MOV)",
	"reindex":            "mkvgo reindex <input.mkv> [output.mkv] [--deep-verify] [--replace] [--keep-backup] [--resync] [--clean-cut] [--strict] [--rollback-delta <file>] (rebuild the seek index; --resync repairs corrupted regions surgically)",
	"reindex-inplace":    "mkvgo reindex-inplace <file.mkv> [--deep-verify] [--rollback] [--strict] [--rollback-delta <file>] (rebuild the seek index by patching the file itself, crash-safe journal)",
	"salvage":            "mkvgo salvage <in.mkv> <out.mkv> [--json] [--clean-cut] [--rollback-delta <file>] | mkvgo salvage <in.mkv> --dry-run [--json] [--clean-cut] (best-effort recovery copy of a damaged file; --dry-run maps the damage)",
	"rollback":           "mkvgo rollback <repaired.mkv> <delta.rbd> <restored.mkv> (reconstruct the pre-repair original from its --rollback-delta entry)",
	"retime":             "mkvgo retime <file.mkv|.mp4> --shift <track>=<ms> [--shift ...] [--in-place | --replace] [--keep-backup] [--deep-verify] [--strict] [--rollback-delta <file>] (cancel a constant A/V desync; MP4 = moov edit list only, mode flags do not apply)",
	"track-ends":         "mkvgo track-ends <file.mkv> [-json] (where each track's content really ends: statistics tags when they describe the file, else a bounded header-only tail walk; picture end and audio shortfall)",
	"cue-health":         "mkvgo cue-health <file.mkv> [-json] [-probe] (head-only seek-index triage: which tracks the cues reference; -probe looks inside each hole; exit 1 when unhealthy)",
	"diagnose":           "mkvgo diagnose <file.mkv|.mp4> [--deep-verify] [-json] (one-call triage with a remedy per finding; MKV: index health + audio delay + size coherence; MP4: box layout + edit-list delays; exit 1 on findings)",
	"serve":              "mkvgo serve <file.mkv|.mp4|url> [-addr 127.0.0.1:8478] [--strict] [--direct | --auto [-target mse-generic]] [--window-cache <MiB>|off] [--window-bytes <MiB>|off] [--max-walks N] [--max-in-flight N] [--max-waiting N] [--memory-limit <MiB>] [--measure-bandwidth] [--buffered] [--cors] [--signed-offsets] [--source-access auto|local|network] (serve one file's on-demand HLS plan over HTTP, or the raw file for a direct-play client)",
	"serve-growing":      "mkvgo serve-growing <file.mkv> [-addr 127.0.0.1:8478] [-segment 6] [--cors] [--signed-offsets] [--max-in-flight 64] [--max-waiting 1024] [--memory-limit <MiB>] (play while downloading: serve a still-growing file as HLS, EVENT playlist until it finishes)",
	"to-mp4":             "mkvgo to-mp4 [--faststart] [--skip-unsupported] [--strict] [--flatten-subs] [--webvtt-native] [--mp3-container-delay] [--hash] [--dolby-vision 8.1|base] <input.mkv|.mp4> <output.mp4> (an MP4/MOV input is rewritten fast start, sample for sample)",
	"from-mp4":           "mkvgo from-mp4 [--skip-unsupported] [--strict] [--mp3-container-delay] [--dolby-vision 8.1|base] <input.mp4> <output.mkv>",
	"to-webm":            "mkvgo to-webm <input.mkv> <output.webm>",
	"dolby-vision":       "mkvgo dolby-vision --dolby-vision 8.1|base <input.mkv|.mp4> <output.mkv> (profile 7 to profile 8.1, or the base layer alone; no re-encode, the base layer byte for byte)",
	"to-hls":             "mkvgo to-hls <input.mkv|.mp4> -o <dir> [-segment 6] [--skip-unsupported] [--strict] [--keep-tracks 1,2 | --keep-lang fre] [--sub-offset ms] [--audio-shift track=ms] [--chapter-markers] [--no-iframes] [--signed-offsets] [--dolby-vision 8.1|base] (fragmented-MP4 HLS; virtual track subset by ID or language; virtual subtitle/audio resync; opt-in chapter/ad-insertion markers)",
	"hls-segment":        "mkvgo hls-segment <input.mkv|url> <master|playlist|init|N|resource-name> [-o out] [--dolby-vision 8.1|base] [-segment 6] [--keep-tracks 1,2 | --keep-lang fre] [--sub-offset ms] [--audio-shift track=ms] [--synthesize-index] [--measure-bandwidth] [--chapter-markers] [--no-iframes] [--signed-offsets] [--damage-bytes n] (build one HLS resource on demand; --synthesize-index serves a no-Cue source by walking it once, --measure-bandwidth reads the file for the exact bit rates)",
	"to-abr":             "mkvgo to-abr -o <dir> <best.mkv> <lower.mkv> [...] [-segment 6] [--keep-tracks 1,2 | --keep-lang fre] [--sub-offset ms] [--chapter-markers] [--no-iframes] (multi-variant HLS master from pre-encoded qualities)",
	"abr-segment":        "mkvgo abr-segment <master.m3u8|v{k}/name> <best> <lower> [...] [-o out] [-segment 6] [--keep-tracks 1,2 | --keep-lang fre] [--sub-offset ms] [--chapter-markers] [--no-iframes] [--damage-bytes n] [--measure-bandwidth] (build one ABR resource on demand)",
	"cmaf-mpd":           "mkvgo cmaf-mpd -o <manifest.mpd> [<rung-dir> ...] [--audio <dir>]... (DASH manifest over CMAF rungs an external encoder produced: each dir holds one rendition's init.mp4 + .m4s segments; rungs are checked segment-aligned first)",
	"cmaf-hls":           "mkvgo cmaf-hls -o <dir> [<rung-dir> ...] [--audio <dir>]... (HLS master + one media playlist per rendition over CMAF rungs an external encoder produced; same rung directories as cmaf-mpd)",
	"watermark-segment":  "mkvgo watermark-segment <a.mkv> <b.mkv> <master|playlist|init|N|name> [--variant A|B] [--pattern <hex>] [-o out] [-segment 6] (serve one resource of an A/B session-watermarked stream; segment N drawn from A/B per --variant or bit N of --pattern)",
	"forensic-segment":   "mkvgo forensic-segment <src.mkv|mp4> <master|playlist|init|N|name> [--variant A|B] [--pattern <hex>] [--distinct] [-o out] [-segment 6] (single-source A/B watermark: variant B drops one disposable H.264 frame per segment, timing-compensated; --distinct tells whether segment N carries a bit. Experimental session marking, robust neither to collusion nor to re-encoding)",
	"concat-hls":         "mkvgo concat-hls <in1> <in2> [...] -o <dir> [-segment 6] [--keep-tracks 1,2 | --keep-lang fre] [--sub-offset ms] (concatenate sources into one continuous HLS session)",
	"concat-segment":     "mkvgo concat-segment <master.m3u8|p{k}/name> <in1> <in2> [...] [-o out] [-segment 6] [--keep-tracks 1,2 | --keep-lang fre] [--sub-offset ms] [--measure-bandwidth] (build one concat resource on demand)",
	"extract-frame":      "mkvgo extract-frame <file.mkv> <time> -o <out.h264|.hevc|.ivf> (keyframe nearest <time>, decoder-ready)",
	"extract-frames":     "mkvgo extract-frames <file.mkv|.mp4|url> (-every <time> | -at <t1,t2,...>) [-start <time>] [-end <time>] [-json] -o <out.mkv|-> (keyframe-only Matroska stream; stats on stderr)",
	"analyze":            "mkvgo analyze [-json] <file.mkv|.mp4|url> (per-track frame/keyframe counts, bitrate, GOP, duration, cfr/vfr - a Matroska walks every block header: reads about the whole file, no decode; an MP4 reads its sample tables)",
	"fingerprint":        "mkvgo fingerprint [-json] <file.mkv|.mp4|url> (container-independent content identity: Presentation hash + per-track payload SHA-256, full read)",
	"playability":        "mkvgo playability [-target safari|chrome|firefox|chromecast-gen3|mse-generic|chromium-generic|brave|opera|vivaldi|samsung-internet|edge] [-json] <file.mkv|.mp4|url> (default target: mse-generic)",
	"ladder":             "mkvgo ladder [-json] <file.mkv|.mp4|url> (recommended ABR rungs, capped at the source resolution/bitrate)",
	"ingest":             "mkvgo ingest [-target name] [-reindex] [-analyze] [-json] <file.mkv|.mp4|url> (one-call serving plan: direct-play/remux-hls/transcode, default target: mse-generic)",
}

func CmdHelp(cmd string) {
	if u, ok := CmdUsage[cmd]; ok {
		fmt.Fprintf(os.Stderr, "usage: %s\n", u)
	} else {
		fmt.Fprintf(os.Stderr, "unknown command: %s\n", cmd)
	}
}

// maxSegmentSeconds bounds -segment: a day, far past any segment, so the milliseconds always fit.
const maxSegmentSeconds = 86400

// parseSegmentSeconds reads a -segment duration in seconds (the HLS convention) as milliseconds, at least one.
func parseSegmentSeconds(v string) int64 {
	secs, err := strconv.ParseFloat(v, 64)
	if err != nil || !(secs >= 0.001 && secs <= maxSegmentSeconds) {
		FatalUsage(fmt.Sprintf("invalid -segment duration %q (seconds, at least 0.001 and at most %d)", v, maxSegmentSeconds))
	}
	return int64(secs * 1000)
}

// osExit is the process-exit hook Fatal uses. It is a variable so tests can
// override it (recovering from a panic) to exercise the CLI error paths
// in-process; in production it is os.Exit.
var osExit = os.Exit

// Fatal ends a command that failed: exit status 1.
func Fatal(msg string) { exitWith(msg, 1) }

// FatalUsage ends a command used wrongly (unknown flag, missing argument, invalid value), decided from the
// command line alone: exit status 2.
func FatalUsage(msg string) { exitWith(msg, 2) }

// exitWith writes msg to stderr, as {"error":msg,"exit":code} under --json, and exits with code.
func exitWith(msg string, code int) {
	if JsonOutput {
		b, _ := json.Marshal(struct {
			Error string `json:"error"`
			Exit  int    `json:"exit"`
		}{msg, code})
		fmt.Fprintln(os.Stderr, string(b))
	} else {
		fmt.Fprintln(os.Stderr, msg)
	}
	for _, undo := range onFatal {
		undo()
	}
	onFatal = nil
	osExit(code)
}

// onFatal is what a failing command undoes before it exits, where no defer runs: a file it created for a result
// it will not have.
var onFatal []func()

// FatalErr is Fatal with err's message, naming the command that repairs a damaged file when err is one.
func FatalErr(err error) {
	if interruptedBy(err) {
		fmt.Fprintln(os.Stderr, "interrupted")
		dieOfInterrupt()
		return
	}
	msg := flagPhrases.Replace(err.Error()) // every command exits here: the library's option names read as its flags
	if errors.Is(err, matroska.ErrDamagedRegion) {
		msg += "\nrepair it with `mkvgo reindex --resync`"
	}
	Fatal(msg)
}

// FlagWords is err as a command that takes --skip-unsupported and --strict tells it: the library's hint names the
// Options (or DemuxOptions) field, the command line the flag. errors.Is and As still reach err.
func FlagWords(err error) error {
	if err == nil || (!strings.Contains(err.Error(), "Options.SkipUnsupported") && !strings.Contains(err.Error(), "Options.Strict")) {
		return err
	}
	return flagWords{err}
}

type flagWords struct{ error }

// flagPhrases are the library's option hints and the command line's.
var flagPhrases = strings.NewReplacer(
	"set DemuxOptions.SkipUnsupported", "pass --skip-unsupported",
	"set Options.SkipUnsupported", "pass --skip-unsupported",
	"which DemuxOptions.Strict refuses", "which --strict refuses",
	"which Options.Strict refuses", "which --strict refuses",
	"set Options.FlattenStyledSubs", "pass --flatten-subs",
	"give the frame rate it plays at, in TrackInput.FrameRate", "give the frame rate it plays at with --frame-rate",
	"plan with Options.SynthesizeIndex", "pass --synthesize-index",
	"Options.NoIFrames is set", "--no-iframes is set",
)

func (f flagWords) Error() string { return flagPhrases.Replace(f.error.Error()) }

// dropLineOf prints each track an operation on srcs leaves out, on stderr, the reason naming the command line's flags.
func dropLineOf(srcs ...string) func(mp4.DroppedTrack) {
	var listed map[uint64]uint64
	looked := false
	return func(d mp4.DroppedTrack) {
		if !looked {
			listed, looked = listedTrackIDs(srcs), true
		}
		ClearProgress()
		fmt.Fprintln(os.Stderr, dropText(d, listed))
	}
}

// dropText names a track left out: by the ID `tracks` lists it under, the file's own track_ID beside it when the
// two differ, and by the ID the operation gives alone when the list does not hold it.
func dropText(d mp4.DroppedTrack, listed map[uint64]uint64) string {
	name := fmt.Sprintf("%d", d.ID)
	if id, ok := listed[d.ID]; ok && id != d.ID {
		name = fmt.Sprintf("%d (file track %d)", id, d.ID)
	}
	return fmt.Sprintf("dropped track %s (%s): %s", name, d.Codec, flagPhrases.Replace(d.Reason))
}

// listedTrackIDs maps the track_ID of each track of the MP4 sources to the ID `tracks` lists it under. It is empty
// when a source is not an MP4, whose dropped tracks are named by the listed ID already, and leaves out a track_ID
// two sources list differently.
func listedTrackIDs(srcs []string) map[uint64]uint64 {
	listed, clash, seen := map[uint64]uint64{}, map[uint64]bool{}, map[string]bool{}
	for _, src := range srcs {
		if seen[src] {
			continue
		}
		seen[src] = true
		if !isMP4Content(src) {
			return nil
		}
		meta, _, err := mp4.OpenMeta(cliCtx, src, mp4.Options{FS: sourceFS(src)})
		if err != nil {
			return nil
		}
		for _, t := range meta.Tracks {
			if id, ok := listed[t.FileTrackID]; ok && id != t.ID {
				clash[t.FileTrackID] = true
			}
			listed[t.FileTrackID] = t.ID
		}
	}
	for id := range clash {
		delete(listed, id)
	}
	return listed
}

// carriageOf is what to-mp4 and to-hls/serve would do with each track of a Matroska source (nil for an MP4, which
// to-mp4 rewrites whole), the reasons naming the command line's flags.
func carriageOf(c *matroska.Container) []mp4.Carriage {
	if c.DocType == "" {
		return nil
	}
	cr, err := mp4.TracksCarriage(c)
	if err != nil {
		return nil
	}
	for i := range cr {
		cr[i].MP4, cr[i].HLS = flagPhrases.Replace(cr[i].MP4), flagPhrases.Replace(cr[i].HLS)
	}
	return cr
}

func (f flagWords) Unwrap() error { return f.error }

// rejectFlagArg fails with a clear "unknown flag" error when a positional argument
// looks like an option (starts with '-'), so a mistyped flag fails loudly instead of
// being treated as a filename. A lone "-" (conventionally stdin) is allowed.
func rejectFlagArg(a string) {
	if len(a) > 1 && a[0] == '-' {
		FatalUsage("unknown flag: " + a)
	}
}

func RequireArgs(args []string, n int, usage string) {
	if len(args) < n {
		FatalUsage("usage: " + usage)
	}
}

// isRemoteURL reports whether path is a remote source this CLI can read
// directly without downloading it first: an http(s) URL (httpfs) or an
// s3://bucket/key reference (s3fs).
func isRemoteURL(path string) bool {
	return httpfs.IsURL(path) || s3fs.IsURL(path)
}

// remotePort returns the mkv.FS port for a remote URL (http(s) or s3://).
// s3:// credentials/region/endpoint come from the standard AWS environment
// variables (AWS_ACCESS_KEY_ID, AWS_SECRET_ACCESS_KEY, AWS_SESSION_TOKEN,
// AWS_REGION or AWS_DEFAULT_REGION, AWS_ENDPOINT_URL) - see s3fs.Options.
func remotePort(url string) *mkv.FS {
	if s3fs.IsURL(url) {
		return s3fs.New(s3fs.Options{}).Port()
	}
	return httpfs.New().Port()
}

// s3Hybrid mirrors httpfs.Hybrid for s3:// sources: reads go through s3fs,
// every other path (including all writes) goes to the operating system.
func s3Hybrid() *mkv.FS {
	remote := s3fs.New(s3fs.Options{}).Port()
	return &mkv.FS{
		Open: func(path string) (mkv.ReadSeekCloser, error) {
			if s3fs.IsURL(path) {
				return remote.DoOpen(path)
			}
			return os.Open(path)
		},
		OpenContext: func(ctx context.Context, path string) (mkv.ReadSeekCloser, error) {
			if s3fs.IsURL(path) {
				return remote.DoOpenContext(ctx, path)
			}
			return os.Open(path)
		},
		Stat: func(path string) (os.FileInfo, error) {
			if s3fs.IsURL(path) {
				return remote.DoStat(path)
			}
			return os.Stat(path)
		},
	}
}

// remoteCommands names the commands that read an http(s)/s3:// source, for the refusal of the others.
const remoteCommands = "info, tracks, probe, keyframes, analyze, chapters, tags, attachments, compare, fingerprint, playability, ladder, ingest, extract-frames, and as the source of to-mp4, from-mp4, to-hls, to-abr, the segment commands and serve"

// requireLocal refuses an http(s)/s3:// path for a command that reads the whole file from a local disk.
func requireLocal(cmd string, paths ...string) {
	for _, p := range paths {
		if isRemoteURL(p) {
			FatalUsage(fmt.Sprintf("%s needs the file on a local disk: download it first (http(s)/s3:// sources are read by %s)", cmd, remoteCommands))
		}
	}
}

func OpenMKV(path string) *matroska.Container {
	requireLocal("this command", path)
	c, err := matroska.Open(cliCtx, path)
	if err != nil {
		FatalErr(err)
	}
	return c
}

// openInput opens the MKV container from path. When path is "-" it reads from
// os.Stdin via ReadStream (forward-only; Cues are not populated). For any other
// path the existing seekable reader is used so behaviour is identical to before.
func openInput(path string) *matroska.Container {
	if path == "-" {
		c, _, err := matroska.ReadStream(cliCtx, os.Stdin)
		if err != nil {
			FatalErr(err)
		}
		c.Path = "<stdin>"
		return c
	}
	return OpenMKV(path)
}

// isMP4Content sniffs the source's first bytes for an ISO-BMFF box structure,
// as the library does (mp4.OpensLikeISOBMFF): the extension never decides, so
// a mislabeled file routes correctly. "-" and read errors return false and let
// the Matroska engine report them.
func isMP4Content(path string) bool {
	if !isRemoteURL(path) {
		isMP4, _ := sniffSource(path)
		return isMP4
	}
	f, err := remotePort(path).DoOpen(path)
	if err != nil {
		return false
	}
	defer f.Close()
	head := make([]byte, 8)
	_, err = io.ReadFull(f, head)
	return err == nil && mp4.OpensLikeISOBMFF(head)
}

// sniffSource is isMP4Content plus the FS to open path with: nil for a local
// file, for a remote one a port whose first open of path reads on from the
// sniff's response (sniff.Head), so the sniff costs no request of its own.
func sniffSource(path string) (bool, *mkv.FS) {
	if path == "-" {
		return false, nil
	}
	var port *mkv.FS
	if isRemoteURL(path) {
		port = remotePort(path)
	}
	head, fs, _, err := sniff.Head(cliCtx, path, port, 8) // the command opens path next, or exits
	if err != nil {
		return false, port // the engine reopens and says what failed
	}
	return mp4.OpensLikeISOBMFF(head), fs
}

// loadContainer reads metadata from path, handling MP4 (mp4.OpenMeta) as well as
// Matroska/WebM. keyframes requests the MP4 keyframe index (which builds the
// sample table); for MKV the keyframe index is filled from the Cues regardless.
// The second return is any non-carried MP4 tracks (cover art, hint/timecode).
func loadContainer(path string, keyframes bool) (*matroska.Container, []mp4.DroppedTrack) {
	if isRemoteURL(path) {
		return loadRemote(path, keyframes)
	}
	if path != "-" && isMP4Content(path) {
		return loadMP4Meta(path, keyframes)
	}
	if path == "-" {
		return openInput(path), nil
	}
	// A local path with a non-MP4 extension. Try Matroska first; if the bytes
	// are actually ISO base media (a .mkv that is really an MP4/MOV - mislabeled
	// rips happen), route to the mp4 reader transparently instead of failing
	// with a cryptic EBML error.
	c, err := matroska.Open(cliCtx, path, append(globalReadOptions(), matroska.WithoutAttachmentData())...) // the listing, not the payloads
	if err != nil {
		if errors.Is(err, matroska.ErrNotMatroska) {
			return loadMP4Meta(path, keyframes)
		}
		FatalErr(err)
	}
	return c, nil
}

// globalReadOptions are the Matroska read options the -in-band and -fps-reads flags add.
func globalReadOptions() []matroska.ReadOption {
	var o []matroska.ReadOption
	if InBand {
		o = append(o, matroska.WithInBandColourFallback(), matroska.WithInBandChannels(), matroska.WithDolbyVisionLayer())
	}
	if FrameRateReads {
		o = append(o, matroska.WithFrameRateReads())
	}
	return o
}

// loadMP4Meta reads MP4/MOV metadata (mp4.OpenMeta), optionally building the
// keyframe index. Shared by the extension dispatch and the mislabeled-container
// fallback in loadContainer.
func loadMP4Meta(path string, keyframes bool) (*matroska.Container, []mp4.DroppedTrack) {
	c, dropped, err := mp4.OpenMeta(cliCtx, path, mp4.Options{Keyframes: keyframes, InBandColour: InBand, DolbyVisionLayer: InBand})
	if err != nil {
		FatalErr(err)
	}
	return c, dropped
}

// sourceFS returns the FS for a remux whose source may be a remote URL: the
// hybrid port (remote reads ranged, local paths and all writes on the OS), or
// nil (pure OS) for a local source. A remux reads sequentially, so a remote
// source amounts to a streamed download. Supports both http(s):// (httpfs)
// and s3:// (s3fs; credentials/region/endpoint from the AWS environment).
func sourceFS(src string) *mkv.FS {
	switch {
	case s3fs.IsURL(src):
		return s3Hybrid()
	case httpfs.IsURL(src):
		return httpfs.Hybrid()
	default:
		return nil
	}
}

// loadRemote reads a remote file's metadata over ranged reads - the head-only
// probe, so only a few ranged kilobytes are transferred whatever the file
// size. The MP4 probe is fully head-only (chapters/tags included); a remote
// Matroska read takes Info, Tracks, chapters, tags and the attachment list (no
// payload), and its keyframes from the Cues alone: without Cues the index is a
// walk of every Cluster, a full download. url may be an http(s):// or an
// s3://bucket/key reference.
func loadRemote(url string, keyframes bool) (*matroska.Container, []mp4.DroppedTrack) {
	isMP4, fs := sniffSource(url)
	if isMP4 {
		c, dropped, err := mp4.OpenMeta(cliCtx, url,
			mp4.Options{Keyframes: keyframes, InBandColour: InBand, DolbyVisionLayer: InBand, FS: fs})
		if err != nil {
			FatalErr(err)
		}
		return c, dropped
	}
	ro := append(globalReadOptions(), matroska.WithChapters(), matroska.WithTags(),
		matroska.WithAttachments(), matroska.WithoutAttachmentData())
	c, err := matroska.OpenMetaWithFS(cliCtx, url, fs, ro...)
	if err != nil {
		FatalErr(err)
	}
	fmt.Fprintln(os.Stderr, "note: remote Matroska reads are metadata-only (keyframes from the Cues, attachment payloads stay remote)")
	return c, nil
}

func PrintJSON(v any) {
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	if err := enc.Encode(jsonfill.Of(v)); err != nil {
		FatalErr(err)
	}
}

// trackJSON augments a Track for JSON output with the derived display strings
// a stream prober consumes as fields but which the library exposes as
// methods: codec/channel names, aspect ratios, the colour code points as
// names, and the one-word HDR classification a tonemap-or-direct-play
// decision keys on. The embedded Track's fields are promoted, so the JSON
// shape is the Track plus these extras.
type trackJSON struct {
	matroska.Track
	// FrameRate is the Track's, else its EstimatedFrameRate with FrameRateEstimated set.
	FrameRate           *float64 `json:"frame_rate,omitempty"`
	FrameRateEstimated  bool     `json:"frame_rate_estimated,omitempty"`
	EstimatedFrameRate  *float64 `json:"estimated_frame_rate,omitempty"` // folded into frame_rate
	CodecName           string   `json:"codec_name,omitempty"`
	CodecLongName       string   `json:"codec_long_name,omitempty"`
	ChannelLayout       string   `json:"channel_layout,omitempty"`
	AvgFrameRate        float64  `json:"avg_frame_rate,omitempty"`
	SampleAspectRatio   string   `json:"sample_aspect_ratio,omitempty"`
	DisplayAspectRatio  string   `json:"display_aspect_ratio,omitempty"`
	ColorSpaceName      string   `json:"color_space_name,omitempty"`
	ColorTransferName   string   `json:"color_transfer_name,omitempty"`
	ColorPrimariesName  string   `json:"color_primaries_name,omitempty"`
	ColorRangeName      string   `json:"color_range_name,omitempty"`
	HDRFormat           string   `json:"hdr_format,omitempty"`
	StereoModeName      string   `json:"stereo_mode_name,omitempty"`
	ResolvedLanguage    string   `json:"resolved_language,omitempty"`
	EffectiveSampleRate float64  `json:"effective_sample_rate,omitempty"`
	// ToMatroska says whether a remux to Matroska carries the track (always for a Matroska source); when it does
	// not, ToMatroskaRefusal is the reason from-mp4 drops or refuses it by (Track.Unsupported).
	ToMatroska        bool   `json:"to_matroska"`
	ToMatroskaRefusal string `json:"to_matroska_refusal,omitempty"`
	// ToMP4 and ToHLS say, on a Matroska source, whether to-mp4 and to-hls/serve carry the track; when not, the
	// refusal is the reason they drop it by (mp4.TracksCarriage). Absent on an MP4 source.
	ToMP4        *bool  `json:"to_mp4,omitempty"`
	ToMP4Refusal string `json:"to_mp4_refusal,omitempty"`
	ToHLS        *bool  `json:"to_hls,omitempty"`
	ToHLSRefusal string `json:"to_hls_refusal,omitempty"`
}

// tracksForJSON wraps tracks so the marshaled JSON carries the derived display
// fields alongside the raw values.
func tracksForJSON(c *matroska.Container) []trackJSON {
	out := make([]trackJSON, len(c.Tracks))
	cr := carriageOf(c)
	for i, t := range c.Tracks {
		out[i] = trackJSON{Track: t,
			CodecName:           c.TrackCodecName(&t),
			CodecLongName:       t.CodecLongName(),
			ChannelLayout:       t.ChannelLayout(),
			AvgFrameRate:        t.AvgFrameRate(),
			SampleAspectRatio:   t.SampleAspectRatio(),
			DisplayAspectRatio:  t.DisplayAspectRatio(),
			ColorSpaceName:      t.ColorSpaceName(),
			ColorTransferName:   t.ColorTransferName(),
			ColorPrimariesName:  t.ColorPrimariesName(),
			ColorRangeName:      t.ColorRangeName(),
			HDRFormat:           t.HDRFormat(),
			StereoModeName:      t.StereoModeName(),
			ResolvedLanguage:    c.TrackLanguage(&t),
			EffectiveSampleRate: t.EffectiveSampleRate(),
			ToMatroska:          t.Unsupported == "",
			ToMatroskaRefusal:   t.Unsupported,
		}
		if cr != nil {
			mp4OK, hlsOK := cr[i].MP4 == "", cr[i].HLS == ""
			out[i].ToMP4, out[i].ToMP4Refusal, out[i].ToHLS, out[i].ToHLSRefusal = &mp4OK, cr[i].MP4, &hlsOK, cr[i].HLS
		}
		out[i].FrameRate, out[i].FrameRateEstimated = t.FrameRate, t.FrameRate == nil && t.EstimatedFrameRate != nil
		if out[i].FrameRateEstimated {
			out[i].FrameRate = t.EstimatedFrameRate
		}
	}
	return out
}

// containerForJSON wraps a container so its tracks carry the derived display
// fields. The outer Tracks field shadows the embedded container's in the JSON.
func containerForJSON(c *matroska.Container, cut *matroska.CutShort) any {
	return struct {
		*matroska.Container
		Tracks    []trackJSON        `json:"tracks"`
		Truncated *matroska.CutShort `json:"truncated,omitempty"`
	}{Container: c, Tracks: tracksForJSON(c), Truncated: cut}
}

// splitTrackSpec splits a "file:trackID" argument on its LAST colon, so a path
// that itself contains a colon survives - most importantly a Windows
// drive-letter path (C:\dir\file.mkv:1). ok is false when there is no separator
// leaving a non-empty path on the left and a non-empty trackID on the right.
func splitTrackSpec(spec string) (path, trackID string, ok bool) {
	sep := strings.LastIndex(spec, ":")
	if sep <= 0 || sep == len(spec)-1 {
		return "", "", false
	}
	return spec[:sep], spec[sep+1:], true
}

func ParseTrackIDs(s string) []uint64 {
	var ids []uint64
	for _, part := range strings.Split(s, ",") {
		id, err := strconv.ParseUint(strings.TrimSpace(part), 10, 64)
		if err != nil {
			FatalUsage(fmt.Sprintf("invalid track ID %q: %v", part, err))
		}
		ids = append(ids, id)
	}
	return ids
}

func ParseTimeRanges(s string) []matroska.TimeRange {
	var ranges []matroska.TimeRange
	for _, part := range strings.Split(s, ",") {
		parts := strings.SplitN(part, "-", 2)
		if len(parts) != 2 {
			FatalUsage(fmt.Sprintf("invalid range %q, expected start-end", part))
		}
		start, err := ParseTimePoint(parts[0])
		if err != nil {
			FatalUsage(fmt.Sprintf("invalid start time %q: %v", parts[0], err))
		}
		end, err := ParseTimePoint(parts[1])
		if err != nil {
			FatalUsage(fmt.Sprintf("invalid end time %q: %v", parts[1], err))
		}
		ranges = append(ranges, matroska.TimeRange{StartMs: start, EndMs: end})
	}
	return ranges
}

// ParseTimePoint parses one range bound into milliseconds. Accepted forms:
// plain integer milliseconds ("300000"), seconds with a fraction ("90.5"),
// or a clock time [HH:]MM:SS[.fraction] ("5:00", "01:30:00", "1:30.5").
func ParseTimePoint(s string) (int64, error) {
	s = strings.TrimSpace(s)
	if !strings.ContainsAny(s, ":.") {
		return strconv.ParseInt(s, 10, 64) // milliseconds
	}
	parts := strings.Split(s, ":")
	if len(parts) > 3 {
		return 0, fmt.Errorf("expected [HH:]MM:SS[.fraction]")
	}
	// The last field carries the seconds (possibly fractional); the fields
	// before it are minutes, then hours.
	sec, err := strconv.ParseFloat(parts[len(parts)-1], 64)
	if err != nil || sec < 0 {
		return 0, fmt.Errorf("invalid seconds %q", parts[len(parts)-1])
	}
	total := sec
	for i, mult := len(parts)-2, float64(60); i >= 0; i, mult = i-1, mult*60 {
		v, err := strconv.ParseInt(parts[i], 10, 64)
		if err != nil || v < 0 {
			return 0, fmt.Errorf("invalid time component %q", parts[i])
		}
		total += float64(v) * mult
	}
	ms := math.Round(total * 1000) // 1.001 s is 1000.9999... ms in binary floating point: rounded, not truncated
	if ms > math.MaxInt64/2 {
		return 0, fmt.Errorf("time %q is out of range", s)
	}
	return int64(ms), nil
}

func FmtMs(ms int64) string {
	s := ms / 1000
	return fmt.Sprintf("%02d:%02d:%02d", s/3600, (s%3600)/60, s%60)
}

func NewProgressBar() matroska.ProgressFunc {
	if JsonOutput {
		return nil // stderr carries only the JSON error
	}
	var mu sync.Mutex
	var lastPrint time.Time

	return func(processed, total int64) {
		mu.Lock()
		defer mu.Unlock()

		if time.Since(lastPrint) < progressThrottle {
			return
		}
		lastPrint = time.Now()

		if total <= 0 {
			fmt.Fprintf(os.Stderr, "\r  %s processed", FormatBytes(processed))
			return
		}

		pct := float64(processed) / float64(total) * 100
		if pct > 100 {
			pct = 100
		}
		filled := int(pct / 100 * float64(barWidth))
		bar := strings.Repeat("=", filled) + strings.Repeat(" ", barWidth-filled)
		fmt.Fprintf(os.Stderr, "\r  [%s] %5.1f%% %s/%s", bar, pct, FormatBytes(processed), FormatBytes(total))
	}
}

// writeFileFrom runs write against a buffer and stores the result at path only
// once it has succeeded: a refused request neither leaves an empty file under
// the output name nor empties one already there. For small text outputs only
// (subtitles) - the whole result is held in memory.
func writeFileFrom(path string, write func(io.Writer) error) error {
	var buf bytes.Buffer
	if err := write(&buf); err != nil {
		return err
	}
	return os.WriteFile(path, buf.Bytes(), 0o644)
}

func ClearProgress() {
	if JsonOutput {
		return
	}
	fmt.Fprintf(os.Stderr, "\r%s\r", strings.Repeat(" ", 70))
}

func FormatBytes(b int64) string {
	switch {
	case b >= 1<<30:
		return fmt.Sprintf("%.1f GB", float64(b)/(1<<30))
	case b >= 1<<20:
		return fmt.Sprintf("%.1f MB", float64(b)/(1<<20))
	case b >= 1<<10:
		return fmt.Sprintf("%.1f KB", float64(b)/(1<<10))
	default:
		return fmt.Sprintf("%d B", b)
	}
}

// needValue advances *i to the value of the flag at args[*i] and returns it, exiting when the flag is the last argument.
func needValue(args []string, i *int) string {
	flag := args[*i]
	*i++
	if *i >= len(args) {
		FatalUsage(flag + " needs a value")
	}
	return args[*i]
}

// refuseMP4 exits when source is an MP4/MOV, for a command that takes a Matroska/WebM, with what to run instead.
func refuseMP4(cmd, source, instead string) {
	if isMP4Content(source) {
		Fatal(fmt.Sprintf("%s is an MP4/MOV and %s takes a Matroska/WebM: %s", source, cmd, instead))
	}
}
