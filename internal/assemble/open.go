package assemble

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/gravity-zero/mkvgo/internal/elementary"
	"github.com/gravity-zero/mkvgo/internal/shown"
	"github.com/gravity-zero/mkvgo/internal/sniff"
	"github.com/gravity-zero/mkvgo/mkv"
	"github.com/gravity-zero/mkvgo/mkv/reader"
)

// Opened is one source file of a mux, opened once: the tracks it declares and how its blocks are read.
type Opened struct {
	Tracks     []mkv.Track
	Scale      int64 // 0 for a source with no timebase of its own (a subtitle file)
	DurationMs int64
	Subtitle   *Subtitle // a text subtitle file, held whole; nil for any other source
	// Open, when set, opens the blocks of a source that is no Matroska file.
	Open func() (Source, error)
	// Reads are the files the source is read from beside the one it is named by (the .sub of a VobSub .idx): inputs
	// of the operation all the same, which its output must not be.
	Reads []string
	// SkippedHead is how many bytes a raw video source passed over to reach its first keyframe, 0 for none.
	SkippedHead int64
	// Skipped are the spans a raw video source left out past its head, known once its blocks are read to their end.
	Skipped []mkv.DamagedRange
	// RefuseGaps makes reading the source fail where a raw video leaves out a span past its head: the pictures
	// after it are timed as if nothing were missing, so they would play early beside another track. Set by a mux
	// that writes other tracks with this one.
	RefuseGaps bool
	// Attachments are those an MP4 source holds (its cover), which a mux given none keeps.
	Attachments []mkv.Attachment
	// Dropped are the tracks of an MP4 source its remux to Matroska leaves out, named when the caller asks for one.
	Dropped []Dropped
	// Cadence, by track ID, is the clock of a raw video stream, whose frames have no time but their rank at a rate.
	Cadence map[uint64]Cadence
	// PrimingNs, by track ID, is the time of the samples a raw audio file says come ahead of its audio.
	PrimingNs map[uint64]int64
	// measure, set while DurationMs is not known (an elementary stream states no length), reads the source through for it.
	measure func(context.Context) (int64, error)
}

// EndKnown is whether DurationMs is the source's: false for an elementary stream until MeasureEnd, or until the
// blocks Open hands out are read to their end.
func (s *Opened) EndKnown() bool { return s.measure == nil }

// MeasureEnd reads a source whose end is not known through once for DurationMs, for an output that states its
// length before its blocks; the mux then opens it again for the frames.
func (s *Opened) MeasureEnd(ctx context.Context) error {
	if s.measure == nil {
		return nil
	}
	end, err := s.measure(ctx)
	if err != nil {
		return err
	}
	s.DurationMs, s.measure = end, nil
	return nil
}

// Cadence is a frame rate that alone times a track: Num/Den frames per second when the stream states it so, else
// Rate. A frame's time in milliseconds is its rank at that rate, rounded.
type Cadence struct {
	Num, Den uint64
	Rate     float64
}

// Dropped is a track of a source a mux cannot take, by the source's own track ID.
type Dropped struct {
	ID            uint64
	Codec, Reason string
}

// MP4Opener opens an MP4/MOV source, the head of the file in hand: nil, nil when the head is no MP4/MOV. The caller
// supplies it, so that this package needs no MP4 reader of its own.
type MP4Opener func(ctx context.Context, path string, fs *mkv.FS, head []byte) (*Opened, error)

// ErrUnknownFormat is a source that is none of the formats a mux reads.
var ErrUnknownFormat = errors.New("the file is in no format a mux reads: it takes a Matroska/WebM, an MP4/MOV, a subtitle file (SRT, ASS/SSA, WebVTT, PGS .sup, VobSub .idx with its .sub) or an elementary stream (ADTS AAC, AC-3, E-AC-3, MP3, MP2, DTS, TrueHD, MLP, FLAC, Ogg Opus, Vorbis or Theora, WAV, CAF, IVF, H.264, HEVC, AV1 .obu, MPEG-4 .m4v, MPEG-1/2 video, Motion JPEG, WavPack)")

// Open opens path as a Matroska/WebM file or, failing that, by its content as an MP4/MOV (through openMP4, which
// may be nil), an elementary stream or a text subtitle file (SRT, ASS/SSA, WebVTT); a file that is none keeps the
// Matroska reader's word on it. frameRate times a raw video stream that states none (0: none given). opts add to the
// Matroska reader's options.
func Open(ctx context.Context, path string, fs *mkv.FS, openMP4 MP4Opener, frameRate float64, opts ...reader.ReadOption) (*Opened, error) {
	c, err := reader.OpenWithFS(ctx, path, fs, append([]reader.ReadOption{reader.WithoutAttachmentData()}, opts...)...)
	if err == nil {
		return &Opened{Tracks: c.Tracks, Scale: c.Info.TimecodeScale, DurationMs: c.DurationMs}, nil
	}
	head, fs, release, herr := sniff.Head(ctx, path, fs, elementary.SniffLen)
	defer release() // a source no reader below opens leaves none behind
	if herr != nil || len(head) == 0 {
		return nil, err
	}
	if openMP4 != nil {
		if src, merr := openMP4(ctx, path, fs, head); src != nil || merr != nil {
			return src, merr
		}
	}
	switch format := elementary.SniffNamed(head, path); format {
	case "":
	case elementary.VobSub:
		return openVobSubSource(ctx, path, fs)
	default:
		return openElementarySource(ctx, path, fs, format, frameRate)
	}
	sub, serr := readSubtitleSource(ctx, path, fs, head)
	if serr != nil {
		return nil, serr
	}
	if sub == nil {
		if !sniff.IsEBML(head) { // no Matroska file either: the reader's word on its header says nothing
			return nil, ErrUnknownFormat
		}
		return nil, err
	}
	return &Opened{Tracks: []mkv.Track{sub.Track}, DurationMs: sub.EndMs(), Subtitle: sub}, nil
}

// Source opens the blocks of the source at path, in the order it stores them, timed in milliseconds.
func (s *Opened) Source(fs *mkv.FS, path string) (Source, error) {
	switch {
	case s.Subtitle != nil:
		return Blocks(s.Subtitle.Blocks), nil
	case s.Open != nil:
		return s.Open()
	}
	f, err := OpenFile(fs, path, s.Scale, 0)
	if err != nil {
		return nil, err // not the nil *File, which a Source holding it would not compare equal to nil
	}
	return f, nil
}

// Track is the source's track id; 0 is the only track of a source that holds one.
func (s *Opened) Track(id uint64, path string) (*mkv.Track, error) {
	if id == 0 && len(s.Tracks) == 1 {
		return &s.Tracks[0], nil
	}
	for i := range s.Tracks {
		if s.Tracks[i].ID == id && id != 0 {
			return &s.Tracks[i], nil
		}
	}
	if id == 0 {
		return nil, fmt.Errorf("%s holds %d tracks: name the one to take by its track ID", shown.Path(path), len(s.Tracks))
	}
	if len(s.Dropped) > 0 {
		ids := make([]string, len(s.Tracks))
		for i := range s.Tracks {
			ids[i] = strconv.FormatUint(s.Tracks[i].ID, 10)
		}
		takes := "it takes none of this file's tracks"
		if len(ids) > 0 {
			takes = "it takes track " + strings.Join(ids, ", ") + ", by the IDs `mkvgo tracks` lists"
		}
		return nil, fmt.Errorf("track %d of %s is not one a mux can take (%s); left out: %s",
			id, shown.Path(path), takes, droppedList(s.Dropped))
	}
	return nil, fmt.Errorf("track %d not found in %s", id, shown.Path(path))
}

// droppedList names each track an MP4 source leaves out, by its own track ID, with its codec and why.
func droppedList(dropped []Dropped) string {
	parts := make([]string, len(dropped))
	for i, d := range dropped {
		parts[i] = fmt.Sprintf("MP4 track %d (%s): %s", d.ID, d.Codec, d.Reason)
	}
	return strings.Join(parts, "; ")
}

// elementaryFile is an elementary stream file read as a source.
type elementaryFile struct {
	elementary.Stream
	f mkv.ReadSeekCloser
}

func (e *elementaryFile) Close() error { return e.f.Close() }

// openElementary opens the elementary stream file at path, of the format its head showed.
func openElementary(ctx context.Context, path string, fs *mkv.FS, format string, frameRate float64) (*elementaryFile, error) {
	f, err := fs.DoOpenContext(ctx, path)
	if err != nil {
		return nil, err
	}
	st, err := elementary.Open(format, f, frameRate)
	if err != nil {
		f.Close()
		return nil, err
	}
	return &elementaryFile{Stream: st, f: f}, nil
}

// openElementarySource is the elementary stream at path as a source of its one track.
func openElementarySource(ctx context.Context, path string, fs *mkv.FS, format string, frameRate float64) (*Opened, error) {
	e, err := openElementary(ctx, path, fs, format, frameRate)
	if err != nil {
		return nil, err
	}
	track := e.Track()
	track.Language = cmp.Or(track.Language, "und") // the file states none: not the Matroska default, English
	var skipped int64
	if hs, ok := e.Stream.(elementary.HeadSkipper); ok {
		skipped = hs.SkippedHead()
	}
	clock := e.Stream
	e.Close()
	if h, ok := clock.(interface{ Hybrid() bool }); ok && h.Hybrid() {
		// A hybrid WavPack file is lossy alone and lossless with its correction file, which a mux cannot carry.
		if wvc := correctionFile(fs, path); wvc != "" {
			return nil, fmt.Errorf("this hybrid WavPack file has its correction file beside it (%s), and the correction would be lost: the mux reads the .wv alone, which is the lossy stream. Move the .wvc away to mux the lossy stream, or decode the pair and encode it as lossless WavPack", shown.Path(wvc))
		}
	}
	open := func() (Source, error) { return openElementary(ctx, path, fs, format, frameRate) }
	src := lateSource(path, []mkv.Track{track}, open)
	src.SkippedHead = skipped
	if c, ok := clock.(elementary.Clocked); ok {
		num, den, rate := c.FrameClock()
		src.Cadence = map[uint64]Cadence{track.ID: {Num: num, Den: den, Rate: rate}}
	}
	if p, ok := clock.(elementary.Primed); ok && p.PrimingNs() > 0 {
		src.PrimingNs = map[uint64]int64{track.ID: p.PrimingNs()}
	}
	return src, nil
}

// correctionFile is the WavPack correction file beside path, its .wvc extension in any case, "" when there is none.
func correctionFile(fs *mkv.FS, path string) string {
	stem := strings.TrimSuffix(path, filepath.Ext(path))
	for n := range 8 {
		ext := []byte(".wvc")
		for i := range 3 {
			if n>>i&1 == 1 {
				ext[i+1] -= 'a' - 'A'
			}
		}
		if _, err := fs.DoStat(stem + string(ext)); err == nil {
			return stem + string(ext)
		}
	}
	return ""
}

// TellSkips reports, in the inputs' order, what each raw video source left out: the head it passed over to reach its
// first keyframe, then the spans it could not time.
func TellSkips(inputs []mkv.TrackInput, opened map[string]*Opened, onSkip func(mkv.DamagedRange)) {
	told := map[string]bool{}
	for _, in := range inputs {
		src := opened[in.SourcePath]
		if onSkip == nil || src == nil || told[in.SourcePath] {
			continue
		}
		told[in.SourcePath] = true
		if src.SkippedHead > 0 {
			onSkip(mkv.DamagedRange{StartOffset: 0, EndOffset: src.SkippedHead})
		}
		for _, r := range src.Skipped {
			onSkip(r)
		}
	}
}

// lateSource is a source that states no length: its end is measured on demand (MeasureEnd), or learnt as the blocks
// Open hands out are read to their end.
func lateSource(path string, tracks []mkv.Track, open func() (Source, error)) *Opened {
	frameMs := map[uint64]int64{}
	for _, t := range tracks {
		frameMs[t.ID] = (t.DefaultDurationNs + 500000) / 1000000
	}
	s := &Opened{Tracks: tracks}
	s.measure = func(ctx context.Context) (int64, error) {
		src, err := open()
		if err != nil {
			return 0, shown.Opening(path, err)
		}
		defer src.Close()
		e := &ending{Source: src, frameMs: frameMs, owner: s, path: path}
		for {
			if ctx.Err() != nil {
				return 0, ctx.Err()
			}
			if _, err := e.Next(); err == io.EOF {
				return e.end, nil
			} else if err != nil {
				return 0, err
			}
		}
	}
	s.Open = func() (Source, error) {
		src, err := open()
		if err != nil {
			return nil, err
		}
		return &ending{Source: src, frameMs: frameMs, of: s, owner: s, path: path}, nil
	}
	return s
}

// ending follows a source to where its last frame ends, and gives that to the source it was opened from once read
// through; with a path, it names the file in what the read fails on.
type ending struct {
	Source
	frameMs map[uint64]int64
	end     int64
	of      *Opened
	owner   *Opened // the source this reads, for what it refuses
	path    string
}

// skipped are the spans the raw video under e left out so far.
func (e *ending) skipped() []elementary.Span {
	if f, ok := e.Source.(*elementaryFile); ok {
		if d, ok := f.Stream.(elementary.DamageSkipper); ok {
			return d.Skipped()
		}
	}
	return nil
}

func (e *ending) Next() (mkv.Block, error) {
	blk, err := e.Source.Next()
	if (err == nil || err == io.EOF) && e.owner != nil && e.owner.RefuseGaps {
		if sp := e.skipped(); len(sp) > 0 {
			return mkv.Block{}, fmt.Errorf("read %s: %w, from byte %d, a keyframe among them, and the ones after them would play early beside the other tracks: mux this file alone to keep what it holds, or use the complete file",
				shown.Path(e.path), mkv.ErrSourceGap, sp[0].Start)
		}
	}
	switch {
	case err == nil:
		e.end = max(e.end, blk.Timecode+max(blk.Duration, e.frameMs[blk.TrackNumber]))
		return blk, nil
	case err == io.EOF:
		if e.of != nil && e.of.measure != nil {
			e.of.DurationMs, e.of.measure = e.end, nil
		}
		if e.of != nil {
			e.of.Skipped = e.of.Skipped[:0]
			for _, sp := range e.skipped() {
				e.of.Skipped = append(e.of.Skipped, mkv.DamagedRange{StartOffset: sp.Start, EndOffset: sp.End})
			}
		}
		return blk, err
	case errors.Is(err, elementary.ErrTruncated):
		err = fmt.Errorf("%w: %w: use it once the file is complete", mkv.ErrSourceTruncated, err)
	}
	if e.path != "" {
		err = fmt.Errorf("read %s: %w", shown.Path(e.path), err)
	}
	return blk, err
}

// vobSubFile is one stream of a .idx/.sub pair read as a source, its blocks numbered by the stream's track ID.
type vobSubFile struct {
	elementary.Stream
	sub mkv.ReadSeekCloser
	id  uint64
}

func (v *vobSubFile) Next() (mkv.Block, error) {
	b, err := v.Stream.Next()
	b.TrackNumber = v.id
	return b, err
}

func (v *vobSubFile) Close() error { return v.sub.Close() }

// openVobSubSource is the .idx at path, with the .sub of the same name beside it, as a source: one track per subtitle
// stream of the .idx, numbered from 1 in the order the .idx lists them.
func openVobSubSource(ctx context.Context, path string, fs *mkv.FS) (*Opened, error) {
	idx, err := ReadText(ctx, fs, path)
	if err != nil {
		return nil, err
	}
	langs, err := elementary.VobSubLanguages(bytes.NewReader(idx))
	if err != nil {
		return nil, err
	}
	if len(langs) == 0 {
		return nil, fmt.Errorf("the VobSub index %s lists no subtitle stream", shown.Path(path))
	}
	ext := filepath.Ext(path)
	subExt := ".sub"
	if ext == strings.ToUpper(ext) && ext != strings.ToLower(ext) {
		subExt = ".SUB"
	}
	subPath := strings.TrimSuffix(path, ext) + subExt
	openOne := func(i int) (*vobSubFile, error) {
		f, err := fs.DoOpenContext(ctx, subPath)
		if err != nil {
			return nil, fmt.Errorf("the VobSub index %s needs its .sub beside it, under the same name: %w", shown.Path(path), err)
		}
		st, err := elementary.OpenVobSub(bytes.NewReader(idx), f, i)
		if err != nil {
			f.Close()
			return nil, err
		}
		return &vobSubFile{Stream: st, sub: f, id: uint64(i + 1)}, nil
	}
	tracks := make([]mkv.Track, len(langs))
	for i := range langs {
		v, err := openOne(i)
		if err != nil {
			return nil, err
		}
		tracks[i] = v.Track()
		tracks[i].ID = uint64(i + 1)
		v.Close()
	}
	open := func() (Source, error) {
		inputs := make([]Input, 0, len(langs))
		for i := range langs {
			v, err := openOne(i)
			if err != nil {
				CloseAll(inputs)
				return nil, err
			}
			inputs = append(inputs, Input{Source: v, Remap: map[uint64]uint64{v.id: v.id}})
		}
		m, err := Merge(inputs)
		if err != nil {
			CloseAll(inputs)
			return nil, err
		}
		return mergedSource{m}, nil
	}
	s := lateSource(path, tracks, open)
	s.Reads = []string{subPath}
	return s, nil
}

// mergedSource is a merge as a Source.
type mergedSource struct{ *Merged }

func (m mergedSource) Close() error { m.Merged.Close(); return nil }

// subtitleSniffBytes is how much of a file says whether it is text, before a mux reads it whole as a subtitle.
const subtitleSniffBytes = 4096

// readSubtitleSource reads path as a text subtitle file: nil when its head is not text or its content no subtitle.
func readSubtitleSource(ctx context.Context, path string, fs *mkv.FS, head []byte) (*Subtitle, error) {
	if bytes.IndexByte(head[:min(len(head), subtitleSniffBytes)], 0) >= 0 {
		return nil, nil
	}
	text, err := ReadText(ctx, fs, path)
	if err != nil {
		return nil, err
	}
	sub, err := ParseText(text, path)
	if errors.Is(err, ErrNotSubtitle) {
		return nil, nil
	}
	return sub, err
}
