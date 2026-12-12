package ops

import (
	"fmt"
	"strings"

	"github.com/gravity-zero/mkvgo/internal/asstext"
	"github.com/gravity-zero/mkvgo/mkv"
)

// cueRewrite turns one block of a text subtitle track into the block of its WebVTT form, timing untouched.
type cueRewrite func(*mkv.Block) error

// webVTTHeader is the WebVTT header a converted track carries as its CodecPrivate: the minimal one a WebVTT file holds.
const webVTTHeader = "WEBVTT"

// webmSubtitles readies the text subtitles of c for a WebM, whose only subtitle is WebVTT: an SRT track becomes
// WebVTT, an ASS/SSA track too under flatten and is refused without it. The tracks of c change here, and the
// returned rewrites, by output track number, convert each block as the merge hands it out.
func webmSubtitles(c *mkv.Container, flatten bool) (map[uint64]cueRewrite, error) {
	rewrites := make(map[uint64]cueRewrite)
	for i := range c.Tracks {
		t := &c.Tracks[i]
		var text func([]byte) []byte
		switch t.Codec {
		case "srt":
			text = func(p []byte) []byte { return webVTTCueText(p, true) }
		case "ass", "ssa":
			if !flatten {
				return nil, fmt.Errorf("track %d (%s): a WebM carries WebVTT as its only subtitle, and styled subtitles (ASS/SSA) go to it only as plain text: set Options.FlattenStyledSubs to carry it so (styling, positioning and karaoke are lost), leave the track out, or write the output as .mkv", t.ID, t.Codec)
			}
			text = func(p []byte) []byte { return webVTTCueText(asstext.Block(p), false) }
		default:
			continue
		}
		src := *t // the source's encoding, to read each block's text
		rewrites[t.ID] = func(b *mkv.Block) error {
			p, err := src.DecodePayload(b.Data)
			if err != nil {
				return err
			}
			b.Data, b.Additions = text(p), nil // an SRT or ASS block's additions say nothing a WebVTT cue reads
			return nil
		}
		t.Codec, t.CodecPrivate = "webvtt", []byte(webVTTHeader)
		t.Compression, t.HeaderStripping = mkv.CompressionNone, nil
	}
	return rewrites, nil
}

// webVTTCueText is a subtitle's text as a WebVTT cue payload: &, < and > escaped, line ends as \n, blank lines
// dropped so the cue does not end early. Under markup the SRT tags WebVTT shares (b, i, u) are kept and font tags
// dropped; escaping > leaves no arrow to time another cue.
func webVTTCueText(data []byte, markup bool) []byte {
	s := strings.ReplaceAll(strings.ReplaceAll(string(data), "\r\n", "\n"), "\r", "\n")
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); {
		switch s[i] {
		case '&':
			b.WriteString("&amp;")
		case '>':
			b.WriteString("&gt;")
		case '<':
			if tag, n, ok := srtTag(s[i:]); markup && ok {
				b.WriteString(tag)
				i += n
				continue
			}
			b.WriteString("&lt;")
		default:
			b.WriteByte(s[i])
		}
		i++
	}
	lines := strings.Split(b.String(), "\n")
	kept := lines[:0]
	for _, l := range lines {
		if strings.TrimSpace(l) != "" {
			kept = append(kept, l)
		}
	}
	return []byte(strings.Join(kept, "\n"))
}

// srtTag is the SRT tag s opens on as WebVTT writes it ("" for a font tag, which WebVTT has no form for) and its
// length; ok is false when s opens on no such tag.
func srtTag(s string) (tag string, n int, ok bool) {
	end := strings.IndexByte(s, '>')
	if end < 0 || strings.IndexByte(s[1:end], '<') >= 0 {
		return "", 0, false
	}
	inner := strings.ToLower(s[1:end])
	name, closing := strings.CutPrefix(inner, "/")
	switch {
	case name == "b" || name == "i" || name == "u":
		if closing {
			return "</" + name + ">", end + 1, true
		}
		return "<" + name + ">", end + 1, true
	case name == "font" || !closing && (strings.HasPrefix(name, "font ") || strings.HasPrefix(name, "font\t")):
		return "", end + 1, true
	}
	return "", 0, false
}
