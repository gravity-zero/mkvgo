package mp4

import (
	"context"

	"github.com/gravity-zero/mkvgo/internal/assemble"
	"github.com/gravity-zero/mkvgo/internal/oneopt"
	"github.com/gravity-zero/mkvgo/mkv"
)

// MuxOptionsFrom fills the options that mux the MP4/MOV srcPath again as it is: every track its metadata lists,
// in the file's order, with its language, name and default flag, the title, the chapters, the tags and the cover
// (the covr as OpenMeta lists it, cover.jpg or cover.png, its payload in memory). OutputPath is left to the caller,
// who edits the rest before Mux; the tracks answer to the same IDs in mp4.Mux and matroska.Mux.
func MuxOptionsFrom(ctx context.Context, srcPath string, opts ...Options) (mkv.MuxOptions, error) {
	if err := oneopt.Check(opts); err != nil {
		return mkv.MuxOptions{}, err
	}
	c, _, err := OpenMeta(ctx, srcPath, opts...)
	if err != nil {
		return mkv.MuxOptions{}, err
	}
	mo := mkv.MuxOptions{Title: c.Info.Title, Chapters: c.Chapters, Tags: c.Tags, Attachments: c.Attachments}
	mo.Tracks = assemble.TrackInputs(srcPath, c.Tracks)
	return mo, nil
}
