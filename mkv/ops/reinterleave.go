package ops

import (
	"context"

	"github.com/gravity-zero/mkvgo/internal/oneopt"
	"github.com/gravity-zero/mkvgo/mkv"
	"github.com/gravity-zero/mkvgo/mkv/reader"
	"github.com/gravity-zero/mkvgo/mkv/writer"
)

// Reinterleave writes dstPath: srcPath with its blocks in the order of their time across the tracks, whatever
// order the file stores them in. It is the repair of a file stored in blocks - minutes of video, then the same
// minutes of audio - whose Cluster timestamps step back (AnalyzeReport.ClusterTimecodeBackstepMs) and which
// Mux, Merge and AddTrack refuse.
//
// Every track is followed through the file by its own reader, so the file is read once per track, and the
// memory held is one frame per track and the cluster being written, whatever the size of the stored blocks. The
// frames, their bytes and their order within a track are the source's; so are the tracks, the title, the
// chapters, the tags and the attachments. The clusters and the Cues are written anew, as every rewrite of blocks
// writes them: the laced frames of a track that states a frame duration go out one a block (the frame count is
// kept, the block count grows), and block times go through milliseconds, exact on the 1 ms timebase and within a
// millisecond on a finer one.
func Reinterleave(ctx context.Context, srcPath, dstPath string, opts ...mkv.Options) (err error) {
	if err := oneopt.Check(opts); err != nil {
		return err
	}
	fs := mkv.FSFrom(opts)
	c, err := reader.OpenWithFS(ctx, srcPath, fs, reader.WithoutAttachmentData())
	if err != nil {
		return err
	}
	out, err := createOutput(fs, mkv.SyncOutputFrom(opts), dstPath, srcPath)
	if err != nil {
		return err
	}
	defer out.finish(&err) // a failed write leaves no truncated output, nor touches a file already there

	mw := writer.NewMKVWriter(out)
	mw.SetAttachmentSource(attachmentSource(fs))
	if err := writeStartLike(mw, c, c.Tracks); err != nil {
		return err
	}
	if err := mw.WriteMetadata(c, c.Tracks, c.DurationMs); err != nil {
		return err
	}
	sources := make([]mergeSource, 0, len(c.Tracks))
	for _, t := range c.Tracks {
		sources = append(sources, mergeSource{
			path: srcPath, scale: c.Info.TimecodeScale, remap: map[uint64]uint64{t.ID: t.ID}, only: t.ID,
		})
	}
	if _, err := streamMergeToWriter(ctx, mw, c.Info.TimecodeScale, fs, sources, mkv.ProgressFrom(opts)); err != nil {
		return err
	}
	return mw.Finalize()
}
