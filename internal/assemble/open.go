package assemble

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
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
	// Dropped are the tracks of an MP4 source its remux to Matroska leaves out, named when the caller asks for one.
	Dropped []Dropped
}

// Dropped is a track of a source a mux cannot take, by the source's own track ID.
type Dropped struct {
	ID            uint64
	Codec, Reason string
}

// MP4Opener opens an MP4/MOV source, the head of the file in hand: nil, nil when the head is no MP4/MOV. The caller
// supplies it, so that this package needs no MP4 reader of its own.
type MP4Opener func(ctx context.Context, path string, fs *mkv.FS, head []byte) (*Opened, error)

// Open opens path as a Matroska/WebM file or, failing that, by its content as an MP4/MOV (through openMP4, which
// may be nil), an elementary stream or a text subtitle file (SRT, ASS/SSA, WebVTT); a file that is none keeps the
// Matroska reader's word on it. opts add to the Matroska reader's options.
func Open(ctx context.Context, path string, fs *mkv.FS, openMP4 MP4Opener, opts ...reader.ReadOption) (*Opened, error) {
	c, err := reader.OpenWithFS(ctx, path, fs, append([]reader.ReadOption{reader.WithoutAttachmentData()}, opts...)...)
	if err == nil {
		return &Opened{Tracks: c.Tracks, Scale: c.Info.TimecodeScale, DurationMs: c.DurationMs}, nil
	}
	head, fs, herr := sniff.Head(ctx, path, fs, elementary.SniffLen)
	if herr != nil || len(head) == 0 {
		return nil, err
	}
	if openMP4 != nil {
		if src, merr := openMP4(ctx, path, fs, head); src != nil || merr != nil {
			return src, merr
		}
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
	return OpenFile(fs, path, s.Scale, 0)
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
		return nil, fmt.Errorf("track %d of %s is not one a mux can take (it takes %d, numbered as `mkvgo tracks` lists them); left out: %s",
			id, shown.Path(path), len(s.Tracks), droppedList(s.Dropped))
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
func openElementarySource(ctx context.Context, path string, fs *mkv.FS, format string) (*Opened, error) {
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
	open := func() (Source, error) { return openElementary(ctx, path, fs, format) }
	return &Opened{Tracks: []mkv.Track{track}, DurationMs: end, Open: open}, nil
}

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
