package writer

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"io"

	"github.com/gravity-zero/mkvgo/ebml"
	"github.com/gravity-zero/mkvgo/mkv"
)

// SeekHeadReserve is the byte budget reserved at the head of the Segment for
// the SeekHead written by Finalize. When the final SeekHead does not fit (more
// entries than the reserve allows), it is appended at the END of the file
// instead of the reserved spot - still valid, but readers discover it later.
const SeekHeadReserve = 256

// MetadataReserve is the Void padding WriteMetadata leaves after the metadata
// elements, so a later in-place edit (ops.EditInPlace) that grows the metadata
// - a longer title, added tags or chapters - still fits without a full
// rewrite. mkvpropedit reserves space the same way.
const MetadataReserve = 1024

// MKVWriter writes a Matroska file in one pass: the header and an open Segment, the metadata, clusters with their
// cue points, then Finalize writes the Cues and the SeekHead and seals the Segment size.
type MKVWriter struct {
	W             io.WriteSeeker
	SegDataStart  int64
	SeekHeadPos   int64
	InfoPos       int64
	TracksPos     int64
	ChaptersPos   int64
	AttachPos     int64
	TagsPos       int64
	CuesPos       int64
	Cues          []mkv.CuePoint
	TimecodeScale int64
	videoTracks   map[uint64]bool // set by WriteMetadata; cue selection keys on these
	chaptersSlot  int             // bytes booked by ReserveChapters, 0 if none
	tagsSlot      int             // bytes booked by ReserveTags, 0 if none
	tagsSlotPos   int64
	info          mkv.SegmentInfo // kept by WriteMetadata for RestateDuration
	infoDurMs     int64           // the duration WriteMetadata was given
	infoWritten   bool
	frameNs       map[uint64]int64 // each track's DefaultDuration, set by WriteMetadata
	edition       mkv.Edition      // the ChaptersEdition WriteMetadata was given, for the reserved chapters
	attachOpen    func(*mkv.Attachment) (io.Reader, error)
	clusterBuf    ew    // every cluster is assembled here, so its storage is allocated once
	posErr        error // the first position the output could not tell (pos)
}

// NewMKVWriter returns a writer that writes a Matroska file to w.
func NewMKVWriter(w io.WriteSeeker) *MKVWriter {
	return &MKVWriter{W: w}
}

// pos is the write position. An output that cannot tell it fails the write: the error is kept, and returned by the
// method that asked and by every one after it, Finalize included, so no file placed by a wrong position is
// announced as written.
func (m *MKVWriter) pos() int64 {
	p, err := m.W.Seek(0, io.SeekCurrent)
	if err != nil && m.posErr == nil {
		m.posErr = err
	}
	return p
}

// placed is err or, when err is nil, the error of a position the output could not tell.
func (m *MKVWriter) placed(err error) error {
	if err == nil {
		return m.posErr
	}
	return err
}

// RelPos is the write position relative to the start of the Segment's data, the base of every SeekHead and Cues
// offset.
func (m *MKVWriter) RelPos() int64 {
	return m.pos() - m.SegDataStart
}

// WriteStart writes the EBML header (DocType "matroska") and opens the Segment, its size left open and room
// reserved for the SeekHead.
func (m *MKVWriter) WriteStart() error {
	if m.posErr != nil {
		return m.posErr
	}
	return m.placed(m.writeStartUnplaced())
}

func (m *MKVWriter) writeStartUnplaced() error {
	if err := WriteEBMLHeader(m.W); err != nil {
		return err
	}
	return m.startSegment()
}

// WriteStartWebM is WriteStart with a "webm" DocType header at the given
// DocTypeVersion (see mkv.WebMDocTypeVersion).
func (m *MKVWriter) WriteStartWebM(version uint64) error {
	if m.posErr != nil {
		return m.posErr
	}
	return m.placed(m.writeStartWebMUnplaced(version))
}

func (m *MKVWriter) writeStartWebMUnplaced(version uint64) error {
	if err := writeEBMLHeaderDocType(m.W, "webm", version); err != nil {
		return err
	}
	return m.startSegment()
}

func (m *MKVWriter) startSegment() error {
	if _, err := ebml.WriteElementID(m.W, mkv.IDSegment); err != nil {
		return err
	}
	if _, err := ebml.WriteDataSize(m.W, -1); err != nil {
		return err
	}
	m.SegDataStart = m.pos()
	m.SeekHeadPos = m.RelPos()
	return WriteVoid(m.W, SeekHeadReserve)
}

const minCueIntervalMs = 500

// WriteClusterWithCues writes one cluster at clusterTS (milliseconds) and records a cue point for its first video
// keyframe; in a file without video, for its first block, at most one every 500 ms.
func (m *MKVWriter) WriteClusterWithCues(clusterTS int64, timecodeScale int64, blocks []mkv.Block) error {
	if m.posErr != nil {
		return m.posErr
	}
	return m.placed(m.writeClusterWithCuesUnplaced(clusterTS, timecodeScale, blocks))
}

func (m *MKVWriter) writeClusterWithCuesUnplaced(clusterTS int64, timecodeScale int64, blocks []mkv.Block) error {
	clusterOffset := m.RelPos()

	// Cue the cluster's first VIDEO keyframe. Every audio block carries the
	// keyframe flag, so keying on "first keyframe-flagged block" cued audio in
	// mixed clusters - cue times then named the audio block, not the seek
	// target, skewing every consumer of the index (same bug class as the
	// reindex fix; here in the writer).
	cued := false
	cueAt := -1 // the cued block, whose offset inside the cluster the write below reveals
	for i := range blocks {
		if blocks[i].Keyframe && (m.videoTracks == nil || m.videoTracks[blocks[i].TrackNumber]) {
			m.Cues = append(m.Cues, mkv.CuePoint{
				TimeMs: blocks[i].Timecode, Track: blocks[i].TrackNumber,
				ClusterPos: clusterOffset,
			})
			cued, cueAt = true, i
			break
		}
	}

	// Audio-only file (no video track declared): cue on the first block,
	// throttled (max 1 per 500ms per spec). A video file's cluster without a
	// video keyframe is NOT cued - a mid-GOP cue is a false seek target.
	if !cued && len(blocks) > 0 && len(m.videoTracks) == 0 {
		lastCueTime := int64(-minCueIntervalMs - 1)
		if len(m.Cues) > 0 {
			lastCueTime = m.Cues[len(m.Cues)-1].TimeMs
		}
		if blocks[0].Timecode-lastCueTime >= minCueIntervalMs {
			m.Cues = append(m.Cues, mkv.CuePoint{
				TimeMs: blocks[0].Timecode, Track: blocks[0].TrackNumber,
				ClusterPos: clusterOffset,
			})
			cueAt = 0
		}
	}

	offsets, err := writeClusterOffsets(m.W, &m.clusterBuf, clusterTS, timecodeScale, blocks, m.frameNs)
	if err == nil && cueAt >= 0 {
		m.Cues[len(m.Cues)-1].RelativePos = offsets[cueAt]
	}
	return err
}

// WriteTagsElement writes a Tags element at the current position (typically
// after the clusters, for tags only known once the media has streamed - e.g.
// per-track statistics) and records it for the SeekHead, so head-only readers
// following SeekHead→Tags find it without a cluster scan.
func (m *MKVWriter) WriteTagsElement(tags []mkv.Tag) error {
	if m.posErr != nil {
		return m.posErr
	}
	return m.placed(m.writeTagsElementUnplaced(tags))
}

func (m *MKVWriter) writeTagsElementUnplaced(tags []mkv.Tag) error {
	if len(tags) == 0 {
		return nil
	}
	pos := m.RelPos()
	if err := WriteTags(m.W, tags); err != nil {
		return err
	}
	if m.TagsPos == 0 {
		m.TagsPos = pos
	}
	return nil
}

// Finalize writes the Cues, fills the reserved SeekHead with the positions of the top-level elements and seals the
// Segment size.
func (m *MKVWriter) Finalize() error {
	if m.posErr != nil {
		return m.posErr
	}
	return m.placed(m.finalizeUnplaced())
}

func (m *MKVWriter) finalizeUnplaced() error {
	if len(m.Cues) > 0 {
		m.CuesPos = m.RelPos()
		if err := WriteCues(m.W, m.Cues, m.TimecodeScale); err != nil {
			return err
		}
	}

	var entries []SeekEntry
	add := func(id uint32, pos int64) {
		if pos > 0 {
			entries = append(entries, SeekEntry{id, pos})
		}
	}
	add(mkv.IDInfo, m.InfoPos)
	add(mkv.IDTracks, m.TracksPos)
	add(mkv.IDChapters, m.ChaptersPos)
	add(mkv.IDAttachments, m.AttachPos)
	add(mkv.IDTags, m.TagsPos)
	add(mkv.IDCues, m.CuesPos)

	var buf bytes.Buffer
	if err := WriteSeekHead(&buf, entries); err != nil {
		return err
	}

	seekData := buf.Bytes()
	// A leftover of exactly one byte cannot be filled: no EBML element is
	// shorter than two, and the stray byte of the old Void would be read as an
	// element ID. Fall back to the append-at-the-end path, which leaves the
	// head's Void whole.
	if len(seekData) > SeekHeadReserve || SeekHeadReserve-len(seekData) == 1 {
		if _, err := m.W.Write(seekData); err != nil {
			return err
		}
		return m.sealSegmentSize(m.RelPos())
	}

	// Capture the segment's final extent BEFORE seeking back into the file:
	// everything below writes inside already-written regions.
	segSize := m.RelPos()
	if _, err := m.W.Seek(m.SegDataStart+m.SeekHeadPos, io.SeekStart); err != nil {
		return err
	}
	if _, err := m.W.Write(seekData); err != nil {
		return err
	}
	remaining := SeekHeadReserve - len(seekData)
	if remaining >= 2 {
		if err := WriteVoid(m.W, remaining); err != nil {
			return err
		}
	}
	return m.sealSegmentSize(segSize)
}

// sealSegmentSize replaces the Segment's unknown-size marker (written by
// startSegment as an 8-byte all-ones VINT) with the real segment data size,
// at the same 8-byte width, so finished files declare their extent the way
// every mainstream muxer does. Readers stop at the declared end - which is
// what lets the in-place operations (ReindexInPlace, RetimeTracks) hide
// their transient journal past it.
func (m *MKVWriter) sealSegmentSize(segSize int64) error {
	if _, err := m.W.Seek(m.SegDataStart-8, io.SeekStart); err != nil {
		return err
	}
	if segSize >= int64(1)<<56-1 {
		return fmt.Errorf("segment size %d does not fit an 8-byte VINT", segSize)
	}
	var buf [8]byte
	binary.BigEndian.PutUint64(buf[:], uint64(segSize)|uint64(1)<<56)
	_, err := m.W.Write(buf[:])
	return err
}

// WriteMetadata writes Info (duration durationMs), Tracks, and the chapters, attachments and tags of c.
func (m *MKVWriter) WriteMetadata(c *mkv.Container, tracks []mkv.Track, durationMs int64) error {
	if m.posErr != nil {
		return m.posErr
	}
	return m.placed(m.writeMetadataUnplaced(c, tracks, durationMs))
}

func (m *MKVWriter) writeMetadataUnplaced(c *mkv.Container, tracks []mkv.Track, durationMs int64) error {
	m.videoTracks = map[uint64]bool{}
	for _, t := range tracks {
		if t.Type == mkv.VideoTrack {
			m.videoTracks[t.ID] = true
		}
	}
	m.edition, m.frameNs = c.ChaptersEdition, frameDurations(tracks)
	m.TimecodeScale = c.Info.TimecodeScale
	if m.TimecodeScale == 0 {
		m.TimecodeScale = 1000000
	}
	m.InfoPos = m.RelPos()
	m.info, m.infoDurMs, m.infoWritten = c.Info, durationMs, true
	if err := WriteSegmentInfo(m.W, &c.Info, durationMs); err != nil {
		return err
	}
	if len(tracks) > 0 {
		m.TracksPos = m.RelPos()
		if err := WriteTracks(m.W, tracks); err != nil {
			return err
		}
	}
	if len(c.Chapters) > 0 || len(c.OtherEditions) > 0 {
		m.ChaptersPos = m.RelPos()
		if err := WriteContainerChapters(m.W, c); err != nil {
			return err
		}
	}
	if len(c.Attachments) > 0 {
		m.AttachPos = m.RelPos()
		if err := WriteAttachmentsFrom(m.W, c.Attachments, m.attachOpen); err != nil {
			return err
		}
	}
	if len(c.Tags) > 0 {
		m.TagsPos = m.RelPos()
		if err := WriteTags(m.W, c.Tags); err != nil {
			return err
		}
	}
	// Padding for later in-place metadata edits (see MetadataReserve).
	return WriteVoid(m.W, MetadataReserve)
}

// RestateDuration rewrites the Segment Info with a duration measured after the
// fact, for an op that only learns how long its output really is once the last
// block is written - a concatenation, whose parts each hold a little more than
// the range they were cut on, so the sum of what they DECLARE falls short of
// what they hold.
//
// The Info is re-serialised over itself: a Matroska Duration is a float, always
// eight bytes, so the element keeps its size as long as it was there to begin
// with. A rewrite that would not fit is refused rather than written over what
// follows.
func (m *MKVWriter) RestateDuration(durationMs int64) error {
	if m.posErr != nil {
		return m.posErr
	}
	return m.placed(m.restateDurationUnplaced(durationMs))
}

func (m *MKVWriter) restateDurationUnplaced(durationMs int64) error {
	// Nothing was written to rewrite over, or nothing to say. The second case is
	// an Info that carries NO Duration element - sources that declared none - and
	// there is no room to add one in place: the output then declares nothing, as
	// its sources did. Failing the whole operation over that (which this used to
	// do, leaving a truncated file behind) is worse than the honest silence.
	if !m.infoWritten || durationMs <= 0 {
		return nil
	}
	if m.infoDurMs <= 0 && m.info.Duration <= 0 {
		return nil
	}
	info := m.info
	info.Duration = 0 // the measured value is the one to write, see WriteSegmentInfo
	var before, after bytes.Buffer
	if err := WriteSegmentInfo(&before, &m.info, m.infoDurMs); err != nil {
		return err
	}
	if err := WriteSegmentInfo(&after, &info, durationMs); err != nil {
		return err
	}
	if before.Len() != after.Len() {
		return fmt.Errorf("restated Info is %d bytes, was %d - refusing to write past it", after.Len(), before.Len())
	}
	end := m.pos()
	if _, err := m.W.Seek(m.SegDataStart+m.InfoPos, io.SeekStart); err != nil {
		return err
	}
	if _, err := m.W.Write(after.Bytes()); err != nil {
		return err
	}
	_, err := m.W.Seek(end, io.SeekStart)
	return err
}

// ReserveChapters books room in the HEAD for a Chapters element whose timestamps
// are not known yet, and WriteReservedChapters fills it in once they are. That
// is the case of a concatenation: a chapter must be shifted by the offset at
// which its source's blocks really landed, and that offset is only known after
// those blocks have been written.
//
// The alternative - writing Chapters after the clusters, like Mux does for its
// statistics Tags - would put the element where ops.EditInPlace folds only Tags
// back into the head, leaving a second Chapters element behind. Keeping the
// conventional layout avoids that entirely.
//
// The slot is sized for the widest timestamps EBML can encode, so no offset can
// overflow it, plus two bytes so the leftover can always hold a Void.
// ReserveChapters is a no-op for an empty list, and so is its counterpart.
func (m *MKVWriter) ReserveChapters(chapters []mkv.Chapter) error {
	if m.posErr != nil {
		return m.posErr
	}
	return m.placed(m.reserveChaptersUnplaced(chapters))
}

func (m *MKVWriter) reserveChaptersUnplaced(chapters []mkv.Chapter) error {
	if len(chapters) == 0 {
		return nil
	}
	size, err := maxChaptersSize(m.edition, chapters)
	if err != nil {
		return err
	}
	m.ChaptersPos = m.RelPos()
	m.chaptersSlot = size
	return WriteVoid(m.W, size)
}

// WriteReservedChapters writes chapters into the slot ReserveChapters booked and
// voids what is left of it, then returns to the end of the file. chapters must
// fit the slot - a subset of the list ReserveChapters sized it on, with the
// timestamps it was waiting for; anything that does not fit is refused rather
// than written over the clusters.
//
// A subset may be EMPTY: a booking made before the blocks said where the cut
// fell can find every candidate out of range. The whole slot becomes a Void and
// the SeekHead entry is dropped - writing a Chapters element whose EditionEntry
// holds no atom would put a spec-invalid element at the end of an index.
func (m *MKVWriter) WriteReservedChapters(chapters []mkv.Chapter) error {
	if m.posErr != nil {
		return m.posErr
	}
	return m.placed(m.writeReservedChaptersUnplaced(chapters))
}

func (m *MKVWriter) writeReservedChaptersUnplaced(chapters []mkv.Chapter) error {
	if m.chaptersSlot == 0 {
		return nil
	}
	if len(chapters) == 0 {
		end := m.pos()
		if _, err := m.W.Seek(m.SegDataStart+m.ChaptersPos, io.SeekStart); err != nil {
			return err
		}
		if err := WriteVoid(m.W, m.chaptersSlot); err != nil {
			return err
		}
		m.ChaptersPos = 0
		_, err := m.W.Seek(end, io.SeekStart)
		return err
	}
	var buf bytes.Buffer
	ed := m.edition
	ed.Chapters = chapters
	if err := writeEditions(&buf, ed, nil); err != nil {
		return err
	}
	if buf.Len() > m.chaptersSlot {
		return fmt.Errorf("chapters need %d bytes, slot holds %d", buf.Len(), m.chaptersSlot)
	}
	end := m.pos()
	if _, err := m.W.Seek(m.SegDataStart+m.ChaptersPos, io.SeekStart); err != nil {
		return err
	}
	if _, err := m.W.Write(buf.Bytes()); err != nil {
		return err
	}
	if err := WriteVoid(m.W, m.chaptersSlot-buf.Len()); err != nil {
		return err
	}
	_, err := m.W.Seek(end, io.SeekStart)
	return err
}

// SetAttachmentSource tells WriteMetadata how to reach attachment payloads that
// were left on disk (mkv.Attachment.DataPath, from reader.WithoutAttachmentData):
// they are then copied straight through instead of being loaded. Setting it
// changes nothing about the bytes written, only where they travel from.
func (m *MKVWriter) SetAttachmentSource(open func(*mkv.Attachment) (io.Reader, error)) {
	m.attachOpen = open
}

// ReserveTags books room in the HEAD for a Tags element whose values are only
// known once the media has streamed - a content hash, a frame count - and
// WriteReservedTags fills it in.
//
// Writing them after the clusters instead (which is what Mux does for its own
// statistics) costs three things a head element does not: a forward-only reader
// never reaches them, ops.EditInPlace has to fold them back into a head region
// that was never sized for them, and finding them at all depends on the
// SeekHead. upper must bound the real list - see ops.contentTagPlan.
func (m *MKVWriter) ReserveTags(upper []mkv.Tag) error {
	if m.posErr != nil {
		return m.posErr
	}
	return m.placed(m.reserveTagsUnplaced(upper))
}

func (m *MKVWriter) reserveTagsUnplaced(upper []mkv.Tag) error {
	if len(upper) == 0 {
		return nil
	}
	var buf bytes.Buffer
	if err := WriteTags(&buf, upper); err != nil {
		return err
	}
	m.tagsSlotPos = m.RelPos()
	m.tagsSlot = buf.Len() + 2 // +2 so the leftover can always hold a Void
	if m.TagsPos == 0 {
		m.TagsPos = m.tagsSlotPos
	}
	return WriteVoid(m.W, m.tagsSlot)
}

// WriteReservedTags writes tags into the slot ReserveTags booked and voids the
// rest of it. A list that does not fit is refused rather than written over what
// follows.
func (m *MKVWriter) WriteReservedTags(tags []mkv.Tag) error {
	if m.posErr != nil {
		return m.posErr
	}
	return m.placed(m.writeReservedTagsUnplaced(tags))
}

func (m *MKVWriter) writeReservedTagsUnplaced(tags []mkv.Tag) error {
	if m.tagsSlot == 0 {
		return nil
	}
	var buf bytes.Buffer
	if len(tags) > 0 {
		if err := WriteTags(&buf, tags); err != nil {
			return err
		}
	}
	if buf.Len() > m.tagsSlot {
		return fmt.Errorf("tags need %d bytes, slot holds %d", buf.Len(), m.tagsSlot)
	}
	end := m.pos()
	if _, err := m.W.Seek(m.SegDataStart+m.tagsSlotPos, io.SeekStart); err != nil {
		return err
	}
	if _, err := m.W.Write(buf.Bytes()); err != nil {
		return err
	}
	if err := WriteVoid(m.W, m.tagsSlot-buf.Len()); err != nil {
		return err
	}
	_, err := m.W.Seek(end, io.SeekStart)
	return err
}

// maxChaptersSize is the size the list would serialise to with every timestamp
// at EBML's widest encoding, which no real offset can exceed, plus the two bytes
// a Void needs to fill whatever the real write leaves over.
func maxChaptersSize(ed mkv.Edition, chapters []mkv.Chapter) (int, error) {
	var buf bytes.Buffer
	ed.Chapters = widenChapterTimes(chapters)
	if err := writeEditions(&buf, ed, nil); err != nil {
		return 0, err
	}
	return buf.Len() + 2, nil
}

// widestChapterMs, multiplied by the nanosecond factor WriteChapters applies,
// lands between 2^56 and 2^63: the widest a Matroska uint is written, and still
// clear of the overflow the multiplication would hit near the top of the range.
const widestChapterMs = 100_000_000_000

func widenChapterTimes(chapters []mkv.Chapter) []mkv.Chapter {
	out := make([]mkv.Chapter, len(chapters))
	for i, ch := range chapters {
		out[i] = ch
		out[i].StartMs = widestChapterMs
		// A zero end writes no element at all: keep it zero, or the slot would
		// be sized for an element the real write never produces.
		if ch.EndMs > 0 {
			out[i].EndMs = widestChapterMs
		}
		out[i].SubChapters = widenChapterTimes(ch.SubChapters)
	}
	return out
}
