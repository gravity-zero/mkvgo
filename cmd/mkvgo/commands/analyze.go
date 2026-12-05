package commands

import (
	"fmt"

	"github.com/gravity-zero/mkvgo/matroska"
	"github.com/gravity-zero/mkvgo/mkv"
)

// CmdAnalyze prints a file's stream statistics: exact per-track frame/keyframe
// counts (lacing expanded), byte totals, average/peak bitrate, GOP spans and a
// declared-vs-true duration reconciliation - computed from block headers
// alone, a structural pass that never decodes a sample but reads about the
// whole file (the payloads between the headers are read through). An MP4/MOV
// is analyzed from its sample tables, without reading the media.
func CmdAnalyze(args []string) {
	rest := newFlags("CmdAnalyze").Parse(args)
	if len(rest) < 1 {
		FatalUsage("usage: " + CmdUsage["analyze"])
	}
	path := rest[0]
	_, fs := sniffSource(path)

	var opts []matroska.Options
	if fs != nil {
		opts = append(opts, matroska.Options{FS: fs})
	}

	report, err := matroska.Analyze(cliCtx, path, opts...)
	if err != nil {
		FatalErr(err)
	}

	if JsonOutput {
		PrintJSON(report)
		return
	}
	printAnalyzeReport(report)
}

func printAnalyzeReport(r *matroska.AnalyzeReport) {
	fmt.Printf("Duration: %s (declared %s)\n", FmtMs(r.DurationMs), FmtMs(r.DeclaredDurationMs))
	if r.StartMs > 0 {
		fmt.Printf("Timeline starts at %.3fs: the content spans %s (rates are measured over that span)\n", float64(r.StartMs)/1000, FmtMs(r.DurationMs-r.StartMs))
	}
	fmt.Printf("Overall bitrate: %d kb/s\n", r.OverallBitrateBps/1000)
	if r.ClusterCount > 0 {
		fmt.Printf("Clusters: %d, blocks: %d\n", r.ClusterCount, r.BlockCount)
	} else {
		fmt.Printf("Samples: %d\n", r.BlockCount)
	}
	if r.ClusterTimecodeBackstepMs > 0 {
		fmt.Printf("Cluster order: timestamp steps back by up to %s in file order (tracks stored in blocks)\n", FmtMs(r.ClusterTimecodeBackstepMs))
	}

	for _, ts := range r.Tracks {
		fmt.Printf("\nTrack %d (%s, %s): %d frames (%d packets), %d keyframes, %d bytes\n",
			ts.TrackID, ts.Type, ts.Codec, ts.Frames, ts.Packets, ts.Keyframes, ts.Bytes)
		fps := fmt.Sprintf("%.3f fps", ts.FrameRateAvg)
		if ts.FrameRateMode != "" {
			fps += " " + ts.FrameRateMode
		}
		fmt.Printf("  avg %d kb/s, peak %d kb/s, duration %s, %s\n",
			ts.AvgBitrateBps/1000, ts.PeakBitrateBps/1000, FmtMs(ts.DurationMs), fps)
		if ts.MaxFrameBytes > 0 {
			sizes := fmt.Sprintf("  frame sizes: %d to %d bytes, %d distinct", ts.MinFrameBytes, ts.MaxFrameBytes, ts.DistinctFrameSizes)
			if ts.FrameSizeChanges > 0 {
				sizes += fmt.Sprintf(", %d change(s), the first at %s", ts.FrameSizeChanges, FmtMs(ts.FirstFrameSizeChangeMs))
			}
			fmt.Println(sizes)
		}
		if ts.Type == string(mkv.VideoTrack) && ts.MaxGopFrames > 0 {
			fmt.Printf("  GOP: min %d, max %d, avg %.1f frames; keyframe every ~%dms (max %dms at %s); reordered=%v\n",
				ts.MinGopFrames, ts.MaxGopFrames, ts.AvgGopFrames, ts.KeyframeEveryMsAvg,
				ts.MaxKeyframeGapMs, FmtMs(ts.MaxKeyframeGapAtMs), ts.Reordered)
		}
	}

	if len(r.Warnings) > 0 {
		fmt.Println("\nWarnings:")
		for _, w := range r.Warnings {
			fmt.Println("  - " + w)
		}
	}
}
