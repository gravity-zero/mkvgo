package subtitle

import (
	"strings"
	"testing"
)

// TestParseSRTKeepsACarriageReturnInsideACue: a file whose lines end in LF keeps a CR written inside a cue's text -
// what a Matroska cue stored with CRLF line breaks demuxes to - so the cue comes back byte for byte; a file whose
// lines all end in CRLF has them read as line ends, as before.
func TestParseSRTKeepsACarriageReturnInsideACue(t *testing.T) {
	lf, err := ParseSRTReader(strings.NewReader("1\n00:00:01,000 --> 00:00:02,000\nfirst\r\nsecond\n\n2\n00:00:03,000 --> 00:00:04,000\nalone\n"))
	if err != nil || len(lf) != 2 || lf[0].Text != "first\r\nsecond" || lf[1].Text != "alone" {
		t.Fatalf("LF file: %q, %v; want the CR kept inside the first cue", lf, err)
	}
	crlf, err := ParseSRTReader(strings.NewReader("1\r\n00:00:01,000 --> 00:00:02,000\r\nfirst\r\nsecond\r\n\r\n2\r\n00:00:03,000 --> 00:00:04,000\r\nalone\r\n"))
	if err != nil || len(crlf) != 2 || crlf[0].Text != "first\nsecond" || crlf[1].Text != "alone" {
		t.Fatalf("CRLF file: %q, %v; want its line ends read as line ends", crlf, err)
	}
}
