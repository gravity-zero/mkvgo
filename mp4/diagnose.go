package mp4

import (
	"context"
	"encoding/binary"
	"fmt"
	"io"
	"maps"
	"math"
	"slices"
	"strings"

	"github.com/gravity-zero/mkvgo/internal/oneopt"
	"github.com/gravity-zero/mkvgo/internal/shown"
	"github.com/gravity-zero/mkvgo/mkv"
)

// diagnose.go - Diagnose for MP4/MOV: the same one-call triage the Matroska
// side offers (ops.Diagnose), returning the same mkv.Diagnosis shape so one
// scan loop covers a mixed library. MP4 needs no index triage (the sample
// table IS the index, mandatory and inline) and no tolerant walk: everything
// a triage needs is head-only - the top-level box layout tells truncation
// and trailing junk apart, and each track's edit list carries its
// presentation delay, the exact value `retime` cancels.

// diagnoseDelayThresholdNs mirrors the Matroska triage's threshold: an audio
// track presenting this late (or later) becomes a finding; the raw values
// are always in the report for callers with their own threshold.
const diagnoseDelayThresholdNs = 100_000_000 // 100ms

// Diagnose classifies an MP4/MOV in one call and names the remedy for every
// finding, head-only. Finding kinds: "truncated" (a declared box overruns
// the real end of file - an incomplete download; present X of Y declared
// bytes), "no-moov" (no movie header anywhere - nothing any tool can
// rebuild), "trailing-junk" (bytes after the last well-formed box), and
// "audio-delay" (per track, from the edit list, with the exact retime
// invocation). AudioDelaysNs reports every audio track's presentation delay
// relative to the video, fragmented sources excepted (fragment timelines do
// not honour edit lists consistently, so no delay is derived or judged).
func Diagnose(ctx context.Context, path string, opts ...Options) (*mkv.Diagnosis, error) {
	if err := oneopt.Check(opts); err != nil {
		return nil, err
	}
	o := optionsFrom(opts)
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	f, err := o.FS.DoOpen(path)
	if err != nil {
		return nil, errf("diagnose: %w", err)
	}
	defer f.Close()

	d := &mkv.Diagnosis{AudioDelaysNs: map[uint64]int64{}}
	lay := diagnoseScanBoxes(f, d)

	if lay.moovOff < 0 {
		d.Findings = append(d.Findings, mkv.Finding{
			Kind:   mkv.FindingNoMoov,
			Detail: "no moov box found: the movie header (and with it the sample table) is missing",
			Remedy: "re-download the source (no tool can rebuild a missing sample table)",
		})
		d.Healthy = false
		return d, nil
	}

	moovRaw, err := readRange(f, lay.moovOff+lay.moovHdr, lay.moovSize-lay.moovHdr)
	if err != nil {
		return nil, errf("diagnose: read moov: %w", err)
	}
	if err := diagnoseTracks(moovRaw, d); err != nil {
		return nil, errf("diagnose: %s: %w", shown.Path(path), err)
	}
	diagnoseSampleTables(f, lay.fileSize, moovRaw, d)
	d.Healthy = len(d.Findings) == 0
	return d, nil
}

// DeclaredSize walks the top-level boxes of the MP4/MOV at path, head-only (one header read per box), and returns
// the file's size and where its boxes declare it ends: past the size for a file cut short,
// the size itself for a whole file. Trailing junk, and a last box that runs to the end of the file, declare no more
// than the size. Every top-level box is walked, a fragmented file's included: the rule Diagnose applies.
func DeclaredSize(ctx context.Context, path string, opts ...Options) (size, declared int64, err error) {
	if err := oneopt.Check(opts); err != nil {
		return 0, 0, err
	}
	o := optionsFrom(opts)
	if err := ctx.Err(); err != nil {
		return 0, 0, err
	}
	f, err := o.FS.DoOpen(path)
	if err != nil {
		return 0, 0, err
	}
	defer f.Close()
	return DeclaredSizeOf(ctx, f)
}

// DeclaredSizeOf is DeclaredSize over an open source, from its start: a Blob, a buffer, a ranged reader.
func DeclaredSizeOf(ctx context.Context, r io.ReadSeeker) (size, declared int64, err error) {
	if err := ctx.Err(); err != nil {
		return 0, 0, err
	}
	var d mkv.Diagnosis
	diagnoseScanBoxes(r, &d)
	return d.FileSize, d.DeclaredSize, nil
}

// diagnoseSampleTables reads every track's sample table as a remux does and reports one it cannot hold, or whose
// samples lie outside every mdat box - a chunk at offset 0 reads the ftyp as media.
func diagnoseSampleTables(f mkv.ReadSeekCloser, size int64, moovRaw []byte, d *mkv.Diagnosis) {
	const remedy = "re-download the source: no mkvgo command rebuilds a sample table"
	mv, err := parseMoov(moovRaw, size, sampleFull)
	if err != nil {
		d.Findings = append(d.Findings, mkv.Finding{Kind: mkv.FindingSampleTable, Detail: err.Error(), Remedy: remedy})
		return
	}
	mdats, err := mdatRanges(f, size)
	if err != nil {
		mdats = nil // the box walk already reported the layout; check the tables alone
	}
	for i, tr := range mv.tracks {
		num := uint64(i + 1) // the probe's track number, the one every command takes
		if strings.HasPrefix(tr.unsupported, "sample table: ") {
			d.Findings = append(d.Findings, mkv.Finding{Kind: mkv.FindingSampleTable, Track: num,
				Detail: fmt.Sprintf("track %d: %s", num, strings.TrimPrefix(tr.unsupported, "sample table: ")), Remedy: remedy})
			continue
		}
		if mdats == nil {
			continue
		}
		for k, smp := range tr.samples {
			if !inMdat(mdats, smp.offset, int64(smp.size)) {
				d.Findings = append(d.Findings, mkv.Finding{Kind: mkv.FindingSampleTable, Track: num,
					Detail: fmt.Sprintf("track %d: sample %d (%d bytes at offset %d) lies outside every mdat box", num, k+1, smp.size, smp.offset), Remedy: remedy})
				break
			}
		}
	}
}

// diagnoseScanBoxes walks the top-level boxes tolerantly: instead of failing
// on a malformed layout it records the finding (truncated / trailing junk)
// and still reports the moov when one is reachable.
func diagnoseScanBoxes(f io.ReadSeeker, d *mkv.Diagnosis) *topLayout {
	lay := &topLayout{moovOff: -1}
	size, err := f.Seek(0, io.SeekEnd)
	if err != nil {
		return lay
	}
	lay.fileSize = size
	d.FileSize = size
	var off int64
	hdr := make([]byte, 16)
	for off+8 <= size {
		if _, err := f.Seek(off, io.SeekStart); err != nil {
			return lay
		}
		if _, err := io.ReadFull(f, hdr[:8]); err != nil {
			return lay
		}
		boxSize := int64(binary.BigEndian.Uint32(hdr[:4]))
		typ := string(hdr[4:8])
		hdrLen := int64(8)
		switch boxSize {
		case 1:
			if _, err := io.ReadFull(f, hdr[8:16]); err != nil {
				return lay
			}
			boxSize = int64(binary.BigEndian.Uint64(hdr[8:16]))
			hdrLen = 16
		case 0:
			boxSize = size - off
		}
		if boxSize < hdrLen || !plausibleBoxType(typ) {
			d.Findings = append(d.Findings, mkv.Finding{
				Kind:   mkv.FindingTrailingJunk,
				Scope:  mkv.ScopeTail,
				Detail: fmt.Sprintf("%d byte(s) at offset %d are not a well-formed box", size-off, off),
				Remedy: "remux the file (a rewrite drops them)",
			})
			return lay
		}
		if off+boxSize > size {
			d.DeclaredSize, d.MissingTailBytes = off+boxSize, off+boxSize-size
			d.Findings = append(d.Findings, mkv.Finding{
				Kind:  mkv.FindingTruncated,
				Scope: mkv.ScopeTail,
				Detail: fmt.Sprintf("box %q at offset %d declares %d bytes but only %d remain: the source ends early",
					typ, off, boxSize, size-off),
				Remedy: "re-download the source (the missing tail is not recoverable by any tool)",
			})
			return lay
		}
		if typ == "moov" {
			lay.moovOff, lay.moovSize, lay.moovHdr = off, boxSize, hdrLen
		}
		off += boxSize
	}
	d.DeclaredSize = off
	if off < size {
		d.Findings = append(d.Findings, mkv.Finding{
			Kind:   mkv.FindingTrailingJunk,
			Scope:  mkv.ScopeTail,
			Detail: fmt.Sprintf("%d byte(s) beyond the last box", size-off),
			Remedy: "remux the file (a rewrite drops them)",
		})
	}
	return lay
}

// plausibleBoxType accepts a fourcc of printable bytes - the cheap test that
// separates a real box header from spliced garbage.
func plausibleBoxType(typ string) bool {
	for i := 0; i < len(typ); i++ {
		if typ[i] < 0x20 || typ[i] > 0x7E {
			return false
		}
	}
	return true
}

// diagnoseTracks turns the audio delays of the edit lists (audioDelaysFromMoov) into the report's values and, beyond
// the threshold, into findings.
func diagnoseTracks(moovPayload []byte, d *mkv.Diagnosis) error {
	delays, err := audioDelaysFromMoov(moovPayload)
	if err != nil {
		return err
	}
	for _, num := range slices.Sorted(maps.Keys(delays)) {
		delay := delays[num]
		d.AudioDelaysNs[num] = delay
		if delay >= diagnoseDelayThresholdNs {
			d.Findings = append(d.Findings, mkv.Finding{
				Kind:    mkv.FindingAudioDelay,
				Detail:  fmt.Sprintf("audio track %d is presented %dms after the video (edit list)", num, delay/1_000_000),
				Remedy:  fmt.Sprintf("mkvgo retime --shift %d=-%d", num, delay/1_000_000),
				Track:   num,
				DelayNs: delay,
			})
		}
	}
	return nil
}

// trackLead is how late a track's presentation starts on the movie timeline: the leading empty edits of its edit
// list, by the track number the probe and retime use.
type trackLead struct {
	num     uint64
	handler string
	ns      int64
}

// trackLeadsFromMoov reads each track's leading empty edit. fragmented is true, with no track, for a fragmented moov:
// its timelines live in the fragments.
func trackLeadsFromMoov(moovPayload []byte) (tracks []trackLead, fragmented bool, err error) {
	boxes, err := iterBoxes(moovPayload)
	if err != nil {
		return nil, false, err
	}
	if _, fragmented := findMemBox(boxes, "mvex"); fragmented {
		return nil, true, nil
	}
	mvhd, ok := findMemBox(boxes, "mvhd")
	if !ok {
		return nil, false, fmt.Errorf("moov without mvhd")
	}
	movieTS, _ := parseMovieHeader(mvhd.payload)
	if movieTS == 0 {
		return nil, false, fmt.Errorf("mvhd declares no timescale")
	}
	// Tracks are named as the probe and retime number them: a chapter or timecode trak is no track of theirs.
	probeNum := map[int]uint64{}
	if mv, err := parseMoov(moovPayload, math.MaxInt64, sampleNone); err == nil {
		for i, tr := range mv.tracks {
			probeNum[tr.trakIndex] = uint64(i + 1)
		}
	}
	trakIndex := -1
	for _, b := range boxes {
		if b.typ != "trak" {
			continue
		}
		trakIndex++
		num, ok := probeNum[trakIndex]
		if !ok {
			continue
		}
		tb, err := iterBoxes(b.payload)
		if err != nil {
			continue // an unparseable foreign trak is not this triage's business
		}
		entries, err := trakElstEntries(tb)
		if err != nil {
			continue
		}
		var empty int64
		for _, e := range entries {
			if e.mediaTime < 0 {
				empty += e.segDur
			}
		}
		tracks = append(tracks, trackLead{num: num, handler: trakHandler(tb), ns: ticksToNs(empty, movieTS)})
	}
	return tracks, false, nil
}

// audioDelaysFromMoov derives, from each track's edit list, how late every audio track is presented against the
// earliest video, by the track number the probe and retime use. A fragmented moov gives an empty map: its
// timelines live in the fragments.
func audioDelaysFromMoov(moovPayload []byte) (map[uint64]int64, error) {
	delays := map[uint64]int64{}
	tracks, _, err := trackLeadsFromMoov(moovPayload)
	if err != nil {
		return nil, err
	}

	// Anchor on the earliest video presentation (0 without video), exactly
	// like the Matroska probe: the reported value is the A/V misalignment,
	// and its negation is the retime shift that cancels it.
	var videoAnchor int64
	haveVideo := false
	for _, t := range tracks {
		if t.handler == "vide" && (!haveVideo || t.ns < videoAnchor) {
			videoAnchor, haveVideo = t.ns, true
		}
	}
	for _, t := range tracks {
		if t.handler != "soun" {
			continue
		}
		delays[t.num] = t.ns - videoAnchor
	}
	return delays, nil
}

// AudioStartDelays returns, for each audio track (by the track number the probe and retime use), how late its
// presentation starts against the video's, in nanoseconds: the leading empty edit of its edit list less the
// earliest video track's, 0 as the anchor without video. Negated, it is the shift RetimeTracks takes to cancel
// it. Only the moov is read. A fragmented file gives an empty map, its timelines living in the fragments: a
// track absent from the map was not measured, one present at 0 has no delay.
func AudioStartDelays(ctx context.Context, path string, opts ...Options) (map[uint64]int64, error) {
	if err := oneopt.Check(opts); err != nil {
		return nil, err
	}
	moov, err := moovOf(ctx, path, optionsFrom(opts), "audio delays")
	if err != nil {
		return nil, err
	}
	delays, err := audioDelaysFromMoov(moov)
	if err != nil {
		return nil, errf("audio delays: %s: %w", shown.Path(path), err)
	}
	return delays, nil
}

// StartTimeMs returns where the file's presentation starts, in milliseconds: the smallest leading empty edit among
// its video and audio tracks, 0 for a file whose first picture or sound sits at the head of the timeline. Only the
// moov is read. known is false when nothing measures it: a fragmented file, whose timelines live in the fragments,
// or a file with no video or audio track.
func StartTimeMs(ctx context.Context, path string, opts ...Options) (startMs int64, known bool, err error) {
	if err := oneopt.Check(opts); err != nil {
		return 0, false, err
	}
	moov, err := moovOf(ctx, path, optionsFrom(opts), "start time")
	if err != nil {
		return 0, false, err
	}
	tracks, _, err := trackLeadsFromMoov(moov)
	if err != nil {
		return 0, false, errf("start time: %s: %w", shown.Path(path), err)
	}
	for _, t := range tracks {
		if t.handler != "vide" && t.handler != "soun" {
			continue
		}
		if ms := t.ns / 1_000_000; !known || ms < startMs {
			startMs, known = ms, true
		}
	}
	return startMs, known, nil
}

// moovOf reads the moov of path; what names the operation in the error.
func moovOf(ctx context.Context, path string, o Options, what string) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	f, err := o.FS.DoOpen(path)
	if err != nil {
		return nil, errf("%s: %w", what, err)
	}
	defer f.Close()
	size, err := f.Seek(0, io.SeekEnd)
	if err != nil {
		return nil, errf("%s: %w", what, err)
	}
	moov, err := readMoov(f, size)
	if err != nil {
		return nil, errf("%s: %s: %w", what, shown.Path(path), err)
	}
	return moov, nil
}

// trakHandler returns the trak's mdia/hdlr handler fourcc ("vide", "soun",
// "text"...), or "" when unreadable.
func trakHandler(trakBoxes []memBox) string {
	mdia, ok := findMemBox(trakBoxes, "mdia")
	if !ok {
		return ""
	}
	mb, err := iterBoxes(mdia.payload)
	if err != nil {
		return ""
	}
	hdlr, ok := findMemBox(mb, "hdlr")
	if !ok || len(hdlr.payload) < 12 {
		return ""
	}
	return string(hdlr.payload[8:12])
}
