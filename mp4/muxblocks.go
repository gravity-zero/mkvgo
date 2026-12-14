package mp4

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/gravity-zero/mkvgo/internal/assemble"
	"github.com/gravity-zero/mkvgo/internal/shown"
	"github.com/gravity-zero/mkvgo/internal/sniff"
	"github.com/gravity-zero/mkvgo/mkv"
	"github.com/gravity-zero/mkvgo/mkv/reader"
)

// openMuxSources opens each source a mux names once. An MP4/MOV, or a file whose head cannot be read (the
// sample-copying mux then says what is wrong with it), is listed in native; any other is opened as matroska.Mux
// opens it. o.FS is replaced where the sniff kept a reader, for the first open of that source; release, never nil,
// closes the readers no open took, once the mux is over.
func openMuxSources(ctx context.Context, o *Options, tracks []mkv.TrackInput) (opened map[string]*assemble.Opened, native map[string]bool, release func(), err error) {
	opened, native = map[string]*assemble.Opened{}, map[string]bool{}
	var kept []func()
	release = func() {
		for _, drop := range kept {
			drop()
		}
	}
	for _, ti := range tracks {
		path := ti.SourcePath
		if opened[path] != nil || native[path] {
			continue
		}
		head, fs, drop, err := sniff.Head(ctx, path, o.FS, textSniffBytes)
		kept = append(kept, drop)
		o.FS = fs
		if err != nil || len(head) == 0 || OpensLikeISOBMFF(head) {
			native[path] = true
			continue
		}
		// The track description RemuxToMP4 reads: colour and channels completed from the first frames.
		rate, err := assemble.FrameRateFor(tracks, path)
		if err != nil {
			return nil, nil, release, errf("mux: %w", err)
		}
		src, err := assemble.Open(ctx, path, o.FS, nil, rate, reader.WithInBandColourFallback(), reader.WithInBandChannels())
		if err != nil {
			return nil, nil, release, errf("mux: %s: %w", shown.Path(path), err)
		}
		src.RefuseGaps = len(tracks) > 1
		// The movie header states its length before the samples: an elementary stream is read through for it, but
		// where a fast start's sizing pass reads it through anyway (measuredBySizing).
		if !o.FastStart || src.Subtitle != nil || hintsRanges(o.FS, path) {
			if err := src.MeasureEnd(ctx); err != nil { // the error names the file it read
				return nil, nil, release, errf("mux: %w", err)
			}
		}
		opened[path] = src
	}
	return opened, native, release, nil
}

// measuredBySizing is whether the sources left unmeasured can stay so: a fast start of block sources alone, none
// of whose tracks is text (a cue that states no end stops at the sources' end, which the sizing pass would not
// know yet), learns each end as its sizing pass reads the source through.
func measuredBySizing(tracks []mkv.TrackInput, opened map[string]*assemble.Opened, native map[string]bool) bool {
	if len(native) > 0 {
		return false
	}
	for _, ti := range tracks {
		src := opened[ti.SourcePath]
		if st, err := sourceTrack(ti, src); src.Subtitle != nil || err != nil || st.Type == mkv.SubtitleTrack {
			return false
		}
	}
	return true
}

// measureEnds reads through the sources of tracks whose end is still unknown, in the order tracks names them.
func measureEnds(ctx context.Context, tracks []mkv.TrackInput, opened map[string]*assemble.Opened) error {
	for _, ti := range tracks {
		if src := opened[ti.SourcePath]; src != nil {
			if err := src.MeasureEnd(ctx); err != nil {
				return errf("mux: %w", err)
			}
		}
	}
	return nil
}

// sizingSource is a fast start's sizing pass over sources it measures as it reads: what a source refuses is told
// as the measuring pass told it.
type sizingSource struct{ blockSource }

func (s sizingSource) Next() (mkv.Block, error) {
	b, err := s.blockSource.Next()
	if err == nil || isSourceEnd(err) {
		return b, err
	}
	return b, sourceError{errf("mux: %w", err)}
}

// blockInput is one source of the block path and the output track of each of its tracks taken.
type blockInput struct {
	path  string
	src   *assemble.Opened
	remap map[uint64]uint64
}

// blockMux is the part of a mux the MP4 writer of RemuxToMP4 writes from blocks: tracks numbered by their place in
// MuxOptions.Tracks (1-based), planned, and the sources their blocks are merged from.
type blockMux struct {
	c      *mkv.Container
	tracks []*outTrack
	brands []string
	inputs []blockInput
	live   []assemble.Input // the sources of the pass last opened
}

// sourceTrack is the track ti names in its opened source.
func sourceTrack(ti mkv.TrackInput, src *assemble.Opened) (*mkv.Track, error) {
	if src.Subtitle != nil && ti.TrackID > 1 {
		return nil, oneTrackFile(ti.SourcePath)
	}
	return src.Track(ti.TrackID, ti.SourcePath)
}

// planBlockMux plans the tracks of opts at the places picks (0-based) for the block path. With meta, the title, tags
// and chapters of opts are set, the TrackInput overrides applied and Edit run, under the rules the sample-copying
// mux applies to them; without, the tracks go as their sources describe them, left for that mux to finish.
func planBlockMux(opts mkv.MuxOptions, picks []int, opened map[string]*assemble.Opened, tags []mkv.Tag, o Options, meta bool) (*blockMux, error) {
	m := &blockMux{}
	index := map[string]int{}
	for _, i := range picks {
		ti := opts.Tracks[i]
		src := opened[ti.SourcePath]
		st, err := sourceTrack(ti, src)
		if err != nil {
			return nil, errf("mux: %w", err)
		}
		k, ok := index[ti.SourcePath]
		if !ok {
			k = len(m.inputs)
			index[ti.SourcePath] = k
			m.inputs = append(m.inputs, blockInput{path: ti.SourcePath, src: src, remap: map[uint64]uint64{}})
		}
		if n, taken := m.inputs[k].remap[st.ID]; taken {
			return nil, errf("mux: %w", assemble.TakenTwice(st.ID, ti.SourcePath, n, uint64(i+1)))
		}
		m.inputs[k].remap[st.ID] = uint64(i + 1)
	}
	build := func(meta bool) *mkv.Container {
		c := &mkv.Container{Info: mkv.SegmentInfo{TimecodeScale: mkv.DefaultTimecodeScale}}
		for _, i := range picks {
			ti := opts.Tracks[i]
			src := opened[ti.SourcePath]
			st, _ := sourceTrack(ti, src)
			t := cloneTrack(st) // an Edit writing through a pointer reaches neither the source nor the state it is checked against
			t.ID = uint64(i + 1)
			if meta {
				trackInputOverride(ti)(&t)
			}
			c.Tracks = append(c.Tracks, t)
			c.DurationMs = max(c.DurationMs, src.DurationMs)
		}
		if meta {
			c.Info.Title, c.Tags, c.Chapters = opts.Title, cloneTags(tags), cloneChapters(opts.Chapters)
		}
		return c
	}
	m.c = build(meta)
	if meta {
		before := build(false)
		if opts.Edit != nil {
			opts.Edit(m.c)
			if len(m.c.Tracks) != len(before.Tracks) {
				return nil, errf("mux: an edit keeps the output's %d tracks: choose, order and add tracks through Tracks (TrackInput), not in Edit", len(before.Tracks))
			}
		}
		if err := checkEditable(before, m.c); err != nil {
			var u unstorable
			if opts.Edit != nil && errors.As(err, &u) {
				return nil, fmt.Errorf("%w; a mux to MKV (matroska.Mux) keeps it", errf("%w", err))
			}
			return nil, errf("%w", err)
		}
	}
	if err := m.plan(opts, opened, o); err != nil {
		return nil, err
	}
	return m, nil
}

// plan plans the output tracks of m.c under o: a track an MP4 cannot carry is refused by its place in opts.Tracks or,
// under Options.SkipUnsupported, dropped and reported.
func (m *blockMux) plan(opts mkv.MuxOptions, opened map[string]*assemble.Opened, o Options) error {
	po := o
	po.SkipUnsupported, po.Strict = true, false
	var drops []DroppedTrack
	po.OnDrop = func(d DroppedTrack) { drops = append(drops, d) }
	tracks, brands, err := planTracks(m.c, po)
	for _, d := range drops {
		if !o.SkipUnsupported {
			return errf("mux: track %d of the output (%s, from %s) cannot go into an MP4: %s; leave it out of Tracks, set Options.SkipUnsupported to drop it, or mux to MKV",
				d.ID, d.Codec, shown.Path(opts.Tracks[d.ID-1].SourcePath), d.Reason)
		}
		if err := o.drop(d); err != nil {
			return err
		}
	}
	if err != nil {
		return err
	}
	for _, t := range tracks {
		if t.isChapter {
			continue // the chapter track is planned beside the media ones: it comes from no TrackInput
		}
		// A raw video stream's frames are timed by their rank at its rate: the track states that rate itself.
		ti := opts.Tracks[t.mkv.ID-1]
		if st, err := sourceTrack(ti, opened[ti.SourcePath]); err == nil {
			if c, ok := opened[ti.SourcePath].Cadence[st.ID]; ok {
				t.cadence = newCadence(c)
			}
			// A raw MP3 lost the frame that told a decoder what to skip: the edit list says it in its place.
			if ns := opened[ti.SourcePath].PrimingNs[st.ID]; ns > 0 {
				t.mkv.CodecDelay, t.mp3Delay = ns, true
			}
		}
	}
	m.tracks, m.brands = tracks, brands
	return nil
}

// twoPass is the fast start of local sources: a lone Matroska file is sized by its block headers, and the write
// pass plans the tracks again without reporting the drops twice.
func (m *blockMux) twoPass(opts mkv.MuxOptions, opened map[string]*assemble.Opened) twoPass {
	p := twoPass{replan: func(o Options) ([]*outTrack, error) {
		again := *m
		err := again.plan(opts, opened, o)
		return again.tracks, err
	}}
	if in := m.inputs[0]; len(m.inputs) == 1 && in.src.Open == nil && in.src.Subtitle == nil {
		p.path, p.headers = in.path, m.sizeByHeaders
	}
	return p
}

// sizeByHeaders makes the pass last opened over the one Matroska source walk its block headers alone, for the
// tracks whose samples are their stored bytes.
func (m *blockMux) sizeByHeaders(_ blockSource, tracks []*outTrack) {
	f, ok := m.live[0].Source.(*assemble.File)
	ids, sized := headerSized(tracks)
	if !ok || len(sized) == 0 {
		return
	}
	own := make(map[uint64]uint64, len(m.inputs[0].remap))
	for src, out := range m.inputs[0].remap {
		own[out] = src
	}
	f.HeadersOnly(sourceIDs(own, ids), sourceIDs(own, sized))
}

// sourceIDs are the output tracks ids under the numbers their source gives them.
func sourceIDs(own map[uint64]uint64, ids []uint64) []uint64 {
	out := make([]uint64, len(ids))
	for i, id := range ids {
		out[i] = own[id]
	}
	return out
}

// remote reports a source that takes range hints: read once, its fast start goes through a temporary file.
func (m *blockMux) remote(fs *mkv.FS) bool {
	return slices.ContainsFunc(m.inputs, func(in blockInput) bool { return hintsRanges(fs, in.path) })
}

// opener opens the sources' blocks merged in the order of time, numbered for the output, in one pass.
func (m *blockMux) opener(fs *mkv.FS) blockOpener {
	return func(pass, passes int) (blockSource, func(), error) {
		late := false
		for _, in := range m.inputs {
			late = late || !in.src.EndKnown()
		}
		ins := make([]assemble.Input, 0, len(m.inputs))
		for _, in := range m.inputs {
			src, err := in.src.Source(fs, in.path)
			if err != nil {
				assemble.CloseAll(ins)
				return nil, nil, errf("%s: %w", shown.Path(in.path), err)
			}
			ins = append(ins, assemble.Input{Source: src, Remap: in.remap})
		}
		merged, err := assemble.Merge(ins)
		if err != nil {
			assemble.CloseAll(ins)
			return nil, nil, err
		}
		m.live = ins
		if late && pass == 0 && passes == 2 {
			return sizingSource{merged}, merged.Close, nil
		}
		return merged, merged.Close, nil
	}
}

// muxBlocks writes a mux no source of which is an MP4/MOV: the merged blocks of its sources through the MP4 writer
// of RemuxToMP4, in its layouts: moov last or, under Options.FastStart, first, the sources then read twice, or once
// with the media through a temporary file next to the output when one of them is remote.
func muxBlocks(ctx context.Context, opts mkv.MuxOptions, opened map[string]*assemble.Opened, tags []mkv.Tag, o Options) (err error) {
	picks := make([]int, len(opts.Tracks))
	for i := range picks {
		picks[i] = i
	}
	m, err := planBlockMux(opts, picks, opened, tags, o, true)
	if err != nil {
		return err
	}
	cover, err := muxCover(o.FS, opts.Attachments)
	if err != nil {
		return err
	}
	fs, dstPath := o.FS, opts.OutputPath
	inputs := append(assemble.Inputs(opts.Tracks, opened), attachmentPaths(opts.Attachments)...)
	if err := distinctOutput(fs, dstPath, inputs...); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	dst, err := createOutput(fs, dstPath, inputs...)
	if err != nil {
		return err
	}
	defer finishOutput(dst, &err) // a mux that fails leaves the output's name as it was
	meta := movieMeta{title: cmp.Or(m.c.Info.Title, tagValue(m.c, "TITLE")), tags: globalTags(m.c), chapters: m.c.Chapters, cover: cover}
	open, ftyp := m.opener(fs), buildFtyp(m.brands)
	switch {
	case !o.FastStart:
		return writeMoovLast(ctx, dst, open, m.tracks, ftyp, meta)
	case m.remote(fs):
		return writeFastStartViaTemp(ctx, dst, dstPath, open, m.tracks, ftyp, meta, o)
	}
	return writeFastStart(ctx, dst, m.twoPass(opts, opened), open, m.tracks, ftyp, meta, o)
}

// muxCover is the cover image of a mux's attachments: none, or one JPEG/PNG picture, the one RemuxToMP4 carries.
func muxCover(fs *mkv.FS, atts []mkv.Attachment) (*coverArt, error) {
	if len(atts) == 0 {
		return nil, nil
	}
	if len(atts) > 1 || pickCoverAttachment(atts) == nil {
		names := make([]string, len(atts))
		for i, a := range atts {
			names[i] = fmt.Sprintf("%q (%s)", a.Name, a.MIMEType)
		}
		return nil, errf("mux: an MP4 carries one attachment, a cover image (JPEG or PNG, up to %d MiB), and %s given: keep the cover alone in Attachments, or mux to MKV to keep them all",
			maxCoverArtBytes>>20, strings.Join(names, ", "))
	}
	return loadCoverArt(fs, atts)
}

// attachmentPaths are the files attachments still read their payload from.
func attachmentPaths(atts []mkv.Attachment) []string {
	var out []string
	for _, a := range atts {
		if a.DataPath != "" && len(a.Data) == 0 {
			out = append(out, a.DataPath)
		}
	}
	return out
}

// muxMixed writes a mux of MP4/MOV sources and others: the tracks of the others are written from their blocks into
// a temporary MP4 next to the output, which then joins the MP4/MOV sources in the sample-copying mux, where the
// metadata and the cover are set. The temporary file is removed whatever happens.
func muxMixed(ctx context.Context, opts mkv.MuxOptions, opened map[string]*assemble.Opened, tags []mkv.Tag, o Options) (err error) {
	cover, err := muxCover(o.FS, opts.Attachments)
	if err != nil {
		return err
	}
	inputs := make([]muxInput, len(opts.Tracks))
	var picks []int
	for i, ti := range opts.Tracks {
		src := opened[ti.SourcePath]
		if src != nil && src.Subtitle == nil {
			picks = append(picks, i)
			continue
		}
		if inputs[i], err = nativeInput(o, ti, src, opts.OutputPath); err != nil {
			return errf("mux: %w", err)
		}
		if src == nil {
			if err := checkNativeTrack(o, ti); err != nil {
				return errf("mux: track %d of the output: %w", i+1, err)
			}
		}
	}
	m, err := planBlockMux(opts, picks, opened, nil, o, false)
	if err != nil {
		return err
	}
	fs := o.FS
	all := assemble.Inputs(opts.Tracks, opened)
	if err := distinctOutput(fs, opts.OutputPath, all...); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	tmpPath, err := writeTracksTemp(ctx, fs, opts.OutputPath, m)
	if tmpPath != "" {
		defer func() { _ = fs.DoRemove(tmpPath) }()
	}
	if err != nil {
		return err
	}
	ids, err := tempTrackIDs(ctx, fs, tmpPath)
	if err != nil {
		return err
	}
	for _, t := range m.tracks {
		i := int(t.mkv.ID) - 1
		if id, ok := ids[t.mp4ID]; ok {
			inputs[i] = muxInput{path: tmpPath, id: id, apply: trackInputOverride(opts.Tracks[i])}
		}
	}
	// A track dropped (SkipUnsupported) or left without a sample is not in the output, as in RemuxToMP4.
	var kept []muxInput
	var places []int // the place in opts.Tracks of each track kept
	for i, in := range inputs {
		if in.path != "" || in.trak != nil {
			kept, places = append(kept, in), append(places, i)
		}
	}
	if len(kept) < len(inputs) && opts.Edit != nil {
		opts.Edit = editByPlace(opts.Edit, places, m.c.Tracks, len(inputs))
	}
	return muxInputs(ctx, opts, opened, kept, tags, cover, o)
}

// editByPlace is edit for a mux that left tracks out: edit sees every track of MuxOptions.Tracks at its place there,
// numbered from 1, as when nothing is left out, so what it changes by place or by ID reaches the track it names;
// what it writes on a track left out (described from planned, when it is there) goes nowhere. places are the places
// of the tracks kept, in the order the output holds them, of n in all.
func editByPlace(edit func(*mkv.Container), places []int, planned []mkv.Track, n int) func(*mkv.Container) {
	return func(c *mkv.Container) {
		out := c.Tracks
		if len(out) != len(places) {
			edit(c)
			return
		}
		view := make([]mkv.Track, n)
		for i := range view {
			view[i].ID = uint64(i + 1)
		}
		for _, t := range planned {
			if t.ID >= 1 && t.ID <= uint64(n) {
				view[t.ID-1] = cloneTrack(&t)
			}
		}
		ids := make([]uint64, len(out))
		for k, at := range places {
			ids[k] = out[k].ID
			view[at] = out[k]
			view[at].ID = uint64(at + 1)
		}
		c.Tracks = view
		edit(c)
		if len(c.Tracks) != n {
			c.Tracks = c.Tracks[:0] // tracks added or removed: refused by the caller, which counts them
			return
		}
		for k, at := range places {
			out[k] = c.Tracks[at]
			if out[k].ID == uint64(at+1) {
				out[k].ID = ids[k] // not renumbered
			}
		}
		c.Tracks = out
	}
}

// checkNativeTrack refuses, before the temporary file is written, a track of an MP4/MOV source the sample-copying
// mux would refuse by its ID, or a source it cannot open.
func checkNativeTrack(o Options, ti mkv.TrackInput) error {
	f, err := o.FS.DoOpen(ti.SourcePath)
	if err != nil {
		return err
	}
	defer f.Close()
	s, err := openMuxSource(f, o)
	if err != nil {
		return fmt.Errorf("%s: %w", shown.Path(ti.SourcePath), err)
	}
	if _, err := s.track(ti.TrackID); err != nil {
		return fmt.Errorf("%s: %w", shown.Path(ti.SourcePath), err)
	}
	return nil
}

// writeTracksTemp writes the block path's tracks to a temporary MP4 of its own next to dstPath (createTemp), moov
// last, with no metadata of its own. tmpPath is the file to remove, "" when none was created.
func writeTracksTemp(ctx context.Context, fs *mkv.FS, dstPath string, m *blockMux) (tmpPath string, err error) {
	tmp, tmpPath, err := createTemp(fs, dstPath, "tracks")
	if err != nil {
		return "", errf("create temp: %w", err)
	}
	defer func() {
		if cerr := tmp.Close(); cerr != nil && err == nil {
			err = errf("close temp: %w", cerr)
		}
	}()
	return tmpPath, writeMoovLast(ctx, tmp, m.opener(fs), m.tracks, buildFtyp(m.brands), movieMeta{})
}

// tempTrackIDs maps each track_ID of the temporary MP4 to the ID OpenMeta lists it under, the one muxMP4 takes.
func tempTrackIDs(ctx context.Context, fs *mkv.FS, path string) (map[uint32]uint64, error) {
	c, _, err := OpenMeta(ctx, path, Options{FS: fs})
	if err != nil {
		return nil, errf("read back the temporary file: %w", err)
	}
	ids := make(map[uint32]uint64, len(c.Tracks))
	for _, t := range c.Tracks {
		ids[uint32(t.FileTrackID)] = t.ID
	}
	return ids, nil
}

// storableTags is tags less what an MP4 cannot store, which RemuxToMP4 leaves out too: a tag targeting a track, an
// edition, a chapter or an attachment, a name with no MP4 counterpart, a name given twice, a binary value. A value's language is not kept. Under strict the
// first tag to leave out is refused instead.
func storableTags(tags []mkv.Tag, strict bool) ([]mkv.Tag, error) {
	seen := map[string]bool{}
	var out []mkv.Tag
	for _, tg := range tags {
		var kept []mkv.SimpleTag
		for _, st := range tg.SimpleTags {
			key := movieTagKey(tg.TargetTypeValue, st.Name)
			_, number := seriesNumber(st.Value)
			why := ""
			switch {
			case tg.TargetID != 0:
				why = fmt.Sprintf("targets track %d, and an MP4 stores file-level tags only", tg.TargetID)
			case !tg.FileLevel():
				why = "targets " + tagTargetKinds(&tg) + ", and an MP4 stores file-level tags only"
			case key == "":
				why = "has no MP4 counterpart (" + storedMovieTags + ")"
			case seen[key]:
				why = "is given twice, and an MP4 stores one value per tag"
			case (key == atomSeason || key == atomEpisode) && !number:
				why = fmt.Sprintf("is %q, and an MP4 stores a season or episode number as a whole number", st.Value)
			case st.Value == "" && len(st.Binary) > 0:
				why = "holds a binary value, which an MP4 tag cannot"
			case len(st.SubTags) > 0:
				why = "holds nested tags, which an MP4 tag cannot"
			}
			if why != "" {
				if strict {
					return nil, errf("mux: tag %q %s (left out, which Options.Strict refuses): remove it from Tags, or mux to MKV to keep it", st.Name, why)
				}
				continue
			}
			seen[key] = true
			kept = append(kept, mkv.SimpleTag{Name: st.Name, Value: st.Value})
		}
		if len(kept) > 0 {
			out = append(out, mkv.Tag{TargetTypeValue: tg.TargetTypeValue, TargetType: tg.TargetType, SimpleTags: kept})
		}
	}
	return out, nil
}

// storedMovieTags says, for a refusal, which tags an MP4 stores.
var storedMovieTags = "an MP4 stores TITLE, " + strings.Join(slices.Sorted(maps.Keys(mp4MetaAtoms)), ", ") +
	", a show's TITLE at level 70 and the PART_NUMBER of a season at level 60 or of an episode at level 50"

// tagTargetKinds names what a tag that is not file-level targets, for a refusal.
func tagTargetKinds(tg *mkv.Tag) string {
	var kinds []string
	for _, k := range []struct {
		name string
		on   bool
	}{
		{"a track", len(tg.TrackUIDs()) > 0},
		{"an edition", len(tg.EditionUIDs) > 0},
		{"a chapter", len(tg.ChapterUIDs) > 0},
		{"an attachment", len(tg.AttachmentUIDs) > 0},
	} {
		if k.on {
			kinds = append(kinds, k.name)
		}
	}
	return strings.Join(kinds, " and ")
}

// cloneTags copies tags down to their simple tags and target UIDs, so an edit of one copy leaves the other as it was.
func cloneTags(tags []mkv.Tag) []mkv.Tag {
	if tags == nil {
		return nil
	}
	out := make([]mkv.Tag, len(tags))
	for i, tg := range tags {
		out[i] = tg
		out[i].SimpleTags = slices.Clone(tg.SimpleTags)
		out[i].OtherTrackUIDs, out[i].EditionUIDs = slices.Clone(tg.OtherTrackUIDs), slices.Clone(tg.EditionUIDs)
		out[i].ChapterUIDs, out[i].AttachmentUIDs = slices.Clone(tg.ChapterUIDs), slices.Clone(tg.AttachmentUIDs)
	}
	return out
}

// cloneChapters copies chapters down to their sub-chapters.
func cloneChapters(chs []mkv.Chapter) []mkv.Chapter {
	if chs == nil {
		return nil
	}
	out := make([]mkv.Chapter, len(chs))
	for i, ch := range chs {
		out[i] = ch
		out[i].SubChapters = cloneChapters(ch.SubChapters)
	}
	return out
}
