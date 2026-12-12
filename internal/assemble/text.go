package assemble

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"

	"github.com/gravity-zero/mkvgo/mkv"
	"github.com/gravity-zero/mkvgo/mkv/subtitle"
)

// MaxSubtitleBytes bounds the subtitle file a mux reads whole.
const MaxSubtitleBytes = 64 << 20

// ErrNotSubtitle says a file's content is no text subtitle format a mux reads.
var ErrNotSubtitle = errors.New("not a subtitle file (SRT, ASS/SSA, WebVTT)")

// Subtitle is a text subtitle file as one track, numbered 1, and its blocks in the order of time.
type Subtitle struct {
	Track  mkv.Track
	Blocks []mkv.Block
}

// EndMs is when the last cue to end leaves the screen.
func (s *Subtitle) EndMs() int64 {
	var end int64
	for _, b := range s.Blocks {
		end = max(end, b.Timecode+b.Duration)
	}
	return end
}

// Numbered gives the blocks the track number id and returns them.
func (s *Subtitle) Numbered(id uint64) []mkv.Block {
	for i := range s.Blocks {
		s.Blocks[i].TrackNumber = id
	}
	return s.Blocks
}

// cue is a block of a text subtitle: on screen from startMs to endMs, depending on no other.
func cue(startMs, endMs int64, data []byte) mkv.Block {
	// The end rides as the BlockDuration: without it a reader falls back to a guessed duration. BlockTimecode is
	// the cue's own time, as a reader reports for an unlaced block: an MP4 writer keys its clock on it.
	return mkv.Block{TrackNumber: 1, Timecode: startMs, BlockTimecode: startMs, Duration: max(endMs-startMs, 0), Keyframe: true, Data: data}
}

// inTimeOrder sorts cues a file lists in any order: one out of order would land in a cluster it is timed before.
func inTimeOrder(blocks []mkv.Block) []mkv.Block {
	slices.SortStableFunc(blocks, func(a, b mkv.Block) int { return cmp.Compare(a.Timecode, b.Timecode) })
	return blocks
}

// FromSRT is the S_TEXT/UTF8 track of SRT entries.
func FromSRT(entries []subtitle.SRTEntry) *Subtitle {
	blocks := make([]mkv.Block, len(entries))
	for i, e := range entries {
		blocks[i] = cue(e.StartMs, e.EndMs, []byte(e.Text))
	}
	return &Subtitle{
		Track:  mkv.Track{ID: 1, Type: mkv.SubtitleTrack, Codec: "srt", Language: "und"},
		Blocks: inTimeOrder(blocks),
	}
}

// FromASS is the track of an ASS/SSA file under codec ("ass" or "ssa"): its header and styles as the track's
// private data, each event behind the place it holds in the file (ReadOrder).
func FromASS(ass *subtitle.ASSFile, codec string) *Subtitle {
	blocks := make([]mkv.Block, len(ass.Events))
	for i, ev := range ass.Events {
		blocks[i] = cue(ev.StartMs, ev.EndMs, []byte(fmt.Sprintf("%d,%s,%s", i, cmp.Or(ev.Layer, "0"), ev.Fields)))
	}
	return &Subtitle{
		Track: mkv.Track{
			ID: 1, Type: mkv.SubtitleTrack, Codec: codec, Language: "und", CodecPrivate: []byte(ass.Header),
		},
		Blocks: inTimeOrder(blocks),
	}
}

// ASSCodec is the codec of the ASS/SSA file at path: SSA under the .ssa extension, ASS otherwise.
func ASSCodec(path string) string {
	if strings.HasSuffix(strings.ToLower(path), ".ssa") {
		return "ssa"
	}
	return "ass"
}

// ReadText reads the subtitle file at path whole through fs, refusing one past MaxSubtitleBytes.
func ReadText(ctx context.Context, fs *mkv.FS, path string) ([]byte, error) {
	f, err := fs.DoOpenContext(ctx, path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, MaxSubtitleBytes+1))
	if err != nil {
		return nil, err
	}
	if bytes.HasPrefix(data, []byte{0xFF, 0xFE}) || bytes.HasPrefix(data, []byte{0xFE, 0xFF}) {
		return nil, fmt.Errorf("the subtitle file is encoded in UTF-16: convert it to UTF-8 first")
	}
	if len(data) > MaxSubtitleBytes {
		return nil, fmt.Errorf("the subtitle file passes the %d MiB a subtitle track takes: split it into several files", MaxSubtitleBytes>>20)
	}
	return data, nil
}

// assSections are the section names an ASS/SSA script opens with or holds.
var assSections = []string{"[script info]", "[v4+ styles]", "[v4 styles]", "[events]"}

// LooksLikeASS reports whether text holds a section of an ASS/SSA script within its first lines.
func LooksLikeASS(text []byte) bool {
	head := text[:min(len(text), 64<<10)]
	for line := range bytes.Lines(head) {
		name := strings.ToLower(strings.TrimSpace(strings.TrimPrefix(string(line), "\xef\xbb\xbf")))
		if slices.Contains(assSections, name) {
			return true
		}
	}
	return false
}

// LooksLikeWebVTT reports whether text opens on the WebVTT signature.
func LooksLikeWebVTT(text []byte) bool {
	text = bytes.TrimPrefix(text, []byte("\xef\xbb\xbf"))
	return bytes.HasPrefix(text, []byte("WEBVTT")) && (len(text) == 6 || strings.ContainsRune(" \t\r\n", rune(text[6])))
}

// FromWebVTT is the S_TEXT/WEBVTT track of a WebVTT file: its header as the private data, each cue's settings and
// identifier beside its text.
func FromWebVTT(text []byte) (*Subtitle, error) {
	vtt, err := subtitle.ParseWebVTTReader(bytes.NewReader(text))
	if err != nil {
		return nil, fmt.Errorf("parse WebVTT: %w", err)
	}
	if len(vtt.Cues) == 0 {
		return nil, fmt.Errorf("WebVTT file has no cues")
	}
	track := vtt.Track()
	track.ID, track.Language = 1, cmp.Or(track.Language, "und")
	blocks := vtt.Blocks(1)
	for i := range blocks {
		blocks[i].BlockTimecode = blocks[i].Timecode // as cue sets it
	}
	return &Subtitle{Track: track, Blocks: blocks}, nil
}

// ParseText is the track of a subtitle file's content, its format told by the content: WebVTT by its signature, an ASS/SSA script by its
// sections (path's extension says which of the two), SRT by its cues. ErrNotSubtitle is content that is neither.
func ParseText(text []byte, path string) (*Subtitle, error) {
	if LooksLikeWebVTT(text) {
		return FromWebVTT(text)
	}
	if LooksLikeASS(text) {
		ass, err := subtitle.ParseASSReader(bytes.NewReader(text))
		if err != nil {
			return nil, fmt.Errorf("parse ASS: %w", err)
		}
		if len(ass.Events) == 0 {
			return nil, fmt.Errorf("ASS file has no dialogue events")
		}
		return FromASS(ass, ASSCodec(path)), nil
	}
	entries, err := subtitle.ParseSRTReader(bytes.NewReader(text))
	if len(entries) == 0 {
		return nil, ErrNotSubtitle // a text that yields no cue is not SRT, whatever stopped its read
	}
	if err != nil {
		return nil, fmt.Errorf("parse SRT: %w", err)
	}
	return FromSRT(entries), nil
}
