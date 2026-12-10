package subtitle

import (
	"bufio"
	"bytes"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/gravity-zero/mkvgo/mkv"
)

// SRTEntry is one SubRip cue: its start and end in milliseconds and its text.
type SRTEntry struct {
	StartMs int64
	EndMs   int64
	Text    string
}

// ParseSRT reads the SubRip file at path.
func ParseSRT(path string) ([]SRTEntry, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return ParseSRTReader(f)
}

// ParseSRTReader parses SRT entries from r, as ParseSRT does from a file - for a source the caller opened, through
// its own filesystem.
func ParseSRTReader(r io.Reader) ([]SRTEntry, error) {
	var entries []SRTEntry
	scanner := bufio.NewScanner(r)
	scanner.Buffer(make([]byte, 64*1024), 64*1024)
	scanner.Split(scanLinesKeepCR)

	for scanner.Scan() {
		raw := scanner.Text()
		line := strings.TrimSpace(raw)
		if line == "" || isDigitsOnly(line) {
			continue
		}
		start, end, ok := parseSRTTimeLine(line)
		if !ok {
			continue
		}
		// A file whose lines end in CRLF: the CR is the line end. In one whose lines end in LF, a CR inside a
		// cue is the cue's own - a Matroska cue stored with CRLF line breaks, demuxed - and stays.
		crlf := strings.HasSuffix(raw, "\r")
		var textLines []string
		for scanner.Scan() {
			tl := scanner.Text()
			if strings.TrimSpace(tl) == "" {
				break
			}
			if crlf {
				tl = strings.TrimSuffix(tl, "\r")
			}
			textLines = append(textLines, tl)
		}
		if n := len(textLines); n > 0 {
			textLines[n-1] = strings.TrimSuffix(textLines[n-1], "\r") // the cue's last line ends the cue
		}
		if len(textLines) > 0 {
			entries = append(entries, SRTEntry{
				StartMs: start, EndMs: end,
				Text: strings.Join(textLines, "\n"),
			})
		}
	}
	return entries, scanner.Err()
}

// scanLinesKeepCR is bufio.ScanLines without the removal of a CR before the LF.
func scanLinesKeepCR(data []byte, atEOF bool) (advance int, token []byte, err error) {
	if atEOF && len(data) == 0 {
		return 0, nil, nil
	}
	if i := bytes.IndexByte(data, '\n'); i >= 0 {
		return i + 1, data[:i], nil
	}
	if atEOF {
		return len(data), data, nil
	}
	return 0, nil, nil
}

// FormatSRTTime formats milliseconds as a SubRip time, HH:MM:SS,mmm.
func FormatSRTTime(ms int64) string {
	h := ms / mkv.MsPerHour
	m := (ms % mkv.MsPerHour) / mkv.MsPerMinute
	s := (ms % mkv.MsPerMinute) / mkv.MsPerSecond
	milli := ms % mkv.MsPerSecond
	return fmt.Sprintf("%02d:%02d:%02d,%03d", h, m, s, milli)
}

func isDigitsOnly(s string) bool {
	for _, c := range s {
		if c < '0' || c > '9' {
			return false
		}
	}
	return len(s) > 0
}

func parseSRTTimeLine(line string) (int64, int64, bool) {
	parts := strings.Split(line, "-->")
	if len(parts) != 2 {
		return 0, 0, false
	}
	start, ok1 := ParseSRTTimestamp(strings.TrimSpace(parts[0]))
	end, ok2 := ParseSRTTimestamp(strings.TrimSpace(parts[1]))
	return start, end, ok1 && ok2
}

// ParseSRTTimestamp reads hh:mm:ss,mmm, the milliseconds after a comma or, as some editors write them, a dot.
func ParseSRTTimestamp(s string) (int64, bool) {
	var h, m, sec, ms int64
	if i := strings.IndexAny(s, ",."); i >= 0 {
		s = s[:i] + ":" + s[i+1:]
	}
	n, _ := fmt.Sscanf(s, "%d:%d:%d:%d", &h, &m, &sec, &ms)
	if n != 4 || h < 0 || m < 0 || sec < 0 || ms < 0 {
		return 0, false
	}
	return h*mkv.MsPerHour + m*mkv.MsPerMinute + sec*mkv.MsPerSecond + ms, true
}
