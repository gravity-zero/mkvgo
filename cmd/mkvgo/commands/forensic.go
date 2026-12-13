package commands

import (
	"fmt"
	"os"

	"github.com/gravity-zero/mkvgo/mp4"
)

// CmdForensicSegment serves one resource of a SINGLE-SOURCE forensic A/B
// session-watermarking presentation: variant A segments are the source's
// ordinary HLS segments, variant B segments have one disposable H.264 frame
// dropped (timing-compensated, so the manifest and durations are shared).
// A media segment N is drawn from A by default, from B with --variant B, or
// routed by bit N of --pattern (hex, LSB-first). --distinct prints, instead
// of bytes, whether segment N carries a watermark bit at all.
//
//	mkvgo forensic-segment <src.mkv|mp4> <master|playlist|init|N> \
//	    [--variant A|B] [--pattern <hex>] [--distinct] [-o out] [-segment 6]
func CmdForensicSegment(args []string) {
	var outPath, variant, patternHex string
	var segMs int64
	var distinct bool
	var rest []string
	fl := newFlags("forensic-segment")
	fl.String(&outPath, "-o")
	fl.Func(func(v string) {
		segMs = parseSegmentSeconds(v)
	}, "-segment", "--segment")
	fl.String(&variant, "--variant")
	fl.String(&patternHex, "--pattern")
	fl.Bool(&distinct, "--distinct")
	rest = fl.Parse(args)
	if len(rest) < 2 {
		FatalUsage("usage: " + CmdUsage["forensic-segment"])
	}
	src, what := rest[0], rest[1]

	opts := mp4.Options{FS: sourceFS(src), SegmentMs: segMs}
	plan, err := mp4.PlanForensic(cliCtx, src, opts)
	if err != nil {
		FatalErr(err)
	}

	var data []byte
	switch what {
	case "master":
		data = plan.MasterPlaylist()
	case "playlist":
		data = plan.MediaPlaylist()
	case "init":
		data = plan.InitSegment()
	default:
		seg, shared := watermarkResource(what, plan)
		if seg < 0 {
			data = shared
			break
		}
		if distinct {
			d, derr := plan.Distinct(cliCtx, seg)
			if derr != nil {
				Fatal(derr.Error())
			}
			fmt.Printf("segment %d distinct: %v\n", seg+1, d)
			return
		}
		fromB, serr := watermarkVariant(variant, patternHex, seg)
		if serr != nil {
			FatalUsage(serr.Error())
		}
		data, err = plan.Segment(cliCtx, seg, fromB)
		if err != nil {
			FatalErr(err)
		}
	}

	if outPath == "" || outPath == "-" {
		if _, err := os.Stdout.Write(data); err != nil {
			FatalErr(err)
		}
		return
	}
	guardOutput(outPath, src)
	if err := os.WriteFile(outPath, data, 0o644); err != nil {
		FatalErr(err)
	}
	fmt.Fprintf(os.Stderr, "%s -> %s (%d bytes, %d segments)\n", what, outPath, len(data), plan.NumSegments())
}
