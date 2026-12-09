package ops

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"slices"
	"strconv"
	"strings"

	"github.com/gravity-zero/mkvgo/internal/assemble"
	"github.com/gravity-zero/mkvgo/internal/elementary"
	"github.com/gravity-zero/mkvgo/internal/lang"
	"github.com/gravity-zero/mkvgo/internal/oneopt"
	"github.com/gravity-zero/mkvgo/internal/shown"
	"github.com/gravity-zero/mkvgo/internal/sniff"
	"github.com/gravity-zero/mkvgo/mkv"
	"github.com/gravity-zero/mkvgo/mkv/reader"
	"github.com/gravity-zero/mkvgo/mkv/writer"
	"github.com/gravity-zero/mkvgo/mp4"
)

// Mux writes a new file from tracks taken from one or more source files, with the metadata opts gives. A source is a
// Matroska/WebM, an MP4/MOV (its tracks numbered as mp4.OpenMeta lists them), an elementary stream or a text
// subtitle file. An OutputPath ending in .webm writes a WebM, refusing what WebM does not carry; any other a Matroska.
func Mux(ctx context.Context, opts mkv.MuxOptions, extra ...mkv.Options) (err error) {
	if err := oneopt.Check(extra); err != nil {
		return err
	}
	fs := mkv.FSFrom(extra)
	// The sources are read before the output is created: a request naming a
	// missing file or track is refused without emptying whatever already
	// sits at the output path.
	opened, err := openMuxSources(ctx, opts.Tracks, fs)
	if err != nil {
		return err
	}
	tracks, trackMap, err := buildMuxTracks(opts.Tracks, opened)
	if err != nil {
		return err
	}
	sources, timecodeScale, durationMs := buildMuxSources(opts.Tracks, trackMap, opened)

	c := &mkv.Container{
		Info: mkv.SegmentInfo{
			TimecodeScale: timecodeScale,
			Title:         opts.Title,
			MuxingApp:     "mkvgo",
			WritingApp:    "mkvgo",
		},
		Tracks:      tracks,
		Chapters:    opts.Chapters,
		Attachments: opts.Attachments,
		DurationMs:  durationMs,
	}
	tags := opts.Tags
	if opts.Edit != nil {
		// Edit runs before the output is created: a refused one leaves whatever sits at the output path as it was.
		if tags, err = editMux(c, tags, opts.Edit); err != nil {
			return err
		}
		timecodeScale = c.Info.TimecodeScale
	}
	webm := strings.HasSuffix(strings.ToLower(opts.OutputPath), ".webm")
	if webm {
		if err := checkWebMMux(c); err != nil {
			return err
		}
	}

	inputs := make([]string, 0, len(opts.Tracks))
	for _, in := range opts.Tracks {
		inputs = append(inputs, in.SourcePath)
	}
	out, err := createOutput(fs, mkv.SyncOutputFrom(extra), opts.OutputPath, append(inputs, attachmentPaths(c.Attachments)...)...)
	if err != nil {
		return fmt.Errorf("create output: %w", err)
	}
	defer out.finish(&err) // a failed write leaves no truncated output, nor touches a file already there

	mw := writer.NewMKVWriter(out)
	mw.SetAttachmentSource(attachmentSource(fs))
	start := mw.WriteStart
	if webm {
		start = func() error { return mw.WriteStartWebM(mkv.WebMDocTypeVersion(c)) }
	}
	if err := start(); err != nil {
		return err
	}
	if err := mw.WriteMetadata(c, c.Tracks, durationMs); err != nil {
		return err
	}
	stats, err := streamMergeToWriter(ctx, mw, timecodeScale, fs, sources, mkv.ProgressFrom(extra))
	if err != nil {
		return err
	}
	// One Tags element after the clusters: the caller's tags plus the
	// convention per-track statistics accumulated during the stream. The
	// SeekHead points to it, so head-only readers (WithBitrate) still find it.
	if err := mw.WriteTagsElement(append(append([]mkv.Tag{}, tags...), statsTags(c.Tracks, stats)...)); err != nil {
		return err
	}
	return mw.Finalize()
}

// checkWebMMux refuses, before the output is created, a mux to a .webm path of what WebM does not carry.
func checkWebMMux(c *mkv.Container) error {
	if len(c.Attachments) > 0 {
		return fmt.Errorf("a WebM output carries no attachments (%d asked for): leave Attachments empty, or write the output as .mkv", len(c.Attachments))
	}
	if err := mkv.ValidateWebM(c); err != nil {
		return fmt.Errorf("%w: leave those tracks out, or write the output as .mkv", err)
	}
	return nil
}

// editMux runs a Mux's Edit over c, the caller's tags in c.Tags for the call, and returns the tags it leaves: they
// are written after the clusters with the statistics, so c goes back to the writer without them.
func editMux(c *mkv.Container, tags []mkv.Tag, edit func(*mkv.Container)) ([]mkv.Tag, error) {
	c.Chapters, c.Attachments, c.Tags = slices.Clone(c.Chapters), slices.Clone(c.Attachments), slices.Clone(tags)
	n, scale := len(c.Tracks), c.Info.TimecodeScale
	if err := applyEdit(c, edit); err != nil || len(c.Tracks) != n {
		return nil, fmt.Errorf("a mux edit keeps the output's %d tracks as numbered: choose, order and add tracks through Tracks (TrackInput), not in Edit", n)
	}
	if c.Info.TimecodeScale <= 0 {
		c.Info.TimecodeScale = scale
	}
	tags, c.Tags = c.Tags, nil
	return tags, nil
}

// MuxOptionsFrom fills the options that mux srcPath again as it is: every track in the file's order with its
// language, name and default flag, the title, the chapters, the attachments and the tags, less those a mux measures
// for itself (statistics, content hash). OutputPath is left to the caller, who edits the rest before Mux.
func MuxOptionsFrom(ctx context.Context, srcPath string, opts ...mkv.Options) (mkv.MuxOptions, error) {
	if err := oneopt.Check(opts); err != nil {
		return mkv.MuxOptions{}, err
	}
	c, err := reader.OpenWithFS(ctx, srcPath, mkv.FSFrom(opts), reader.WithoutAttachmentData())
	if err != nil {
		return mkv.MuxOptions{}, err
	}
	mo := mkv.MuxOptions{
		Title:       c.Info.Title,
		Chapters:    c.Chapters,
		Tags:        planContentTags(c.Tags).kept,
		Attachments: c.Attachments,
	}
	for _, t := range c.Tracks {
		mo.Tracks = append(mo.Tracks, mkv.TrackInput{
			SourcePath: srcPath, TrackID: t.ID, Language: t.Language, Name: t.Name, IsDefault: t.IsDefault,
		})
	}
	return mo, nil
}

// statsTags builds convention per-track statistics tags (BPS, DURATION,
// NUMBER_OF_FRAMES, NUMBER_OF_BYTES), keyed by track UID - the values probers
// surfaces as TAG:BPS etc. and matroska.WithBitrate reads back head-only.
func statsTags(tracks []mkv.Track, stats map[uint64]*trackStats) []mkv.Tag {
	var out []mkv.Tag
	for _, t := range tracks {
		// A declared track that received nothing reports zero, it does not
		// vanish: that is the truth about the output, and it matches the
		// empty-stream content hash the same track gets.
		s := stats[t.ID]
		if s == nil {
			s = &trackStats{}
		}
		uid := t.UID
		if uid == 0 {
			uid = t.ID // the writer defaults a zero UID to the track ID
		}
		// A frame count and a byte count are true whatever the track's duration
		// is; only the rate and the duration itself need one. Declining the whole
		// set when a part holds a single frame of a track - so its measured
		// duration is 0 - deleted the source's statistics and put nothing back.
		names := []string{"NUMBER_OF_FRAMES", "NUMBER_OF_BYTES"}
		simple := []mkv.SimpleTag{
			{Name: "NUMBER_OF_FRAMES", Value: strconv.FormatInt(s.frames, 10)},
			{Name: "NUMBER_OF_BYTES", Value: strconv.FormatInt(s.bytes, 10)},
		}
		if dur := s.durationMs(); dur > 0 {
			names = append([]string{"BPS", "DURATION"}, names...)
			simple = append([]mkv.SimpleTag{
				{Name: "BPS", Value: strconv.FormatInt(bitsPerSecond(s.bytes, dur), 10)},
				{Name: "DURATION", Value: formatStatsDuration(dur)},
			}, simple...)
		}
		// The conventional markers that say these values are auto-generated and
		// by whom. Without them a consumer keying on _STATISTICS_TAGS treats the
		// set as hand-written. No date is stamped: mkvgo's outputs stay
		// reproducible, and a wall clock would make two identical runs differ.
		simple = append(simple,
			mkv.SimpleTag{Name: "_STATISTICS_TAGS", Value: strings.Join(names, " ")},
			mkv.SimpleTag{Name: "_STATISTICS_WRITING_APP", Value: "mkvgo"})
		out = append(out, mkv.Tag{TargetID: uid, SimpleTags: simple})
	}
	return out
}

// formatStatsDuration renders a duration the way the statistics-tag convention
// do: HH:MM:SS.nnnnnnnnn.
// bitsPerSecond is bytes*8000/durationMs without the overflow that wrote a
// NEGATIVE bitrate into the file: the product passes 2^63 at about 1.15 PB, so
// beyond that the division comes first - a rounding no real file can notice, and
// a rate that stays a rate.
func bitsPerSecond(bytes, durationMs int64) int64 {
	if durationMs <= 0 || bytes <= 0 {
		return 0
	}
	if bytes <= math.MaxInt64/8000 {
		return bytes * 8 * 1000 / durationMs
	}
	// Past ~1.15 PB the product no longer fits: divide first, and saturate
	// rather than wrap - dividing first is not enough on its own, the result
	// can still pass 2^63.
	perMs := bytes / durationMs
	if perMs > math.MaxInt64/8000 {
		return math.MaxInt64
	}
	return perMs * 8000
}

func formatStatsDuration(ms int64) string {
	return fmt.Sprintf("%02d:%02d:%02d.%09d",
		ms/3_600_000, ms/60_000%60, ms/1000%60, ms%1000*1_000_000)
}

// muxSource is one source file of a mux, opened once: the tracks it declares and how its blocks are read.
type muxSource struct {
	tracks     []mkv.Track
	scale      int64 // 0 for a source with no timebase of its own (a subtitle file)
	durationMs int64
	subtitle   *assemble.Subtitle // a text subtitle file, held whole; nil for a Matroska file
	// open, when set, opens the blocks of a source that is no Matroska file.
	open func() (assemble.Source, error)
	// dropped are the tracks of an MP4 source its remux to Matroska leaves out, named when the caller asks for one.
	dropped []mp4.DroppedTrack
}

// openMuxSource opens path as a Matroska/WebM file or, failing that, by its content as an MP4/MOV, an elementary
// stream or a text subtitle file (SRT, ASS/SSA, WebVTT); a file that is none keeps the Matroska reader's word on it.
func openMuxSource(ctx context.Context, path string, fs *mkv.FS) (*muxSource, error) {
	c, err := reader.OpenWithFS(ctx, path, fs, reader.WithoutAttachmentData())
	if err == nil {
		return &muxSource{tracks: c.Tracks, scale: c.Info.TimecodeScale, durationMs: c.DurationMs}, nil
	}
	head, fs, herr := sniff.Head(ctx, path, fs, elementary.SniffLen)
	if herr != nil || len(head) == 0 {
		return nil, err
	}
	if mp4.OpensLikeISOBMFF(head) {
		return openMP4Source(ctx, path, fs)
	}
	if format := elementary.Sniff(head); format != "" {
		return openElementarySource(ctx, path, fs, format)
	}
	sub, serr := readSubtitleSource(ctx, path, fs, head)
	if serr != nil {
		return nil, serr
	}
	if sub == nil {
		return nil, err
	}
	return &muxSource{tracks: []mkv.Track{sub.Track}, durationMs: sub.EndMs(), subtitle: sub}, nil
}

// elementaryFile is an elementary stream file read as a source.
type elementaryFile struct {
	elementary.Stream
	f mkv.ReadSeekCloser
}

func (e *elementaryFile) Close() error { return e.f.Close() }

// openElementary opens the elementary stream file at path, of the format its head showed.
func openElementary(ctx context.Context, path string, fs *mkv.FS, format string) (*elementaryFile, error) {
	f, err := fs.DoOpenContext(ctx, path)
	if err != nil {
		return nil, err
	}
	st, err := elementary.Open(format, f)
	if err != nil {
		f.Close()
		return nil, err
	}
	return &elementaryFile{Stream: st, f: f}, nil
}

// openElementarySource reads the elementary stream at path through once for its track and where its last frame
// ends, which the output declares before its blocks are written; the mux reads it again for the frames.
func openElementarySource(ctx context.Context, path string, fs *mkv.FS, format string) (*muxSource, error) {
	e, err := openElementary(ctx, path, fs, format)
	if err != nil {
		return nil, err
	}
	defer e.Close()
	track := e.Track()
	var end int64
	for {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		blk, err := e.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, err
		}
		end = max(end, blk.Timecode+max(blk.Duration, (track.DefaultDurationNs+500000)/1000000))
	}
	open := func() (assemble.Source, error) { return openElementary(ctx, path, fs, format) }
	return &muxSource{tracks: []mkv.Track{track}, durationMs: end, open: open}, nil
}

// openMP4Source reads the movie header of the MP4/MOV at path for the tracks and the duration its remux to Matroska
// declares; the mux opens it again for the blocks. A track the remux cannot carry is left out and remembered. The
// tracks answer to the IDs the file's metadata gives them (mp4.OpenMeta, `mkvgo tracks`), which count such a track.
func openMP4Source(ctx context.Context, path string, fs *mkv.FS) (*muxSource, error) {
	meta, _, err := mp4.OpenMetaWithFS(ctx, path, fs)
	if err != nil {
		return nil, err
	}
	listed := make(map[uint64]uint64, len(meta.Tracks)) // the file's own track ID -> the ID its metadata lists
	for _, t := range meta.Tracks {
		listed[t.FileTrackID] = t.ID
	}
	src := &muxSource{scale: mkv.DefaultTimecodeScale}
	bs, err := mp4.OpenBlocks(ctx, path, mp4.Options{FS: fs, SkipUnsupported: true,
		OnDrop: func(d mp4.DroppedTrack) { src.dropped = append(src.dropped, d) }})
	if err != nil {
		return nil, err
	}
	c := bs.Container()
	src.tracks, src.durationMs = slices.Clone(c.Tracks), c.DurationMs
	if err := bs.Close(); err != nil {
		return nil, err
	}
	numbers := make(map[uint64]uint64, len(src.tracks)) // a block's track number -> the listed ID
	for i := range src.tracks {
		t := &src.tracks[i]
		id, ok := listed[t.FileTrackID]
		if !ok {
			return nil, fmt.Errorf("%s: track %d of the file is not among the tracks its metadata lists", shown.Path(path), t.FileTrackID)
		}
		numbers[t.ID], t.ID = id, id
	}
	src.open = func() (assemble.Source, error) {
		bs, err := mp4.OpenBlocks(ctx, path, mp4.Options{FS: fs, SkipUnsupported: true})
		if err != nil {
			return nil, err
		}
		return &renumbered{Source: bs, numbers: numbers}, nil
	}
	return src, nil
}

// renumbered hands out a source's blocks under other track numbers.
type renumbered struct {
	assemble.Source
	numbers map[uint64]uint64
}

func (r *renumbered) Next() (mkv.Block, error) {
	b, err := r.Source.Next()
	b.TrackNumber = r.numbers[b.TrackNumber]
	return b, err
}

// subtitleSniffBytes is how much of a file says whether it is text, before a mux reads it whole as a subtitle.
const subtitleSniffBytes = 4096

// readSubtitleSource reads path as a text subtitle file: nil when its head is not text or its content no subtitle.
func readSubtitleSource(ctx context.Context, path string, fs *mkv.FS, head []byte) (*assemble.Subtitle, error) {
	if bytes.IndexByte(head[:min(len(head), subtitleSniffBytes)], 0) >= 0 {
		return nil, nil
	}
	text, err := assemble.ReadText(ctx, fs, path)
	if err != nil {
		return nil, err
	}
	sub, err := assemble.ParseText(text, path)
	if errors.Is(err, assemble.ErrNotSubtitle) {
		return nil, nil
	}
	return sub, err
}

// openMuxSources opens each source file the inputs name, once.
func openMuxSources(ctx context.Context, inputs []mkv.TrackInput, fs *mkv.FS) (map[string]*muxSource, error) {
	opened := make(map[string]*muxSource)
	for _, inp := range inputs {
		if opened[inp.SourcePath] != nil {
			continue
		}
		src, err := openMuxSource(ctx, inp.SourcePath, fs)
		if err != nil {
			return nil, fmt.Errorf("open %s: %w", shown.Path(inp.SourcePath), err)
		}
		opened[inp.SourcePath] = src
	}
	return opened, nil
}

// mergeSource is the source at path as an input of the merge, remap naming the output number of each track taken.
func (s *muxSource) mergeSource(path string, remap map[uint64]uint64) mergeSource {
	ms := mergeSource{path: path, scale: s.scale, remap: remap}
	ms.open = s.open
	if sub := s.subtitle; sub != nil {
		ms.open = func() (assemble.Source, error) { return assemble.Blocks(sub.Blocks), nil }
	}
	return ms
}

// track is the source's track id; 0 is the only track of a source that holds one.
func (s *muxSource) track(id uint64, path string) (*mkv.Track, error) {
	if id == 0 && len(s.tracks) == 1 {
		return &s.tracks[0], nil
	}
	for i := range s.tracks {
		if s.tracks[i].ID == id && id != 0 {
			return &s.tracks[i], nil
		}
	}
	if id == 0 {
		return nil, fmt.Errorf("%s holds %d tracks: name the one to take by its track ID", shown.Path(path), len(s.tracks))
	}
	if len(s.dropped) > 0 {
		return nil, fmt.Errorf("track %d of %s is not one a mux can take (it takes %d, numbered as `mkvgo tracks` lists them); left out: %s",
			id, shown.Path(path), len(s.tracks), droppedList(s.dropped))
	}
	return nil, fmt.Errorf("track %d not found in %s", id, shown.Path(path))
}

// droppedList names each track an MP4 source leaves out, by its own track ID, with its codec and why.
func droppedList(dropped []mp4.DroppedTrack) string {
	parts := make([]string, len(dropped))
	for i, d := range dropped {
		parts[i] = fmt.Sprintf("MP4 track %d (%s): %s", d.ID, d.Codec, d.Reason)
	}
	return strings.Join(parts, "; ")
}

// buildMuxTracks is the output's tracks, one per input in the inputs' order, and the output number of each.
func buildMuxTracks(inputs []mkv.TrackInput, opened map[string]*muxSource) ([]mkv.Track, map[trackKey]uint64, error) {
	var tracks []mkv.Track
	trackMap := make(map[trackKey]uint64)
	nextID := uint64(1)

	for _, inp := range inputs {
		srcTrack, err := opened[inp.SourcePath].track(inp.TrackID, inp.SourcePath)
		if err != nil {
			return nil, nil, err
		}

		t := *srcTrack
		t.ID = nextID
		setLanguage(&t, inp.Language)
		if inp.Name != "" {
			t.Name = inp.Name
		}
		t.IsDefault = inp.IsDefault
		if inp.IsForced != nil {
			t.IsForced = *inp.IsForced
		}

		trackMap[trackKey{inp.SourcePath, srcTrack.ID}] = nextID
		tracks = append(tracks, t)
		nextID++
	}
	return tracks, trackMap, nil
}

type trackKey struct {
	path    string
	trackID uint64
}

// buildMuxSources groups the track inputs by source file (each becomes one
// mergeSource with a track remap) and returns them along with the output
// TimecodeScale and duration -- read from source metadata, so no blocks are
// loaded. streamMergeToWriter then merges them with bounded memory.
func buildMuxSources(inputs []mkv.TrackInput, trackMap map[trackKey]uint64, opened map[string]*muxSource) ([]mergeSource, int64, int64) {
	order := make([]string, 0, len(inputs))
	remaps := make(map[string]map[uint64]uint64)
	for _, inp := range inputs {
		rm, ok := remaps[inp.SourcePath]
		if !ok {
			rm = make(map[uint64]uint64)
			remaps[inp.SourcePath] = rm
			order = append(order, inp.SourcePath)
		}
		src, _ := opened[inp.SourcePath].track(inp.TrackID, inp.SourcePath)
		rm[src.ID] = trackMap[trackKey{inp.SourcePath, src.ID}]
	}

	var timecodeScale, durationMs int64
	sources := make([]mergeSource, 0, len(order))
	for _, path := range order {
		src := opened[path]
		if timecodeScale == 0 {
			timecodeScale = src.scale
		}
		durationMs = max(durationMs, src.durationMs)
		sources = append(sources, src.mergeSource(path, remaps[path]))
	}
	if timecodeScale == 0 {
		timecodeScale = 1000000
	}
	return sources, timecodeScale, durationMs
}

// setLanguage gives t the language lang, when set; a language that changes drops the BCP-47 tag that would take
// precedence over it, one passed through unchanged (merge passes every track's own) keeps it.
func setLanguage(t *mkv.Track, language string) {
	t.Language, t.LanguageBCP47 = lang.Set(t.Language, t.LanguageBCP47, language)
}

// applyEdit runs an edit callback over c, then drops the BCP-47 tag of every track whose language the callback
// changed but whose tag it left: the tag takes precedence, and would keep the old language in effect. A callback
// that leaves a track of the file out, removed or renumbered, is refused: an edit copies the blocks as they are.
func applyEdit(c *mkv.Container, edit func(*mkv.Container)) error {
	before := make(map[uint64][2]string, len(c.Tracks))
	ids := make([]uint64, 0, len(c.Tracks))
	for _, t := range c.Tracks {
		before[t.ID] = [2]string{t.Language, t.LanguageBCP47}
		ids = append(ids, t.ID)
	}
	edit(c)
	kept := make(map[uint64]bool, len(c.Tracks))
	for i := range c.Tracks {
		t := &c.Tracks[i]
		kept[t.ID] = true
		if b, ok := before[t.ID]; ok {
			t.LanguageBCP47 = lang.Edited(b[0], b[1], t.Language, t.LanguageBCP47)
		}
	}
	for _, id := range ids {
		if !kept[id] {
			return fmt.Errorf("an edit keeps the tracks of the file (track %d is left out, and its blocks would stay with no track to belong to): remove a track with remove-track or mux (RemoveTrack, Mux)", id)
		}
	}
	return nil
}
