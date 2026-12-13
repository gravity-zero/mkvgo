package commands

import (
	"context"
	"encoding/hex"
	"fmt"
	"os"
	"strconv"

	"github.com/gravity-zero/mkvgo/mp4"
)

// watermarkPlan is what watermark-segment and forensic-segment serve from.
type watermarkPlan interface {
	NumSegments() int
	SegmentName(n int) string
	Resource(ctx context.Context, name string) ([]byte, string, error)
}

// watermarkResource reads what a watermark command is asked for: a video segment, by its number from 1 or by the
// name the playlist gives it, returned as its index; or a resource every session shares, by its name, returned as
// its bytes with index -1.
func watermarkResource(what string, plan watermarkPlan) (seg int, shared []byte) {
	if n, err := strconv.Atoi(what); err == nil {
		if n < 1 || n > plan.NumSegments() {
			Fatal(fmt.Sprintf("segment %d out of range (1..%d)", n, plan.NumSegments()))
		}
		return n - 1, nil
	}
	for i := 0; i < plan.NumSegments(); i++ {
		if plan.SegmentName(i) == what {
			return i, nil
		}
	}
	data, _, err := plan.Resource(cliCtx, what)
	if err != nil {
		Fatal(fmt.Sprintf("%v (a resource is master, playlist, init, a segment number 1..%d, or a name the playlists give)", err, plan.NumSegments()))
	}
	return -1, data
}

// CmdWatermarkSegment serves one resource of a forensic A/B session-watermarking
// presentation: two GOP-aligned encodes of one title (variant A and B) served as
// one HLS stream whose per-segment bytes come from A or B by a per-viewer bit.
// The manifest (master/playlist/init) is shared; a media segment N is drawn from
// A by default, from B with --variant B, or routed by bit N of --pattern (hex,
// LSB-first). The caller owns the code assignment - which session gets which
// pattern, and collusion-resistant codes.
//
//	mkvgo watermark-segment <a.mkv> <b.mkv> <master|playlist|init|N> \
//	    [--variant A|B] [--pattern <hex>] [-o out] [-segment 6]
func CmdWatermarkSegment(args []string) {
	var outPath, variant, patternHex string
	var segMs int64
	var rest []string
	fl := newFlags("watermark-segment")
	fl.String(&outPath, "-o")
	fl.Func(func(v string) {
		segMs = parseSegmentSeconds(v)
	}, "-segment", "--segment")
	fl.String(&variant, "--variant")
	fl.String(&patternHex, "--pattern")
	rest = fl.Parse(args)
	if len(rest) < 3 {
		FatalUsage("usage: " + CmdUsage["watermark-segment"])
	}
	srcA, srcB, what := rest[0], rest[1], rest[2]

	opts := mp4.Options{FS: sourceFS(srcA), SegmentMs: segMs}
	plan, err := mp4.PlanWatermark(cliCtx, srcA, srcB, opts)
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
	guardOutput(outPath, srcA, srcB)
	if err := os.WriteFile(outPath, data, 0o644); err != nil {
		FatalErr(err)
	}
	fmt.Fprintf(os.Stderr, "%s -> %s (%d bytes, %d segments)\n", what, outPath, len(data), plan.NumSegments())
}

// watermarkVariant decides whether segment n is drawn from variant B, from
// either an explicit --variant A|B or bit n of a --pattern hex string.
func watermarkVariant(variant, patternHex string, n int) (bool, error) {
	if patternHex != "" {
		pat, err := hex.DecodeString(patternHex)
		if err != nil {
			return false, fmt.Errorf("invalid --pattern (hex): %v", err)
		}
		byteIdx := n / 8
		return byteIdx < len(pat) && pat[byteIdx]&(1<<(uint(n)%8)) != 0, nil
	}
	switch variant {
	case "", "A", "a":
		return false, nil
	case "B", "b":
		return true, nil
	}
	return false, fmt.Errorf("--variant must be A or B, got %q", variant)
}
