package commands

import (
	"fmt"
	"strings"

	"github.com/gravity-zero/mkvgo/matroska"
	"github.com/gravity-zero/mkvgo/mp4"
)

// sourceCutShort reports whether path stops before the end it declares; nil for a whole file, stdin, a size that
// cannot be read, or a remote source: the check walks a fragmented MP4's every box, a request each.
func sourceCutShort(path string) *matroska.CutShort {
	if path == "-" || isRemoteURL(path) {
		return nil
	}
	var opts []matroska.Options
	if fs := sourceFS(path); fs != nil {
		opts = append(opts, matroska.Options{FS: fs})
	}
	cut, err := matroska.SourceCutShort(cliCtx, path, opts...)
	if err != nil {
		return nil
	}
	return cut
}

func CmdInfo(path string) {
	c, _ := loadContainer(path, false)
	cut := sourceCutShort(path)
	if cut != nil {
		noteDamage()
	}
	if JsonOutput {
		PrintJSON(struct {
			Path          string             `json:"path"`
			Title         string             `json:"title"`
			DurationMs    int64              `json:"duration_ms"`
			Truncated     *matroska.CutShort `json:"truncated,omitempty"`
			TimecodeScale int64              `json:"timecode_scale"`
			DocType       string             `json:"doc_type"`
			MuxingApp     string             `json:"muxing_app"`
			WritingApp    string             `json:"writing_app"`
			Tracks        int                `json:"tracks"`
			Chapters      int                `json:"chapters"`
			Attachments   int                `json:"attachments"`
			Tags          int                `json:"tags"`
		}{
			c.Path, c.Info.Title, c.DurationMs, cut, c.Info.TimecodeScale, c.DocType,
			c.Info.MuxingApp, c.Info.WritingApp,
			len(c.Tracks), len(c.Chapters), len(c.Attachments), len(c.Tags),
		})
		return
	}
	fmt.Printf("File:        %s\n", c.Path)
	fmt.Printf("Title:       %s\n", c.Info.Title)
	fmt.Printf("Duration:    %d ms\n", c.DurationMs)
	if cut != nil {
		fmt.Printf("Truncated:   %d of %d bytes - run `mkvgo diagnose`\n", cut.FileSize, cut.DeclaredSize)
	}
	fmt.Printf("Timebase:    %d ns/unit\n", c.Info.TimecodeScale)
	if c.DocType != "" {
		fmt.Printf("DocType:     %s\n", c.DocType)
	}
	fmt.Printf("MuxingApp:   %s\n", c.Info.MuxingApp)
	fmt.Printf("WritingApp:  %s\n", c.Info.WritingApp)
	fmt.Printf("Tracks:      %d\n", len(c.Tracks))
	fmt.Printf("Chapters:    %d\n", len(c.Chapters))
	fmt.Printf("Attachments: %d\n", len(c.Attachments))
	fmt.Printf("Tags:        %d\n", len(c.Tags))
}

// codecShown is the codec a listing names a track of c by: its short name, an MPEG audio track's among them (mp3,
// mp2), which the track keeps under its Matroska CodecID, and mov_text for the timed text of an MP4, read as srt.
func codecShown(c *matroska.Container, t matroska.Track) string {
	if n := c.TrackCodecName(&t); n == "mov_text" || strings.HasPrefix(t.Codec, "A_MPEG/L") {
		return n
	}
	return t.Codec
}

// langShown is the language a listing gives a track, the one its JSON resolves: und where that is empty, as for an
// MP4 track that states none.
func langShown(c *matroska.Container, t matroska.Track) string {
	if l := c.TrackLanguage(&t); l != "" {
		return l
	}
	return "und"
}

func CmdTracks(path string) {
	c, _ := loadContainer(path, false)
	if JsonOutput {
		PrintJSON(tracksForJSON(c))
		return
	}
	cr := carriageOf(c)
	for i, t := range c.Tracks {
		fmt.Printf("#%d  %-8s  %-10s  lang=%-5s  name=%q", t.ID, t.Type, codecShown(c, t), langShown(c, t), t.Name)
		fmt.Print(ownTrackID(t))
		if t.Width != nil && t.Height != nil {
			fmt.Printf("  %dx%d", *t.Width, *t.Height)
		}
		if t.Channels != nil {
			fmt.Printf("  %dch", *t.Channels)
		}
		if t.IsDefault {
			fmt.Print("  [default]")
		}
		if t.IsForced {
			fmt.Print("  [forced]")
		}
		if t.DolbyVision != nil {
			fmt.Printf("  [DoVi p%d%s]", t.DolbyVision.Profile, elSuffix(t.DolbyVision.EnhancementLayer))
		}
		if t.Unsupported != "" {
			fmt.Printf("  [not carried to Matroska: %s]", t.Unsupported)
		}
		if cr != nil && cr[i].MP4 != "" {
			fmt.Printf("  [not carried to MP4: %s]", cr[i].MP4)
		}
		if cr != nil && cr[i].HLS != "" {
			fmt.Printf("  [not carried to HLS: %s]", cr[i].HLS)
		}
		fmt.Println()
	}
}

func CmdChapters(path string) {
	c, _ := loadContainer(path, false)
	if JsonOutput {
		PrintJSON(c.Chapters)
		return
	}
	if len(c.Chapters) == 0 {
		fmt.Println("No chapters found.")
		return
	}
	for _, ch := range c.Chapters {
		fmt.Printf("  %s  [%s - %s]\n", ch.Title, FmtMs(ch.StartMs), FmtMs(ch.EndMs))
	}
}

func CmdAttachments(path string) {
	c, _ := loadContainer(path, false)
	if JsonOutput {
		type attJSON struct {
			ID          uint64 `json:"id"`
			Name        string `json:"name"`
			MIMEType    string `json:"mime_type"`
			Description string `json:"description,omitempty"`
			Size        int64  `json:"size"`
		}
		out := make([]attJSON, len(c.Attachments))
		for i, a := range c.Attachments {
			out[i] = attJSON{a.ID, a.Name, a.MIMEType, a.Description, a.Size}
		}
		PrintJSON(out)
		return
	}
	if len(c.Attachments) == 0 {
		fmt.Println("No attachments found.")
		return
	}
	for _, a := range c.Attachments {
		fmt.Printf("  #%d  %s  (%s, %d bytes)\n", a.ID, a.Name, a.MIMEType, a.Size)
	}
}

func CmdTags(path string) {
	c, _ := loadContainer(path, false)
	if JsonOutput {
		PrintJSON(c.Tags)
		return
	}
	if len(c.Tags) == 0 {
		fmt.Println("No tags found.")
		return
	}
	for i, tag := range c.Tags {
		target := tag.TargetType
		if target == "" {
			target = "global"
		}
		if tag.TargetTypeValue > 0 {
			target += fmt.Sprintf("  level=%d", tag.TargetTypeValue)
		}
		if tag.TargetID > 0 {
			target += fmt.Sprintf("  track=%d", tag.TargetID)
		}
		for _, more := range []struct {
			name string
			uids []uint64
		}{{"other_tracks", tag.OtherTrackUIDs}, {"editions", tag.EditionUIDs}, {"chapters", tag.ChapterUIDs}, {"attachments", tag.AttachmentUIDs}} {
			if len(more.uids) > 0 {
				target += "  " + more.name + "=" + strings.Trim(strings.ReplaceAll(fmt.Sprint(more.uids), " ", ","), "[]")
			}
		}
		fmt.Printf("Tag #%d  target=%s\n", i+1, target)
		for _, st := range tag.SimpleTags {
			lang := st.Language
			if lang == "" {
				lang = "und"
			}
			if st.LanguageBCP47 != "" {
				lang += ", " + st.LanguageBCP47
			}
			if st.Default != nil && !*st.Default {
				lang += ", not default"
			}
			fmt.Printf("  %s = %q  [%s]\n", st.Name, st.Value, lang)
		}
	}
}

func CmdProbe(path string) {
	c, dropped := loadContainer(path, true)
	cut := sourceCutShort(path)
	if cut != nil {
		noteDamage()
	}
	if JsonOutput {
		if len(dropped) == 0 {
			PrintJSON(containerForJSON(c, cut))
			return
		}
		PrintJSON(struct {
			*matroska.Container
			Tracks    []trackJSON        `json:"tracks"`
			Truncated *matroska.CutShort `json:"truncated,omitempty"`
			Dropped   []mp4.DroppedTrack `json:"dropped_tracks"`
		}{c, tracksForJSON(c), cut, dropped})
		return
	}
	fmt.Printf("File:        %s\n", c.Path)
	fmt.Printf("Title:       %s\n", c.Info.Title)
	fmt.Printf("Duration:    %s (%d ms)\n", FmtMs(c.DurationMs), c.DurationMs)
	if cut != nil {
		fmt.Printf("Truncated:   %d of %d bytes - run `mkvgo diagnose`\n", cut.FileSize, cut.DeclaredSize)
	}
	if c.DocType != "" {
		fmt.Printf("DocType:     %s\n", c.DocType)
	}
	fmt.Printf("MuxingApp:   %s\n", c.Info.MuxingApp)
	fmt.Printf("WritingApp:  %s\n", c.Info.WritingApp)
	if c.Info.DateUTC != nil {
		fmt.Printf("Date:        %s\n", c.Info.DateUTC.Format("2006-01-02 15:04:05 UTC"))
	}
	fmt.Println()

	fmt.Printf("Tracks (%d):\n", len(c.Tracks))
	cr := carriageOf(c)
	for i, t := range c.Tracks {
		fmt.Printf("  #%d  %-8s  %-10s  lang=%-5s  name=%q", t.ID, t.Type, codecShown(c, t), langShown(c, t), t.Name)
		fmt.Print(ownTrackID(t))
		if t.Width != nil && t.Height != nil {
			fmt.Printf("  %dx%d", *t.Width, *t.Height)
		}
		if t.SampleRate != nil {
			fmt.Printf("  %.0fHz", *t.SampleRate)
			if t.OutputSampleRate != nil && *t.OutputSampleRate != *t.SampleRate {
				fmt.Printf("(out %.0fHz)", *t.OutputSampleRate)
			}
		}
		if t.Channels != nil {
			fmt.Printf("  %dch", *t.Channels)
			if cl := t.ChannelLayout(); cl != "" {
				fmt.Printf("(%s)", cl)
			}
		}
		if t.BitDepth != nil {
			fmt.Printf("  %dbit", *t.BitDepth)
		}
		if t.Bitrate != nil {
			fmt.Printf("  %dkb/s", *t.Bitrate/1000)
		}
		if t.FrameCount > 0 {
			fmt.Printf("  %dframes", t.FrameCount)
		}
		if avg := t.AvgFrameRate(); avg > 0 {
			nominal := 0.0
			if t.FrameRate != nil {
				nominal = *t.FrameRate
			}
			// Show the average rate when it diverges from the nominal (VFR) or the
			// nominal is unknown; for clean CFR the two agree and it adds nothing.
			if nominal == 0 || avg < nominal*0.99 || avg > nominal*1.01 {
				fmt.Printf("  %.3ffps(avg)", avg)
			}
		}
		if t.DurationMs > 0 {
			fmt.Printf("  %.2fs", float64(t.DurationMs)/1000)
		}
		if t.IsDefault {
			fmt.Print("  [default]")
		}
		if t.IsForced {
			fmt.Print("  [forced]")
		}
		if t.Encryption != "" {
			fmt.Printf("  [encrypted: %s]", t.Encryption)
		}
		if t.Commentary {
			fmt.Print("  [comment]")
		}
		if t.HearingImpaired {
			fmt.Print("  [hearing-impaired]")
		}
		if t.VisualImpaired {
			fmt.Print("  [visual-impaired]")
		}
		if t.Original {
			fmt.Print("  [original]")
		}
		if t.TextDescriptions {
			fmt.Print("  [descriptions]")
		}
		if len(t.CodecPrivate) > 0 {
			fmt.Printf("  codec_private=%d bytes", len(t.CodecPrivate))
		}
		fmt.Println()
		if cn := t.FFprobeCodecName(); cn != t.Codec {
			fmt.Printf("        codec_name: %s\n", cn)
		}
		if ln := t.CodecLongName(); ln != "" {
			fmt.Printf("        codec_long_name: %s\n", ln)
		}
		if t.Type == matroska.VideoTrack && t.DisplayWidth != nil && t.DisplayHeight != nil {
			fmt.Printf("        aspect: sar=%s dar=%s\n", t.SampleAspectRatio(), t.DisplayAspectRatio())
		}
		if t.HFlip {
			fmt.Printf("        mirrored horizontally, then rotated %d° clockwise\n", t.Rotation)
		} else if t.Rotation != 0 {
			fmt.Printf("        rotation: %d° clockwise\n", t.Rotation)
		}
		if t.Profile != "" || t.Level != nil || t.PixelFormat != "" || t.ScanType != "" || t.FieldOrder != "" {
			fmt.Printf("        codec: profile=%q", t.Profile)
			if t.Level != nil {
				fmt.Printf(" level=%d", *t.Level)
			}
			if t.PixelFormat != "" {
				fmt.Printf(" pix_fmt=%s", t.PixelFormat)
			}
			if t.ScanType != "" {
				fmt.Printf(" scan=%s", t.ScanType)
			}
			if t.FieldOrder != "" {
				fmt.Printf(" field_order=%s", t.FieldOrder)
			}
			fmt.Println()
		}
		if t.ColorSpace != nil || t.ColorTransfer != nil || t.ColorPrimaries != nil {
			fmt.Printf("        colour: space=%s transfer=%s primaries=%s range=%s\n",
				t.ColorSpaceName(), t.ColorTransferName(), t.ColorPrimariesName(), t.ColorRangeName())
		} else if t.ColourDetermined {
			fmt.Printf("        colour: unspecified (determined - SDR)\n")
		}
		if hdr := t.HDR; hdr != nil {
			fmt.Print("        hdr10:")
			if hdr.MaxCLL > 0 || hdr.MaxFALL > 0 {
				fmt.Printf(" MaxCLL=%d MaxFALL=%d", hdr.MaxCLL, hdr.MaxFALL)
			}
			if md := hdr.MasteringDisplay; md != nil {
				fmt.Printf(" mastering(R=%.4g,%.4g G=%.4g,%.4g B=%.4g,%.4g WP=%.4g,%.4g lum=%.4g-%.4g)",
					md.RedX, md.RedY, md.GreenX, md.GreenY, md.BlueX, md.BlueY, md.WhiteX, md.WhiteY, md.LuminanceMin, md.LuminanceMax)
			}
			fmt.Println()
		}
		if dv := t.DolbyVision; dv != nil {
			fmt.Printf("        dolby vision: profile %d, level %d, bl_compatibility_id %d (rpu=%v el=%v bl=%v)%s\n",
				dv.Profile, dv.Level, dv.BLSignalCompatID, dv.RPUPresent, dv.ELPresent, dv.BLPresent, elSuffix(dv.EnhancementLayer))
		}
		if t.Unsupported != "" {
			fmt.Printf("        not carried to Matroska: %s\n", t.Unsupported)
		}
		if cr != nil && cr[i].MP4 != "" {
			fmt.Printf("        not carried to MP4: %s\n", cr[i].MP4)
		}
		if cr != nil && cr[i].HLS != "" {
			fmt.Printf("        not carried to HLS: %s\n", cr[i].HLS)
		}
		if t.StereoMode != nil || t.Projection != "" {
			fmt.Print("        spatial:")
			if sm := t.StereoModeName(); sm != "" {
				fmt.Printf(" stereo=%q", sm)
			}
			if t.Projection != "" {
				fmt.Printf(" projection=%s", t.Projection)
			}
			fmt.Println()
		}
	}

	if len(dropped) > 0 {
		fmt.Printf("\nDropped tracks (%d, not carried):\n", len(dropped))
		for _, d := range dropped {
			fmt.Printf("  #%d  %-8s  %s\n", d.ID, d.Type, d.Reason)
		}
	}
	if len(c.Keyframes) > 0 {
		fmt.Printf("\nKeyframes: %d (first %s, last %s)\n",
			len(c.Keyframes), FmtMs(c.Keyframes[0]), FmtMs(c.Keyframes[len(c.Keyframes)-1]))
	} else if c.DocType != "" && hasVideoTrack(c) {
		fmt.Printf("\nKeyframes: none (no Cues: probe reads the index, it does not walk the clusters; `mkvgo reindex` writes one)\n")
	}
	if c.Fragmented {
		fmt.Printf("\nFragmented MP4 (frame rate from trex, keyframes from mfra/sidx; fall back if either is empty)\n")
	}

	if len(c.Chapters) > 0 {
		fmt.Printf("\nChapters (%d):\n", len(c.Chapters))
		for _, ch := range c.Chapters {
			fmt.Printf("  %s  [%s - %s]\n", ch.Title, FmtMs(ch.StartMs), FmtMs(ch.EndMs))
		}
	}
	if len(c.Attachments) > 0 {
		fmt.Printf("\nAttachments (%d):\n", len(c.Attachments))
		for _, a := range c.Attachments {
			fmt.Printf("  #%d  %s  (%s, %d bytes)\n", a.ID, a.Name, a.MIMEType, a.Size)
		}
	}
	if len(c.Tags) > 0 {
		fmt.Printf("\nTags (%d):\n", len(c.Tags))
		for _, tag := range c.Tags {
			for _, st := range tag.SimpleTags {
				fmt.Printf("  %s = %q\n", st.Name, st.Value)
			}
		}
	}
}

// hasVideoTrack reports whether the container carries a video track.
func hasVideoTrack(c *matroska.Container) bool {
	for i := range c.Tracks {
		if c.Tracks[i].Type == matroska.VideoTrack {
			return true
		}
	}
	return false
}

// elSuffix names a profile 7 enhancement layer when -in-band read it.
func elSuffix(el matroska.DolbyVisionEL) string {
	if el == matroska.DolbyVisionELUnknown {
		return ""
	}
	return " " + string(el)
}

// ownTrackID names the track ID the file itself gives t when it is not the ID the commands take (an MP4 that numbers
// its tracks otherwise): the one a remux refusal uses, and a "dropped track N (file track M)" line gives beside N.
func ownTrackID(t matroska.Track) string {
	if t.FileTrackID == 0 || t.FileTrackID == t.ID {
		return ""
	}
	return fmt.Sprintf("  [file track %d]", t.FileTrackID)
}
