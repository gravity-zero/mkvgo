// Package asstext reduces ASS/SSA dialogue to plain text, the one flattening the MP4 and WebM outputs share.
package asstext

import "strings"

// Block is the plain text of a Matroska S_TEXT/ASS block payload (ReadOrder, Layer, Style, Name, MarginL, MarginR,
// MarginV, Effect, Text): the eight leading fields dropped, then Text. A payload without them is taken whole as the
// text. Drawing commands are not handled apart: their braces go, their coordinates stay as text. Lossy by nature:
// styling, positioning and karaoke are discarded.
func Block(payload []byte) []byte {
	s := string(payload)
	if parts := strings.SplitN(s, ",", 9); len(parts) == 9 {
		s = parts[8]
	}
	return []byte(Text(s))
}

// Text strips the override blocks ({...}) of an ASS dialogue text and turns the escapes \N and \n into line breaks
// and \h into a space.
func Text(s string) string {
	s = stripOverrides(s)
	s = strings.ReplaceAll(s, `\N`, "\n")
	s = strings.ReplaceAll(s, `\n`, "\n")
	return strings.ReplaceAll(s, `\h`, " ")
}

// stripOverrides removes the override blocks delimited by { and }, nested ones included.
func stripOverrides(s string) string {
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
