package ops

import (
	"bufio"
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"hash/crc32"
	"io"
	"os"
	"slices"

	"github.com/gravity-zero/mkvgo/ebml"
	"github.com/gravity-zero/mkvgo/internal/oneopt"
	"github.com/gravity-zero/mkvgo/internal/poison"
	"github.com/gravity-zero/mkvgo/mkv"
	"github.com/gravity-zero/mkvgo/mkv/reader"
	"github.com/gravity-zero/mkvgo/mkv/writer"
)

// reindex_inplace.go - surgical in-place reindex: ReindexInPlace patches the
// Cues index directly into the source file (append the new Cues, extend the
// Segment size, repoint the head SeekHead, void any stale Cues) instead of
// copying every cluster to a new file the way Reindex does. Cluster bytes are
// never touched. A crash-safety journal, appended past the current end of
// file and truncated away on success, makes the patch recoverable if the
// process dies mid-operation (see RecoverInPlace).

const (
	// maxInplaceJournal caps the journal payload so a crafted/corrupt trailer
	// cannot make readInPlaceJournal allocate an unbounded buffer.
	maxInplaceJournal = 16 << 20 // 16 MiB
	// inplaceTrailerLen is the fixed-size trailer: payloadLen(4) + crc32(4) + magic(16).
	inplaceTrailerLen = 24
)

// inplaceJournalMagic marks the trailer of an in-place journal. Exactly 16 bytes.
var inplaceJournalMagic = [16]byte{'m', 'k', 'v', 'g', 'o', '.', 'j', 'r', 'n', 'l', '.', 'v', '1', 0, 0, 0}

// ReindexInPlace rebuilds the Cues index of the Matroska/WebM file at path by
// patching the file itself: it appends a fresh Cues element at the end of the
// Segment, extends the Segment size to cover it, points the head SeekHead at
// the new Cues, and voids any stale Cues element. Cluster bytes are never
// moved or rewritten, and no second copy of the file is ever created on disk.
//
// The operation needs write access to path only (no temp file, no second
// path). It is crash-safe: every byte it is about to overwrite is captured
// into a small journal appended past the end of the file before any patch is
// applied; on success that journal is truncated away, so a finished file
// carries no trace of it. If the process dies mid-operation, RecoverInPlace
// (or the auto-recovery this function itself runs first) restores the
// original bytes from that journal. Once ReindexInPlace has returned
// successfully there is no going back: the journal no longer exists.
//
// Streamed (unknown-size) clusters and truncated files are refused outright,
// with a message pointing at Reindex (which copies to a new file and can
// therefore fall back to a full rewrite); a file with neither a head SeekHead
// nor a Void large enough to hold the rebuilt SeekHead is refused the same way.
func ReindexInPlace(ctx context.Context, path string, opts ...mkv.Options) error {
	if err := oneopt.Check(opts); err != nil {
		return err
	}
	fs := mkv.FSFrom(opts)
	deep := mkv.DeepVerifyFrom(opts)
	progress := mkv.ProgressFrom(opts)

	if mkv.ResyncFrom(opts) {
		return fmt.Errorf("reindex inplace: Options.Resync is not supported in place (skipped corrupt bytes cannot be dropped from the file itself); use Reindex or ReindexReplace")
	}

	f, trunc, sync, size, err := beginInPlacePatch(path, fs, "reindex inplace")
	if err != nil {
		return err
	}
	defer f.Close()

	// Head-only metadata: which track IDs are video, and the timecode scale
	// cue times are stored in.
	meta, err := reader.OpenMetaWithFS(ctx, path, fs)
	if err != nil {
		return fmt.Errorf("reindex inplace: read metadata: %w", err)
	}
	videoTracks := videoTrackSet(meta.Tracks)
	timecodeScale := meta.Info.TimecodeScale
	if timecodeScale == 0 {
		timecodeScale = 1_000_000
	}

	scan, err := scanInPlace(ctx, path, fs, timecodeScale, videoTracks, progress, size)
	if err != nil {
		return err
	}
	if len(scan.cues) == 0 {
		return fmt.Errorf("reindex inplace: no cueable keyframes found")
	}

	if clean, err := endsOnElement(path, fs, scan.segDataStart, size, scan.cues); err != nil {
		return fmt.Errorf("reindex inplace: %w", err)
	} else if !clean {
		return fmt.Errorf("reindex inplace: the end of the file is damaged, an index written behind it would not be read: use mkvgo reindex --resync, which writes a new file: %w", ErrIndexNotHeadDiscoverable)
	}

	// Build the patch set in memory; nothing is written until this is done.
	patch, err := buildInPlacePatch(scan, size, timecodeScale)
	if err != nil {
		return err
	}
	cuesBytes := patch.cuesBytes
	segSizePatch := patch.segSizePatch
	slotOff, slotPatch := patch.slotOff, patch.slotPatch
	oldCuesHdrs := patch.oldCuesHdrs

	// What the file reads as now, for the check that the patch hides none of it.
	before, _ := reader.OpenWithFS(ctx, path, fs, reader.WithoutAttachmentData())
	endBefore := walkTails(path, fs, before, scan.tailStart())

	// Capture the ORIGINAL bytes of every region about to be overwritten.
	readOrig := func(off int64, n int) ([]byte, error) {
		buf := make([]byte, n)
		if _, err := f.Seek(off, io.SeekStart); err != nil {
			return nil, err
		}
		if _, err := io.ReadFull(f, buf); err != nil {
			return nil, err
		}
		return buf, nil
	}
	segSizeOrig, err := readOrig(scan.segSizeOff, scan.segSizeLen)
	if err != nil {
		return fmt.Errorf("reindex inplace: read original segment-size bytes: %w", err)
	}
	slotOrig, err := readOrig(slotOff, len(slotPatch))
	if err != nil {
		return fmt.Errorf("reindex inplace: read original SeekHead-slot bytes: %w", err)
	}
	zones := []inplaceZone{
		{off: scan.segSizeOff, orig: segSizeOrig},
		{off: slotOff, orig: slotOrig},
	}
	for i, oc := range scan.oldCues {
		orig, err := readOrig(oc.off, len(oldCuesHdrs[i]))
		if err != nil {
			return fmt.Errorf("reindex inplace: read original old-Cues bytes: %w", err)
		}
		zones = append(zones, inplaceZone{off: oc.off, orig: orig})
	}
	for _, v := range patch.voidSizes {
		orig, err := readOrig(v.off, len(v.data))
		if err != nil {
			return fmt.Errorf("reindex inplace: read original Void size bytes: %w", err)
		}
		zones = append(zones, inplaceZone{off: v.off, orig: orig})
	}
	intentOff := int64(-1) // where the intent record goes: the tail of the head Void, when it is free (zeros) before and after the patch
	if slack := patch.slotLen - int64(len(slotPatch)); slack >= intentLen {
		at := slotOff + patch.slotLen - intentLen
		if cur, err := readOrig(at, intentLen); err == nil && bytes.Count(cur, []byte{0}) == intentLen {
			intentOff = at
			zones = append(zones, inplaceZone{off: at, orig: cur})
		}
	}

	journalNow := &inplaceJournal{origSize: size, zones: zones}
	rollback := func(cause error) error {
		if rbErr := rollbackInPlaceJournal(f, journalNow); rbErr != nil {
			return fmt.Errorf("reindex inplace: %w; rollback ALSO failed (%v), the file is left mid-operation with its journal still attached, run RecoverInPlace", cause, rbErr)
		}
		return fmt.Errorf("reindex inplace: %w (original file restored)", cause)
	}

	// The deep-verify diff needs the pre-patch issue set, captured before any
	// byte moves (a full read, but DeepVerify is expensive by contract).
	var beforeIssues []mkv.Issue
	if deep {
		beforeIssues = preValidate(ctx, path, fs)
	}

	// 0. The intent record in the head Void: a tail appended next and cut
	// before its trailer still tells where the original file ended.
	if intentOff >= 0 {
		if err := writeIntent(f, intentOff, size); err != nil {
			return rollback(fmt.Errorf("write intent record: %w", err))
		}
		if err := sync(); err != nil {
			return rollback(fmt.Errorf("sync after intent record: %w", err))
		}
	}

	// 1. Land the crash-safety journal past the current end of file
	// The Segment size is not extended yet, so no reader can see cuesBytes or
	// the journal that follows it.
	if _, err := f.Seek(size, io.SeekStart); err != nil {
		return rollback(fmt.Errorf("seek to end of file: %w", err))
	}
	if err := writeInPlaceJournal(f, cuesBytes, size, zones); err != nil {
		return rollback(fmt.Errorf("append cues and journal: %w", err))
	}
	if err := sync(); err != nil {
		return rollback(fmt.Errorf("sync after journal: %w", err))
	}

	// 2. Apply the patches
	applyPatch := func(off int64, data []byte) error {
		if _, err := f.Seek(off, io.SeekStart); err != nil {
			return err
		}
		_, err := f.Write(data)
		return err
	}
	if err := applyPatch(scan.segSizeOff, segSizePatch); err != nil {
		return rollback(fmt.Errorf("apply segment-size patch: %w", err))
	}
	if err := applyPatch(slotOff, slotPatch); err != nil {
		return rollback(fmt.Errorf("apply SeekHead-slot patch: %w", err))
	}
	for i, oc := range scan.oldCues {
		if err := applyPatch(oc.off, oldCuesHdrs[i]); err != nil {
			return rollback(fmt.Errorf("apply old-Cues void patch: %w", err))
		}
	}
	for _, v := range patch.voidSizes {
		if err := applyPatch(v.off, v.data); err != nil {
			return rollback(fmt.Errorf("apply Void size patch: %w", err))
		}
	}
	if err := sync(); err != nil {
		return rollback(fmt.Errorf("sync after patches: %w", err))
	}

	// 3. Always-on light verify
	if err := verifyReindexedCues(ctx, path, fs, scan.cues, timecodeScale); err != nil {
		return rollback(err)
	}

	after, err := metadataKept(ctx, path, fs, before)
	if err != nil {
		return rollback(err)
	}
	if media, err := firstMediaCluster(f); err != nil {
		return rollback(fmt.Errorf("verify: reread the head: %w", err))
	} else if media != scan.media {
		return rollback(fmt.Errorf("the head of the file is damaged, and players would start on other media once it is indexed: use mkvgo reindex --resync, which writes a new file: %w", ErrIndexNotHeadDiscoverable))
	}
	for i, now := range walkTails(path, fs, after, scan.tailStart()) {
		if endBefore[i].whole && now != endBefore[i] {
			return rollback(fmt.Errorf("the end of the file is damaged, and the media would no longer read to its end once the old index is voided: use mkvgo reindex --resync, which writes a new file: %w", ErrIndexNotHeadDiscoverable))
		}
	}

	// 4. Optional deep verify
	if deep {
		if err := deepVerifyValidate(ctx, path, fs, beforeIssues, mkv.StrictVerifyFrom(opts), mkv.OnPreexistingFrom(opts)); err != nil {
			return rollback(err)
		}
	}

	// The intent record goes before the journal: a crash between the two leaves
	// a journal, which undoes everything, never a record facing a finished file.
	if intentOff >= 0 {
		if err := clearIntent(f, intentOff); err != nil {
			return rollback(fmt.Errorf("clear intent record: %w", err))
		}
		if err := sync(); err != nil {
			return rollback(fmt.Errorf("sync after clearing the intent record: %w", err))
		}
	}

	// 5. Rollback delta, while the journal still allows undoing everything:
	// the final file is the [0, size+cues) prefix of the current one, so the
	// entry can be emitted before the truncate commits the repair.
	if err := emitInPlaceRollback(ctx, f, size, size+int64(len(cuesBytes)), zones, opts); err != nil {
		return rollback(err)
	}

	// 6. Success: drop the journal
	if err := trunc.Truncate(size + int64(len(cuesBytes))); err != nil {
		return fmt.Errorf("reindex inplace: truncate away journal: %w", err)
	}
	if err := sync(); err != nil {
		return fmt.Errorf("reindex inplace: final sync: %w", err)
	}
	return nil
}

// metadataKept checks path still reads with the metadata before holds (nil: it did not open), which a new head index can
// hide when it cannot name an element, or when the head is damaged. It returns what path reads as.
func metadataKept(ctx context.Context, path string, fs *mkv.FS, before *mkv.Container) (*mkv.Container, error) {
	if before == nil {
		return nil, nil
	}
	after, err := reader.OpenWithFS(ctx, path, fs, reader.WithoutAttachmentData())
	if err != nil {
		return nil, fmt.Errorf("verify: reopen result: %w", err)
	}
	if (before.Info.Title != "" && after.Info.Title != before.Info.Title) || len(after.Tracks) != len(before.Tracks) || len(after.Tags) < len(before.Tags) ||
		len(after.Chapters) < len(before.Chapters) || len(after.Attachments) < len(before.Attachments) {
		return nil, fmt.Errorf("the head has no room to index the file's metadata, or is damaged, and part of it would no longer be read: use mkvgo reindex: %w", ErrIndexNotHeadDiscoverable)
	}
	return after, nil
}

// tailStart is the cluster the end of the media is checked from: the last one the cues name ahead of the first Cues
// behind the media, whose voiding changes what a reader meets there.
func (scan *inplaceScan) tailStart() int64 {
	limit := int64(-1)
	for _, oc := range scan.oldCues {
		if oc.off > scan.firstCluster {
			limit = oc.off
			break
		}
	}
	at := scan.firstCluster
	for _, cp := range scan.cues {
		pos := scan.segDataStart + cp.ClusterPos
		if limit >= 0 && pos > limit {
			break
		}
		at = pos
	}
	return at
}

// tailWalk is what a walk of the end of the media met: how many blocks, and whether it ended without an error.
type tailWalk struct {
	blocks int
	whole  bool
}

// walkTails is walkTail as a reader told the file's tracks and as one that was not, which judge damage apart.
func walkTails(path string, fs *mkv.FS, c *mkv.Container, from int64) (out [2]tailWalk) {
	for i, told := range []bool{true, false} {
		out[i].blocks, out[i].whole = walkTail(path, fs, c, from, told)
	}
	return out
}

// walkTail counts the blocks from the cluster at from to the end of the Segment, headers alone, and reports whether the
// walk ended without an error. c is what the file reads as; nil walks nothing.
func walkTail(path string, fs *mkv.FS, c *mkv.Container, from int64, told bool) (n int, whole bool) {
	if c == nil {
		return 0, false
	}
	f, err := fs.DoOpen(path)
	if err != nil {
		return 0, false
	}
	defer f.Close()
	br, err := reader.NewBlockReaderAt(f, c.Info.TimecodeScale, from)
	if err != nil {
		return 0, false
	}
	br.SetSegmentEnd(c.SegmentEnd)
	if told {
		br.SetKnownTracks(c.Tracks)
	}
	br.SetHeaderOnly(true)
	for {
		if _, err := br.Next(); err != nil {
			return n, errors.Is(err, io.EOF)
		}
		n++
	}
}

// RecoverInPlace rolls back an interrupted ReindexInPlace run: if path carries
// an in-file journal (the process died after landing it but before the final
// truncate removed it), the original bytes are restored and the journal is
// truncated away. It is a no-op, returning (false, nil), when path carries no
// journal. ReindexInPlace already runs this same recovery on its own before
// doing anything else, so calling RecoverInPlace directly is only needed to
// clean up a file without immediately reindexing it again.
func RecoverInPlace(ctx context.Context, path string, opts ...mkv.Options) (recovered bool, err error) {
	if err := oneopt.Check(opts); err != nil {
		return false, err
	}
	fs := mkv.FSFrom(opts)

	f, err := fs.DoOpenFile(path, os.O_RDWR, 0)
	if err != nil {
		return false, fmt.Errorf("recover inplace: open %s: %w", path, err)
	}
	defer f.Close()

	if _, ok := f.(interface{ Truncate(size int64) error }); !ok {
		return false, fmt.Errorf("recover inplace: file handle for %s does not support Truncate, cannot recover in place", path)
	}

	stat, err := fs.DoStat(path)
	if err != nil {
		return false, fmt.Errorf("recover inplace: stat %s: %w", path, err)
	}

	journal, err := readInPlaceJournal(f, stat.Size())
	if err != nil {
		return false, fmt.Errorf("recover inplace: %w", err)
	}
	if journal == nil {
		cut, err := recoverIntent(f, f.(interface{ Truncate(size int64) error }), stat.Size())
		if err != nil {
			return false, fmt.Errorf("recover inplace: %w", err)
		}
		if cut {
			if s, ok := f.(interface{ Sync() error }); ok {
				if err := s.Sync(); err != nil {
					return false, fmt.Errorf("recover inplace: sync: %w", err)
				}
			}
		}
		return cut, nil
	}
	if err := rollbackInPlaceJournal(f, journal); err != nil {
		return false, fmt.Errorf("recover inplace: %w", err)
	}
	_ = ctx // no cancellation point in a bounded, in-memory rollback
	return true, nil
}

// inplacePatch is the set of in-place edits ReindexInPlace computes before it
// touches the file: the new Cues bytes to append, and three overwrite patches
// (the Segment size, the head SeekHead slot, and a Void header over each stale
// Cues element). It is pure - computed from the scan, no I/O - so the write
// orchestration (journal, apply, verify, rollback) stays separate.
type inplacePatch struct {
	cuesBytes    []byte         // appended at the old EOF
	segSizePatch []byte         // written at scan.segSizeOff (same VINT width)
	slotOff      int64          // where slotPatch goes (head SeekHead or a head Void)
	slotPatch    []byte         // rebuilt SeekHead + any trailing Void header
	slotLen      int64          // the slot's length: past slotPatch, Void payload
	oldCuesHdrs  [][]byte       // parallel to scan.oldCues; a Void header per stale Cues
	voidSizes    []inplaceWrite // a grown size field per Void outside the slot that null padding follows
}

// buildInPlacePatch computes the in-place edit set from a completed scan. Any
// layout that cannot be patched in place (a size that will not fit the Segment
// size VINT, a head SeekHead slot too small, no SeekHead or Void to hold the
// rebuilt SeekHead) returns an error pointing at the copy reindex.
func buildInPlacePatch(scan *inplaceScan, size, timecodeScale int64) (*inplacePatch, error) {
	var cuesBuf bytes.Buffer
	if err := writer.WriteCues(&cuesBuf, scan.cues, timecodeScale); err != nil {
		return nil, fmt.Errorf("reindex inplace: encode cues: %w", err)
	}
	cuesBytes := cuesBuf.Bytes()

	newCuesPosRel := size - scan.segDataStart
	newSegSize := size + int64(len(cuesBytes)) - scan.segDataStart

	segSizePatch, err := encodeDataSizeFixed(newSegSize, scan.segSizeLen)
	if err != nil {
		return nil, fmt.Errorf("reindex inplace: %w, use mkvgo reindex instead", err)
	}

	// New head SeekHead: keep every preserved entry that does not point at the
	// Cues element type, does not land inside a stale Cues span, and stays
	// within the new Segment bounds; then append the fresh Cues entry.
	var newEntries []writer.SeekEntry
	for _, e := range scan.seekEntries {
		if e.ID == mkv.IDCues {
			continue
		}
		abs := scan.segDataStart + e.Pos
		stale := false
		for _, oc := range scan.oldCues {
			if abs >= oc.off && abs < oc.off+oc.len {
				stale = true
				break
			}
		}
		if stale || e.Pos < 0 || e.Pos >= newSegSize {
			continue
		}
		newEntries = append(newEntries, e)
	}
	cuesEntry := writer.SeekEntry{ID: mkv.IDCues, Pos: newCuesPosRel}

	// A reader takes a head index naming the Cues as the file's whole index: what it does not name, found by a scan
	// until now, is lost. Every metadata element goes in, those ahead of the media left out first when room is short.
	missing, tail := scan.unindexed(newEntries)
	var shBytes []byte
	var slotOff, slotLen int64
	var fitErr error
	for _, add := range [][]writer.SeekEntry{missing, tail, nil} {
		var buf bytes.Buffer
		if err := writer.WriteSeekHead(&buf, append(slices.Concat(newEntries, add), cuesEntry)); err != nil {
			return nil, fmt.Errorf("reindex inplace: encode SeekHead: %w", err)
		}
		shBytes = buf.Bytes()
		if slotOff, slotLen, fitErr = scan.slotFor(int64(len(shBytes))); fitErr == nil {
			break
		}
	}
	if fitErr != nil {
		return nil, fitErr
	}
	remainder := slotLen - int64(len(shBytes))

	slotPatch := append([]byte(nil), shBytes...)
	if remainder >= 2 {
		voidHdr, err := voidHeaderBytes(int(remainder))
		if err != nil {
			return nil, fmt.Errorf("reindex inplace: %w", err)
		}
		slotPatch = append(slotPatch, voidHdr...)
	}

	// Stale Cues spans become a Void header only: the old cue bytes underneath
	// stay put as the Void's ignored payload, so the journal entry for this
	// zone is a few bytes, not the whole span.
	oldCuesHdrs := make([][]byte, len(scan.oldCues))
	for i, oc := range scan.oldCues {
		hdr, err := voidHeaderBytes(int(oc.len))
		if err != nil {
			return nil, fmt.Errorf("reindex inplace: %w", err)
		}
		oldCuesHdrs[i] = hdr
	}

	// A Void the slot holds is rewritten with it, over the padding; any other grows by its size field, when the field's
	// width holds the new size (else the padding stays, which every reader steps over).
	var voidSizes []inplaceWrite
	for _, g := range scan.voidGrows {
		if g.off >= slotOff && g.off < slotOff+slotLen {
			continue
		}
		if b, err := encodeDataSizeFixed(g.size+g.by, g.sizeLen); err == nil {
			voidSizes = append(voidSizes, inplaceWrite{off: g.sizeOff, data: b})
		}
	}

	return &inplacePatch{
		voidSizes:    voidSizes,
		cuesBytes:    cuesBytes,
		segSizePatch: segSizePatch,
		slotOff:      slotOff,
		slotPatch:    slotPatch,
		slotLen:      slotLen,
		oldCuesHdrs:  oldCuesHdrs,
	}, nil
}

// unindexed lists the metadata elements entries does not name, and those of them behind the first cluster.
func (scan *inplaceScan) unindexed(entries []writer.SeekEntry) (missing, tail []writer.SeekEntry) {
	for _, e := range scan.metadata {
		if slices.Contains(entries, e) {
			continue
		}
		missing = append(missing, e)
		if scan.firstCluster > 0 && scan.segDataStart+e.Pos > scan.firstCluster {
			tail = append(tail, e)
		}
	}
	return missing, tail
}

// slotFor finds the head span a SeekHead of n bytes goes in: the existing head SeekHead's, or (when there is none) the
// first head Void that is big enough. Neither means the layout cannot hold a head-discoverable index in place - exactly
// what ErrIndexNotHeadDiscoverable tells a caller, so both refusals carry it and Ingest keeps returning a plan that
// points at the copy reindex instead of failing outright.
func (scan *inplaceScan) slotFor(n int64) (off, length int64, err error) {
	fits := func(s inplaceSpan) bool { return s.len == n || s.len >= n+2 } // what is left holds a Void, 2 bytes at least
	if s := scan.seekHeadSlot; s != nil {
		if !fits(*s) {
			return 0, 0, fmt.Errorf("reindex inplace: head SeekHead too small for the Cues entry, use mkvgo reindex: %w", ErrIndexNotHeadDiscoverable)
		}
		return s.off, s.len, nil
	}
	for _, s := range scan.voidCandidates {
		if fits(s) {
			return s.off, s.len, nil
		}
	}
	return 0, 0, fmt.Errorf("reindex inplace: no head SeekHead or Void space, use mkvgo reindex: %w", ErrIndexNotHeadDiscoverable)
}

// Read-only scan pass

// inplaceSpan is a byte range within the file (element header + body).
type inplaceSpan struct {
	off int64
	len int64
}

// inplaceScan is everything ReindexInPlace's patch-building step needs,
// gathered by a single sequential pass over the source Segment.
type inplaceScan struct {
	media        int64 // firstMediaCluster of the file
	segSizeOff   int64 // absolute offset of the Segment size VINT
	segSizeLen   int   // encoded width (bytes) of that VINT
	segDataStart int64 // absolute offset where Segment data begins

	cues         []mkv.CuePoint
	firstCluster int64              // absolute offset of the first cluster, 0 before one is met
	metadata     []writer.SeekEntry // every Info, Tracks, Chapters, Attachments and Tags met

	seekHeadSlot   *inplaceSpan       // the first head SeekHead's span, extended by any contiguous trailing Void
	seekEntries    []writer.SeekEntry // parsed from that SeekHead's body
	voidCandidates []inplaceSpan      // standalone head Voids, for files with no SeekHead
	oldCues        []inplaceSpan      // every Cues element found (current or stale, all get voided)
	voidGrows      []voidGrow         // Voids followed by null padding, to grow over it
}

// voidGrow is a Void that declares fewer bytes than it holds: null padding follows it. Its size field, sizeLen bytes
// at sizeOff, is rewritten to size+by, so the Void covers the padding and the file holds elements only.
type voidGrow struct {
	off, sizeOff int64
	sizeLen      int
	size, by     int64
}

// scanInPlace walks path's Segment sequentially (its own read-only handle,
// buffered) building an inplaceScan: cue points from every cluster, the head
// SeekHead's span and entries (or head Void candidates when there is none),
// and every Cues element's span. Mirrors the walk in Reindex, but records
// positions instead of copying bytes.
func scanInPlace(ctx context.Context, path string, fs *mkv.FS, timecodeScale int64, videoTracks map[uint64]bool, progress mkv.ProgressFunc, totalBytes int64) (*inplaceScan, error) {
	raw, err := fs.DoOpen(path)
	if err != nil {
		return nil, fmt.Errorf("reindex inplace: open scan: %w", err)
	}
	defer raw.Close()
	media, err := firstMediaCluster(raw)
	if err != nil {
		return nil, fmt.Errorf("reindex inplace: seek start: %w", err)
	}
	r := bufio.NewReaderSize(raw, reindexBufSize)

	ebmlHdr, ebmlHdrBytes, err := ebml.ReadElementHeader(r)
	if err != nil {
		return nil, inplaceReadErr("EBML header", err)
	}
	if ebmlHdr.ID != ebml.IDEBMLHeader {
		return nil, fmt.Errorf("reindex inplace: expected EBML header, got 0x%X", ebmlHdr.ID)
	}
	if ebmlHdr.Size < 0 {
		return nil, fmt.Errorf("reindex inplace: EBML header has unknown size")
	}
	if _, err := io.CopyN(io.Discard, r, ebmlHdr.Size); err != nil {
		return nil, inplaceReadErr("skip EBML header body", err)
	}
	pos := int64(ebmlHdrBytes) + ebmlHdr.Size

	segIDLen := ebml.ElementIDLen(mkv.IDSegment)
	segHdr, segHdrBytes, err := ebml.ReadElementHeader(r)
	if err != nil {
		return nil, inplaceReadErr("Segment header", err)
	}
	if segHdr.ID != mkv.IDSegment {
		return nil, fmt.Errorf("reindex inplace: expected Segment, got 0x%X", segHdr.ID)
	}
	if segHdr.Size < 0 {
		// The crash-safety window rests on the Segment ending where it says: the
		// appended Cues and the journal live PAST that end, invisible to readers
		// until the size is extended last. An unknown-size Segment has no end -
		// the journal bytes would sit inside it for the whole operation.
		return nil, fmt.Errorf("reindex inplace: unknown-size Segment (streamed file), use mkvgo reindex")
	}

	scan := &inplaceScan{
		media:        media,
		segSizeOff:   pos + int64(segIDLen),
		segSizeLen:   segHdrBytes - segIDLen,
		segDataStart: pos + int64(segHdrBytes),
	}
	pos = scan.segDataStart
	// The Cues go right after the file's last byte and the Segment is extended over them: bytes past the Segment's
	// declared end (a file appended to another) would be swallowed into it.
	if segEnd := scan.segDataStart + segHdr.Size; totalBytes > 0 && segEnd < totalBytes {
		return nil, fmt.Errorf("reindex inplace: %d bytes follow the Segment's end at byte %d: repair the file with mkvgo reindex (a copy), which leaves them out", totalBytes-segEnd, segEnd)
	}

	var firstClusterSeen bool
	var clusterBuf []byte  // reused across clusters, grown as needed (mirrors reindexFastCopy)
	var lastVoid *voidGrow // the element just walked, when it is a Void
	for {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if n := peekZeroGap(r, pos, scan.segDataStart+segHdr.Size); n > 0 {
			_, _ = r.Discard(n) // no element starts in it: the Void before it, if any, grows over it
			scan.growOver(lastVoid, pos, int64(n))
			pos += int64(n)
		}
		lastVoid = nil
		h, hdrBytes, err := ebml.ReadElementHeader(r)
		if err != nil {
			if errors.Is(err, io.EOF) {
				break // clean end at an element boundary
			}
			return nil, inplaceReadErr("top-level element", err)
		}
		elemOff := pos
		pos += int64(hdrBytes)
		if err := hidesMedia("reindex inplace", h.ID, elemOff, pos+h.Size, media); err != nil {
			return nil, err
		}

		switch h.ID {
		case mkv.IDCluster:
			if h.Size < 0 {
				return nil, fmt.Errorf("reindex inplace: unknown-size cluster (streamed file), use mkvgo reindex")
			}
			if h.Size > maxReindexClusterSize {
				return nil, fmt.Errorf("reindex inplace: cluster size %d exceeds limit (%d)", h.Size, maxReindexClusterSize)
			}
			if !firstClusterSeen {
				firstClusterSeen, scan.firstCluster = true, elemOff
			}
			clusterBuf = poison.Reuse(clusterBuf, int(h.Size))
			body := clusterBuf
			if _, err := io.ReadFull(r, body); err != nil {
				return nil, inplaceReadErr("read cluster body", err)
			}
			appendCueFromCluster(&scan.cues, body, timecodeScale, elemOff-scan.segDataStart, videoTracks)
			pos += h.Size
			if progress != nil && totalBytes > 0 {
				progress(pos, totalBytes)
			}

		case mkv.IDSeekHead:
			if h.Size < 0 {
				return nil, fmt.Errorf("reindex inplace: unknown-size SeekHead")
			}
			if h.Size > maxSeekHeadBytes {
				return nil, fmt.Errorf("reindex inplace: a SeekHead of %d bytes, past the %d an index holds: repair the file with mkvgo reindex (a copy) instead", h.Size, maxSeekHeadBytes)
			}
			body := make([]byte, h.Size)
			if _, err := io.ReadFull(r, body); err != nil {
				return nil, inplaceReadErr("read SeekHead body", err)
			}
			pos += h.Size
			if scan.seekHeadSlot != nil {
				// A second SeekHead carries its own Cues entry, still pointing at
				// the index this run is about to void, and only the head one is
				// rewritten here. Rather than leave a chained SeekHead aiming at a
				// Void, hand the file to the full reindex, which drops every
				// SeekHead and writes one.
				return nil, fmt.Errorf("reindex inplace: the file carries a second SeekHead at %d, use mkvgo reindex", elemOff)
			}
			scan.seekHeadSlot = &inplaceSpan{off: elemOff, len: int64(hdrBytes) + h.Size}
			scan.seekEntries = parseSeekHeadBody(body)

		case mkv.IDVoid:
			if h.Size < 0 {
				return nil, fmt.Errorf("reindex inplace: unknown-size Void")
			}
			voidLen := int64(hdrBytes) + h.Size
			idLen := int64(ebml.ElementIDLen(mkv.IDVoid))
			lastVoid = &voidGrow{off: elemOff, sizeOff: elemOff + idLen, sizeLen: hdrBytes - int(idLen), size: h.Size}
			switch {
			case scan.seekHeadSlot != nil && elemOff == scan.seekHeadSlot.off+scan.seekHeadSlot.len:
				scan.seekHeadSlot.len += voidLen
			case !firstClusterSeen:
				scan.voidCandidates = append(scan.voidCandidates, inplaceSpan{off: elemOff, len: voidLen})
			}
			if _, err := io.CopyN(io.Discard, r, h.Size); err != nil {
				return nil, inplaceReadErr("skip Void", err)
			}
			pos += h.Size

		case mkv.IDCues:
			if h.Size < 0 {
				return nil, fmt.Errorf("reindex inplace: unknown-size Cues")
			}
			scan.oldCues = append(scan.oldCues, inplaceSpan{off: elemOff, len: int64(hdrBytes) + h.Size})
			if _, err := io.CopyN(io.Discard, r, h.Size); err != nil {
				return nil, inplaceReadErr("skip Cues", err)
			}
			pos += h.Size

		default:
			if h.Size < 0 {
				return nil, fmt.Errorf("reindex inplace: unknown-size non-cluster element 0x%X", h.ID)
			}
			switch h.ID {
			case mkv.IDInfo, mkv.IDTracks, mkv.IDChapters, mkv.IDAttachments, mkv.IDTags:
				scan.metadata = append(scan.metadata, writer.SeekEntry{ID: h.ID, Pos: elemOff - scan.segDataStart})
			}
			if _, err := io.CopyN(io.Discard, r, h.Size); err != nil {
				return nil, inplaceReadErr(fmt.Sprintf("element 0x%X at offset %d", h.ID, elemOff), err)
			}
			pos += h.Size
		}
	}

	return scan, nil
}

// growOver records that the Void v, when it ends at pos, grows over the n null bytes there; the head span that holds
// it (the SeekHead slot, a Void candidate) grows with it.
func (scan *inplaceScan) growOver(v *voidGrow, pos, n int64) {
	if v == nil || v.sizeOff+int64(v.sizeLen)+v.size != pos {
		return
	}
	v.by = n
	scan.voidGrows = append(scan.voidGrows, *v)
	if s := scan.seekHeadSlot; s != nil && s.off+s.len == pos {
		s.len += n
	}
	for i := range scan.voidCandidates {
		if c := &scan.voidCandidates[i]; c.off+c.len == pos {
			c.len += n
		}
	}
}

// inplaceReadErr wraps a read failure encountered while scanning. A genuine
// EOF partway through an element means the file is cut short, or damaged where
// bytes read as a header: point the caller at the resyncing Reindex, which
// copies what the file holds to a new one. Any other error is reported as-is.
func inplaceReadErr(context string, err error) error {
	if errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, io.EOF) {
		return fmt.Errorf("reindex inplace: the file is cut short or damaged (%s runs past its end): `mkvgo reindex --resync` rewrites what it holds into a new file: %w", context, err)
	}
	return fmt.Errorf("reindex inplace: %s: %w", context, err)
}

// Patch-set arithmetic

// encodeDataSizeFixed encodes size as an EBML data-size VINT of exactly width
// bytes, so patching it in place never shifts any byte that follows it.
// Returns an error when size does not fit in width bytes.
func encodeDataSizeFixed(size int64, width int) ([]byte, error) {
	if width < 1 || width > 8 {
		return nil, fmt.Errorf("encodeDataSizeFixed: invalid width %d", width)
	}
	max := int64(1)<<uint(7*width) - 2
	if size < 0 || size > max {
		return nil, fmt.Errorf("size %d does not fit a %d-byte VINT (max %d)", size, width, max)
	}
	val := uint64(size) | (uint64(1) << uint(7*width))
	buf := make([]byte, width)
	for i := width - 1; i >= 0; i-- {
		buf[i] = byte(val)
		val >>= 8
	}
	return buf, nil
}

// voidHeaderBytes returns the encoded Void element header (ID + size VINT) for
// a Void spanning exactly totalSize bytes. Unlike writer.WriteVoid it does not
// also emit the zero-filled payload: the caller leaves whatever bytes were
// already there in place, so the patch (and its journal entry) is proportional
// to the header alone rather than to the whole voided span.
//
// That makes the DECLARED size the whole contract - nothing overwrites the span
// afterwards - so the layout comes from writer.VoidHeader rather than a second
// copy of the arithmetic: a Void declaring one byte too many would swallow the
// head of the next element, and the journal would commit it as a success.
func voidHeaderBytes(totalSize int) ([]byte, error) {
	if totalSize < 2 {
		return nil, fmt.Errorf("void slot too small (%d bytes, need at least 2)", totalSize)
	}
	return writer.VoidHeader(totalSize)
}

// beginInPlacePatch is the shared prologue of every in-place patch operation
// (ReindexInPlace, RetimeTracks): open the file read-write, require Truncate
// AND Sync support, and auto-recover a journal left by a crashed previous
// run before touching anything else. On success the caller owns closing f.
//
// Sync is a hard requirement, not best-effort: the crash-safety guarantee IS
// the write barrier (journal durable before any patch lands). A handle that
// cannot sync would degrade that guarantee silently - worse than not
// patching at all - so it is refused the same way a Truncate-less handle is.
// A port whose medium has nothing to flush (an in-memory FS) declares that
// by implementing Sync as an explicit no-op.
func beginInPlacePatch(path string, fs *mkv.FS, op string) (f mkv.ReadWriteSeekCloser, trunc interface{ Truncate(size int64) error }, sync func() error, size int64, err error) {
	f, err = fs.DoOpenFile(path, os.O_RDWR, 0)
	if err != nil {
		return nil, nil, nil, 0, fmt.Errorf("%s: open %s: %w", op, path, err)
	}
	closeOnErr := func(e error) (mkv.ReadWriteSeekCloser, interface{ Truncate(size int64) error }, func() error, int64, error) {
		f.Close() //nolint:errcheck
		return nil, nil, nil, 0, e
	}

	var ok bool
	trunc, ok = f.(interface{ Truncate(size int64) error })
	if !ok {
		return closeOnErr(fmt.Errorf("%s: file handle for %s does not support Truncate, cannot patch in place", op, path))
	}
	syncer, ok := f.(interface{ Sync() error })
	if !ok {
		return closeOnErr(fmt.Errorf("%s: file handle for %s does not support Sync, cannot make the in-place journal crash-safe; refusing to patch without the write barrier", op, path))
	}
	sync = syncer.Sync

	stat, err := fs.DoStat(path)
	if err != nil {
		return closeOnErr(fmt.Errorf("%s: stat %s: %w", op, path, err))
	}
	size = stat.Size()

	// Auto-recovery: a previous run may have crashed after landing its journal
	// but before removing it. Roll that back before touching anything else.
	journal, err := readInPlaceJournal(f, size)
	if err != nil {
		return closeOnErr(fmt.Errorf("%s: %w", op, err))
	}
	if journal == nil {
		cut, err := recoverIntent(f, trunc, size)
		if err != nil {
			return closeOnErr(fmt.Errorf("%s: auto-recovery: %w", op, err))
		}
		if cut {
			if err := sync(); err != nil {
				return closeOnErr(fmt.Errorf("%s: auto-recovery sync: %w", op, err))
			}
			if stat, err = fs.DoStat(path); err != nil {
				return closeOnErr(fmt.Errorf("%s: re-stat after auto-recovery: %w", op, err))
			}
			size = stat.Size()
		}
	}
	if journal != nil {
		if err := rollbackInPlaceJournal(f, journal); err != nil {
			return closeOnErr(fmt.Errorf("%s: auto-recovery: %w", op, err))
		}
		stat, err = fs.DoStat(path)
		if err != nil {
			return closeOnErr(fmt.Errorf("%s: re-stat after auto-recovery: %w", op, err))
		}
		size = stat.Size()
	}
	return f, trunc, sync, size, nil
}

// Crash-safety journal

// intentLen is the intent record's size: magic, the original file size, a CRC32C over both.
const intentLen = 64

// intentMagic opens an intent record.
var intentMagic = [8]byte{0x8A, 'M', 'K', 'V', 'G', 'O', 'I', '1'}

// intentHeadScan is how much of the file's head recovery looks through for an intent record.
const intentHeadScan = 1 << 20

var intentCRC = crc32.MakeTable(crc32.Castagnoli)

// intentBytes is the intent record for an operation on a file of origSize bytes.
func intentBytes(origSize int64) []byte {
	b := make([]byte, intentLen)
	copy(b, intentMagic[:])
	binary.BigEndian.PutUint64(b[8:], uint64(origSize))
	binary.BigEndian.PutUint32(b[intentLen-4:], crc32.Checksum(b[:intentLen-4], intentCRC))
	return b
}

// writeIntent writes the intent record at off.
func writeIntent(f mkv.ReadWriteSeekCloser, off, origSize int64) error {
	if _, err := f.Seek(off, io.SeekStart); err != nil {
		return err
	}
	_, err := f.Write(intentBytes(origSize))
	return err
}

// clearIntent restores the zeros the intent record at off covered.
func clearIntent(f mkv.ReadWriteSeekCloser, off int64) error {
	if _, err := f.Seek(off, io.SeekStart); err != nil {
		return err
	}
	_, err := f.Write(make([]byte, intentLen))
	return err
}

// recoverIntent looks at the tail of every Void before the first Cluster,
// where an operation puts its intent record. A whole record, left by an
// operation that died before its journal's trailer landed, cuts the file back
// to the size it names; a record the crash cut short (only appended bytes
// follow it, never patches) is cleared back to the zeros it covered. It
// reports whether there was either.
func recoverIntent(f mkv.ReadWriteSeekCloser, trunc interface{ Truncate(size int64) error }, size int64) (bool, error) {
	at, orig, found, err := findIntent(f, size)
	if err != nil || !found {
		return false, err
	}
	if orig >= 0 && orig < size {
		if err := trunc.Truncate(orig); err != nil {
			return false, err
		}
	}
	return true, clearIntent(f, at)
}

// findIntent finds the intent record recoverIntent acts on: its offset, and the size it names (-1 for a record a crash
// cut short).
func findIntent(f mkv.ReadSeekCloser, size int64) (at, orig int64, found bool, err error) {
	head := make([]byte, min(size, intentHeadScan))
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return 0, 0, false, err
	}
	if _, err := io.ReadFull(f, head); err != nil {
		return 0, 0, false, err
	}
	for _, end := range headVoidEnds(head) {
		at := end - intentLen
		if at < 0 {
			continue
		}
		rec := head[at:end]
		switch {
		case binary.BigEndian.Uint32(rec[intentLen-4:]) == crc32.Checksum(rec[:intentLen-4], intentCRC) && bytes.Equal(rec[:8], intentMagic[:]):
			orig := int64(binary.BigEndian.Uint64(rec[8:]))
			if orig < int64(end) || orig > size {
				continue
			}
			return int64(at), orig, true, nil
		case tornIntent(rec):
			return int64(at), -1, true, nil
		}
	}
	return 0, 0, false, nil
}

// errPendingInPlacePatch refuses an edit of a file an in-place patch (reindex-inplace, retime --in-place) was
// interrupted on: its journal or intent record is still in the file, and the edit would write over what rolling it
// back needs.
var errPendingInPlacePatch = errors.New("an interrupted in-place patch left its journal in the file; run mkvgo reindex-inplace on it first, which rolls the patch back")

// pendingInPlacePatch reports whether f holds the journal or the intent record of an interrupted in-place patch.
func pendingInPlacePatch(f mkv.ReadSeekCloser, size int64) (bool, error) {
	j, err := readInPlaceJournal(f, size)
	if err != nil || j != nil {
		return j != nil, err
	}
	_, _, found, err := findIntent(f, size)
	return found, err
}

// tornIntent reports whether rec is the start of an intent record a crash cut short: the magic, or its first bytes,
// then whatever of the record landed, then the zeros it was writing over.
func tornIntent(rec []byte) bool {
	k := len(bytes.TrimRight(rec, "\x00"))
	if k == 0 || k == len(rec) {
		return false
	}
	return bytes.Equal(rec[:min(k, len(intentMagic))], intentMagic[:min(k, len(intentMagic))])
}

// headVoidEnds lists where the Voids before the first Cluster end, from the head of the file: the EBML header, the
// Segment header, then its children.
func headVoidEnds(head []byte) []int {
	r := bytes.NewReader(head)
	h, _, err := ebml.ReadElementHeader(r)
	if err != nil || h.ID != ebml.IDEBMLHeader || h.Size < 0 || h.Size > int64(r.Len()) {
		return nil
	}
	if _, err := r.Seek(h.Size, io.SeekCurrent); err != nil {
		return nil
	}
	if seg, _, err := ebml.ReadElementHeader(r); err != nil || seg.ID != mkv.IDSegment {
		return nil
	}
	var ends []int
	for r.Len() > 0 {
		e, _, err := ebml.ReadElementHeader(r)
		if err != nil || e.ID == mkv.IDCluster || e.Size < 0 || e.Size > int64(r.Len()) {
			return ends
		}
		pos, _ := r.Seek(e.Size, io.SeekCurrent)
		if e.ID == mkv.IDVoid {
			ends = append(ends, int(pos))
		}
	}
	return ends
}

// inplaceWrite is bytes a patch writes at off.
type inplaceWrite struct {
	off  int64
	data []byte
}

// inplaceZone is one region of the file whose original bytes were captured
// before being overwritten, so a rollback can restore them verbatim.
type inplaceZone struct {
	off  int64
	orig []byte
}

// inplaceJournal is the parsed form of the trailer readInPlaceJournal finds.
type inplaceJournal struct {
	origSize int64
	zones    []inplaceZone
}

// writeInPlaceJournal appends lead (the bytes the operation appends for good,
// if any), then the journal payload and its trailer, to w, which must already
// be positioned at the current end of the file, before the Segment size has
// been extended to cover any of this. Everything goes in one write call, so a
// process dying around it leaves either nothing or a journal recovery finds:
// a tail cut between two calls carried no trailer and stayed in the file.
func writeInPlaceJournal(w io.Writer, lead []byte, origSize int64, zones []inplaceZone) error {
	payload := make([]byte, 0, 12+len(zones)*12)
	payload = appendUint64(payload, uint64(origSize))
	payload = appendUint32(payload, uint32(len(zones)))
	for _, z := range zones {
		payload = appendUint64(payload, uint64(z.off))
		payload = appendUint32(payload, uint32(len(z.orig)))
		payload = append(payload, z.orig...)
	}
	if len(payload) > maxInplaceJournal {
		return fmt.Errorf("journal payload %d bytes exceeds cap (%d)", len(payload), maxInplaceJournal)
	}
	tail := make([]byte, 0, len(lead)+len(payload)+inplaceTrailerLen)
	tail = append(append(tail, lead...), payload...)
	tail = appendUint32(tail, uint32(len(payload)))
	tail = appendUint32(tail, crc32.ChecksumIEEE(payload))
	tail = append(tail, inplaceJournalMagic[:]...)
	_, err := w.Write(tail)
	return err
}

// readInPlaceJournal looks for a journal trailer at the end of a file of the
// given size. Returns (nil, nil) when none is present (a clean file, or one
// too small to hold a trailer at all): that is the common case and not an
// error. Returns a non-nil error only when a trailer-shaped tail IS present
// but is corrupt (CRC mismatch or nonsensical geometry) - in that case the
// file must not be touched further.
func readInPlaceJournal(f mkv.ReadSeekCloser, fileSize int64) (*inplaceJournal, error) {
	if fileSize < inplaceTrailerLen {
		return nil, nil
	}
	if _, err := f.Seek(fileSize-inplaceTrailerLen, io.SeekStart); err != nil {
		return nil, fmt.Errorf("seek journal trailer: %w", err)
	}
	trailer := make([]byte, inplaceTrailerLen)
	if _, err := io.ReadFull(f, trailer); err != nil {
		return nil, fmt.Errorf("read journal trailer: %w", err)
	}
	if !bytes.Equal(trailer[8:24], inplaceJournalMagic[:]) {
		return nil, nil
	}
	payloadLen := int64(binary.BigEndian.Uint32(trailer[0:4]))
	wantCRC := binary.BigEndian.Uint32(trailer[4:8])
	if payloadLen < 0 || payloadLen > maxInplaceJournal || payloadLen > fileSize-inplaceTrailerLen {
		// The magic matched by coincidence on non-journal data; treat as absent
		// rather than failing an unrelated file.
		return nil, nil
	}

	payloadOff := fileSize - inplaceTrailerLen - payloadLen
	if _, err := f.Seek(payloadOff, io.SeekStart); err != nil {
		return nil, fmt.Errorf("seek journal payload: %w", err)
	}
	payload := make([]byte, payloadLen)
	if _, err := io.ReadFull(f, payload); err != nil {
		return nil, fmt.Errorf("read journal payload: %w", err)
	}
	if crc32.ChecksumIEEE(payload) != wantCRC {
		return nil, fmt.Errorf("journal CRC mismatch, refusing to touch the file: the in-place journal at its end is damaged, so whether the last in-place edit landed cannot be told; rebuild the file with mkvgo reindex (a copy, which leaves the journal out), or restore it from a backup: %w", errCorruptJournal)
	}

	j, err := parseInplaceJournalPayload(payload)
	if err != nil {
		return nil, fmt.Errorf("corrupt journal payload: %w", err)
	}
	if j.origSize < 0 || j.origSize > fileSize {
		return nil, fmt.Errorf("journal origSize %d out of range (file is %d bytes)", j.origSize, fileSize)
	}
	for _, z := range j.zones {
		if z.off < 0 || z.off+int64(len(z.orig)) > j.origSize {
			return nil, fmt.Errorf("journal zone at offset %d (len %d) falls outside origSize %d", z.off, len(z.orig), j.origSize)
		}
	}
	return j, nil
}

// errCorruptJournal is wrapped into the CRC-mismatch error only to give
// callers something stable to match on with errors.Is, if ever needed.
var errCorruptJournal = errors.New("corrupt journal")

// parseInplaceJournalPayload decodes the origSize + zone list from a journal
// payload buffer whose CRC has already been verified.
func parseInplaceJournalPayload(payload []byte) (*inplaceJournal, error) {
	if len(payload) < 12 {
		return nil, fmt.Errorf("payload too short (%d bytes)", len(payload))
	}
	origSize := int64(binary.BigEndian.Uint64(payload[0:8]))
	zoneCount := binary.BigEndian.Uint32(payload[8:12])
	off := 12
	// A declared count is not an authorisation to allocate: each zone costs at
	// least its 12-byte header on the wire, so a count that cannot fit in what
	// is left is corrupt. The CRC does not help here - a crafted trailer
	// carries its own matching CRC - and the range checks the caller applies
	// run only once this function has returned, i.e. after the allocation.
	if maxZones := uint32((len(payload) - 12) / 12); zoneCount > maxZones {
		return nil, fmt.Errorf("journal declares %d zones but only %d fit in %d bytes",
			zoneCount, maxZones, len(payload))
	}
	zones := make([]inplaceZone, 0, zoneCount)
	for i := uint32(0); i < zoneCount; i++ {
		if off+12 > len(payload) {
			return nil, fmt.Errorf("truncated zone header at index %d", i)
		}
		zoff := int64(binary.BigEndian.Uint64(payload[off : off+8]))
		zlen := binary.BigEndian.Uint32(payload[off+8 : off+12])
		off += 12
		if int64(zlen) > int64(len(payload)-off) {
			return nil, fmt.Errorf("truncated zone data at index %d", i)
		}
		orig := append([]byte(nil), payload[off:off+int(zlen)]...)
		off += int(zlen)
		zones = append(zones, inplaceZone{off: zoff, orig: orig})
	}
	return &inplaceJournal{origSize: origSize, zones: zones}, nil
}

// rollbackInPlaceJournal restores every zone's original bytes and truncates
// the file back to origSize, undoing an interrupted (or failed) patch. Both
// capabilities are checked before the first write, so a handle that cannot
// finish the restore durably never starts it.
func rollbackInPlaceJournal(f mkv.ReadWriteSeekCloser, j *inplaceJournal) error {
	trunc, ok := f.(interface{ Truncate(size int64) error })
	if !ok {
		return fmt.Errorf("rollback: handle does not support Truncate")
	}
	syncer, ok := f.(interface{ Sync() error })
	if !ok {
		// Same hard requirement as beginInPlacePatch: a recovery whose final
		// state is not durable could be silently lost to the next crash.
		return fmt.Errorf("rollback: handle does not support Sync, restored bytes would not be durable")
	}
	for _, z := range j.zones {
		if _, err := f.Seek(z.off, io.SeekStart); err != nil {
			return fmt.Errorf("rollback seek: %w", err)
		}
		if _, err := f.Write(z.orig); err != nil {
			return fmt.Errorf("rollback write: %w", err)
		}
	}
	if err := trunc.Truncate(j.origSize); err != nil {
		return fmt.Errorf("rollback truncate: %w", err)
	}
	if err := syncer.Sync(); err != nil {
		return fmt.Errorf("rollback sync: %w", err)
	}
	return nil
}

func appendUint64(buf []byte, v uint64) []byte {
	var b [8]byte
	binary.BigEndian.PutUint64(b[:], v)
	return append(buf, b[:]...)
}

func appendUint32(buf []byte, v uint32) []byte {
	var b [4]byte
	binary.BigEndian.PutUint32(b[:], v)
	return append(buf, b[:]...)
}
