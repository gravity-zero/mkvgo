package ops

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"strings"

	"github.com/gravity-zero/mkvgo/internal/assemble"
	"github.com/gravity-zero/mkvgo/internal/oneopt"
	"github.com/gravity-zero/mkvgo/mkv"
	"github.com/gravity-zero/mkvgo/mkv/reader"
	"github.com/gravity-zero/mkvgo/mkv/subtitle"
)

// MergeASS writes dstPath: srcPath with the ASS/SSA file assPath added as a subtitle track, its styles kept,
// with the given language and name. The ASS file is read through the FS of the options, as the source is.
func MergeASS(ctx context.Context, srcPath, assPath, dstPath string, lang, name string, opts ...mkv.Options) (err error) {
	if err := oneopt.Check(opts); err != nil {
		return err
	}
	fs := mkv.FSFrom(opts)
	text, err := assemble.ReadText(ctx, fs, assPath)
	if err != nil {
		return fmt.Errorf("parse ASS: %w", err)
	}
	return mergeASS(ctx, srcPath, assPath, dstPath, text, lang, name, fs, opts)
}

// mergeASS adds the ASS/SSA script text, read from assPath, to srcPath as a subtitle track.
func mergeASS(ctx context.Context, srcPath, assPath, dstPath string, text []byte, lang, name string, fs *mkv.FS, opts []mkv.Options) error {
	ass, err := subtitle.ParseASSReader(bytes.NewReader(text))
	if err != nil {
		return fmt.Errorf("parse ASS: %w", err)
	}
	if len(ass.Events) == 0 {
		return fmt.Errorf("ASS file has no dialogue events")
	}
	sub := assemble.FromASS(ass, assemble.ASSCodec(assPath))
	return mergeSubtitleTrack(ctx, srcPath, assPath, dstPath, sub, lang, name, "merge-ass", fs, opts)
}

// ExtractASS writes the ASS/SSA subtitle track trackID of srcPath to outPath as an .ass file, its header and styles
// restored from the track's CodecPrivate.
func ExtractASS(ctx context.Context, srcPath string, trackID uint64, outPath string, opts ...mkv.Options) (err error) {
	if err := oneopt.Check(opts); err != nil {
		return err
	}
	fs := mkv.FSFrom(opts)
	c, err := reader.OpenWithFS(ctx, srcPath, fs, reader.WithoutAttachmentData())
	if err != nil {
		return err
	}

	var track *mkv.Track
	for i := range c.Tracks {
		if c.Tracks[i].ID == trackID && c.Tracks[i].Type == mkv.SubtitleTrack {
			track = &c.Tracks[i]
			break
		}
	}
	if track == nil {
		return fmt.Errorf("subtitle track %d not found", trackID)
	}
	if track.Codec != "ass" && track.Codec != "ssa" {
		return fmt.Errorf("track %d is %s, not ASS/SSA", trackID, track.Codec)
	}

	f, err := fs.DoOpen(srcPath)
	if err != nil {
		return err
	}
	defer f.Close()

	br, err := reader.NewBlockReader(f, c.Info.TimecodeScale)
	if err != nil {
		return err
	}
	// Filter in the reader, not after the fact - see ExtractSubtitle: the other
	// tracks' payloads are neither delivered nor, past the read window, read.
	br.KeepTracks(trackID)
	dmg := tolerateSubtitleDamage(br, opts)

	out, err := createOutput(fs, mkv.SyncOutputFrom(opts), outPath, srcPath)
	if err != nil {
		return err
	}
	defer out.finish(&err) // a failed write leaves no truncated output, nor touches a file already there

	if len(track.CodecPrivate) > 0 {
		if _, err := fmt.Fprintf(out, "%s\n", track.CodecPrivate); err != nil {
			return fmt.Errorf("write ASS header: %w", err)
		}
	}

	q := openCues{mediaEndMs: c.DurationMs}
	for {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		blk, err := br.Next()
		if err == io.EOF {
			if fromMs, ok := dmg.skipped(); ok {
				return q.flush(fromMs, true)
			}
			return q.flush(0, false)
		}
		if err != nil {
			return err
		}
		if fromMs, ok := dmg.skipped(); ok {
			if err := q.flush(fromMs, true); err != nil {
				return err
			}
		}
		payload, err := decompressSubtitleBlock(track, blk.Data)
		if err != nil {
			return err
		}
		text := trimNulls(payload)
		if len(text) == 0 {
			continue
		}
		parts := strings.SplitN(text, ",", 3)
		if len(parts) < 3 {
			continue
		}
		endMs := int64(0)
		if blk.Duration > 0 {
			endMs = blk.Timecode + blk.Duration
		}
		start := subtitle.FormatASSTimestamp(blk.Timecode)
		if err := q.add(blk.Timecode, endMs, subtitle.FlattenASSBlock([]byte(text)), func(endMs int64) error {
			if _, err := fmt.Fprintf(out, "Dialogue: %s,%s,%s,%s\n", parts[1], start, subtitle.FormatASSTimestamp(endMs), parts[2]); err != nil {
				return fmt.Errorf("write ASS dialogue: %w", err)
			}
			return nil
		}); err != nil {
			return err
		}
	}
}
