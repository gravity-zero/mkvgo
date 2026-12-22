package ops

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/gravity-zero/mkvgo/ebml"
	"github.com/gravity-zero/mkvgo/mkv"
	"github.com/gravity-zero/mkvgo/mkv/reader"
	"github.com/gravity-zero/mkvgo/mkv/writer"
)

// elem is one EBML element around body.
func elem(id uint32, body ...[]byte) []byte {
	var b bytes.Buffer
	data := slices.Concat(body...)
	_, _ = ebml.WriteElementHeader(&b, id, int64(len(data)))
	return append(b.Bytes(), data...)
}

func num(id uint32, v uint64) []byte {
	var b bytes.Buffer
	_ = writer.WriteUintElement(&b, id, v)
	return b.Bytes()
}

const idChapterStringID = 0x5654

// specChapters is a Chapters body using what RFC 9559 section 5.1.7 allows: an ordered default edition with an UID,
// titles in two languages, hidden and disabled chapters, nanosecond times.
func specChapters() []byte {
	title := func(s, lang, bcp47 string) []byte {
		return elem(mkv.IDChapterDisplay, elem(mkv.IDChapString, []byte(s)), elem(mkv.IDChapLanguage, []byte(lang)), elem(0x437D, []byte(bcp47)))
	}
	return elem(mkv.IDChapters,
		elem(mkv.IDEditionEntry, num(mkv.IDEditionUID, 777), num(mkv.IDEditionFlagDefault, 1), num(mkv.IDEditionFlagOrdered, 1),
			elem(mkv.IDChapterAtom, num(mkv.IDChapterUID, 11), num(mkv.IDChapterTimeStart, 0), num(mkv.IDChapterTimeEnd, 1_000_000_123),
				elem(idChapterStringID, []byte("cue-1")), title("Opening", "eng", "en"), title("Ouverture", "fre", "fr")),
			elem(mkv.IDChapterAtom, num(mkv.IDChapterUID, 12), num(mkv.IDChapterTimeStart, 1_000_000_123), num(mkv.IDChapterTimeEnd, 2_000_000_000),
				num(mkv.IDChapterFlagHidden, 1), title("Suite", "fre", "fr")),
			elem(mkv.IDChapterAtom, num(mkv.IDChapterUID, 13), num(mkv.IDChapterTimeStart, 2_000_000_000), num(mkv.IDChapterTimeEnd, 3_000_000_000),
				num(mkv.IDChapterFlagEnabled, 0), title("Fin", "fre", "fr"))),
		elem(mkv.IDEditionEntry, num(mkv.IDEditionUID, 888), num(mkv.IDEditionFlagHidden, 1), num(mkv.IDEditionFlagOrdered, 1),
			elem(mkv.IDChapterAtom, num(mkv.IDChapterUID, 21), num(mkv.IDChapterTimeStart, 0), num(mkv.IDChapterTimeEnd, 700_000_000), title("Zwei", "ger", "de"))))
}

// writeSpecSource writes a two-track Matroska around specChapters, tags targeting its editions, and blocks flagged
// invisible and discardable.
func writeSpecSource(t *testing.T, path string) {
	t.Helper()
	var info, tracks, tags, body bytes.Buffer
	w, h, rate := uint32(160), uint32(120), 48000.0
	mustNil(t, writer.WriteSegmentInfo(&info, &mkv.SegmentInfo{TimecodeScale: 1_000_000}, 4000))
	mustNil(t, writer.WriteTracks(&tracks, []mkv.Track{
		{ID: 1, Type: mkv.VideoTrack, Codec: "h264", Width: &w, Height: &h},
		{ID: 2, Type: mkv.AudioTrack, Codec: "opus", SampleRate: &rate, CodecPrivate: []byte("OpusHead\x01\x02")}}))
	mustNil(t, writer.WriteTags(&tags, []mkv.Tag{
		{EditionUIDs: []uint64{777}, SimpleTags: []mkv.SimpleTag{{Name: "TITLE", Value: "first"}}},
		{EditionUIDs: []uint64{888}, SimpleTags: []mkv.SimpleTag{{Name: "TITLE", Value: "second"}}},
		{AttachmentUIDs: []uint64{55}, SimpleTags: []mkv.SimpleTag{{Name: "COMMENT", Value: "font"}}}}))
	for _, b := range [][]byte{info.Bytes(), tracks.Bytes(), specChapters(),
		elem(mkv.IDAttachments, elem(mkv.IDAttachedFile, elem(mkv.IDFileName, []byte("empty.bin")), elem(mkv.IDFileMimeType, []byte("application/octet-stream")), elem(mkv.IDFileData), num(mkv.IDFileUID, 55))),
		tags.Bytes()} {
		body.Write(b)
	}
	for ts := uint64(0); ts < 4000; ts += 1000 {
		body.Write(elem(mkv.IDCluster, num(mkv.IDTimestamp, ts),
			elem(mkv.IDSimpleBlock, []byte{0x81, 0, 0, 0x80, 1, 2, 3}),
			elem(mkv.IDSimpleBlock, []byte{0x81, 0, 40, 0x08, 4}),
			elem(mkv.IDSimpleBlock, []byte{0x81, 0, 80, 0x01, 5}),
			elem(mkv.IDBlockGroup, elem(mkv.IDBlock, []byte{0x82, 0, 90, 0x08, 6}), num(mkv.IDBlockDuration, 20))))
	}
	var head bytes.Buffer
	mustNil(t, writer.WriteEBMLHeader(&head))
	mustNil(t, os.WriteFile(path, slices.Concat(head.Bytes(), elem(mkv.IDSegment, body.Bytes())), 0o644))
}

// TestRewriteKeepsWhatTheChaptersState: a chapter's languages, its titles in other languages, its flags and
// nanoseconds, and each edition's UID and flags come out of a rewrite as they went in.
func TestRewriteKeepsWhatTheChaptersState(t *testing.T) {
	src, out := filepath.Join(t.TempDir(), "s.mkv"), filepath.Join(t.TempDir(), "o.mkv")
	writeSpecSource(t, src)
	mustNil(t, EditMetadata(context.Background(), src, out, func(c *mkv.Container) { c.Info.Title = "x" }))
	data, err := os.ReadFile(out)
	mustNil(t, err)
	at := bytes.LastIndex(data, // the first one is the SeekHead's
		[]byte{0x10, 0x43, 0xA7, 0x70})
	got := chapterFacts(t, data[at:])
	if want := chapterFacts(t, specChapters()); !slices.Equal(got, want) {
		t.Errorf("chapters rewritten as\n%q\nwant\n%q", got, want)
	}
}

// chapterFacts lists the leaves of a Chapters element, sorted within each master: the schema orders none of them.
func chapterFacts(t *testing.T, element []byte) []string {
	t.Helper()
	var walk func(r *bytes.Reader, path string) []string
	walk = func(r *bytes.Reader, path string) []string {
		var out []string
		for r.Len() > 0 {
			h, _, err := ebml.ReadElementHeader(r)
			mustNil(t, err)
			data, err := ebml.ReadBytes(r, h.Size)
			mustNil(t, err)
			at := path + "/" + string(writer.EncodeElementID(h.ID))
			switch h.ID {
			case mkv.IDEditionEntry, mkv.IDChapterAtom, mkv.IDChapterDisplay:
				sub := walk(bytes.NewReader(data), at)
				slices.Sort(sub)
				out = append(out, sub...)
			default:
				out = append(out, at+"="+string(data))
			}
		}
		return out
	}
	r := bytes.NewReader(element)
	h, _, err := ebml.ReadElementHeader(r)
	mustNil(t, err)
	data, err := ebml.ReadBytes(r, h.Size)
	mustNil(t, err)
	return walk(bytes.NewReader(data), "")
}

// TestRewriteKeepsBlockFlags: a frame marked invisible (decoded, not displayed) or discardable stays so.
func TestRewriteKeepsBlockFlags(t *testing.T) {
	ctx := context.Background()
	src, out := filepath.Join(t.TempDir(), "s.mkv"), filepath.Join(t.TempDir(), "o.mkv")
	writeSpecSource(t, src)
	mustNil(t, Reinterleave(ctx, src, out))
	f, err := os.Open(out)
	mustNil(t, err)
	defer f.Close()
	br, err := reader.NewBlockReader(f, 1_000_000)
	mustNil(t, err)
	var invisible, discardable int
	for b, err := br.Next(); err == nil; b, err = br.Next() {
		if want := len(b.Data) == 1 && (b.Data[0] == 4 || b.Data[0] == 6); b.Invisible != want {
			t.Errorf("frame %v: invisible = %v, want %v", b.Data, b.Invisible, want)
		}
		if want := len(b.Data) == 1 && b.Data[0] == 5; b.Discardable != want {
			t.Errorf("frame %v: discardable = %v, want %v", b.Data, b.Discardable, want)
		}
		if b.Invisible {
			invisible++
		}
		if b.Discardable {
			discardable++
		}
	}
	if invisible != 8 || discardable != 4 {
		t.Errorf("%d invisible and %d discardable frames, want 8 and 4", invisible, discardable)
	}
}

// TestTagTargetsExist: a tag's UID names an element of the file it is in (RFC 9559 section 5.1.8.1.1), so the tags
// of an edition or attachment an operation leaves out go with it.
func TestTagTargetsExist(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	plain, src := filepath.Join(dir, "s.mkv"), filepath.Join(dir, "cued.mkv")
	writeSpecSource(t, plain)
	mustNil(t, Reinterleave(ctx, plain, src)) // with the Cues a split needs
	parts, err := Split(ctx, mkv.SplitOptions{SourcePath: src, OutputDir: filepath.Join(dir, "p"), EveryMs: 2000})
	mustNil(t, err)
	joined, noFile := filepath.Join(dir, "j.mkv"), filepath.Join(dir, "a.mkv")
	mustNil(t, Join(ctx, []string{src, src}, joined))
	mustNil(t, RemoveAttachment(ctx, src, noFile, "55"))
	for path, want := range map[string]int{parts[0]: 2, joined: 2, noFile: 2, src: 3} {
		c, err := reader.Open(ctx, path)
		mustNil(t, err)
		uids := tagUIDsOf(c)
		n := 0
		for _, tag := range c.Tags {
			for _, u := range tag.EditionUIDs {
				n++
				if !uids.editions[u] {
					t.Errorf("%s: a tag targets edition %d, which the file does not hold", filepath.Base(path), u)
				}
			}
			for _, u := range tag.AttachmentUIDs {
				n++
				if !uids.attachments[u] {
					t.Errorf("%s: a tag targets attachment %d, which the file does not hold", filepath.Base(path), u)
				}
			}
		}
		if n != want {
			t.Errorf("%s: %d edition and attachment targets, want %d", filepath.Base(path), n, want)
		}
	}
}

// TestMandatoryElementsAreWritten: elements the schema requires without a default are there even when empty, and
// values stay in their range.
func TestMandatoryElementsAreWritten(t *testing.T) {
	var atts, info, tracks, chapters bytes.Buffer
	mustNil(t, writer.WriteAttachments(&atts, []mkv.Attachment{{}, {ID: 1, Name: "a"}}))
	want := elem(mkv.IDAttachments,
		elem(mkv.IDAttachedFile, elem(mkv.IDFileName), elem(mkv.IDFileMimeType), num(mkv.IDFileUID, 2), elem(mkv.IDFileData)),
		elem(mkv.IDAttachedFile, elem(mkv.IDFileName, []byte("a")), elem(mkv.IDFileMimeType), num(mkv.IDFileUID, 1), elem(mkv.IDFileData)))
	if !bytes.Equal(atts.Bytes(), want) {
		t.Errorf("attachments = %x, want %x", atts.Bytes(), want)
	}
	date := time.Date(2002, 1, 1, 0, 1, 40, 123456789, time.UTC)
	mustNil(t, writer.WriteSegmentInfo(&info, &mkv.SegmentInfo{DateUTC: &date}, 0))
	if want := elem(mkv.IDDateUTC, []byte{0x00, 0x70, 0x09, 0xEA, 0x7D, 0x75, 0xB5, 0x15}); !bytes.Contains(info.Bytes(), want) {
		t.Errorf("Info = %x, want the 8-byte date %x", info.Bytes(), want)
	}
	mustNil(t, writer.WriteTracks(&tracks, []mkv.Track{{ID: 1, Type: mkv.VideoTrack, Codec: "hevc", DolbyVision: &mkv.DolbyVision{Profile: 8}}}))
	if bytes.Contains(tracks.Bytes(), []byte{0x41, 0xF0}) {
		t.Errorf("the Dolby Vision mapping states a BlockAddIDValue: %x", tracks.Bytes())
	}
	mustNil(t, writer.WriteChapters(&chapters, []mkv.Chapter{{Title: "a"}, {ID: 1, Title: "b"}}))
	if !bytes.Contains(chapters.Bytes(), num(mkv.IDChapterUID, 2)) || bytes.Contains(chapters.Bytes(), num(mkv.IDChapterUID, 0)) {
		t.Errorf("a chapter without UID is not given a free one: %x", chapters.Bytes())
	}
}

// TestTrackChecksumIsNotCarried: a TrackEntry's CRC-32 covers the source's bytes, not a rewrite's.
func TestTrackChecksumIsNotCarried(t *testing.T) {
	var info bytes.Buffer
	mustNil(t, writer.WriteSegmentInfo(&info, &mkv.SegmentInfo{}, 0))
	entry := elem(mkv.IDTrackEntry, elem(idCRC32, []byte{1, 2, 3, 4}), num(mkv.IDTrackNumber, 1), num(mkv.IDTrackUID, 1), num(mkv.IDTrackType, 17), elem(mkv.IDCodecID, []byte("S_TEXT/UTF8")), num(0x9C, 0))
	var head bytes.Buffer
	mustNil(t, writer.WriteEBMLHeader(&head))
	c, err := reader.Read(context.Background(), bytes.NewReader(slices.Concat(head.Bytes(), elem(mkv.IDSegment, info.Bytes(), elem(mkv.IDTracks, entry)))), "x.mkv")
	mustNil(t, err)
	if len(c.Tracks) != 1 || len(c.Tracks[0].Unmodeled) != 1 || c.Tracks[0].Unmodeled[0].ID != 0x9C {
		t.Errorf("tracks = %+v, want one keeping its FlagLacing alone", c.Tracks)
	}
}
