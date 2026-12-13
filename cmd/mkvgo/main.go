package main

import (
	"fmt"
	"os"

	"github.com/gravity-zero/mkvgo/cmd/mkvgo/commands"
)

var version = "dev"

func main() {
	if len(os.Args) < 2 {
		usage()
		os.Exit(2)
	}

	filtered, showVersion := commands.TakeGlobalFlags(os.Args[1:])
	if showVersion {
		fmt.Printf("mkvgo %s\n", version)
		os.Exit(0)
	}
	if len(filtered) == 0 || filtered[0] == "--help" || filtered[0] == "-h" {
		usage()
		os.Exit(0)
	}

	cmd := filtered[0]
	args := filtered[1:]
	defer commands.WatchInterrupt()()

	if len(args) > 0 && (args[0] == "--help" || args[0] == "-h") {
		commands.CmdHelp(cmd)
		return
	}

	switch cmd {
	case "info":
		commands.CmdInfo(commands.SourceArg("info", args))
	case "tracks":
		commands.CmdTracks(commands.SourceArg("tracks", args))
	case "chapters":
		commands.CmdChapters(commands.SourceArg("chapters", args))
	case "attachments":
		commands.CmdAttachments(commands.SourceArg("attachments", args))
	case "tags":
		commands.CmdTags(commands.SourceArg("tags", args))
	case "probe":
		commands.CmdProbe(commands.SourceArg("probe", args))
	case "keyframes":
		commands.CmdKeyframesArgs(args)
	case "to-vtt":
		commands.CmdToVTT(args)
	case "demux":
		commands.CmdDemux(args)
	case "mux":
		commands.CmdMux(args)
	case "reinterleave":
		commands.CmdReinterleave(args)
	case "remove-track":
		commands.CmdRemoveTrack(args)
	case "add-track":
		commands.CmdAddTrack(args)
	case "edit":
		commands.CmdEdit(args)
	case "edit-title":
		commands.CmdEditTitle(args)
	case "edit-track":
		commands.CmdEditTrack(args)
	case "extract-attachment":
		commands.CmdExtractAttachment(args)
	case "add-attachment":
		commands.CmdAddAttachment(args)
	case "set-chapters":
		commands.CmdSetChapters(args)
	case "extract-chapters":
		commands.CmdExtractChapters(args)
	case "remove-attachment":
		commands.CmdRemoveAttachment(args)
	case "subtitle-index":
		commands.CmdSubtitleIndex(args)
	case "extract-subtitle":
		commands.CmdExtractSubtitle(args)
	case "split":
		commands.CmdSplit(args)
	case "join":
		commands.CmdJoin(args)
	case "validate":
		commands.RequireArgs(args, 1, commands.CmdUsage["validate"])
		commands.CmdValidate(args)
	case "track-ends":
		commands.RequireArgs(args, 1, commands.CmdUsage["track-ends"])
		commands.CmdTrackEnds(args)
	case "cue-health":
		commands.RequireArgs(args, 1, commands.CmdUsage["cue-health"])
		commands.CmdCueHealth(args)
	case "diagnose":
		commands.RequireArgs(args, 1, commands.CmdUsage["diagnose"])
		commands.CmdDiagnose(args)
	case "hash":
		commands.CmdHash(args)
	case "verify":
		commands.CmdVerify(args)
	case "compare":
		commands.RequireArgs(args, 2, commands.CmdUsage["compare"])
		commands.CmdCompare(args)
	case "reindex":
		commands.RequireArgs(args, 2, commands.CmdUsage["reindex"])
		commands.CmdReindex(args)
	case "reindex-inplace":
		commands.RequireArgs(args, 1, commands.CmdUsage["reindex-inplace"])
		commands.CmdReindexInPlace(args)
	case "salvage":
		commands.RequireArgs(args, 1, commands.CmdUsage["salvage"])
		commands.CmdSalvage(args)
	case "rollback":
		commands.RequireArgs(args, 3, commands.CmdUsage["rollback"])
		commands.CmdRollback(args)
	case "retime":
		commands.RequireArgs(args, 3, commands.CmdUsage["retime"])
		commands.CmdRetime(args)
	case "serve":
		commands.RequireArgs(args, 1, commands.CmdUsage["serve"])
		commands.CmdServe(args)
	case "serve-growing":
		commands.RequireArgs(args, 1, commands.CmdUsage["serve-growing"])
		commands.CmdServeGrowing(args)
	case "merge":
		commands.CmdMerge(args)
	case "merge-subtitle":
		commands.CmdMergeSubtitle(args)
	case "edit-inplace":
		commands.CmdEditInPlace(args)
	case "to-mp4":
		commands.CmdToMP4(args)
	case "from-mp4":
		commands.CmdFromMP4(args)
	case "to-webm":
		commands.CmdToWebM(args)
	case "dolby-vision":
		commands.CmdDolbyVision(args)
	case "to-hls":
		commands.CmdToHLS(args)
	case "hls-segment":
		commands.CmdHLSSegment(args)
	case "to-abr":
		commands.CmdToABR(args)
	case "abr-segment":
		commands.CmdABRSegment(args)
	case "cmaf-mpd":
		commands.CmdCMAFMPD(args)
	case "cmaf-hls":
		commands.CmdCMAFHLS(args)
	case "watermark-segment":
		commands.CmdWatermarkSegment(args)
	case "forensic-segment":
		commands.CmdForensicSegment(args)
	case "concat-hls":
		commands.CmdConcatHLS(args)
	case "concat-segment":
		commands.CmdConcatSegment(args)
	case "extract-frame":
		commands.CmdExtractFrame(args)
	case "extract-frames":
		commands.CmdExtractFrames(args)
	case "analyze":
		commands.RequireArgs(args, 1, commands.CmdUsage["analyze"])
		commands.CmdAnalyze(args)
	case "fingerprint":
		commands.RequireArgs(args, 1, commands.CmdUsage["fingerprint"])
		commands.CmdFingerprint(args)
	case "playability":
		commands.RequireArgs(args, 1, commands.CmdUsage["playability"])
		commands.CmdPlayability(args)
	case "ladder":
		commands.RequireArgs(args, 1, commands.CmdUsage["ladder"])
		commands.CmdLadder(args)
	case "ingest":
		commands.RequireArgs(args, 1, commands.CmdUsage["ingest"])
		commands.CmdIngest(args)
	default:
		if commands.JsonOutput {
			commands.FatalUsage("unknown command: " + cmd)
		}
		fmt.Fprintf(os.Stderr, "unknown command: %s\n", cmd)
		usage()
		os.Exit(2)
	}
	if code := commands.DamagedStatus(); code != 0 {
		os.Exit(code)
	}
}

func usage() {
	fmt.Fprintln(os.Stderr, `mkvgo - pure Go Matroska/WebM and MP4/MOV toolkit

Commands:
  info          Show container info (MKV/WebM or MP4)
  tracks        List tracks (MKV/WebM or MP4)
  chapters      List chapters (MKV/WebM or MP4)
  attachments   List attachments
  demux         Extract tracks, each as the file its codec's tools read (MKV/WebM or MP4); mux reads them back
  mux           Combine tracks of any sources into one file (the output's name picks MKV, WebM or MP4)
  remove-track  Remove tracks (MKV/WebM or MP4)
  reinterleave  Rewrite a Matroska with its blocks in time order across the tracks
  add-track     Add a track from another file of the same container
  edit          Edit metadata, or remove/order/add tracks and attachments in one write, from a JSON patch (MKV/WebM or MP4)
  edit-title    Change the container title (MKV/WebM or MP4)
  edit-track    Edit track properties (lang, name, default, forced; MKV/WebM or MP4)
  extract-attachment  Extract an attachment to file
  add-attachment      Attach a file (font, cover art; MIME sniffed)
  remove-attachment   Remove an attachment by ID or name
  extract-subtitle    Extract subtitle track as SRT/ASS/WebVTT, or PGS bitmaps as PNGs (MKV or MP4); -index serves from a subtitle-index
  subtitle-index      Build the subtitle block index of an MKV/WebM (Cues index only the video), so extraction seeks instead of walking
  to-vtt        Convert an external .srt/.ass/.vtt sidecar to WebVTT
  keyframes     List video keyframe timestamps (from Cues / sample table)
  split         Split by time ranges or chapters (MKV/WebM or MP4)
  join          Concatenate files with the same streams (all MKV/WebM or all MP4)
  merge         Combine all tracks from several files (all MKV/WebM or all MP4)
  merge-subtitle  Inject an external SRT (MKV/WebM or MP4; ASS into MKV)
  edit-inplace  Edit metadata without rewriting the media (instant; MKV/WebM or MP4)
  set-chapters  Replace chapters from an OGM-format text file (MKV/WebM or MP4)
  extract-chapters  Export chapters as OGM text (the standard chapter interchange format)
  tags          Show tags
  probe         Full dump of all metadata (MKV/WebM or MP4: colour, Dolby Vision, keyframes, dropped tracks)
  validate      Check MKV structure for issues
  cue-health    Head-only seek-index triage: which tracks the cues reference (spots indexes that seek wrong)
  track-ends    Where each track's content really ends (statistics tags, else a bounded tail walk): picture end, audio shortfall
  diagnose      One-call triage with a remedy per finding (MKV/WebM or MP4: index health, audio delay, truncation)
  hash          Store per-track content hashes (self-verifying file)
  verify        Recompute content hashes; exit 1 on corruption
  compare       Diff metadata, or content with -blocks (several files right = their concatenation)
  reindex       Rebuild the seek index (Cues) into a new file, verified; --replace swaps it in, --resync repairs corrupted regions
  reindex-inplace  Rebuild the seek index by patching the file itself (no copy, crash-safe journal, auto-rollback)
  salvage       Best-effort recovery copy of a damaged file (surgical repair, --dry-run damage map)
  rollback      Reconstruct the pre-repair original from a repaired file + its --rollback-delta entry
  retime        Cancel a constant A/V desync in place (MKV: 2 bytes per block, no rewrite; MP4: moov edit list only)
  serve         Serve one file's on-demand HLS plan over HTTP (ETag/Range/Cache-Control), no pre-generation; --direct/--auto serve the raw file for a direct-play client
  serve-growing Play while downloading: serve a still-growing file as HLS (EVENT playlist, VOD once it finishes)
  to-mp4        Remux an MKV/WebM to MP4, or rewrite an MP4/MOV fast start (--faststart, --skip-unsupported, --flatten-subs, --webvtt-native, --mp3-container-delay)
  from-mp4      Remux an MP4 to MKV (--skip-unsupported, --mp3-container-delay)
  to-webm       Remux an MKV/WebM to WebM (WebM-subset codecs only)
  dolby-vision  Convert a Dolby Vision profile 7 track to profile 8.1 or to
                its base layer, without re-encoding (output: Matroska)
  to-hls        Package an MKV/WebM or MP4/MOV as fragmented-MP4 HLS + DASH (init + segments + m3u8 + mpd)
  hls-segment   Serve one HLS resource on demand (master/playlist/init/N) - no pre-generation
  to-abr        Package pre-encoded quality variants as one multi-variant HLS master (ABR light)
  abr-segment   Serve one to-abr resource on demand, no pre-generation
  concat-hls    Package several sources as ONE continuous HLS session (no player reload)
  concat-segment  Serve one concat-hls resource on demand, no pre-generation
  cmaf-mpd      Write a DASH manifest over CMAF rungs an external encoder produced
  cmaf-hls      Write HLS playlists over CMAF rungs an external encoder produced
  watermark-segment  Serve one resource of an A/B forensic-watermarked stream
  forensic-segment   Serve one resource of a single-source A/B marked stream (experimental)
  extract-frame Extract the video keyframe nearest a time, decoder-ready (thumbnails/scrubbing)
  extract-frames  Write a keyframe-only Matroska stream (one keyframe every -every, or at -at times) for a decoder: trickplay strips in one pass
  analyze       Stream statistics: per-track frame/keyframe counts, bitrate, GOP, duration, cfr/vfr (no decode; Matroska reads every block header, MP4 its sample tables)
  fingerprint   Container-independent content identity hash for cross-format dedup (full read of every track's payload; MKV/WebM or MP4)
  playability   Per-track and overall direct-play/remux/transcode verdict against a target (no probe, no decode)
  ladder        Recommend an ABR ladder from the source's resolution/bitrate/codec (guidance, not a guarantee)
  ingest        One-call serving plan: direct-play, remux-hls (optionally reindexing), or transcode with a ladder

Global flags:
  -json, --json Output the report as JSON (info, tracks, chapters, attachments,
                tags, probe, keyframes, validate, compare, analyze, reindex,
                retime, salvage...; ignored by commands without a report); an
                error goes to stderr as {"error":"...","exit":N}
  -in-band      Complete a video track's description from its first sample
                when the header leaves it short: colour behind a bare hvcC
                or av1C, VP9 profile or colour the header does not state,
                HDR10 static metadata kept in-band
                (info, tracks, probe; one bounded read; ignored elsewhere)
  -fps-reads    Let the frame-rate estimate of a Matroska track without
                DefaultDuration read the block headers it needs in the first
                512 KiB, one 32-byte read each (info, tracks, probe; off by
                default: only the bytes already read are used)
  -f, --force   Overwrite an existing output file (commands that write a new
                file refuse to clobber one without it)
  --strict      Fail by name on any track a write would leave out, instead of
                dropping it with a "dropped track" line; validate, reindex,
                reindex-inplace and retime give it their own meaning
  --exit-damaged
                Exit 3 instead of 0 when the source is incomplete or damaged
                and the command said so: those that write passed over it
                (salvage, reindex --resync, subtitle extraction, to-mp4,
                from-mp4, to-webm, to-hls, demux, split, remove-track), those
                that read found it (info, probe,
                diagnose, track-ends, salvage --dry-run)
  --sync        Flush a new Matroska output to disk before renaming it into
                place, so it survives a power loss (costs the wait for the
                disk; without it a power loss can leave an empty file under
                the output's name; the replace commands always flush)

Exit codes: 0 success; 1 error (validate: error-severity issues, -strict:
warnings too; compare: the files differ); 2 bad usage; 3 with
--exit-damaged, done on a damaged or incomplete source.

Usage: mkvgo <command> [options]`)
}
