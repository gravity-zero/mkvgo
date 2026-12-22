package ops

import (
	"context"
	"fmt"

	"github.com/gravity-zero/mkvgo/internal/oneopt"
	"github.com/gravity-zero/mkvgo/internal/shown"
	"github.com/gravity-zero/mkvgo/mkv"
	"github.com/gravity-zero/mkvgo/mkv/reader"
)

// Merge combines the selected tracks of several inputs into one file.
//
// Metadata policy (first-wins): the output's title, chapters, tags and
// attachments come from the FIRST input only; the other inputs contribute
// tracks, not metadata.
func Merge(ctx context.Context, opts mkv.MergeOptions, extra ...mkv.Options) error {
	if err := oneopt.Check(extra); err != nil {
		return err
	}
	fs := mkv.FSFrom(extra)
	if err := refuseInput(fs, opts.OutputPath, mergePaths(opts.Inputs)...); err != nil {
		return err // every input counts, the one that only carries the attachments too
	}
	if len(opts.Inputs) == 0 {
		return fmt.Errorf("no inputs")
	}
	// Honour MergeOptions.Progress unless Options.Progress is already set.
	if opts.Progress != nil && mkv.ProgressFrom(extra) == nil {
		if len(extra) == 0 {
			extra = []mkv.Options{{Progress: opts.Progress}}
		} else {
			o := extra[0] // copy, do not mutate the caller's value
			o.Progress = opts.Progress
			extra = append([]mkv.Options{o}, extra[1:]...)
		}
	}

	var trackInputs []mkv.TrackInput
	for _, inp := range opts.Inputs {
		c, err := reader.OpenWithFS(ctx, inp.SourcePath, fs, reader.WithoutAttachmentData())
		if err != nil {
			return shown.Opening(inp.SourcePath, err)
		}

		want := make(map[uint64]bool)
		if len(inp.TrackIDs) > 0 {
			for _, id := range inp.TrackIDs {
				want[id] = true
			}
		}

		for _, t := range c.Tracks {
			if len(want) > 0 && !want[t.ID] {
				continue
			}
			trackInputs = append(trackInputs, mkv.TrackInput{
				SourcePath: inp.SourcePath,
				TrackID:    t.ID,
				Language:   t.Language,
				Name:       t.Name,
				IsDefault:  t.IsDefault,
			})
		}
	}

	if len(trackInputs) == 0 {
		return fmt.Errorf("no tracks selected")
	}

	first, err := reader.OpenWithFS(ctx, opts.Inputs[0].SourcePath, fs, reader.WithoutAttachmentData())
	if err != nil {
		return err
	}
	muxOpts := mkv.MuxOptions{
		OutputPath:  opts.OutputPath,
		Tracks:      trackInputs,
		Title:       first.Info.Title,
		Chapters:    first.Chapters,
		Tags:        planContentTags(first.Tags).kept, // the mux measures the statistics itself: the first input's would be stated twice
		Attachments: first.Attachments,
	}

	return muxReading(ctx, muxOpts, &mergeFirst{paths: mergePaths(opts.Inputs), edition: first.ChaptersEdition, others: first.OtherEditions}, extra...)
}

// MergeWithSubtitles writes dstPath: basePath with the tracks of extraSources and the SRT file srtPath added as a
// subtitle track with the given language and name.
func MergeWithSubtitles(ctx context.Context, basePath, srtPath, dstPath string, srtLang, srtName string, extraSources []mkv.MergeInput, opts ...mkv.Options) error {
	if err := oneopt.Check(opts); err != nil {
		return err
	}
	fs := mkv.FSFrom(opts)
	if err := refuseInput(fs, dstPath, append([]string{basePath, srtPath}, mergePaths(extraSources)...)...); err != nil {
		return err
	}
	if len(extraSources) == 0 {
		return MergeSubtitle(ctx, basePath, srtPath, dstPath, srtLang, srtName, opts...)
	}

	tmpPath := dstPath + ".tmp"
	if _, err := fs.DoStat(tmpPath); err == nil {
		return fmt.Errorf("%s already exists and the merge needs it for its temporary file: move it, or write the output elsewhere", shown.Path(tmpPath))
	}
	// Each step writes through a temporary file of its own, which no file of the merge may be, whichever step reads it.
	all := append([]string{basePath, srtPath}, mergePaths(extraSources)...)
	for _, out := range []string{tmpPath, dstPath} {
		if err := tempIsInput(fs, out, all); err != nil {
			return err
		}
	}
	defer func() { _ = fs.DoRemove(tmpPath) }()

	inputs := append([]mkv.MergeInput{{SourcePath: basePath}}, extraSources...)
	if err := Merge(ctx, mkv.MergeOptions{OutputPath: tmpPath, Inputs: inputs}, opts...); err != nil {
		return err
	}

	return MergeSubtitle(ctx, tmpPath, srtPath, dstPath, srtLang, srtName, opts...)
}

// mergePaths are the source paths of merge inputs.
func mergePaths(inputs []mkv.MergeInput) []string {
	paths := make([]string, len(inputs))
	for i, in := range inputs {
		paths[i] = in.SourcePath
	}
	return paths
}
