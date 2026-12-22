package subtitle

import (
	"bufio"
	"bytes"
	"cmp"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"

	"github.com/gravity-zero/mkvgo/mkv"
)

// vttfile.go - the WebVTT file parser, and the Matroska track and blocks a parsed file becomes.

// The caps a parse holds to whatever the input: a hostile file costs at most these, plus its cues.
const (
	maxVTTLineBytes   = 64 << 10 // longer than any subtitle line; the scanner's buffer never grows past it
	maxVTTBlockBytes  = 1 << 20  // one cue's text, or the NOTE blocks before it: one Matroska block and its addition
	maxVTTHeaderBytes = 1 << 20  // the STYLE, REGION and NOTE blocks before the first cue: the track's CodecPrivate
)

// ErrNotWebVTT: the content does not start with the WEBVTT signature line, so it is not a WebVTT file.
var ErrNotWebVTT = errors.New("not a WebVTT file")

// WebVTTFile is a parsed WebVTT file: its header and its cues in file order.
type WebVTTFile struct {
	// Header is everything before the first cue a round trip keeps: the WEBVTT line and the lines after it, then the
	// STYLE, REGION and NOTE blocks, separated by a blank line, line ends as \n and no trailing line end.
	Header string
	Cues   []WebVTTCue
	// Skipped counts the blocks after the header that were not cues: a timing line that does not parse, an end not
	// after the start, a block with no timing line.
	Skipped int
}

// WebVTTCue is one cue of a WebVTT file: its identifier, times, settings, the NOTE blocks just before it and its text.
type WebVTTCue struct {
	ID       string // the identifier line; "" for none
	StartMs  int64
	EndMs    int64
	Settings string // the timing line after the end time, trimmed; "" for none
	Comments string // the NOTE blocks between the previous cue and this one, verbatim, separated by a blank line
	Text     string // the payload lines, markup and timestamp tags kept verbatim, joined by \n
}

// ParseWebVTT reads the WebVTT file at path.
func ParseWebVTT(path string) (*WebVTTFile, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return ParseWebVTTReader(f)
}

// ParseWebVTTReader parses WebVTT from r, as ParseWebVTT does from a file - for a source the caller opened, through
// its own filesystem. A block that is not a cue is skipped and counted; content with blocks but no cue is ErrNoCues,
// a header alone an empty file.
func ParseWebVTTReader(r io.Reader) (*WebVTTFile, error) {
	br := bufio.NewReader(r)
	if bom, _ := br.Peek(2); bytes.Equal(bom, []byte{0xFF, 0xFE}) || bytes.Equal(bom, []byte{0xFE, 0xFF}) {
		return nil, errors.New("the WebVTT file is UTF-16 encoded: convert it to UTF-8, the only encoding WebVTT allows")
	}
	p := &vttParser{sc: bufio.NewScanner(br)}
	p.sc.Buffer(make([]byte, 4096), maxVTTLineBytes)
	p.sc.Split(scanVTTLines)
	f, err := p.parse()
	if err != nil {
		return nil, err
	}
	if len(f.Cues) == 0 && f.Skipped > 0 {
		return nil, fmt.Errorf("%w: %d blocks after the header, none a cue with a valid timing line (hh:mm:ss.ttt --> hh:mm:ss.ttt, the end after the start)", ErrNoCues, f.Skipped)
	}
	return f, nil
}

// vttParser reads a WebVTT file line by line; back holds a line read ahead that starts the next block.
type vttParser struct {
	sc      *bufio.Scanner
	line    int
	back    string
	hasBack bool
}

// next returns the next line; ok is false at the end of the input or on a read error, which err then reports.
func (p *vttParser) next() (string, bool, error) {
	if p.hasBack {
		p.hasBack = false
		return p.back, true, nil
	}
	if !p.sc.Scan() {
		return "", false, p.scanErr()
	}
	p.line++
	return p.sc.Text(), true, nil
}

func (p *vttParser) scanErr() error {
	err := p.sc.Err()
	if errors.Is(err, bufio.ErrTooLong) {
		return fmt.Errorf("WebVTT line %d is over %d KiB: no subtitle line is that long - is the file text, with line ends?", p.line+1, maxVTTLineBytes>>10)
	}
	return err
}

func (p *vttParser) parse() (*WebVTTFile, error) {
	first, ok, err := p.next()
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, fmt.Errorf("%w: it is empty", ErrNotWebVTT)
	}
	first = strings.TrimPrefix(first, "\xef\xbb\xbf")
	if rest, found := strings.CutPrefix(first, "WEBVTT"); !found || (rest != "" && rest[0] != ' ' && rest[0] != '\t') {
		return nil, fmt.Errorf("%w: its first line must start with WEBVTT - is it SRT or ASS saved under a .vtt name?", ErrNotWebVTT)
	}
	// The header block runs to the first blank line; a timing line ends it early and starts the first cue.
	head, err := p.block([]string{first}, -1, true)
	if err != nil {
		return nil, err
	}
	f := &WebVTTFile{}
	var header strings.Builder // a Builder: added to block by block, a string would be copied whole each time
	header.WriteString(strings.Join(head.lines, "\n"))
	var comments []string
	commentBytes := 0
	for {
		b, err := p.nextBlock()
		if err != nil {
			return nil, err
		}
		if b == nil {
			break
		}
		switch {
		case b.arrow >= 0:
			cue, ok := vttCue(b)
			if !ok {
				f.Skipped++
				continue
			}
			cue.Comments = strings.Join(comments, "\n\n")
			comments, commentBytes = nil, 0
			f.Cues = append(f.Cues, cue)
		case vttKeyword(b.lines[0], "NOTE"):
			text := strings.Join(b.lines, "\n")
			if len(f.Cues) == 0 {
				header.WriteString("\n\n" + text)
				break
			}
			if commentBytes += len(text); commentBytes > maxVTTBlockBytes {
				return nil, fmt.Errorf("the NOTE blocks between two WebVTT cues, up to line %d, are over %d KiB: remove the comments", p.line, maxVTTBlockBytes>>10)
			}
			comments = append(comments, text)
		case len(f.Cues) == 0 && (vttKeyword(b.lines[0], "STYLE") || vttKeyword(b.lines[0], "REGION")):
			header.WriteString("\n\n" + strings.Join(b.lines, "\n"))
		default:
			f.Skipped++ // a block with no timing line, or a STYLE or REGION after a cue, which WebVTT ignores
		}
		if header.Len() > maxVTTHeaderBytes {
			return nil, fmt.Errorf("the WebVTT header (the STYLE, REGION and NOTE blocks before the first cue) is over %d KiB: remove comments or styles from it", maxVTTHeaderBytes>>10)
		}
	}
	f.Header = header.String()
	return f, nil
}

// vttBlock is a run of lines up to a blank line; arrow is the index of its timing line, -1 for none.
type vttBlock struct {
	lines []string
	arrow int
	start int // the line number of its first line
}

// nextBlock reads the next block, nil at the end of the input.
func (p *vttParser) nextBlock() (*vttBlock, error) {
	for {
		l, ok, err := p.next()
		if err != nil || !ok {
			return nil, err
		}
		if isBlankVTT(l) {
			continue
		}
		arrow := -1
		if strings.Contains(l, "-->") {
			arrow = 0
		}
		return p.block([]string{l}, arrow, false)
	}
}

// block reads the lines after a block's first; a timing line past the second, or after one already read, ends the
// block and starts the next, as WebVTT parses it.
func (p *vttParser) block(lines []string, arrow int, header bool) (*vttBlock, error) {
	b := &vttBlock{lines: lines, arrow: arrow, start: p.line}
	size := len(lines[0])
	for {
		l, ok, err := p.next()
		if err != nil {
			return nil, err
		}
		if !ok || isBlankVTT(l) {
			return b, nil
		}
		if strings.Contains(l, "-->") {
			if header || b.arrow >= 0 || len(b.lines) > 1 {
				p.back, p.hasBack = l, true
				return b, nil
			}
			b.arrow = len(b.lines)
		}
		if size += len(l) + 1; size > maxVTTBlockBytes {
			return nil, fmt.Errorf("the WebVTT block from line %d is over %d KiB: a blank line must end each cue - is the file missing them?", b.start, maxVTTBlockBytes>>10)
		}
		b.lines = append(b.lines, l)
	}
}

// vttCue reads a block with a timing line as a cue; ok is false when the timing does not parse or ends too early.
func vttCue(b *vttBlock) (WebVTTCue, bool) {
	start, end, settings, ok := parseVTTTiming(b.lines[b.arrow])
	if !ok || end <= start {
		return WebVTTCue{}, false
	}
	c := WebVTTCue{StartMs: start, EndMs: end, Settings: settings, Text: strings.Join(b.lines[b.arrow+1:], "\n")}
	if b.arrow == 1 {
		c.ID = b.lines[0]
	}
	return c, true
}

// isBlankVTT: a line of white space ends a block as an empty one does, as the writer and most files treat it.
func isBlankVTT(l string) bool { return strings.TrimSpace(l) == "" }

// vttKeyword reports whether l is kw alone or followed by a space or a tab.
func vttKeyword(l, kw string) bool {
	rest, ok := strings.CutPrefix(l, kw)
	return ok && (rest == "" || rest[0] == ' ' || rest[0] == '\t')
}

// parseVTTTiming reads "start --> end settings"; a setting holding an arrow is dropped, since it would time a cue.
func parseVTTTiming(line string) (start, end int64, settings string, ok bool) {
	start, rest, ok := parseVTTTimestamp(strings.TrimLeft(line, " \t"))
	if !ok {
		return 0, 0, "", false
	}
	rest, found := strings.CutPrefix(strings.TrimLeft(rest, " \t"), "-->")
	if !found {
		return 0, 0, "", false
	}
	end, rest, ok = parseVTTTimestamp(strings.TrimLeft(rest, " \t"))
	if !ok || (rest != "" && rest[0] != ' ' && rest[0] != '\t') {
		return 0, 0, "", false
	}
	settings = strings.Trim(rest, " \t")
	if strings.Contains(settings, "-->") {
		settings = strings.Join(slices.DeleteFunc(strings.Fields(settings), func(s string) bool { return strings.Contains(s, "-->") }), " ")
	}
	return start, end, settings, true
}

// maxVTTHourDigits keeps the hours of a timestamp within an int64 of milliseconds.
const maxVTTHourDigits = 10

// parseVTTTimestamp reads [h+:]mm:ss.ttt at the start of s and returns the rest.
func parseVTTTimestamp(s string) (ms int64, rest string, ok bool) {
	v1, n1, s := vttDigits(s)
	if n1 == 0 || n1 > maxVTTHourDigits || !strings.HasPrefix(s, ":") {
		return 0, "", false
	}
	v2, n2, s := vttDigits(s[1:])
	if n2 != 2 {
		return 0, "", false
	}
	var h, m, sec int64
	if strings.HasPrefix(s, ":") {
		v3, n3, r := vttDigits(s[1:])
		if n3 != 2 {
			return 0, "", false
		}
		h, m, sec, s = v1, v2, v3, r
	} else {
		if n1 != 2 {
			return 0, "", false
		}
		m, sec = v1, v2
	}
	if m > 59 || sec > 59 || !strings.HasPrefix(s, ".") {
		return 0, "", false
	}
	frac, nf, s := vttDigits(s[1:])
	if nf != 3 {
		return 0, "", false
	}
	return h*mkv.MsPerHour + m*mkv.MsPerMinute + sec*mkv.MsPerSecond + frac, s, true
}

// vttDigits reads the run of ASCII digits at the start of s: its value (meaningful up to 18 digits), length and rest.
func vttDigits(s string) (v int64, n int, rest string) {
	for n < len(s) && s[n] >= '0' && s[n] <= '9' {
		if n < 18 {
			v = v*10 + int64(s[n]-'0')
		}
		n++
	}
	return v, n, s[n:]
}

// scanVTTLines splits at CR, LF or CRLF; a CR at the end of the data waits for the next byte, which may be its LF.
func scanVTTLines(data []byte, atEOF bool) (int, []byte, error) {
	i := bytes.IndexAny(data, "\r\n")
	switch {
	case i < 0 && atEOF && len(data) > 0:
		return len(data), data, nil
	case i < 0:
		return 0, nil, nil
	case data[i] == '\n':
		return i + 1, data[:i], nil
	case i+1 < len(data):
		if data[i+1] == '\n' {
			return i + 2, data[:i], nil
		}
		return i + 1, data[:i], nil
	case atEOF:
		return i + 1, data[:i], nil
	}
	return 0, nil, nil
}

// Track returns the fields of the Matroska subtitle track the file becomes: S_TEXT/WEBVTT, its header as the
// CodecPrivate. The caller sets the number, language and name.
func (f *WebVTTFile) Track() mkv.Track {
	t := mkv.Track{Type: mkv.SubtitleTrack, Codec: "webvtt", CodecPrivate: []byte(f.Header)}
	if slices.ContainsFunc(f.Cues, func(c WebVTTCue) bool { return webVTTAdditionData(c) != nil }) {
		// The cues' BlockAddition 1, which a track whose MaxBlockAdditionID is 0 says it has none of.
		t.Unmodeled = []mkv.RawElement{{Parent: mkv.IDTrackEntry, ID: mkv.IDMaxBlockAdditionID, Data: []byte{1}}}
	}
	return t
}

// Blocks returns the cues as Matroska blocks of track trackNumber, in time order (a WebVTT file may list cues in
// any): the text as the frame, the end as the duration, the settings, identifier and comments as BlockAddition 1
// the way WebVTTAddition reads it, none when the cue has neither.
func (f *WebVTTFile) Blocks(trackNumber uint64) []mkv.Block {
	blocks := make([]mkv.Block, len(f.Cues))
	for i, c := range f.Cues {
		var dur int64
		if c.EndMs > c.StartMs {
			dur = c.EndMs - c.StartMs
		}
		blocks[i] = mkv.Block{
			TrackNumber: trackNumber, Timecode: c.StartMs, Duration: dur,
			Keyframe: true, // a cue depends on no other
			Data:     []byte(c.Text),
		}
		if add := webVTTAdditionData(c); add != nil {
			blocks[i].Additions = []mkv.BlockAddition{{ID: 1, Data: add}}
		}
	}
	slices.SortStableFunc(blocks, func(a, b mkv.Block) int { return cmp.Compare(a.Timecode, b.Timecode) })
	return blocks
}

// webVTTAdditionData is a cue's BlockAddition 1: settings, identifier, then the comments, each line ending cut so
// the first two stay one line; nil when all three are empty.
func webVTTAdditionData(c WebVTTCue) []byte {
	settings, id := vttLine(c.Settings), vttLine(c.ID)
	if settings == "" && id == "" && c.Comments == "" {
		return nil
	}
	s := settings + "\n" + id
	if c.Comments != "" {
		s += "\n" + c.Comments
	}
	return []byte(strings.TrimRight(s, "\n"))
}

// WebVTTToCues converts parsed WebVTT cues to the cues WriteWebVTT writes: times, settings and text; the identifier
// and comments have no place there.
func WebVTTToCues(cues []WebVTTCue) []Cue {
	out := make([]Cue, 0, len(cues))
	for _, c := range cues {
		out = append(out, Cue{StartMs: c.StartMs, EndMs: c.EndMs, Settings: c.Settings, Text: c.Text})
	}
	return out
}
