package mp4

import (
	"fmt"
	"io"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/gravity-zero/mkvgo/mkv"
)

// moov.go - assembles the movie box (moov) and its sub-tree from the sample
// tables collected during the mdat pass. All timing is in the movie timescale
// (milliseconds), which is lossless for the default Matroska TimecodeScale of
// 1 ms; finer Matroska scales are rounded by the block reader before reaching
// this layer.

const movieTimescale = 1000

// buildFtyp builds the file type box. major_brand isom keeps the file broadly
// compatible; brands lists the codec-specific brands to advertise.
func buildFtyp(brands []string) []byte {
	compatible := dedupeBrands(append([]string{"isom", "iso2"}, append(brands, "mp41")...))
	return boxf("ftyp", func(w *bw) {
		w.fourcc("isom")
		w.u32(512) // minor_version
		for _, b := range compatible {
			w.fourcc(b)
		}
	})
}

func dedupeBrands(in []string) []string {
	seen := make(map[string]bool, len(in))
	out := in[:0]
	for _, b := range in {
		if b == "" || seen[b] {
			continue
		}
		seen[b] = true
		out = append(out, b)
	}
	return out
}

// buildMoov assembles the complete moov box. Tracks with no samples are skipped.
// mdatBase is the absolute file offset of the mdat payload (added to the stored
// relative chunk offsets); co64 selects 64-bit chunk offsets.
func buildMoov(tracks []*outTrack, mdatBase int64, co64 bool, meta movieMeta) []byte {
	var (
		traks    [][]byte
		movieDur uint32
		maxID    uint32
	)
	for _, t := range tracks {
		if len(t.samples.samples) == 0 || t.isChapter {
			continue
		}
		trak, dur := buildTrak(t, mdatBase, co64)
		traks = append(traks, trak)
		if dur > movieDur {
			movieDur = dur
		}
		if t.mp4ID > maxID {
			maxID = t.mp4ID
		}
	}
	// The chapters end with the media: neither list runs past it, nor makes the movie last longer.
	for _, t := range tracks {
		if len(t.samples.samples) == 0 || !t.isChapter {
			continue
		}
		trak, _ := buildTrak(chapterTrackWithin(t, int64(movieDur)), mdatBase, co64)
		traks = append(traks, trak)
		maxID = max(maxID, t.mp4ID)
	}
	children := make([][]byte, 0, len(traks)+2)
	children = append(children, buildMvhd(movieDur, maxID+1))
	children = append(children, traks...)
	// One moov-level udta carrying the movie title (iTunes meta/ilst, what mainstream muxers
	// write and probers read as the format "title") and the chapter list.
	var udtaKids [][]byte
	if mb := buildMovieMeta(meta.title, meta.tags, meta.cover, meta.hashes); mb != nil {
		udtaKids = append(udtaKids, mb)
	}
	if chpl := buildChplBox(closeChapters(flattenChapters(meta.chapters), int64(movieDur))); chpl != nil {
		udtaKids = append(udtaKids, chpl)
	}
	if len(udtaKids) > 0 {
		children = append(children, container("udta", udtaKids...))
	}
	return container("moov", children...)
}

// mp4MetaAtoms maps mkvgo/Matroska global tag names to the iTunes ilst atom that
// carries them in MP4 - the inverse of parse.go's metaAtomNames. TITLE is omitted:
// the movie title is written as ©nam from Info.Title (see buildMovieMeta).
var mp4MetaAtoms = map[string]string{
	"ARTIST":        "\xa9ART",
	"ALBUM":         "\xa9alb",
	"DATE_RELEASED": "\xa9day",
	"GENRE":         "\xa9gen",
	"COMMENT":       "\xa9cmt",
	"ENCODER":       "\xa9too",
	"COMPOSER":      "\xa9wrt",
	"DESCRIPTION":   "desc",
}

// The iTunes TV atoms: a show's title, a season's number and an episode's number. Matroska names none of them: it
// states the show's title as the TITLE of a tag at level 70, the season as the PART_NUMBER of one at level 60 and
// the episode as the PART_NUMBER of one at level 50, the level a tag has when it gives none. Past globalTags and
// parseMP4Tags a file-level simple tag bound for one of these atoms is named after it.
const (
	atomShow    = "tvsh"
	atomSeason  = "tvsn"
	atomEpisode = "tves"
)

// movieTagKey names where an MP4 stores the simple tag name of a file-level tag at level: a TV atom, the name itself
// for TITLE and the names of mp4MetaAtoms, "" when an MP4 stores it nowhere.
func movieTagKey(level uint64, name string) string {
	switch {
	case level == 70 && name == "TITLE":
		return atomShow
	case level == 60 && name == "PART_NUMBER":
		return atomSeason
	case (level == 0 || level == 50) && name == "PART_NUMBER":
		return atomEpisode
	case name == "TITLE" || mp4MetaAtoms[name] != "":
		return name
	}
	return ""
}

// seriesNumber reads the season or episode number an MP4 stores as a 4-byte integer.
func seriesNumber(value string) (uint32, bool) {
	n, err := strconv.ParseUint(strings.TrimSpace(value), 10, 32)
	return uint32(n), err == nil
}

// movieTags is the tags of an MP4 as Matroska states them: the file's own, then the show's title at level 70 and the
// season's number at level 60; the episode's number is one of the file's own.
func movieTags(tags []mkv.SimpleTag) []mkv.Tag {
	var file, show, season []mkv.SimpleTag
	for _, st := range tags {
		switch st.Name {
		case atomShow:
			show = append(show, mkv.SimpleTag{Name: "TITLE", Value: st.Value})
		case atomSeason:
			season = append(season, mkv.SimpleTag{Name: "PART_NUMBER", Value: st.Value})
		case atomEpisode:
			file = append(file, mkv.SimpleTag{Name: "PART_NUMBER", Value: st.Value})
		default:
			file = append(file, st)
		}
	}
	var out []mkv.Tag
	if len(file) > 0 {
		out = append(out, mkv.Tag{SimpleTags: file})
	}
	if len(show) > 0 {
		out = append(out, mkv.Tag{TargetTypeValue: 70, TargetType: "COLLECTION", SimpleTags: show})
	}
	if len(season) > 0 {
		out = append(out, mkv.Tag{TargetTypeValue: 60, TargetType: "SEASON", SimpleTags: season})
	}
	return out
}

// coverArt is an image attachment carried as the iTunes covr ilst atom.
type coverArt struct {
	data []byte
	png  bool // selects the data box's well-known type: 14 (PNG) vs 13 (JPEG)
}

// maxCoverArtBytes bounds the one attachment payload the remux and the
// packagers load: a cover is a picture of a few hundred KB, and an "image"
// attachment past this size is not one - it is skipped rather than held.
const maxCoverArtBytes = 32 << 20

// loadCoverArt is the source attachment to carry as MP4 cover art
// (pickCoverAttachment), nil when there is none. Over attachments read with
// reader.WithoutAttachmentData, the selection needs no payload (MIME type,
// name and size are in the list), and only the chosen picture is then read
// from the source - a font set never enters memory. An attachment whose
// payload was already loaded is used as is.
func loadCoverArt(fs *mkv.FS, atts []mkv.Attachment) (*coverArt, error) {
	a := pickCoverAttachment(atts)
	if a == nil {
		return nil, nil
	}
	png := a.MIMEType == "image/png"
	if len(a.Data) > 0 {
		return &coverArt{data: a.Data, png: png}, nil
	}
	f, err := fs.DoOpen(a.DataPath)
	if err != nil {
		return nil, errf("cover art %q: %w", a.Name, err)
	}
	defer f.Close()
	if _, err := f.Seek(a.DataOffset, io.SeekStart); err != nil {
		return nil, errf("cover art %q: %w", a.Name, err)
	}
	data, err := readExact(f, a.Size)
	if err != nil {
		return nil, errf("cover art %q: %w", a.Name, err)
	}
	return &coverArt{data: data, png: png}, nil
}

// pickCoverAttachment selects the attachment to carry as cover art: the first
// JPEG/PNG image, preferring one whose name starts with "cover". The payload
// may be loaded (Data) or still on disk (Size + DataPath); an empty or
// oversized one is never a cover.
func pickCoverAttachment(atts []mkv.Attachment) *mkv.Attachment {
	var found *mkv.Attachment
	for i := range atts {
		a := &atts[i]
		if a.MIMEType != "image/jpeg" && a.MIMEType != "image/png" {
			continue
		}
		size := int64(len(a.Data))
		if size == 0 && a.DataPath != "" {
			size = a.Size
		}
		if size <= 0 || size > maxCoverArtBytes {
			continue
		}
		if strings.HasPrefix(strings.ToLower(a.Name), "cover") {
			return a
		}
		if found == nil {
			found = a
		}
	}
	return found
}

// coverAtom is the covr ilst atom holding cover's picture, its data box typed 13 (JPEG) or 14 (PNG).
func coverAtom(cover *coverArt) []byte {
	typ := uint32(13)
	if cover.png {
		typ = 14
	}
	return container("covr", fullBox("data", 0, typ, func(w *bw) {
		w.u32(0) // locale
		w.bytes(cover.data)
	}))
}

// buildMovieMeta builds the iTunes-style metadata box carrying the movie title
// (©nam, what probers report as the format "title"), the other global tags as
// ilst atoms (ARTIST→©ART, ALBUM→©alb, …) and the cover art (covr), exactly as
// mainstream muxers write them and as from-mp4 reads them back. Returns nil when there is
// nothing to write.
func buildMovieMeta(title string, tags []mkv.SimpleTag, cover *coverArt, hashes map[uint32]string) []byte {
	type atom struct {
		typ, val string
		num      *uint32 // a season or episode number, stored as an integer
	}
	var atoms []atom
	seen := map[string]bool{}
	add := func(typ, val string, num *uint32) {
		if val == "" || seen[typ] {
			return
		}
		seen[typ] = true
		atoms = append(atoms, atom{typ, val, num})
	}
	add("\xa9nam", title, nil)
	for _, tg := range tags {
		switch a, ok := mp4MetaAtoms[tg.Name]; {
		case ok:
			add(a, tg.Value, nil)
		case tg.Name == atomShow:
			add(atomShow, tg.Value, nil)
		case tg.Name == atomSeason || tg.Name == atomEpisode:
			if n, ok := seriesNumber(tg.Value); ok {
				add(tg.Name, tg.Value, &n)
			}
		}
	}
	if len(atoms) == 0 && cover == nil && len(hashes) == 0 {
		return nil
	}
	ilstChildren := make([][]byte, 0, len(atoms)+1)
	for _, a := range atoms {
		val, num := a.val, a.num
		data := fullBox("data", 0, 1, func(w *bw) { // flags = 1 → UTF-8 text
			w.u32(0) // locale
			w.bytes([]byte(val))
		})
		if num != nil {
			data = fullBox("data", 0, 21, func(w *bw) { // flags = 21 → big-endian integer
				w.u32(0)
				w.u32(*num)
			})
		}
		ilstChildren = append(ilstChildren, container(a.typ, data))
	}
	if cover != nil {
		ilstChildren = append(ilstChildren, coverAtom(cover))
	}
	// Per-track content hashes as freeform atoms, in track order so the moov
	// bytes are deterministic.
	if len(hashes) > 0 {
		ids := make([]uint32, 0, len(hashes))
		for id := range hashes {
			ids = append(ids, id)
		}
		sort.Slice(ids, func(a, b int) bool { return ids[a] < ids[b] })
		for _, id := range ids {
			ilstChildren = append(ilstChildren, freeformAtom(
				fmt.Sprintf("CONTENT_SHA256_%d", id), hashes[id]))
		}
	}
	return ilstMeta(ilstChildren...)
}

// ilstMeta is a movie-level meta box (iTunes mdir handler) holding an ilst of atoms.
func ilstMeta(atoms ...[]byte) []byte {
	ilst := container("ilst", atoms...)
	hdlr := fullBox("hdlr", 0, 0, func(w *bw) {
		w.u32(0)         // pre_defined
		w.fourcc("mdir") // handler_type: metadata
		w.fourcc("appl") // reserved (Apple)
		w.zeros(8)
		w.u8(0) // null name
	})
	return fullBox("meta", 0, 0, func(w *bw) {
		w.bytes(hdlr)
		w.bytes(ilst)
	})
}

// freeformAtom builds an iTunes freeform ilst atom ("----" with mean/name/data),
// the extension point for tags outside the fixed iTunes vocabulary.
func freeformAtom(name, value string) []byte {
	mean := fullBox("mean", 0, 0, func(w *bw) { w.bytes([]byte("org.mkvgo")) })
	nm := fullBox("name", 0, 0, func(w *bw) { w.bytes([]byte(name)) })
	data := fullBox("data", 0, 1, func(w *bw) { // type 1 = UTF-8 text
		w.u32(0) // locale
		w.bytes([]byte(value))
	})
	return container("----", mean, nm, data)
}

// buildTrackName builds the QuickTime udta/name box carrying a track's name (the
// Matroska TrackEntry Name) - the form mainstream muxers write for a per-track title. The box
// payload is the raw UTF-8 string. Returns nil for an empty name.
func buildTrackName(name string) []byte {
	if name == "" {
		return nil
	}
	return boxf("name", func(w *bw) { w.bytes([]byte(name)) })
}

func buildMvhd(durationMs, nextTrackID uint32) []byte {
	return fullBox("mvhd", 0, 0, func(w *bw) {
		w.u32(0) // creation_time
		w.u32(0) // modification_time
		w.u32(movieTimescale)
		w.u32(durationMs)
		w.u32(0x00010000) // rate 1.0
		w.u16(0x0100)     // volume 1.0
		w.u16(0)          // reserved
		w.zeros(8)        // reserved
		w.matrix(unityMatrix)
		w.zeros(24) // pre_defined
		w.u32(nextTrackID)
	})
}

// hasContainerPriming reports whether mkvgo should carry a codec's encoder/decoder
// delay across the MP4 <-> MKV round trip via Matroska CodecDelay and an MP4 edit
// list. The criterion is "the delay is container-signalled (not intrinsic to the
// codec config) and mainstream demuxers reproduce it from a sample-exact edit list":
//   - AAC: encoder delay lives only in the MP4 edit list, lost otherwise.
//   - AC-3, E-AC-3: a fixed decoder delay (256 samples) the source trims via the
//     edit list. mainstream demuxers only trim it when the edit list is sample-exact, which is
//     why audio tracks are written on a sample-rate media timescale (mediaTimescale)
//     rather than the millisecond movie timescale.
//   - Opus: Opus-in-ISOBMFF 4.4 makes the edit list (media_time = pre-skip) the
//     trim; dOps PreSkip is informative only. Without it the audio plays late.
//   - Vorbis, MP3: the delay is intrinsic to the bitstream (MP3 encoder delay in the
//     in-band Xing/LAME header) and the decoder applies it regardless of the
//     container; a derived edit list ADDS to that, over-trimming the head - a
//     native-MKV MP3 lost ~20 ms of real audio at the start before this. A raw MP3
//     file is the exception: its reader drops that header, so Mux carries the
//     priming it stated as the edit list (blockMux, PrimingNs).
//   - FLAC/DTS/PCM: no encoder priming.
func hasContainerPriming(codec string) bool {
	switch codec {
	case "aac", "ac3", "eac3", "opus":
		return true
	}
	return false
}

// mediaTimescale returns the mdia/mdhd timescale for a track. Audio tracks use their
// sample rate (as mainstream muxers do), making the sample table and the CodecDelay-derived
// edit list sample-exact - required for a demuxer to trim a codec's priming precisely
// (notably AC-3, whose decoder delay it ignores from a millisecond-quantised edit
// list). Everything else uses the movie timescale.
func mediaTimescale(t *outTrack) uint32 {
	if t.spec.handler == "soun" && t.mkv.SampleRate != nil && *t.mkv.SampleRate > 0 {
		return uint32(*t.mkv.SampleRate)
	}
	return movieTimescale
}

// buildEdts writes a track's edit list. Up to two entries, the way mainstream muxers write
// them: an optional leading empty edit (media_time -1) carrying a presentation
// offset - the A/V sync gap, since the sample table is rebased to 0 - followed by
// the media edit, whose media_time re-signals an audio track's gapless priming
// (Matroska CodecDelay) as the MP4 encoder delay so a decoder discards it.
//
// ctsShiftTS (media timescale) is the composition shift a fragmented track had to
// add to keep its offsets non-negative (compositionShiftTS): trimming it back out
// here is what puts the first frame back at the presentation time the source gave
// it. Zero on the progressive path, whose sample table needs no such shift.
func buildEdts(codecDelayNs, offsetMovieMs, ctsShiftTS int64, durMovieMs, mts uint32) []byte {
	// media_time is in the media timescale (mts == sample rate for audio), so the
	// trim is sample-exact; segment_duration is in the movie timescale (ms). Round to
	// nearest so an N-sample priming comes back as exactly N samples, not N-1.
	mediaTime := (codecDelayNs*int64(mts)+500_000_000)/1_000_000_000 + ctsShiftTS
	shiftMovieMs := ctsShiftTS * int64(movieTimescale) / int64(mts)
	segDur := int64(durMovieMs) - codecDelayNs/1_000_000 - shiftMovieMs
	if segDur < 0 {
		segDur = 0
	}
	type entry struct {
		segDur    uint32
		mediaTime int32
	}
	var entries []entry
	if offsetMovieMs > 0 {
		entries = append(entries, entry{uint32(offsetMovieMs), -1}) // empty edit: the offset
	}
	entries = append(entries, entry{uint32(segDur), int32(mediaTime)}) // media edit
	elst := fullBox("elst", 0, 0, func(w *bw) {
		w.u32(uint32(len(entries)))
		for _, e := range entries {
			w.u32(e.segDur)    // segment_duration (movie timescale)
			w.i32(e.mediaTime) // media_time (-1 = empty; else media timescale)
			w.u16(1)           // media_rate integer (1.0)
			w.u16(0)           // media_rate fraction
		}
	})
	return container("edts", elst)
}

func buildTrak(t *outTrack, mdatBase int64, co64 bool) ([]byte, uint32) {
	// Audio tracks use their sample rate as the media timescale so the sample table
	// and the CodecDelay-derived edit list are sample-exact (see mediaTimescale);
	// text/video stay on the movie timescale. tim.total is then in the media
	// timescale, while tkhd/mvhd and the edit list's segment_duration need the movie
	// timescale (ms) - durMovie.
	mts := mediaTimescale(t)
	var tim timing
	if t.spec.text || t.isChapter {
		mts = movieTimescale
		tim = textTiming(t.samples.samples)
	} else if t.spec.pcm {
		tim = pcmTiming(t.samples.samples, pcmFrameBytes(&t.mkv))
	} else if t.ownTimed() {
		tim = t.ownTiming(t.samples.samples, mts)
	} else {
		grid := audioGridTS(t, mts)
		if grid == 0 {
			grid = laceGridTS(t, len(t.samples.samples), func(i int) int64 { return t.samples.samples[i].blockPts }, mts)
			grid = settleStride(grid, nil, t, mts, 0, 0, 0)
		}
		if grid == 0 && t.spec.fixedFrames && t.frameSamples > 0 && t.mkv.SampleRate != nil {
			grid = int64(float64(t.frameSamples)*float64(mts)/(*t.mkv.SampleRate) + 0.5) // the frame its header states
		}
		if grid == 0 && lateLace(len(t.samples.samples), func(i int) int64 { return t.samples.samples[i].blockPts }) {
			grid = gridSpread
		}
		if t.spec.fixedFrames && grid > 0 {
			tim = fixedFrameTiming(t.samples.samples, mts, grid)
		} else {
			tim = reconstructTiming(t.samples.samples, t.frameDurMs, mts, grid)
			if n := len(tim.durations); n > 0 {
				short := shortTail(grid, t.samples.samples[n-1].own)
				tim.durations[n-1], tim.total = max(tim.durations[n-1]-short, 1), tim.total-short
			}
		}
	}
	if t.cadence != nil && t.spec.video {
		if exact, ok := t.cadence.timing(t.samples.samples); ok {
			tim, mts = exact, t.cadence.timescale
		}
	}
	durMedia := uint32(tim.total)
	durMovie := durMedia
	if mts != movieTimescale {
		durMovie = uint32(tim.total * int64(movieTimescale) / int64(mts))
	}
	// Presentation offset: the smallest sample PTS is where the track starts on the
	// movie timeline (the A/V sync gap mainstream muxers write as an empty edit). The sample
	// table is rebased to 0, so without re-emitting this the offset is lost and the
	// tracks desync. The track's presentation span is the offset plus its media.
	var offsetMs int64
	if n := len(t.samples.samples); n > 0 {
		offsetMs = t.samples.samples[0].pts
		for _, s := range t.samples.samples {
			if s.pts < offsetMs {
				offsetMs = s.pts
			}
		}
	}
	presentDur := durMovie + uint32(offsetMs)

	var mediaHeader []byte
	switch {
	case t.isChapter:
		mediaHeader = buildGmhd()
	case t.spec.video:
		mediaHeader = vmhd()
	case t.spec.text:
		mediaHeader = nmhd()
	default:
		mediaHeader = smhd()
	}
	minf := container("minf", mediaHeader, buildDinf(), buildStbl(t, tim, mdatBase, co64))
	mdiaChildren := [][]byte{buildMdhd(durMedia, mts, mdhdLanguage(t.mkv))}
	// An elng box carries the BCP-47 language tag (mdhd holds only the legacy
	// ISO 639-2 code), so a full language round-trips through the remux.
	if t.mkv.LanguageBCP47 != "" {
		mdiaChildren = append(mdiaChildren, buildElng(t.mkv.LanguageBCP47))
	}
	// The hdlr name is the human-readable track description QuickTime and probers surface
	// (the conventional handler_name); carry the Matroska track Name there so it is visible,
	// falling back to the generic handler name.
	hName := handlerName(t.spec.handler)
	if t.mkv.Name != "" {
		hName = t.mkv.Name
	}
	mdiaChildren = append(mdiaChildren, buildHdlr(t.spec.handler, hName), minf)
	mdia := container("mdia", mdiaChildren...)

	trakChildren := [][]byte{buildTkhd(t, presentDur, alternateGroup(t.spec.handler, t.isChapter))}
	if t.chapterRefID > 0 {
		trakChildren = append(trakChildren, buildTrefChap(t.chapterRefID))
	}
	// One track-level udta: the track name (QuickTime name box, the way mainstream muxers write
	// a per-track title) and - MP4 having no native forced flag - the forced marker as
	// a kind box with the DASH role scheme, the way mainstream muxers record it.
	var trakUdta [][]byte
	if nm := buildTrackName(t.mkv.Name); nm != nil {
		trakUdta = append(trakUdta, nm)
	}
	if t.mkv.IsForced {
		trakUdta = append(trakUdta, buildKind(dashRoleScheme, "forced-subtitle"))
	}
	if len(trakUdta) > 0 {
		trakChildren = append(trakChildren, container("udta", trakUdta...))
	}
	// Emit an edit list for a presentation offset (A/V sync) and/or to re-signal the
	// gapless priming (CodecDelay) so a decoder discards it across the round trip.
	// Priming is limited to codecs the CodecDelay path reproduces (hasContainerPriming).
	codecDelay := int64(0)
	if wantsEditList(t.mkv.Codec, t.mp3Delay) {
		codecDelay = t.mkv.CodecDelay
	}
	if offsetMs > 0 || codecDelay > 0 {
		trakChildren = append(trakChildren, buildEdts(codecDelay, offsetMs, 0, durMovie, mts))
	}
	trakChildren = append(trakChildren, mdia)
	return container("trak", trakChildren...), presentDur
}

// buildElng builds an Extended Language Tag box (ISO/IEC 14496-12) carrying a
// null-terminated BCP-47 language tag.
func buildElng(bcp47 string) []byte {
	return fullBox("elng", 0, 0, func(w *bw) {
		w.bytes([]byte(bcp47))
		w.u8(0)
	})
}

// buildKind builds a kind box: a fullbox with a null-terminated schemeURI followed
// by a null-terminated value.
func buildKind(scheme, value string) []byte {
	return fullBox("kind", 0, 0, func(w *bw) {
		w.bytes([]byte(scheme))
		w.u8(0)
		w.bytes([]byte(value))
		w.u8(0)
	})
}

func buildTkhd(t *outTrack, durationMs uint32, group uint16) []byte {
	// in_movie | in_preview, plus track_enabled when the track is the default  -
	// probers map track_enabled back to the "default" disposition.
	flags := uint32(0x000006)
	if t.mkv.IsDefault {
		flags |= 0x000001
	}
	var volume uint16
	if t.spec.handler == "soun" {
		volume = 0x0100
	}
	return fullBox("tkhd", 0, flags, func(w *bw) {
		w.u32(0) // creation_time
		w.u32(0) // modification_time
		w.u32(t.mp4ID)
		w.u32(0) // reserved
		w.u32(durationMs)
		w.zeros(8)   // reserved
		w.u16(0)     // layer
		w.u16(group) // alternate_group
		w.u16(volume)
		w.u16(0) // reserved
		w.matrix(orientationMatrix(t.mkv.Rotation, t.mkv.HFlip))
		if t.spec.video {
			w.u32(fixed16_16(derefU32(t.mkv.Width)))
			w.u32(fixed16_16(derefU32(t.mkv.Height)))
		} else {
			w.u32(0)
			w.u32(0)
		}
	})
}

// alternateGroup is a track's tkhd alternate_group, by type as the mainstream muxer sets it (measured): audio 1,
// subtitles 3, video and everything else 0. Players offer the tracks of one group as alternatives, so a second
// language left in group 0 was hidden by Apple players. A chapter track is in no group, or players offer it as a
// subtitle.
func alternateGroup(handler string, chapter bool) uint16 {
	switch {
	case chapter:
		return 0
	case handler == "soun":
		return 1
	case handler == "text", handler == "sbtl", handler == "subt":
		return 3
	}
	return 0
}

func buildMdhd(duration, timescale uint32, lang string) []byte {
	return fullBox("mdhd", 0, 0, func(w *bw) {
		w.u32(0) // creation_time
		w.u32(0) // modification_time
		w.u32(timescale)
		w.u32(duration)
		w.u16(packLanguage(lang))
		w.u16(0) // pre_defined
	})
}

func buildHdlr(handlerType, name string) []byte {
	return fullBox("hdlr", 0, 0, func(w *bw) {
		w.u32(0) // pre_defined
		w.fourcc(handlerType)
		w.zeros(12) // reserved
		w.bytes([]byte(name))
		w.u8(0) // null terminator
	})
}

func buildDinf() []byte {
	url := fullBox("url ", 0, 0x000001, func(w *bw) {}) // self-contained, no location
	dref := fullBox("dref", 0, 0, func(w *bw) {
		w.u32(1) // entry_count
		w.bytes(url)
	})
	return container("dinf", dref)
}

func vmhd() []byte {
	return fullBox("vmhd", 0, 0x000001, func(w *bw) {
		w.u16(0)   // graphicsmode
		w.zeros(6) // opcolor[3]
	})
}

func smhd() []byte {
	return fullBox("smhd", 0, 0, func(w *bw) {
		w.u16(0) // balance
		w.u16(0) // reserved
	})
}

// nmhd is the Null Media Header, used by timed-text (tx3g) tracks.
func nmhd() []byte {
	return fullBox("nmhd", 0, 0, func(w *bw) {})
}

func buildStbl(t *outTrack, tim timing, mdatBase int64, co64 bool) []byte {
	stsd := fullBox("stsd", 0, 0, func(w *bw) {
		w.u32(1) // entry_count
		w.bytes(t.sampleEntry)
	})
	children := [][]byte{stsd, buildSTTS(tim.durations)}
	if stss := buildSTSS(t.samples.samples); stss != nil {
		children = append(children, stss)
	}
	if ctts := buildCTTS(tim); ctts != nil {
		children = append(children, ctts)
	}
	if t.spec.pcm {
		// A QuickTime PCM entry is read one sample a frame: the blocks are told as the frames they hold.
		stts, stsc, stsz := pcmFrameTables(t.samples, pcmFrameBytes(&t.mkv))
		return container("stbl", stsd, stts, stsc, stsz, buildChunkOffsets(t.samples.chunks, mdatBase, co64))
	}
	children = append(children,
		buildSTSC(t.samples.chunks),
		buildSTSZ(t.samples.samples),
		buildChunkOffsets(t.samples.chunks, mdatBase, co64),
	)
	return container("stbl", children...)
}

func handlerName(handlerType string) string {
	switch handlerType {
	case "vide":
		return "VideoHandler"
	case "text":
		return "SubtitleHandler"
	default:
		return "SoundHandler"
	}
}

// mdhdLanguage picks the 3-letter ISO-639-2 code for mdhd. Matroska's legacy
// Language element already uses that vocabulary; the BCP-47 element does not, so
// it is not used here (packLanguage falls back to "und" for anything else).
func mdhdLanguage(t mkv.Track) string {
	if len(t.Language) == 3 {
		return t.Language
	}
	return "und"
}

// orientationMatrix is the tkhd display matrix of a clockwise rotation and an optional horizontal mirror, as ffmpeg writes it.
func orientationMatrix(deg int, hflip bool) [9]uint32 {
	if deg%360 == 0 && !hflip {
		return unityMatrix
	}
	a, b, c, d := mkv.OrientationMatrix(deg, hflip)
	fx := func(v float64) uint32 { return uint32(int32(v * 0x10000)) }
	m := unityMatrix
	m[0], m[1], m[3], m[4] = fx(a), fx(b), fx(c), fx(d)
	return m
}

// chapterTrackWithin is the chapter track t ending with the media at endMs (movie timescale, 0 unknown): the chapters
// starting at or past it left out, the first always kept, and the last one held to it.
func chapterTrackWithin(t *outTrack, endMs int64) *outTrack {
	ss := t.samples.samples
	if endMs <= 0 || len(ss) == 0 {
		return t
	}
	n := len(ss)
	for n > 1 && ss[n-1].pts >= endMs {
		n--
	}
	c := *t
	c.samples.samples = slices.Clone(ss[:n])
	if last := &c.samples.samples[n-1]; last.pts < endMs {
		last.dur = endMs - last.pts
	}
	c.samples.chunks = slices.Clone(t.samples.chunks)
	for i, drop := len(c.samples.chunks)-1, len(ss)-n; i >= 0 && drop > 0; i-- {
		k := min(drop, c.samples.chunks[i].count)
		c.samples.chunks[i].count -= k
		drop -= k
	}
	c.samples.chunks = slices.DeleteFunc(c.samples.chunks, func(ch chunk) bool { return ch.count == 0 })
	return &c
}
