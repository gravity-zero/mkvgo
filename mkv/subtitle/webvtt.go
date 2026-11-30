package subtitle

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/gravity-zero/mkvgo/internal/shown"
	"github.com/gravity-zero/mkvgo/mkv"
)

// webvtt.go - WebVTT serialization. A Cue is the timed-text unit; WriteWebVTT
// emits a valid WebVTT file from cues, and the converters turn the package's
// parsed SRT/ASS into cues. FileToWebVTT is the file-level entry point that
// replaces an external conversion fork for subtitle sidecars.

// Cue is a single WebVTT cue.
type Cue struct {
	StartMs  int64
	EndMs    int64
	Settings string // optional cue settings (e.g. "line:90%"); "" for none
	Text     string // payload, may contain newlines
}

// WebVTTAddition reads a Matroska WebVTT cue's BlockAddition (BlockAddID 1): its first line is the cue settings
// list, its second the cue identifier, the rest the comment blocks before the cue (draft-ietf-cellar-codec 5.4.4).
// Both "" when the block carries none.
func WebVTTAddition(adds []mkv.BlockAddition) (settings, id string) {
	for _, a := range adds {
		if a.ID != 1 {
			continue
		}
		lines := strings.SplitN(strings.ReplaceAll(strings.ReplaceAll(string(a.Data), "\r\n", "\n"), "\r", "\n"), "\n", 3) // CR, LF and CRLF all end a line
		settings = vttLine(lines[0])
		if len(lines) > 1 {
			id = vttLine(lines[1])
		}
		return settings, id
	}
	return "", ""
}

// FormatVTTTime formats a millisecond timestamp as a WebVTT time HH:MM:SS.mmm.
func FormatVTTTime(ms int64) string {
	if ms < 0 {
		ms = 0
	}
	h := ms / mkv.MsPerHour
	m := (ms % mkv.MsPerHour) / mkv.MsPerMinute
	s := (ms % mkv.MsPerMinute) / mkv.MsPerSecond
	milli := ms % mkv.MsPerSecond
	return fmt.Sprintf("%02d:%02d:%02d.%03d", h, m, s, milli)
}

// WriteWebVTT writes cues as a WebVTT file. Cues with empty text are skipped; the
// rest are written in order with a "WEBVTT" header. Inline markup (<i>, <b>, …) is
// kept verbatim - it is valid in both SRT and WebVTT.
func WriteWebVTT(w io.Writer, cues []Cue) error {
	bw := bufio.NewWriter(w)
	if _, err := bw.WriteString("WEBVTT\n\n"); err != nil {
		return err
	}
	for _, c := range cues {
		text := vttCueText(c.Text)
		if text == "" {
			continue
		}
		timing := FormatVTTTime(c.StartMs) + " --> " + FormatVTTTime(c.EndMs)
		if settings := vttLine(c.Settings); settings != "" {
			timing += " " + settings
		}
		if _, err := fmt.Fprintf(bw, "%s\n%s\n\n", timing, text); err != nil {
			return err
		}
	}
	return bw.Flush()
}

// vttLine keeps s up to its first line end, and nothing when it holds an arrow: a settings list or an identifier
// that went on would end its line and time a cue of its own.
func vttLine(s string) string {
	if i := strings.IndexAny(s, "\r\n"); i >= 0 {
		s = s[:i]
	}
	if strings.Contains(s, "-->") {
		return ""
	}
	return s
}

// vttCueText is a cue's text as one cue's payload: line ends as \n, no blank line to end it early, no arrow to time another.
func vttCueText(s string) string {
	s = strings.ReplaceAll(strings.ReplaceAll(s, "\r\n", "\n"), "\r", "\n")
	s = strings.ReplaceAll(s, "-->", "--&gt;")
	var lines []string
	for _, l := range strings.Split(s, "\n") {
		if strings.TrimSpace(l) != "" {
			lines = append(lines, l)
		}
	}
	return strings.Join(lines, "\n")
}

// SRTToCues converts parsed SRT entries to WebVTT cues. SRT and WebVTT share the
// same cue-body syntax, so the text passes through unchanged.
func SRTToCues(entries []SRTEntry) []Cue {
	cues := make([]Cue, 0, len(entries))
	for _, e := range entries {
		cues = append(cues, Cue{StartMs: e.StartMs, EndMs: e.EndMs, Text: e.Text})
	}
	return cues
}

// ASSToCues converts parsed ASS dialogue events to WebVTT cues, reducing each to
// plain text: override blocks ({\...}) are stripped and the ASS escapes \N/\n/\h
// become newlines/spaces. Styling and positioning are discarded (lossy).
func ASSToCues(events []ASSEvent) []Cue {
	cues := make([]Cue, 0, len(events))
	for _, e := range events {
		cues = append(cues, Cue{StartMs: e.StartMs, EndMs: e.EndMs, Text: assEventText(e.Fields)})
	}
	return cues
}

// assEventText extracts the dialogue text from an external ASS event's fields
// (Style,Name,MarginL,MarginR,MarginV,Effect,Text) and flattens it to plain text.
func assEventText(fields string) string {
	parts := strings.SplitN(fields, ",", 7)
	if len(parts) < 7 {
		return ""
	}
	return flattenASSText(parts[6])
}

// FlattenASSBlock flattens a Matroska S_TEXT/ASS block payload
// (ReadOrder,Layer,Style,Name,MarginL,MarginR,MarginV,Effect,Text) to plain text.
// Used when extracting an embedded ASS subtitle track to WebVTT.
func FlattenASSBlock(data []byte) string {
	parts := strings.SplitN(string(data), ",", 9)
	if len(parts) < 9 {
		return ""
	}
	return flattenASSText(parts[8])
}

// flattenASSText strips ASS override blocks and converts the ASS line escapes.
func flattenASSText(s string) string {
	s = stripASSOverride(s)
	s = strings.ReplaceAll(s, `\N`, "\n")
	s = strings.ReplaceAll(s, `\n`, "\n")
	s = strings.ReplaceAll(s, `\h`, " ")
	return strings.TrimSpace(s)
}

// stripASSOverride removes ASS override blocks delimited by { and }.
func stripASSOverride(s string) string {
	if !strings.ContainsRune(s, '{') {
		return s
	}
	var b strings.Builder
	b.Grow(len(s))
	depth := 0
	for _, r := range s {
		switch r {
		case '{':
			depth++
		case '}':
			if depth > 0 {
				depth--
			}
		default:
			if depth == 0 {
				b.WriteRune(r)
			}
		}
	}
	return b.String()
}

// ShiftCues returns cues with every timestamp shifted by offsetMs (positive or
// negative) - a virtual subtitle resync: no source is rewritten, the shift is
// applied wherever cues are about to be rendered or windowed. A cue whose
// shifted end lands at or before 0 is dropped (it would never appear on
// screen); a cue straddling 0 is clamped to start at 0 (some of it still
// airs). offsetMs == 0 returns cues unchanged (same slice, same order), so
// the zero-offset path stays byte-identical to before this existed.
func ShiftCues(cues []Cue, offsetMs int64) []Cue {
	if offsetMs == 0 {
		return cues
	}
	out := make([]Cue, 0, len(cues))
	for _, c := range cues {
		c.StartMs += offsetMs
		c.EndMs += offsetMs
		if c.EndMs <= 0 {
			continue
		}
		if c.StartMs < 0 {
			c.StartMs = 0
		}
		out = append(out, c)
	}
	return out
}

// ResolveCueEnds fills any cue whose end is unset (<= its start, e.g. no source
// duration) from the next cue's start, falling back to defaultDurMs for the last
// cue. Cues must already be in start order. SettleCueEnds is the rule mkvgo
// applies: it also ends a cue once read, and at the media's end.
func ResolveCueEnds(cues []Cue, defaultDurMs int64) {
	for i := range cues {
		if cues[i].EndMs > cues[i].StartMs {
			continue
		}
		if i+1 < len(cues) && cues[i+1].StartMs > cues[i].StartMs {
			cues[i].EndMs = cues[i+1].StartMs
		} else {
			cues[i].EndMs = cues[i].StartMs + defaultDurMs
		}
	}
}

// ErrNoCues: a subtitle file with content in it yielded no cue. The parsers
// skip what they do not understand, so a file in another encoding (UTF-16
// SRT, the common case) or that is not subtitles at all converts to nothing;
// delivering that as an empty WebVTT with success would hide it.
var ErrNoCues = errors.New("no subtitle cue recognized")

// FileToWebVTT reads an external subtitle file and writes it as WebVTT to w. The
// format is detected from the extension: .srt, .ass/.ssa, or .vtt (already WebVTT,
// streamed through). It replaces an external conversion fork for sidecars. A
// file with content that yields no cue is refused with ErrNoCues; a blank file
// converts to an empty WebVTT.
func FileToWebVTT(srcPath string, w io.Writer) error {
	format, err := webVTTSourceFormat(filepath.Ext(srcPath))
	if err != nil {
		return err
	}
	f, err := os.Open(srcPath)
	if err != nil {
		if format == "" {
			return err
		}
		return fmt.Errorf("parse %s: %w", format, err)
	}
	defer f.Close()
	return toWebVTT(f, format, shown.Path(srcPath)+": ", w)
}

// ReaderToWebVTT converts the subtitle file read from r to WebVTT, as FileToWebVTT does a file - for a source the
// caller opened, through its own filesystem. ext is the file's extension (filepath.Ext of its name), which says
// the format as it does there.
func ReaderToWebVTT(r io.Reader, ext string, w io.Writer) error {
	format, err := webVTTSourceFormat(ext)
	if err != nil {
		return err
	}
	return toWebVTT(r, format, "", w)
}

// webVTTSourceFormat names the format an extension stands for, "" for WebVTT itself.
func webVTTSourceFormat(ext string) (string, error) {
	switch strings.ToLower(ext) {
	case ".vtt":
		return "", nil
	case ".ass", ".ssa":
		return "ASS", nil
	case ".srt", "":
		return "SRT", nil
	}
	return "", fmt.Errorf("unsupported subtitle file extension %q", ext)
}

// toWebVTT writes r, in format, as WebVTT; name starts the ErrNoCues refusal of content that yields no cue.
func toWebVTT(r io.Reader, format, name string, w io.Writer) error {
	if format == "" {
		_, err := io.Copy(w, r)
		return err
	}
	src := &contentReader{r: r}
	var cues []Cue
	if format == "ASS" {
		ass, err := ParseASSReader(src)
		if err != nil {
			return fmt.Errorf("parse ASS: %w", err)
		}
		cues = ASSToCues(ass.Events)
	} else {
		entries, err := ParseSRTReader(src)
		if err != nil {
			return fmt.Errorf("parse SRT: %w", err)
		}
		cues = SRTToCues(entries)
	}
	if len(cues) == 0 && src.hasContent() {
		return fmt.Errorf("%s%w (%d bytes of content, none of it %s text - is the file UTF-8 %s?)", name, ErrNoCues, src.n, format, format)
	}
	return WriteWebVTT(w, cues)
}

// contentReader counts the bytes read through it and notes whether any is anything but white space.
type contentReader struct {
	r       io.Reader
	n       int64
	content bool
	cut     []byte // the start of a rune the last read ended inside
}

func (c *contentReader) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	c.n += int64(n)
	if c.content || n == 0 {
		return n, err
	}
	b := p[:n]
	if len(c.cut) > 0 {
		b = append(c.cut, b...)
	}
	for len(b) > 0 && utf8.FullRune(b) {
		r, size := utf8.DecodeRune(b)
		if !unicode.IsSpace(r) {
			c.content = true
			return n, err
		}
		b = b[size:]
	}
	c.cut = append([]byte(nil), b...)
	return n, err
}

// hasContent: a rune the input stopped inside is content, as an undecodable byte is.
func (c *contentReader) hasContent() bool { return c.content || len(c.cut) > 0 }
