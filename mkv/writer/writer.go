package writer

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"

	"github.com/gravity-zero/mkvgo/ebml"
	"github.com/gravity-zero/mkvgo/internal/shown"
	"github.com/gravity-zero/mkvgo/mkv"
)

// ErrBlockOutOfCluster is returned (errors.Is) when a block's time is further from its Cluster's Timestamp than
// the 16 bits of a block's relative timecode hold.
var ErrBlockOutOfCluster = errors.New("block out of its cluster's reach")

type ew struct {
	bytes.Buffer
	err error
}

func (e *ew) uint(id uint32, val uint64) {
	if e.err != nil {
		return
	}
	e.err = WriteUintElement(&e.Buffer, id, val)
}

func (e *ew) float64(id uint32, val float64) {
	if e.err != nil {
		return
	}
	e.err = WriteFloatElement(&e.Buffer, id, val)
}

func (e *ew) str(id uint32, val string) {
	if e.err != nil {
		return
	}
	e.err = WriteStringElement(&e.Buffer, id, val)
}

func (e *ew) raw(id uint32, val []byte) {
	if e.err != nil {
		return
	}
	e.err = WriteBytesElement(&e.Buffer, id, val)
}

func (e *ew) master(id uint32, fn func(*ew)) {
	if e.err != nil {
		return
	}
	var child ew
	fn(&child)
	if child.err != nil {
		e.err = child.err
		return
	}
	e.err = WriteMasterElement(&e.Buffer, id, child.Bytes())
}

func (e *ew) flush(w io.Writer, id uint32) error {
	if e.err != nil {
		return e.err
	}
	return WriteMasterElement(w, id, e.Bytes())
}

// Write serialises c's METADATA ONLY - EBML header, Info, Tracks, Chapters,
// Attachments, Tags. It writes NO Clusters (a Container holds no block data)
// and no Cues/SeekHead, so the result is not a playable media file. For a
// complete file, write blocks through MKVWriter or NewStreamWriter, or remux
// from a source (ops.RemuxToWebM, mp4.RemuxToMP4, ops.Mux).
func Write(w io.Writer, c *mkv.Container) error {
	if err := WriteEBMLHeader(w); err != nil {
		return err
	}
	return writeSegment(w, c)
}

// WriteWebM writes c as a WebM file: it first verifies that every track uses a
// WebM-compatible codec (mkv.ValidateWebM), then writes the container with the
// "webm" DocType. If any track is incompatible it returns an error without
// writing anything - mkvgo cannot transcode, so this is a hard failure.
func WriteWebM(w io.Writer, c *mkv.Container) error {
	if err := mkv.ValidateWebM(c); err != nil {
		return err
	}
	if err := writeEBMLHeaderDocType(w, "webm", mkv.WebMDocTypeVersion(c)); err != nil {
		return err
	}
	// WebM permits only a restricted element set, so write just Info + Tracks
	// (no chapters/attachments/tags). NOTE: like writer.Write, this writes
	// metadata only - NO clusters. For a complete, playable .webm use
	// writer.NewWebMStreamWriter or ops.RemuxToWebM.
	var seg bytes.Buffer
	if err := WriteSegmentInfo(&seg, &c.Info, c.DurationMs); err != nil {
		return err
	}
	if len(c.Tracks) > 0 {
		if err := WriteTracks(&seg, c.Tracks); err != nil {
			return err
		}
	}
	return WriteMasterElement(w, mkv.IDSegment, seg.Bytes())
}

func writeSegment(w io.Writer, c *mkv.Container) error {
	var seg bytes.Buffer
	if err := WriteSegmentInfo(&seg, &c.Info, c.DurationMs); err != nil {
		return err
	}
	if len(c.Tracks) > 0 {
		if err := WriteTracks(&seg, c.Tracks); err != nil {
			return err
		}
	}
	if len(c.Chapters) > 0 || len(c.OtherEditions) > 0 {
		if err := WriteContainerChapters(&seg, c); err != nil {
			return err
		}
	}
	if len(c.Attachments) > 0 {
		if err := WriteAttachments(&seg, c.Attachments); err != nil {
			return err
		}
	}
	if len(c.Tags) > 0 {
		if err := WriteTags(&seg, c.Tags); err != nil {
			return err
		}
	}
	return WriteMasterElement(w, mkv.IDSegment, seg.Bytes())
}

// WriteUintElement writes element id holding val as an unsigned integer in its fewest bytes.
func WriteUintElement(w io.Writer, id uint32, val uint64) error {
	n := ebml.UintLen(val)
	if _, err := ebml.WriteElementHeader(w, id, int64(n)); err != nil {
		return err
	}
	_, err := ebml.WriteUint(w, val, n)
	return err
}

// WriteFloatElement writes element id holding val as an 8-byte float.
func WriteFloatElement(w io.Writer, id uint32, val float64) error {
	if _, err := ebml.WriteElementHeader(w, id, 8); err != nil {
		return err
	}
	_, err := ebml.WriteFloat(w, val)
	return err
}

// WriteStringElement writes element id holding the string val.
func WriteStringElement(w io.Writer, id uint32, val string) error {
	if _, err := ebml.WriteElementHeader(w, id, int64(len(val))); err != nil {
		return err
	}
	_, err := ebml.WriteString(w, val)
	return err
}

// WriteBytesElement writes element id holding the bytes val.
func WriteBytesElement(w io.Writer, id uint32, val []byte) error {
	if _, err := ebml.WriteElementHeader(w, id, int64(len(val))); err != nil {
		return err
	}
	_, err := ebml.WriteBytes(w, val)
	return err
}

// WriteMasterElement writes master element id around children, its already encoded content.
func WriteMasterElement(w io.Writer, id uint32, children []byte) error {
	if _, err := ebml.WriteElementHeader(w, id, int64(len(children))); err != nil {
		return err
	}
	_, err := w.Write(children)
	return err
}

// WriteEBMLHeader writes the EBML header of a Matroska file (DocType "matroska", version 4, read version 2).
func WriteEBMLHeader(w io.Writer) error {
	return writeEBMLHeaderDocType(w, "matroska", 4)
}

// WriteEBMLHeaderWebM writes an EBML header declaring the "webm" DocType.
func WriteEBMLHeaderWebM(w io.Writer) error {
	return writeEBMLHeaderDocType(w, "webm", mkv.WebMDocTypeVersion(nil))
}

func writeEBMLHeaderDocType(w io.Writer, docType string, version uint64) error {
	var e ew
	e.uint(ebml.IDEBMLVersion, 1)
	e.uint(ebml.IDEBMLReadVersion, 1)
	e.uint(ebml.IDEBMLMaxIDLength, 4)
	e.uint(ebml.IDEBMLMaxSizeLength, 8)
	e.str(ebml.IDDocType, docType)
	e.uint(ebml.IDDocTypeVersion, version)
	e.uint(ebml.IDDocTypeReadVersion, 2)
	return e.flush(w, ebml.IDEBMLHeader)
}

// WriteSegmentInfo writes the Segment Info element.
//
// durationMs is a FALLBACK, used only when info.Duration is 0: a non-zero
// info.Duration is the authoritative declared length and is written verbatim,
// so a metadata rewrite preserves the sub-millisecond precision that
// Container.DurationMs has truncated away, and so an explicit edit of
// info.Duration is honoured. An op whose output is NOT the same length as the
// source it copied info from must therefore clear info.Duration - see
// ops.metaForNewDuration and NewStreamWriter, which both do exactly that.
func WriteSegmentInfo(w io.Writer, info *mkv.SegmentInfo, durationMs int64) error {
	var e ew
	// A zero TimecodeScale means "unset": fall back to the Matroska default
	// (1_000_000 = 1 ms) so a Duration can still be derived from durationMs.
	scale := info.TimecodeScale
	if scale <= 0 {
		scale = 1_000_000
	}
	e.uint(mkv.IDTimecodeScale, uint64(scale))
	if info.Duration > 0 {
		e.float64(mkv.IDDuration, info.Duration)
	} else if durationMs > 0 {
		e.float64(mkv.IDDuration, float64(durationMs)*1e6/float64(scale))
	}
	if info.Title != "" {
		e.str(mkv.IDTitle, info.Title)
	}
	mux := info.MuxingApp
	if mux == "" {
		mux = "mkvgo"
	}
	e.str(mkv.IDMuxingApp, mux)
	wapp := info.WritingApp
	if wapp == "" {
		wapp = "mkvgo"
	}
	e.str(mkv.IDWritingApp, wapp)
	if info.DateUTC != nil {
		epoch := int64(978307200)
		nanos := (info.DateUTC.Unix()-epoch)*1e9 + int64(info.DateUTC.Nanosecond())
		e.raw(mkv.IDDateUTC, binary.BigEndian.AppendUint64(nil, uint64(nanos))) // a date is 8 bytes, whatever its value
	}
	if len(info.SegmentUID) > 0 {
		e.raw(mkv.IDSegmentUID, info.SegmentUID)
	}
	if len(info.PrevUID) > 0 {
		e.raw(mkv.IDPrevUID, info.PrevUID)
	}
	if len(info.NextUID) > 0 {
		e.raw(mkv.IDNextUID, info.NextUID)
	}
	return e.flush(w, mkv.IDInfo)
}

// WriteTracks writes the Tracks element: one TrackEntry per track.
func WriteTracks(w io.Writer, tracks []mkv.Track) error {
	var e ew
	for i := range tracks {
		if enc := tracks[i].Encryption; enc != "" {
			return fmt.Errorf("track %d is encrypted (%s): mkvgo does not carry encrypted tracks", tracks[i].ID, enc)
		}
		if tracks[i].Type.Number() == 0 {
			return fmt.Errorf("track %d has no TrackType Matroska defines (%q): mkvgo cannot write it", tracks[i].ID, tracks[i].Type)
		}
		if tracks[i].Compression == mkv.CompressionUnknown {
			return fmt.Errorf("track %d is compressed with %s: mkvgo cannot carry it", tracks[i].ID, tracks[i].Compression)
		}
		e.master(mkv.IDTrackEntry, func(te *ew) {
			writeTrackFields(te, &tracks[i])
		})
	}
	return e.flush(w, mkv.IDTracks)
}

func writeTrackFields(e *ew, t *mkv.Track) {
	e.uint(mkv.IDTrackNumber, t.ID)
	uid := t.UID
	if uid == 0 {
		uid = t.ID
	}
	e.uint(mkv.IDTrackUID, uid)

	e.uint(mkv.IDTrackType, t.Type.Number())
	e.str(mkv.IDCodecID, CodecIDFromShort(t.Codec))
	if len(t.CodecPrivate) > 0 {
		e.raw(mkv.IDCodecPrivate, t.CodecPrivate)
	}
	// DefaultDuration round-trips the source's nominal frame duration: the raw
	// nanosecond value when the reader kept it (audio needs it to time laced
	// frames), else re-derived from the declared frame rate. Without it every
	// rewrite silently dropped the value.
	if ns := defaultDurationNs(t); ns > 0 {
		e.uint(mkv.IDDefaultDuration, uint64(ns))
	}
	if t.Language != "" {
		e.str(mkv.IDLanguage, t.Language)
	}
	if t.LanguageBCP47 != "" {
		e.str(mkv.IDLanguageBCP47, t.LanguageBCP47)
	}
	if t.Name != "" {
		e.str(mkv.IDName, t.Name)
	}
	if t.CodecDelay > 0 {
		e.uint(mkv.IDCodecDelay, uint64(t.CodecDelay))
	}
	if t.SeekPreRoll > 0 {
		e.uint(mkv.IDSeekPreRoll, uint64(t.SeekPreRoll))
	}
	if !t.IsDefault {
		e.uint(mkv.IDFlagDefault, 0)
	}
	if t.IsForced {
		e.uint(mkv.IDFlagForced, 1)
	}
	// The spec default of each disposition flag is 0: a false one is no element, a true one writes 1.
	for _, f := range [...]struct {
		id  uint32
		set bool
	}{{mkv.IDFlagHearingImpaired, t.HearingImpaired}, {mkv.IDFlagVisualImpaired, t.VisualImpaired},
		{mkv.IDFlagTextDescriptions, t.TextDescriptions}, {mkv.IDFlagOriginal, t.Original}, {mkv.IDFlagCommentary, t.Commentary}} {
		if f.set {
			e.uint(f.id, 1)
		}
	}
	rollable := (t.Rotation%360 != 0 || t.HFlip) && (t.Projection == "" || t.Projection == "rectangular")
	if t.Type == mkv.VideoTrack && (t.Width != nil || t.Height != nil || t.DisplayWidth != nil || t.DisplayHeight != nil || hasColour(t) || rollable || hasUnmodeled(t, mkv.IDVideo)) {
		e.master(mkv.IDVideo, func(v *ew) {
			if t.Width != nil {
				v.uint(mkv.IDPixelWidth, uint64(*t.Width))
			}
			if t.Height != nil {
				v.uint(mkv.IDPixelHeight, uint64(*t.Height))
			}
			if stated32(t.DisplayWidth, derived(t).DisplayWidth) {
				v.uint(mkv.IDDisplayWidth, uint64(*t.DisplayWidth))
			}
			if stated32(t.DisplayHeight, derived(t).DisplayHeight) {
				v.uint(mkv.IDDisplayHeight, uint64(*t.DisplayHeight))
			}
			if hasColour(t) {
				v.master(mkv.IDColour, func(c *ew) {
					d := derived(t)
					if stated16(t.ColorRange, d.ColorRange) {
						c.uint(mkv.IDColourRange, uint64(*t.ColorRange))
					}
					if stated16(t.ColorSpace, d.ColorSpace) {
						c.uint(mkv.IDColourMatrix, uint64(*t.ColorSpace))
					}
					if stated16(t.ColorTransfer, d.ColorTransfer) {
						c.uint(mkv.IDColourTransfer, uint64(*t.ColorTransfer))
					}
					if stated16(t.ColorPrimaries, d.ColorPrimaries) {
						c.uint(mkv.IDColourPrimaries, uint64(*t.ColorPrimaries))
					}
					writeColourLayout(c, t.ColourLayout)
					writeHDRStatic(c, t.HDR)
				})
			}
			if rollable {
				v.master(mkv.IDProjection, func(pr *ew) {
					pr.uint(mkv.IDProjectionType, 0)
					yaw, roll := mkv.ProjectionPose(t.Rotation, t.HFlip)
					if yaw != 0 {
						pr.float64(mkv.IDProjectionPoseYaw, yaw)
					}
					if roll != 0 {
						pr.float64(mkv.IDProjectionPoseRoll, roll)
					}
				})
			}
			writeUnmodeled(v, t, mkv.IDVideo)
		})
	}
	for _, m := range t.BlockAdditionMappings {
		e.master(mkv.IDBlockAdditionMapping, func(me *ew) {
			if m.Value != 0 {
				me.uint(mkv.IDBlockAddIDValue, m.Value)
			}
			if m.Name != "" {
				me.str(mkv.IDBlockAddIDName, m.Name)
			}
			me.uint(mkv.IDBlockAddIDType, m.Type)
			if len(m.ExtraData) > 0 {
				me.raw(mkv.IDBlockAddIDExtraData, m.ExtraData)
			}
		})
	}
	if t.DolbyVision != nil {
		_, addType := t.DolbyVision.BoxType()
		rec := mkv.EncodeDolbyVisionConfig(t.DolbyVision)
		e.master(mkv.IDBlockAdditionMapping, func(m *ew) {
			// No BlockAddIDValue: the configuration describes no BlockAdditional, and 1 is out of the element's range.
			m.uint(mkv.IDBlockAddIDType, uint64(addType))
			m.raw(mkv.IDBlockAddIDExtraData, rec)
		})
	}
	if t.Type == mkv.AudioTrack && (t.SampleRate != nil || t.OutputSampleRate != nil || t.Channels != nil || t.BitDepth != nil || hasUnmodeled(t, mkv.IDAudio)) {
		e.master(mkv.IDAudio, func(a *ew) {
			if t.SampleRate != nil {
				a.float64(mkv.IDSamplingFreq, *t.SampleRate)
			}
			if t.OutputSampleRate != nil {
				a.float64(mkv.IDOutputSamplingFreq, *t.OutputSampleRate)
			}
			if t.Channels != nil {
				a.uint(mkv.IDChannels, uint64(*t.Channels))
			}
			if t.BitDepth != nil {
				a.uint(mkv.IDBitDepth, uint64(*t.BitDepth))
			}
			writeUnmodeled(a, t, mkv.IDAudio)
		})
	}
	writeUnmodeled(e, t, mkv.IDTrackEntry)
	switch {
	case len(t.HeaderStripping) > 0:
		e.master(mkv.IDContentEncodings, func(enc *ew) {
			enc.master(mkv.IDContentEncoding, func(ce *ew) {
				ce.master(mkv.IDContentCompression, func(cc *ew) {
					cc.uint(mkv.IDContentCompAlgo, 3)
					cc.raw(mkv.IDContentCompSettings, t.HeaderStripping)
				})
			})
		})
	case t.Compression != mkv.CompressionNone && t.Compression != mkv.CompressionHeaderStrip:
		// The reader hands block payloads back COMPRESSED, so an op that copies
		// blocks copies them still compressed - and the output must keep saying
		// so. Dropping the declaration here is what would leave a remuxed file
		// holding zlib bytes it claims are plain: the track would simply stop
		// working, with nothing in the file to say why.
		e.master(mkv.IDContentEncodings, func(enc *ew) {
			enc.master(mkv.IDContentEncoding, func(ce *ew) {
				ce.master(mkv.IDContentCompression, func(cc *ew) {
					cc.uint(mkv.IDContentCompAlgo, t.Compression.Algo())
				})
			})
		})
	}
}

// WriteChapters writes the Chapters element: chapters in one default edition.
func WriteChapters(w io.Writer, chapters []mkv.Chapter) error {
	return WriteEditions(w, chapters, nil)
}

// WriteEditions writes chapters as the default edition and each of others as its own edition, never mixed.
func WriteEditions(w io.Writer, chapters []mkv.Chapter, others []mkv.Edition) error {
	return writeEditions(w, mkv.Edition{Chapters: chapters}, others)
}

// WriteContainerChapters writes c's Chapters element: its chapters under the UID and flags of c.ChaptersEdition, then
// its other editions.
func WriteContainerChapters(w io.Writer, c *mkv.Container) error {
	first := c.ChaptersEdition
	first.Chapters = c.Chapters
	return writeEditions(w, first, c.OtherEditions)
}

// everyEnd reports whether each chapter that plays states its end, which an ordered edition requires (RFC 9559
// section 20.2.4).
func everyEnd(chapters []mkv.Chapter) bool {
	for i := range chapters {
		ch := &chapters[i]
		if len(ch.SubChapters) == 0 && ch.EndMs <= 0 && ch.EndSubNs <= 0 && len(ch.SegmentUID) == 0 || !everyEnd(ch.SubChapters) {
			return false
		}
	}
	return true
}

// uidTaker hands out UIDs for elements that state none (0, which the schema excludes): the lowest ones left free.
type uidTaker struct {
	used map[uint64]bool
	next uint64
}

func (u *uidTaker) of(id uint64) uint64 {
	if id != 0 {
		return id
	}
	for u.next++; u.used[u.next]; u.next++ {
	}
	return u.next
}

func (u *uidTaker) useChapters(chapters []mkv.Chapter) {
	for i := range chapters {
		u.used[chapters[i].ID] = true
		u.useChapters(chapters[i].SubChapters)
	}
}

func writeEditions(w io.Writer, first mkv.Edition, others []mkv.Edition) error {
	var e ew
	uids := &uidTaker{used: map[uint64]bool{}}
	uids.useChapters(first.Chapters)
	for i := range others {
		uids.useChapters(others[i].Chapters)
	}
	edition := func(ed mkv.Edition) {
		e.master(mkv.IDEditionEntry, func(x *ew) {
			if ed.UID != 0 {
				x.uint(mkv.IDEditionUID, ed.UID)
			}
			if ed.Default {
				x.uint(mkv.IDEditionFlagDefault, 1)
			}
			if ed.Hidden {
				x.uint(mkv.IDEditionFlagHidden, 1)
			}
			if ed.Ordered && everyEnd(ed.Chapters) {
				x.uint(mkv.IDEditionFlagOrdered, 1)
			}
			for _, r := range ed.Unmodeled {
				x.raw(r.ID, r.Data)
			}
			for i := range ed.Chapters {
				writeChapterAtom(x, &ed.Chapters[i], uids, 0)
			}
		})
	}
	first.Default = first.Default || len(others) > 0
	edition(first)
	for _, ed := range others {
		ed.Default = false
		edition(ed)
	}
	return e.flush(w, mkv.IDChapters)
}

// maxChapterWriteDepth mirrors the reader's nesting limit, so a hand-built
// container cannot recurse this writer past what mkvgo will read back.
const maxChapterWriteDepth = 64

// writeChapterAtom writes one chapter and, nested inside it, its sub-chapters -
// which the reader has always parsed and every other op carries around, but
// which this used to drop on the floor at write time.
func writeChapterAtom(ed *ew, ch *mkv.Chapter, uids *uidTaker, depth int) {
	if depth > maxChapterWriteDepth {
		if ed.err == nil {
			ed.err = fmt.Errorf("chapter nesting exceeds %d levels", maxChapterWriteDepth)
		}
		return
	}
	ed.master(mkv.IDChapterAtom, func(a *ew) {
		a.uint(mkv.IDChapterUID, uids.of(ch.ID))
		start := uint64(ch.StartMs)*1000000 + uint64(ch.StartSubNs)
		a.uint(mkv.IDChapterTimeStart, start)
		if ch.EndMs > 0 || ch.EndSubNs > 0 {
			a.uint(mkv.IDChapterTimeEnd, max(uint64(ch.EndMs)*1000000+uint64(ch.EndSubNs), start))
		}
		languages := 0
		for _, r := range ch.Unmodeled {
			if r.Parent == mkv.IDChapterDisplay {
				languages++
			} else {
				a.raw(r.ID, r.Data)
			}
		}
		if ch.Title != "" || languages > 0 { // after the displays kept whole: a reader takes the last one's title
			a.master(mkv.IDChapterDisplay, func(d *ew) {
				d.str(mkv.IDChapString, ch.Title)
				for _, r := range ch.Unmodeled {
					if r.Parent == mkv.IDChapterDisplay {
						d.raw(r.ID, r.Data)
					}
				}
			})
		}
		if len(ch.SegmentUID) > 0 {
			a.raw(mkv.IDChapterSegmentUID, ch.SegmentUID)
		}
		// Nested atoms come after the atom's own fields.
		for i := range ch.SubChapters {
			writeChapterAtom(a, &ch.SubChapters[i], uids, depth+1)
		}
	})
}

// WriteTags writes the Tags element.
func WriteTags(w io.Writer, tags []mkv.Tag) error {
	var e ew
	for i := range tags {
		tag := &tags[i]
		e.master(mkv.IDTag, func(te *ew) {
			te.master(mkv.IDTargets, func(tgt *ew) {
				if tag.TargetTypeValue > 0 {
					tgt.uint(mkv.IDTargetTypeValue, tag.TargetTypeValue)
				}
				if tag.TargetType != "" {
					tgt.str(mkv.IDTargetType, tag.TargetType)
				}
				for _, uids := range []struct {
					id   uint32
					uids []uint64
				}{
					{mkv.IDTagTrackUID, tag.TrackUIDs()},
					{mkv.IDTagEditionUID, tag.EditionUIDs},
					{mkv.IDTagChapterUID, tag.ChapterUIDs},
					{mkv.IDTagAttachmentUID, tag.AttachmentUIDs},
				} {
					for _, uid := range uids.uids {
						if uid > 0 {
							tgt.uint(uids.id, uid)
						}
					}
				}
			})
			for j := range tag.SimpleTags {
				writeSimpleTagElement(te, &tag.SimpleTags[j])
			}
		})
	}
	return e.flush(w, mkv.IDTags)
}

func writeSimpleTagElement(parent *ew, st *mkv.SimpleTag) {
	parent.master(mkv.IDSimpleTag, func(se *ew) {
		se.str(mkv.IDTagName, st.Name)
		if st.Value != "" {
			se.str(mkv.IDTagString, st.Value)
		}
		if len(st.Binary) > 0 {
			se.raw(mkv.IDTagBinary, st.Binary)
		}
		if st.Language != "" {
			se.str(mkv.IDTagLanguage, st.Language)
		}
		if st.LanguageBCP47 != "" {
			se.str(mkv.IDTagLanguageBCP47, st.LanguageBCP47)
		}
		if st.Default != nil {
			def := uint64(0)
			if *st.Default {
				def = 1
			}
			se.uint(mkv.IDTagDefault, def)
		}
		for i := range st.SubTags {
			writeSimpleTagElement(se, &st.SubTags[i])
		}
	})
}

// WriteAttachments streams the Attachments element instead of building it in
// memory. An attachment payload is unbounded user data - a subtitle font set is
// tens of megabytes - and the nested element buffers held every byte three times
// over at the peak: once in the source container, once in the per-file buffer,
// once in the buffer accumulating the set. Sizes are computed from the payload
// lengths, which are known without copying anything, so the peak is now the
// data the caller already holds.
func WriteAttachments(w io.Writer, attachments []mkv.Attachment) error {
	return WriteAttachmentsFrom(w, attachments, nil)
}

// WriteAttachmentsFrom is WriteAttachments for a caller whose payloads are still
// on disk: open is asked for a reader positioned on the payload of an attachment
// whose Data is nil (see mkv.Attachment.DataPath). It may be nil when every
// payload is in hand.
func WriteAttachmentsFrom(w io.Writer, attachments []mkv.Attachment, open func(*mkv.Attachment) (io.Reader, error)) error {
	// The small children (name, mime type, UID) are cheap to materialise; only
	// the payload is kept out of memory.
	metas := make([][]byte, len(attachments))
	bodies := make([]int64, len(attachments))
	var total int64
	uids := &uidTaker{used: map[uint64]bool{}}
	for i := range attachments {
		uids.used[attachments[i].ID] = true
	}
	for i := range attachments {
		att := &attachments[i]
		// The name, media type, UID and data are mandatory without a default: written even when empty.
		var m ew
		m.str(mkv.IDFileName, att.Name)
		m.str(mkv.IDFileMimeType, att.MIMEType)
		if att.Description != "" {
			m.str(mkv.IDFileDescription, att.Description)
		}
		m.uint(mkv.IDFileUID, uids.of(att.ID))
		if m.err != nil {
			return m.err
		}
		metas[i] = m.Bytes()

		n := payloadLen(att)
		hdr, err := elementHeaderLen(mkv.IDFileData, n)
		if err != nil {
			return err
		}
		bodies[i] = int64(len(metas[i])) + hdr + n
		fileHdr, err := elementHeaderLen(mkv.IDAttachedFile, bodies[i])
		if err != nil {
			return err
		}
		total += fileHdr + bodies[i]
	}

	if _, err := ebml.WriteElementHeader(w, mkv.IDAttachments, total); err != nil {
		return err
	}
	for i := range attachments {
		att := &attachments[i]
		if _, err := ebml.WriteElementHeader(w, mkv.IDAttachedFile, bodies[i]); err != nil {
			return err
		}
		if _, err := w.Write(metas[i]); err != nil {
			return err
		}
		n := payloadLen(att)
		if _, err := ebml.WriteElementHeader(w, mkv.IDFileData, n); err != nil {
			return err
		}
		if n == 0 {
			continue
		}
		if att.Data != nil {
			if _, err := w.Write(att.Data); err != nil {
				return err
			}
			continue
		}
		// The payload was left on disk (reader.WithoutAttachmentData): copy it
		// through, so a font never becomes resident just to be forwarded.
		if open == nil {
			return fmt.Errorf("attachment %q: its payload was left in %s (WithoutAttachmentData) and nothing reads it there: load it first (LoadAttachmentData), or open the file with its attachments", att.Name, shown.Path(att.DataPath))
		}
		src, err := open(att)
		if err != nil {
			return fmt.Errorf("attachment %q: %w", att.Name, err)
		}
		copied, cerr := io.CopyN(w, src, n)
		if c, ok := src.(io.Closer); ok {
			c.Close()
		}
		if cerr != nil {
			return fmt.Errorf("attachment %q: %w", att.Name, cerr)
		}
		if copied != n {
			return fmt.Errorf("attachment %q: copied %d bytes, declared %d", att.Name, copied, n)
		}
	}
	return nil
}

// payloadLen is the attachment's payload length whether the bytes are in hand or
// still on disk.
func payloadLen(att *mkv.Attachment) int64 {
	if att.Data != nil {
		return int64(len(att.Data))
	}
	if att.DataPath != "" && att.Size > 0 {
		return att.Size
	}
	return 0
}

// elementHeaderLen is the encoded length of an element header, so a size can be
// computed without writing the element.
func elementHeaderLen(id uint32, size int64) (int64, error) {
	var b bytes.Buffer
	n, err := ebml.WriteElementHeader(&b, id, size)
	return int64(n), err
}

// WriteSimpleBlock writes one SimpleBlock of track trackNum, relTC after its cluster's timestamp.
func WriteSimpleBlock(w io.Writer, trackNum uint64, relTC int16, keyframe bool, data []byte) error {
	return writeSimpleBlock(w, relTC, &mkv.Block{TrackNumber: trackNum, Keyframe: keyframe, Data: data})
}

// The flags of a block, RFC 9559 sections 10.1 and 10.2: a BlockGroup's Block has only the invisible one.
const (
	flagKeyframe    = 0x80
	flagInvisible   = 0x08
	flagDiscardable = 0x01
)

// simpleFlags are the SimpleBlock flags of b, lacing aside.
func simpleFlags(b *mkv.Block) (flags byte) {
	if b.Keyframe {
		flags |= flagKeyframe
	}
	if b.Invisible {
		flags |= flagInvisible
	}
	if b.Discardable {
		flags |= flagDiscardable
	}
	return flags
}

func writeSimpleBlock(w io.Writer, relTC int16, b *mkv.Block) error {
	trackNum, data := b.TrackNumber, b.Data
	trackVINT := ebml.DataSizeLen(int64(trackNum))
	bodySize := int64(trackVINT + 2 + 1 + len(data))

	if _, err := ebml.WriteElementHeader(w, mkv.IDSimpleBlock, bodySize); err != nil {
		return err
	}
	if _, err := ebml.WriteDataSize(w, int64(trackNum)); err != nil {
		return err
	}
	var tcBuf [2]byte
	tcBuf[0] = byte(uint16(relTC) >> 8)
	tcBuf[1] = byte(relTC)
	if _, err := w.Write(tcBuf[:]); err != nil {
		return err
	}
	if _, err := w.Write([]byte{simpleFlags(b)}); err != nil {
		return err
	}
	_, err := w.Write(data)
	return err
}

// unitsOfMs converts milliseconds to the timecode units of scale (nanoseconds a
// unit), rounding away from zero: the first unit the reader, which truncates,
// hands back as ms. Truncating here as well lost a millisecond on every
// rewrite of a file whose timebase is not the millisecond.
func unitsOfMs(ms, scale int64) int64 {
	if scale <= 0 {
		scale = mkv.DefaultTimecodeScale
	}
	if scale == mkv.DefaultTimecodeScale {
		return ms
	}
	ns := ms * mkv.DefaultTimecodeScale
	if ns < 0 {
		return -((-ns + scale - 1) / scale)
	}
	return (ns + scale - 1) / scale
}

// WriteCluster writes one cluster at clusterTS (milliseconds) holding blocks, timed in timecodeScale units.
func WriteCluster(w io.Writer, clusterTS int64, timecodeScale int64, blocks []mkv.Block) error {
	_, err := WriteClusterOffsets(w, clusterTS, timecodeScale, blocks)
	return err
}

// WriteClusterOffsets is WriteCluster that also returns each block's offset inside the cluster's data (what a CueRelativePosition records).
func WriteClusterOffsets(w io.Writer, clusterTS int64, timecodeScale int64, blocks []mkv.Block) ([]int64, error) {
	var e ew
	return writeClusterOffsets(w, &e, clusterTS, timecodeScale, blocks, nil)
}

// grouped reports whether b holds what only a BlockGroup carries.
func grouped(b *mkv.Block) bool {
	return b.Duration > 0 || b.DiscardPaddingNs != 0 || len(b.Additions) > 0 || len(b.Unmodeled) > 0
}

// groupDuration is the BlockDuration of b's BlockGroup in timecodeScale units. A track stating a DefaultDuration
// (frameNs) has one in every group (RFC 9559 section 5.1.3.5.3): the frame's, less the padding it discards.
func groupDuration(b *mkv.Block, timecodeScale, frameNs int64) uint64 {
	if b.Duration > 0 || frameNs <= 0 {
		return uint64(unitsOfMs(b.Duration, timecodeScale))
	}
	padding := b.DiscardPaddingNs
	if padding < 0 {
		padding = -padding
	}
	if padding < 0 || padding > frameNs {
		padding = frameNs
	}
	return uint64(max((frameNs-padding+timecodeScale/2)/timecodeScale, 1))
}

// defaultDurationNs is the DefaultDuration written for t, 0 for none.
func defaultDurationNs(t *mkv.Track) int64 {
	switch {
	case t.DefaultDurationNs > 0:
		return t.DefaultDurationNs
	case t.FrameRate != nil && *t.FrameRate > 0:
		return int64(1e9 / *t.FrameRate + 0.5)
	}
	return 0
}

// frameDurations maps each track stating a DefaultDuration to it.
func frameDurations(tracks []mkv.Track) map[uint64]int64 {
	out := map[uint64]int64{}
	for i := range tracks {
		if ns := defaultDurationNs(&tracks[i]); ns > 0 {
			out[tracks[i].ID] = ns
		}
	}
	return out
}

// writeClusterOffsets is WriteClusterOffsets assembling the cluster in e, which it resets first.
func writeClusterOffsets(w io.Writer, e *ew, clusterTS int64, timecodeScale int64, blocks []mkv.Block, frameNs map[uint64]int64) ([]int64, error) {
	if timecodeScale <= 0 { // guard against divide-by-zero from a malformed source
		timecodeScale = 1000000
	}
	if clusterTS < 0 {
		return nil, fmt.Errorf("cluster timestamp %dms is negative, which a Cluster Timestamp (unsigned) cannot hold", clusterTS)
	}
	clusterUnits := unitsOfMs(clusterTS, timecodeScale)
	rawTS := uint64(clusterUnits)
	e.Reset()
	e.err = nil
	e.uint(mkv.IDTimestamp, rawTS)
	offsets := make([]int64, len(blocks))
	// lastTC is each track's previous block in this cluster, for the
	// ReferenceBlock of a non-keyframe BlockGroup.
	lastTC := map[uint64]int64{}
	for i := 0; i < len(blocks); i++ {
		b := &blocks[i]
		offsets[i] = int64(e.Len())
		// Block timecodes are milliseconds internally; the SimpleBlock offset is
		// stored in raw timecode-scale units, like the cluster Timestamp above.
		// Each end is converted on its own: the offset of two converted times
		// is not the converted offset.
		delta := unitsOfMs(b.Timecode, timecodeScale) - clusterUnits
		if delta < math.MinInt16 || delta > math.MaxInt16 {
			return nil, fmt.Errorf("block timecode %dms is %+d timecode units from cluster start %dms, outside SimpleBlock's int16 range: %w", b.Timecode, delta, clusterTS, ErrBlockOutOfCluster)
		}
		relTC := int16(delta)
		if e.err != nil {
			break
		}
		if grouped(b) {
			// A block with an explicit duration (e.g. a subtitle cue) or a padding
			// to discard is written as a BlockGroup so it can be carried. A Block has no
			// keyframe flag: a frame that is not a keyframe says so by naming a
			// ReferenceBlock, without which every demuxer takes it for one.
			rawDur := groupDuration(b, timecodeScale, frameNs[b.TrackNumber])
			var ref *int64
			if !b.Keyframe {
				// The frame before it on the track, when this cluster holds
				// one; else the tick before. What a demuxer reads is whether a
				// reference exists.
				d := int64(-1)
				if prev, ok := lastTC[b.TrackNumber]; ok && prev < b.Timecode {
					d = min(unitsOfMs(prev, timecodeScale)-unitsOfMs(b.Timecode, timecodeScale), -1)
				}
				ref = &d
			}
			e.err = writeBlockGroup(&e.Buffer, relTC, b, rawDur, ref)
			lastTC[b.TrackNumber] = b.Timecode
			continue
		}
		if n := lacedRun(blocks[i:]); n > 1 {
			// Frames of one source lace that share its timecode: written back
			// as one laced block. As separate blocks they would all claim the
			// same instant, and the timing the lace implied would be lost.
			e.err = writeLacedSimpleBlock(&e.Buffer, relTC, blocks[i:i+n])
			lastTC[b.TrackNumber] = b.Timecode
			for k := i + 1; k < i+n; k++ {
				offsets[k] = offsets[i] // the lace's frames share its block
			}
			i += n - 1
			continue
		}
		e.err = writeSimpleBlock(&e.Buffer, relTC, b)
		lastTC[b.TrackNumber] = b.Timecode
	}
	return offsets, e.flush(w, mkv.IDCluster)
}

// maxLaceFrames is the most frames one laced block can hold: the count is
// stored on one byte, minus one.
const maxLaceFrames = 256

// lacedRun returns how many leading blocks form one lace to write back: frames
// read from a laced block (Block.Laced) of the same track, all at the same
// timecode, none carrying a duration. 1 when blocks[0] stands alone.
func lacedRun(blocks []mkv.Block) int {
	first := &blocks[0]
	if !first.Laced || grouped(first) {
		return 1
	}
	n := 1
	for n < len(blocks) && n < maxLaceFrames {
		b := &blocks[n]
		if !b.Laced || grouped(b) || b.TrackNumber != first.TrackNumber ||
			b.Timecode != first.Timecode || simpleFlags(b) != simpleFlags(first) {
			break
		}
		n++
	}
	return n
}

// writeLacedSimpleBlock writes frames as one laced SimpleBlock: fixed-size
// lacing when every frame has the same size, Xiph lacing otherwise.
func writeLacedSimpleBlock(w io.Writer, relTC int16, frames []mkv.Block) error {
	trackNum := frames[0].TrackNumber
	fixed := true
	total := 0
	for i := range frames {
		fixed = fixed && len(frames[i].Data) == len(frames[0].Data)
		total += len(frames[i].Data)
	}
	// The lacing header: the frame count minus one, then - Xiph lacing only -
	// the size of every frame but the last, each as a run of 255s closed by a
	// smaller byte.
	lace := []byte{byte(len(frames) - 1)}
	flags := byte(0x04) // fixed-size lacing
	if !fixed {
		flags = 0x02 // Xiph lacing
		for i := range frames[:len(frames)-1] {
			sz := len(frames[i].Data)
			for ; sz >= 255; sz -= 255 {
				lace = append(lace, 255)
			}
			lace = append(lace, byte(sz))
		}
	}
	flags |= simpleFlags(&frames[0])
	trackVINT := ebml.DataSizeLen(int64(trackNum))
	bodySize := int64(trackVINT + 2 + 1 + len(lace) + total)
	if _, err := ebml.WriteElementHeader(w, mkv.IDSimpleBlock, bodySize); err != nil {
		return err
	}
	if _, err := ebml.WriteDataSize(w, int64(trackNum)); err != nil {
		return err
	}
	if _, err := w.Write([]byte{byte(uint16(relTC) >> 8), byte(relTC), flags}); err != nil {
		return err
	}
	if _, err := w.Write(lace); err != nil {
		return err
	}
	for i := range frames {
		if _, err := w.Write(frames[i].Data); err != nil {
			return err
		}
	}
	return nil
}

// WriteBlockGroup writes a BlockGroup containing a Block and a BlockDuration
// (in raw timecode-scale units). Used for subtitle cues, which need a duration.
func WriteBlockGroup(w io.Writer, trackNum uint64, relTC int16, data []byte, rawDuration uint64) error {
	return writeBlockGroup(w, relTC, &mkv.Block{TrackNumber: trackNum, Data: data}, rawDuration, nil)
}

// writeSintElement writes a signed integer element in the fewest bytes that
// hold it, two's complement, big-endian.
func writeSintElement(w io.Writer, id uint32, val int64) error {
	n := 1
	for n < 8 && (val < -(int64(1)<<(8*n-1)) || val >= int64(1)<<(8*n-1)) {
		n++
	}
	if _, err := ebml.WriteElementHeader(w, id, int64(n)); err != nil {
		return err
	}
	var buf [8]byte
	for i := 0; i < n; i++ {
		buf[i] = byte(val >> (8 * (n - 1 - i)))
	}
	_, err := w.Write(buf[:n])
	return err
}

// writeBlockGroup is WriteBlockGroup with an optional ReferenceBlock (the
// referenced frame's timestamp relative to this block's, in raw
// timecode-scale units): its presence is what marks the frame as not a
// keyframe. A block with a padding and no duration names no BlockDuration.
func writeBlockGroup(w io.Writer, relTC int16, b *mkv.Block, rawDuration uint64, ref *int64) error {
	trackNum, data, paddingNs, additions := b.TrackNumber, b.Data, b.DiscardPaddingNs, b.Additions
	var head, tail bytes.Buffer // the group around the frame, which goes to w as it is
	trackVINT := ebml.DataSizeLen(int64(trackNum))
	bodySize := int64(trackVINT + 2 + 1 + len(data))
	if _, err := ebml.WriteElementHeader(&head, mkv.IDBlock, bodySize); err != nil {
		return err
	}
	if _, err := ebml.WriteDataSize(&head, int64(trackNum)); err != nil {
		return err
	}
	var flags byte
	if b.Invisible {
		flags = flagInvisible
	}
	head.Write([]byte{byte(uint16(relTC) >> 8), byte(relTC), flags}) // timecode + flags
	if len(additions) > 0 {                                          // after the Block, as the schema orders a BlockGroup
		var adds bytes.Buffer
		for _, a := range additions {
			var more bytes.Buffer
			if a.ID != 1 { // 1 is the default
				if err := WriteUintElement(&more, mkv.IDBlockAddID, a.ID); err != nil {
					return err
				}
			}
			if _, err := ebml.WriteElementHeader(&more, mkv.IDBlockAdditional, int64(len(a.Data))); err != nil {
				return err
			}
			more.Write(a.Data)
			if err := WriteMasterElement(&adds, mkv.IDBlockMore, more.Bytes()); err != nil {
				return err
			}
		}
		if err := WriteMasterElement(&tail, mkv.IDBlockAdditions, adds.Bytes()); err != nil {
			return err
		}
	}
	if rawDuration > 0 || (paddingNs == 0 && len(additions) == 0 && len(b.Unmodeled) == 0) {
		if err := WriteUintElement(&tail, mkv.IDBlockDuration, rawDuration); err != nil {
			return err
		}
	}
	if ref != nil {
		if err := writeSintElement(&tail, mkv.IDReferenceBlock, *ref); err != nil {
			return err
		}
	}
	if paddingNs != 0 {
		if err := writeSintElement(&tail, mkv.IDDiscardPadding, paddingNs); err != nil {
			return err
		}
	}
	for _, el := range b.Unmodeled {
		if err := WriteMasterElement(&tail, el.ID, el.Data); err != nil {
			return err
		}
	}
	if _, err := ebml.WriteElementHeader(w, mkv.IDBlockGroup, int64(head.Len()+len(data)+tail.Len())); err != nil {
		return err
	}
	for _, part := range [][]byte{head.Bytes(), data, tail.Bytes()} {
		if _, err := w.Write(part); err != nil {
			return err
		}
	}
	return nil
}

// hasColour reports whether a track carries any colour code points.
func hasColour(t *mkv.Track) bool {
	d := derived(t)
	return stated16(t.ColorPrimaries, d.ColorPrimaries) || stated16(t.ColorTransfer, d.ColorTransfer) ||
		stated16(t.ColorSpace, d.ColorSpace) || stated16(t.ColorRange, d.ColorRange) ||
		t.ColourLayout != nil || t.HDR.HasContentLightLevel() || t.HDR.HasMasteringDisplay()
}

// hasUnmodeled reports a kept child of parent on t.
func hasUnmodeled(t *mkv.Track, parent uint32) bool {
	for _, r := range t.Unmodeled {
		if r.Parent == parent {
			return true
		}
	}
	return false
}

// writeUnmodeled writes back, as read, the children of parent the writer has no field for.
func writeUnmodeled(e *ew, t *mkv.Track, parent uint32) {
	for _, r := range t.Unmodeled {
		if r.Parent == parent {
			e.raw(r.ID, r.Data)
		}
	}
}

// derived returns what the reader derived for t, empty when nothing.
func derived(t *mkv.Track) *mkv.DerivedFields {
	if t.Derived == nil {
		return &mkv.DerivedFields{}
	}
	return t.Derived
}

// writeColourLayout writes the layout elements the track states, each only when known.
func writeColourLayout(c *ew, l *mkv.ColourLayout) {
	if l == nil {
		return
	}
	for _, e := range []struct {
		id uint32
		v  *uint16
	}{{mkv.IDColourBitsPerChannel, l.BitsPerChannel}, {mkv.IDChromaSubsamplingHorz, l.ChromaSubsamplingHorz},
		{mkv.IDChromaSubsamplingVert, l.ChromaSubsamplingVert}, {mkv.IDCbSubsamplingHorz, l.CbSubsamplingHorz},
		{mkv.IDCbSubsamplingVert, l.CbSubsamplingVert}, {mkv.IDChromaSitingHorz, l.ChromaSitingHorz},
		{mkv.IDChromaSitingVert, l.ChromaSitingVert}} {
		if e.v != nil {
			c.uint(e.id, uint64(*e.v))
		}
	}
}

// writeHDRStatic writes MaxCLL/MaxFALL and MasteringMetadata, each only when known.
func writeHDRStatic(c *ew, h *mkv.HDRStaticMetadata) {
	if h.HasContentLightLevel() {
		if h.MaxCLL != 0 {
			c.uint(mkv.IDColourMaxCLL, uint64(h.MaxCLL))
		}
		if h.MaxFALL != 0 {
			c.uint(mkv.IDColourMaxFALL, uint64(h.MaxFALL))
		}
	}
	if !h.HasMasteringDisplay() {
		return
	}
	md := h.MasteringDisplay
	c.master(mkv.IDMasteringMetadata, func(m *ew) {
		m.float64(mkv.IDPrimaryRChromaX, md.RedX)
		m.float64(mkv.IDPrimaryRChromaY, md.RedY)
		m.float64(mkv.IDPrimaryGChromaX, md.GreenX)
		m.float64(mkv.IDPrimaryGChromaY, md.GreenY)
		m.float64(mkv.IDPrimaryBChromaX, md.BlueX)
		m.float64(mkv.IDPrimaryBChromaY, md.BlueY)
		m.float64(mkv.IDWhitePointChromaX, md.WhiteX)
		m.float64(mkv.IDWhitePointChromaY, md.WhiteY)
		m.float64(mkv.IDLuminanceMax, md.LuminanceMax)
		m.float64(mkv.IDLuminanceMin, md.LuminanceMin)
	})
}

// WriteCues writes the Cues element from cue points in milliseconds, converted to timecodeScale units.
func WriteCues(w io.Writer, cues []mkv.CuePoint, timecodeScale int64) error {
	if timecodeScale <= 0 { // guard against divide-by-zero from a malformed source
		timecodeScale = 1000000
	}
	var e ew
	for i := range cues {
		cp := &cues[i]
		// CueTime is in timecode units, not milliseconds, and unsigned: a block timed before 0 is cued at 0, where its
		// cluster starts.
		cueTime := uint64(unitsOfMs(max(cp.TimeMs, 0), timecodeScale))
		e.master(mkv.IDCuePoint, func(ce *ew) {
			ce.uint(mkv.IDCueTime, cueTime)
			ce.master(mkv.IDCueTrackPositions, func(tp *ew) {
				tp.uint(mkv.IDCueTrack, cp.Track)
				tp.uint(mkv.IDCueClusterPos, uint64(cp.ClusterPos))
				if cp.RelativePos > 0 {
					tp.uint(mkv.IDCueRelativePos, uint64(cp.RelativePos))
				}
			})
		})
	}
	return e.flush(w, mkv.IDCues)
}

// SeekEntry is one SeekHead entry: a top-level element's ID and its position relative to the Segment's data.
type SeekEntry struct {
	ID  uint32
	Pos int64
}

// WriteSeekHead writes a SeekHead element listing entries.
func WriteSeekHead(w io.Writer, entries []SeekEntry) error {
	var e ew
	for _, se := range entries {
		e.master(mkv.IDSeek, func(s *ew) {
			s.raw(mkv.IDSeekID, EncodeElementID(se.ID))
			s.uint(mkv.IDSeekPosition, uint64(se.Pos))
		})
	}
	return e.flush(w, mkv.IDSeekHead)
}

// EncodeElementID returns the bytes of an EBML element ID, its length marker included.
func EncodeElementID(id uint32) []byte {
	n := ebml.ElementIDLen(id)
	buf := make([]byte, n)
	for i := n - 1; i >= 0; i-- {
		buf[i] = byte(id)
		id >>= 8
	}
	return buf
}

// VoidHeader returns the header (ID + size VINT) of a Void element spanning
// EXACTLY totalSize bytes. It is the single place that decides how a Void is
// laid out, because getting it wrong is a silent corruption: callers pad a
// reserved slot with a Void, and one that declares a span a byte longer than
// its budget swallows the head of the element that follows it.
//
// The layout is 1 (the Void ID) + width + payload == totalSize. Some totals are
// out of reach for a minimal-width size VINT - 129 bytes, for one: a 1-byte
// width leaves a 127-byte payload, which no longer fits a 1-byte VINT (127 is
// the reserved unknown-size pattern), while a 2-byte width leaves 126. The
// width is therefore widened until the payload fits it, using the non-minimal
// Data Size encoding EBML allows.
func VoidHeader(totalSize int) ([]byte, error) {
	if totalSize < 2 {
		return nil, fmt.Errorf("a Void spans at least 2 bytes (1 of ID, 1 of size), got %d", totalSize)
	}
	for width := 1; width <= 8; width++ {
		payload := int64(totalSize - 1 - width)
		if payload < 0 {
			break
		}
		if ebml.DataSizeLen(payload) > width {
			continue // payload does not fit this width: widen the size VINT
		}
		var buf bytes.Buffer
		if _, err := ebml.WriteElementID(&buf, mkv.IDVoid); err != nil {
			return nil, err
		}
		if _, err := ebml.WriteDataSizeWidth(&buf, payload, width); err != nil {
			return nil, err
		}
		return buf.Bytes(), nil
	}
	return nil, fmt.Errorf("cannot encode a Void of exactly %d bytes", totalSize)
}

// WriteVoid writes a Void element of EXACTLY totalSize bytes, payload included
// (nothing at all below 2, the smallest an element can be).
func WriteVoid(w io.Writer, totalSize int) error {
	if totalSize < 2 {
		return nil
	}
	hdr, err := VoidHeader(totalSize)
	if err != nil {
		return err
	}
	if _, err := w.Write(hdr); err != nil {
		return err
	}
	zeros := make([]byte, min(totalSize-len(hdr), 64<<10))
	for left := totalSize - len(hdr); left > 0 && err == nil; left -= len(zeros) {
		_, err = w.Write(zeros[:min(left, len(zeros))])
	}
	return err
}

// CodecIDFromShort is the Matroska CodecID of a short codec name ("h264" to "V_MPEG4/ISO/AVC"), short itself
// when it is no short name (already a CodecID).
func CodecIDFromShort(short string) string {
	for full, s := range mkv.CodecShortName {
		if s == short {
			return full
		}
	}
	return short
}

// stated16 reports whether v is a value to write: set, and not the one the reader derived.
func stated16(v, derived *uint16) bool { return v != nil && (derived == nil || *derived != *v) }

// stated32 is stated16 for the display dimensions.
func stated32(v, derived *uint32) bool { return v != nil && (derived == nil || *derived != *v) }
