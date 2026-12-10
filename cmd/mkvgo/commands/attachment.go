package commands

import (
	"fmt"

	"github.com/gravity-zero/mkvgo/matroska"
)

// CmdAddAttachment adds a file (font, cover art, …) as a Matroska attachment.
// The MIME type is sniffed from the content when -mime is not given.
func CmdAddAttachment(args []string) {
	usage := CmdUsage["add-attachment"]
	source := ""
	var outPath, attPath, name, mime string
	var rest []string
	fl := newFlags("add-attachment")
	fl.String(&outPath, "-o")
	fl.String(&name, "-name")
	fl.String(&mime, "-mime")
	rest = fl.Parse(args)
	if len(rest) < 2 || outPath == "" {
		FatalUsage("usage: " + usage)
	}
	source, attPath = rest[0], rest[1]
	refuseMP4("add-attachment", source, "an MP4 holds no attachment but a cover image; `mkvgo edit` with a Matroska output attaches files to its tracks ('{\"attachments\":{\"add\":[...]}}')")
	guardOutput(outPath, source, attPath)

	att, err := matroska.AttachmentFromFile(cliCtx, attPath)
	if err != nil {
		FatalErr(err)
	}
	if name != "" {
		att.Name = name
	}
	if mime != "" {
		att.MIMEType = mime
	}

	err = matroska.AddAttachment(cliCtx, source, outPath, att, writeOptions())
	ClearProgress()
	if err != nil {
		FatalErr(err)
	}
	fmt.Printf("attached %s (%s, %s) → %s\n", att.Name, att.MIMEType, FormatBytes(att.Size), outPath)
}

// CmdRemoveAttachment removes an attachment by ID or by exact name.
func CmdRemoveAttachment(args []string) {
	usage := CmdUsage["remove-attachment"]
	var outPath string
	var rest []string
	fl := newFlags("remove-attachment")
	fl.String(&outPath, "-o")
	rest = fl.Parse(args)
	if len(rest) < 2 || outPath == "" {
		FatalUsage("usage: " + usage)
	}
	source, target := rest[0], rest[1]
	refuseMP4("remove-attachment", source, "an MP4 holds no attachment but a cover image, which `mkvgo attachments` lists")
	guardOutput(outPath, source)

	// RemoveAttachment resolves the target BEFORE writing anything, so a bad
	// ID/name fails without leaving an output file behind.
	err := matroska.RemoveAttachment(cliCtx, source, outPath, target,
		writeOptions())
	ClearProgress()
	if err != nil {
		Fatal(fmt.Sprintf("%v (use `mkvgo attachments` to list them)", err))
	}
	fmt.Printf("removed attachment %s → %s\n", target, outPath)
}
