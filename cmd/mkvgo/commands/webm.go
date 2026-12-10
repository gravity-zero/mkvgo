package commands

import (
	"fmt"
	"os"
	"strings"

	"github.com/gravity-zero/mkvgo/matroska"
	"github.com/gravity-zero/mkvgo/mkv"
)

// CmdToWebM remuxes an MKV/WebM file to a WebM file. It copies the media
// verbatim, rejects sources whose codecs fall outside the WebM subset
// (VP8/VP9/AV1, Vorbis/Opus, WebVTT), and drops non-WebM elements
// (chapters/attachments/tags) - warning about the ones actually present.
func CmdToWebM(args []string) {
	newFlags("CmdToWebM").Parse(args)
	if len(args) < 2 {
		FatalUsage("usage: mkvgo to-webm <input.mkv> <output.webm>")
	}
	src, dst := args[0], args[1]
	refuseMP4("to-webm", src, "`mkvgo mux -o out.webm <file>:<trackID> ...` writes a WebM from the tracks of an MP4")
	guardOutput(dst, src)

	// Warn about the non-WebM elements this remux will drop, so the loss is
	// explicit at run time (not only in the docs).
	if c, err := matroska.OpenMeta(cliCtx, src); err == nil {
		if dropped := mkv.WebMNonSubsetElements(c); len(dropped) > 0 {
			fmt.Fprintf(os.Stderr, "warning: %s are not carried into WebM and will be dropped\n",
				strings.Join(dropped, ", "))
		}
	}

	err := matroska.RemuxToWebM(cliCtx, src, dst, writeOptions())
	ClearProgress()
	if err != nil {
		FatalErr(err)
	}
	tellResynced(src)
	fmt.Printf("remuxed %s → %s\n", src, dst)
}
