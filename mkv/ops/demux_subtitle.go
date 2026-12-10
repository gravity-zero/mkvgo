package ops

import (
	"fmt"
	"io"
	"strings"

	"github.com/gravity-zero/mkvgo/mkv"
	"github.com/gravity-zero/mkvgo/mkv/subtitle"
)

// textSubtitleFormat writes a text subtitle track as the file of its format - SRT, ASS/SSA, WebVTT - each cue with
// its times, one that states no end ended as an extraction ends it; nil for any other track. Written bare, the
// texts followed one another with no time, under the format's name.
func textSubtitleFormat(t mkv.Track, mediaEndMs int64) *demuxFormat {
	if t.Type != mkv.SubtitleTrack {
		return nil
	}
	q := &openCues{mediaEndMs: mediaEndMs}
	cue := func(blk mkv.Block, text string, write func(endMs int64) error) error {
		endMs := int64(0)
		if blk.Duration > 0 {
			endMs = blk.Timecode + blk.Duration
		}
		return q.add(blk.Timecode, endMs, text, write)
	}
	end := func(io.Writer) error { return q.flush(0, false) }
	switch t.Codec {
	case "srt":
		seq := 0
		return &demuxFormat{ext: "srt", end: end, frame: func(w io.Writer, blk mkv.Block, data []byte) error {
			text := trimNulls(data)
			if text == "" {
				return nil
			}
			return cue(blk, text, func(endMs int64) error {
				seq++
				_, err := fmt.Fprintf(w, "%d\n%s --> %s\n%s\n\n", seq, subtitle.FormatSRTTime(blk.Timecode), subtitle.FormatSRTTime(endMs), text)
				return err
			})
		}}
	case "ass", "ssa":
		return &demuxFormat{ext: t.Codec, end: end,
			head: func(w io.Writer) error {
				if len(t.CodecPrivate) == 0 {
					return nil
				}
				_, err := fmt.Fprintf(w, "%s\n", t.CodecPrivate)
				return err
			},
			frame: func(w io.Writer, blk mkv.Block, data []byte) error {
				text := trimNulls(data)
				parts := strings.SplitN(text, ",", 3) // ReadOrder, Layer, then the fields from Style on
				if len(parts) < 3 {
					return nil
				}
				return cue(blk, subtitle.FlattenASSBlock([]byte(text)), func(endMs int64) error {
					_, err := fmt.Fprintf(w, "Dialogue: %s,%s,%s,%s\n", parts[1], subtitle.FormatASSTimestamp(blk.Timecode), subtitle.FormatASSTimestamp(endMs), parts[2])
					return err
				})
			}}
	case "webvtt":
		return &demuxFormat{ext: "vtt", end: end,
			head: func(w io.Writer) error {
				header := strings.TrimRight(string(t.CodecPrivate), "\r\n")
				if !strings.HasPrefix(header, "WEBVTT") {
					header = "WEBVTT"
				}
				_, err := fmt.Fprintf(w, "%s\n\n", header)
				return err
			},
			frame: func(w io.Writer, blk mkv.Block, data []byte) error {
				text := strings.Trim(trimNulls(data), "\r\n")
				if text == "" {
					return nil
				}
				settings, id := subtitle.WebVTTAddition(blk.Additions)
				return cue(blk, text, func(endMs int64) error {
					timing := subtitle.FormatVTTTime(blk.Timecode) + " --> " + subtitle.FormatVTTTime(endMs)
					if settings != "" {
						timing += " " + settings
					}
					if id != "" {
						timing = id + "\n" + timing
					}
					_, err := fmt.Fprintf(w, "%s\n%s\n\n", timing, text)
					return err
				})
			}}
	}
	return nil
}
