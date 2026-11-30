package subtitle

import (
	"bufio"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"

	"github.com/gravity-zero/mkvgo/mkv"
)

// ASSFile is a parsed ASS/SSA file: its header (script info and styles, verbatim) and its Dialogue events.
type ASSFile struct {
	Header string
	Events []ASSEvent
}

// ASSEvent is one Dialogue line: its start and end in milliseconds, its layer and the fields after the times.
type ASSEvent struct {
	StartMs int64
	EndMs   int64
	Layer   string // the Dialogue's first field: the layer a renderer stacks it on
	Fields  string // Style,Name,MarginL,MarginR,MarginV,Effect,Text
}

// ParseASS reads the ASS/SSA file at path.
func ParseASS(path string) (*ASSFile, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return ParseASSReader(f)
}

// ParseASSReader parses ASS/SSA from r, as ParseASS does from a file - for a source the caller opened, through
// its own filesystem.
func ParseASSReader(r io.Reader) (*ASSFile, error) {
	ass := &ASSFile{}
	scanner := bufio.NewScanner(r)
	scanner.Buffer(make([]byte, 256*1024), 256*1024)

	var headerLines []string
	inEvents := false
	pastFormat := false

	for scanner.Scan() {
		line := scanner.Text()
		trimmed := strings.TrimSpace(line)

		if strings.EqualFold(trimmed, "[Events]") {
			inEvents = true
			headerLines = append(headerLines, line)
			continue
		}
		if !inEvents {
			headerLines = append(headerLines, line)
			continue
		}
		if strings.HasPrefix(trimmed, "Format:") {
			headerLines = append(headerLines, line)
			pastFormat = true
			continue
		}
		if !pastFormat {
			headerLines = append(headerLines, line)
			continue
		}
		if strings.HasPrefix(trimmed, "Dialogue:") {
			ev, err := parseASSDialogue(trimmed)
			if err != nil {
				continue
			}
			ass.Events = append(ass.Events, ev)
		}
	}

	ass.Header = strings.Join(headerLines, "\n")
	return ass, scanner.Err()
}

// FormatASSTimestamp formats milliseconds as an ASS time, H:MM:SS.cc (centiseconds, truncated).
func FormatASSTimestamp(ms int64) string {
	h := ms / mkv.MsPerHour
	m := (ms % mkv.MsPerHour) / mkv.MsPerMinute
	s := (ms % mkv.MsPerMinute) / mkv.MsPerSecond
	cs := (ms % mkv.MsPerSecond) / 10
	return fmt.Sprintf("%d:%02d:%02d.%02d", h, m, s, cs)
}

// ParseASSTimestamp reads an ASS time, H:MM:SS.cc, into milliseconds; ok is false when s is not one.
func ParseASSTimestamp(s string) (int64, bool) {
	var h, m, sec, cs int64
	s = strings.Replace(s, ".", ":", 1)
	n, _ := fmt.Sscanf(s, "%d:%d:%d:%d", &h, &m, &sec, &cs)
	if n != 4 {
		return 0, false
	}
	return h*mkv.MsPerHour + m*mkv.MsPerMinute + sec*mkv.MsPerSecond + cs*10, true
}

func parseASSDialogue(line string) (ASSEvent, error) {
	after := strings.TrimPrefix(line, "Dialogue:")
	after = strings.TrimSpace(after)

	parts := strings.SplitN(after, ",", 10)
	if len(parts) < 10 {
		return ASSEvent{}, fmt.Errorf("not enough fields in Dialogue line")
	}

	start, ok1 := ParseASSTimestamp(strings.TrimSpace(parts[1]))
	end, ok2 := ParseASSTimestamp(strings.TrimSpace(parts[2]))
	if !ok1 || !ok2 {
		return ASSEvent{}, fmt.Errorf("invalid timestamps")
	}

	layer := strings.TrimSpace(parts[0])
	if _, err := strconv.Atoi(layer); err != nil {
		layer = "0" // an SSA "Marked=0" or a malformed layer: the bottom one
	}
	return ASSEvent{StartMs: start, EndMs: end, Layer: layer, Fields: strings.Join(parts[3:], ",")}, nil
}
