package ops

import (
	"context"
	"fmt"
	"slices"

	"github.com/gravity-zero/mkvgo/internal/assemble"
	"github.com/gravity-zero/mkvgo/internal/oneopt"
	"github.com/gravity-zero/mkvgo/mkv"
	"github.com/gravity-zero/mkvgo/mkv/reader"
	"github.com/gravity-zero/mkvgo/mkv/writer"
)

// RemoveTrack writes dstPath: srcPath without the tracks removeIDs names, its blocks copied as they are.
func RemoveTrack(ctx context.Context, srcPath, dstPath string, removeIDs []uint64, opts ...mkv.Options) (err error) {
	if err := oneopt.Check(opts); err != nil {
		return err
	}
	fs := mkv.FSFrom(opts)
	c, err := reader.OpenWithFS(ctx, srcPath, fs, reader.WithoutAttachmentData())
	if err != nil {
		return err
	}

	remove := make(map[uint64]bool, len(removeIDs))
	for _, id := range removeIDs {
		remove[id] = true
	}

	var kept []mkv.Track
	remap := map[uint64]uint64{}
	newID := uint64(1)
	for _, t := range c.Tracks {
		if remove[t.ID] {
			continue
		}
		remap[t.ID] = newID
		t.ID = newID
		kept = append(kept, t)
		newID++
	}
	if len(kept) == 0 {
		return fmt.Errorf("cannot remove all tracks")
	}

	// A tag stops targeting the tracks removed, and is dropped when it targeted them alone: it would be an orphan
	// in the output. Tags on the file, on kept tracks, on chapters, editions or attachments survive.
	removedUIDs := map[uint64]bool{}
	for _, t := range c.Tracks {
		if remove[t.ID] {
			uid := t.UID
			if uid == 0 {
				uid = t.ID // the writer defaults a zero UID to the track ID
			}
			removedUIDs[uid] = true
		}
	}
	if len(c.Tags) > 0 {
		keptTags := c.Tags[:0]
		for _, tag := range c.Tags {
			uids := tag.TrackUIDs()
			left := slices.DeleteFunc(slices.Clone(uids), func(uid uint64) bool { return removedUIDs[uid] })
			if len(left) < len(uids) {
				tag.TargetID, tag.OtherTrackUIDs = 0, nil
				if len(left) > 0 {
					tag.TargetID, tag.OtherTrackUIDs = left[0], left[1:]
				}
				if tag.FileLevel() {
					continue
				}
			}
			keptTags = append(keptTags, tag)
		}
		c.Tags = keptTags
	}

	out, err := createOutput(fs, mkv.SyncOutputFrom(opts), dstPath, srcPath)
	if err != nil {
		return err
	}
	defer out.finish(&err) // a failed write leaves no truncated output, nor touches a file already there

	mw := writer.NewMKVWriter(out)
	mw.SetAttachmentSource(attachmentSource(fs))
	if err := writeStartLike(mw, c, kept); err != nil {
		return err
	}
	// A file with fewer tracks is not the file it came from: it gets its own
	// derived identity instead of the source's (see derivedSegmentUID).
	meta := *c
	meta.Info.SegmentUID = derivedSegmentUID(&c.Info, srcPath, "remove-track")
	if err := mw.WriteMetadata(&meta, kept, c.DurationMs); err != nil {
		return err
	}
	if err := streamToWriter(ctx, mw, srcPath, c.Info.TimecodeScale, fs, streamOpts{
		remap: remap, progress: mkv.ProgressFrom(opts),
	}); err != nil {
		return err
	}
	return mw.Finalize()
}

// AddTrack writes dstPath: srcPath with one track added (input): a track of another Matroska/WebM or MP4/MOV file (the
// sources Mux takes), or a text subtitle file (SRT, ASS/SSA) as a track.
func AddTrack(ctx context.Context, srcPath, dstPath string, input mkv.TrackInput, opts ...mkv.Options) (err error) {
	if err := oneopt.Check(opts); err != nil {
		return err
	}
	fs := mkv.FSFrom(opts)
	c, err := reader.OpenWithFS(ctx, srcPath, fs, reader.WithoutAttachmentData())
	if err != nil {
		return err
	}

	srcAdd, err := openMuxSource(ctx, input.SourcePath, fs, input.FrameRate)
	if err != nil {
		return err
	}
	srcAdd.RefuseGaps = true // it goes beside the tracks of the file
	defer func() {
		if err == nil {
			assemble.TellSkips([]mkv.TrackInput{input}, map[string]*assemble.Opened{input.SourcePath: srcAdd}, mkv.OnSkipFrom(opts))
		}
	}()
	addedTrack, err := srcAdd.Track(input.TrackID, input.SourcePath)
	if err != nil {
		return err
	}

	remap := identityRemap(c.Tracks)

	t := appendedTrack(c.Tracks, *addedTrack)
	newID := t.ID
	setLanguage(&t, input.Language)
	if input.Name != "" {
		t.Name = input.Name
	}
	t.IsDefault = input.IsDefault
	if input.IsForced != nil {
		t.IsForced = *input.IsForced
	}
	tracks := append(c.Tracks, t)

	// An added track that outlasts the source makes the output longer than the
	// source's Info declares, so that declaration has to go (when it does not,
	// keeping it preserves its sub-millisecond precision).
	meta := *c
	durationMs := c.DurationMs
	if srcAdd.DurationMs > durationMs {
		durationMs = srcAdd.DurationMs
		meta = metaForNewDuration(c)
	}
	// An added elementary stream states no length: it is not read through for one, and the duration is stated
	// again after its last block when it outlasts the source.
	late := !srcAdd.EndKnown()
	if late && c.Info.Duration == 0 {
		durationMs = heldDuration(durationMs, true)
	}
	// A file with one more track is not the file it came from (derivedSegmentUID).
	meta.Info.SegmentUID = derivedSegmentUID(&c.Info, srcPath, "add-track")

	out, err := createOutput(fs, mkv.SyncOutputFrom(opts), dstPath, append([]string{srcPath, input.SourcePath}, srcAdd.Reads...)...)
	if err != nil {
		return err
	}
	defer out.finish(&err) // a failed write leaves no truncated output, nor touches a file already there

	mw := writer.NewMKVWriter(out)
	mw.SetAttachmentSource(attachmentSource(fs))
	if err := writeStartLike(mw, c, tracks, t); err != nil {
		return err
	}
	if err := mw.WriteMetadata(&meta, tracks, durationMs); err != nil {
		return err
	}
	sources := []mergeSource{
		{path: srcPath, scale: c.Info.TimecodeScale, remap: remap},
		mergeSourceOf(srcAdd, input.SourcePath, map[uint64]uint64{addedTrack.ID: newID}),
	}
	if _, err := streamMergeToWriter(ctx, mw, c.Info.TimecodeScale, fs, sources, mkv.ProgressFrom(opts)); err != nil {
		return err
	}
	if late && srcAdd.DurationMs > c.DurationMs {
		if err := mw.RestateDuration(srcAdd.DurationMs); err != nil {
			return err
		}
	}
	return mw.Finalize()
}

// EditMetadata writes dstPath: srcPath with its metadata as edit leaves the Container read from it, the blocks
// copied as they are.
func EditMetadata(ctx context.Context, srcPath, dstPath string, edit func(*mkv.Container), opts ...mkv.Options) (err error) {
	if err := oneopt.Check(opts); err != nil {
		return err
	}
	fs := mkv.FSFrom(opts)
	c, err := reader.OpenWithFS(ctx, srcPath, fs, reader.WithoutAttachmentData())
	if err != nil {
		return err
	}

	if err := applyEdit(c, edit); err != nil {
		return err
	}
	syncDurationMs(c)

	out, err := createOutput(fs, mkv.SyncOutputFrom(opts), dstPath, append([]string{srcPath}, attachmentPaths(c.Attachments)...)...)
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

	progress := mkv.ProgressFrom(opts)

	// Fast path: copy clusters verbatim and rebuild only the Cues index.
	// Falls back on unknown-size clusters (streaming files) only.
	// When a progress callback is provided, reindexFastCopy reports progress
	// per cluster using the source file size as the total.
	var totalBytes int64
	if progress != nil {
		if stat, _ := fs.DoStat(srcPath); stat != nil {
			totalBytes = stat.Size()
		}
	}
	fastErr := reindexFastCopy(mw, srcPath, c.Info.TimecodeScale, fs, progress, totalBytes, videoTrackSet(c.Tracks))
	if fastErr == nil {
		return mw.Finalize()
	}
	if fastErr != errUnknownSizeCluster && fastErr != errUnreadableHead {
		return fastErr
	}
	// Nothing written yet (a live source, or junk ahead of the media): fall
	// through to streamToWriter.

	if err := streamToWriter(ctx, mw, srcPath, c.Info.TimecodeScale, fs, streamOpts{
		remap: identityRemap(c.Tracks), progress: progress,
	}); err != nil {
		return err
	}
	return mw.Finalize()
}

// ExtractAttachment writes the payload of attachment attachID of srcPath to outPath.
func ExtractAttachment(ctx context.Context, srcPath string, attachID uint64, outPath string, opts ...mkv.Options) error {
	if err := oneopt.Check(opts); err != nil {
		return err
	}
	fs := mkv.FSFrom(opts)
	if err := refuseInput(fs, outPath, srcPath); err != nil {
		return err
	}
	c, err := reader.OpenWithFS(ctx, srcPath, fs)
	if err != nil {
		return err
	}
	for _, a := range c.Attachments {
		if a.ID == attachID {
			return fs.DoWriteFile(outPath, a.Data, 0644)
		}
	}
	return fmt.Errorf("attachment %d not found", attachID)
}

// appendedTrack is t numbered after every track of tracks, under a TrackUID none of them has: numbering by count
// gave a source with tracks 1 and 3 a second track 3, and a track added from the same file kept its UID.
func appendedTrack(tracks []mkv.Track, t mkv.Track) mkv.Track {
	uids := make(map[uint64]bool, len(tracks))
	var maxID, maxUID uint64
	for _, x := range tracks {
		uid := x.UID
		if uid == 0 {
			uid = x.ID // the writer's default
		}
		uids[uid] = true
		maxID, maxUID = max(maxID, x.ID), max(maxUID, uid)
	}
	t.ID = maxID + 1
	if uid := t.UID; uid == 0 && uids[t.ID] || uid != 0 && uids[uid] {
		t.UID = maxUID + 1
	}
	return t
}
