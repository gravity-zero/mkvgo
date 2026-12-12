package reader

import (
	"context"
	"io"

	"github.com/gravity-zero/mkvgo/internal/codec/h26x"
	"github.com/gravity-zero/mkvgo/internal/dovi"
	"github.com/gravity-zero/mkvgo/mkv"
)

// ReadOption configures an optional behaviour of ReadMeta / OpenMeta.
type ReadOption func(*readOpts)

type readOpts struct {
	noTailScan       bool // refuse the EOF fallback: the SeekHead alone must resolve (WithoutTailScan)
	wholeHead        bool // walk the head to the first Cluster whatever was asked (WithWholeHead)
	inBandColour     bool
	sampledKeyframes int  // 0 = off; >0 = number of Cluster timestamps to sample
	keyframeIndex    bool // build the COMPLETE keyframe index (sequential pass)
	keyframeWalk     bool // build it even when the file has Cues
	bitrate          bool // follow the SeekHead to Tags for per-track BPS → Track.Bitrate
	cues             bool // keep the raw CuePoints on the metadata path (WithCues)
	tags             bool // keep the Tags element on the metadata path (WithTags)
	attachments      bool // keep the Attachments on the metadata path (WithAttachments)
	lazyAttachments  bool // record where payloads live instead of loading them
	chapters         bool // keep Container.Chapters on the metadata path (WithChapters)
	frameRateReads   bool // let the frame-rate estimate read the block headers it needs (WithFrameRateReads)
	inBandChannels   bool // read the channel count the audio streams state (WithInBandChannels)
	dolbyVisionLayer bool // read what a profile 7 enhancement layer holds (WithDolbyVisionLayer)
	lookedPast       *bool
}

// withLookedPast sets *b when the read judges an element by looking past its end (pastParent, junkAt), as a stream
// cannot: the differential fuzz target leaves such an input out.
func withLookedPast(b *bool) ReadOption {
	return func(o *readOpts) { o.lookedPast = b }
}

// WithInBandChannels reads the channel count each AC-3, E-AC-3 and AAC track's
// stream states - the first frame header of AC-3 and E-AC-3, the
// AudioSpecificConfig of AAC - into Track.StreamChannels, and sets
// Track.ChannelsMismatch when it contradicts the container's Channels. AC-3 and
// E-AC-3 cost one read of their first block; AAC none. Matroska only. The
// count is the first block's: a stream whose configuration changes mid-file (a
// TV capture opening on a stereo advert) can state fewer channels than the
// container, ChannelsMismatch then set, and which one to trust is the caller's
// choice.
func WithInBandChannels() ReadOption {
	return func(o *readOpts) { o.inBandChannels = true }
}

// WithDolbyVisionLayer reads what the enhancement layer of a Dolby Vision profile 7 track holds - nothing the picture
// needs (MEL) or a residual (FEL) - from the RPU of the track's first sample, into
// Track.DolbyVision.EnhancementLayer; it stays "" when that sample has no readable RPU. Only a track the container
// already states as profile 7 is read: the last 8 KiB of its first block, found by a walk of block headers under the
// bounds of WithInBandColourFallback, which shares its own read of that block when both are passed. An RPU further
// than that from the block's end leaves the field ""; any other file costs nothing more. On a remote source
// OpenMetaWithFS opens under mkv.ShareReads, the caller's scope or one of its own: the walk reads again the head
// already fetched, and the 8 KiB come from it or from one request of that size.
func WithDolbyVisionLayer() ReadOption {
	return func(o *readOpts) { o.dolbyVisionLayer = true }
}

// WithFrameRateReads lets the frame-rate estimate of a video track without
// DefaultDuration read the block headers it needs within the first 512 KiB, one
// exact read (io.ReaderAt) of 32 bytes each, when the head read does not already
// hold them. Off by default: the estimate then uses only the bytes already read.
func WithFrameRateReads() ReadOption {
	return func(o *readOpts) { o.frameRateReads = true }
}

// WithoutAttachmentData parses the attachment list but leaves the payloads on
// disk: Data stays nil while Size, DataPath and DataOffset say where each one
// lives. An op that copies attachments rather than inspecting them - Join,
// Split - then runs without a single font byte resident, which is the
// difference between fitting in a small container and not.
func WithoutAttachmentData() ReadOption {
	return func(o *readOpts) { o.lazyAttachments = true }
}

// WithAttachments keeps Container.Attachments populated on the metadata-only
// path (normally left nil), reached through the SeekHead entry - one seek to
// one element, no Cluster scan - or, when no SeekHead indexes them, through the
// same bounded read back from EOF that recovers the Cues. Attachment bodies
// (cover art, fonts) are read whole, so the cost is their size.
func WithAttachments() ReadOption {
	return func(o *readOpts) { o.attachments = true }
}

// WithTags keeps Container.Tags populated on the metadata-only path (normally
// left nil). The Tags element is reached through its SeekHead entry - one seek
// to one element, no Cluster scan - or, when no SeekHead indexes it (which is
// how most files are muxed), through the same bounded read back from EOF that
// recovers the Cues. The read stays head-only either way.
func WithTags() ReadOption {
	return func(o *readOpts) { o.tags = true }
}

// WithChapters keeps Container.Chapters populated on the metadata-only path
// (normally left nil), reached through the SeekHead entry - one seek to one
// element, no Cluster scan - or, when no SeekHead indexes them, through the same
// bounded read back from EOF that recovers the Cues.
func WithChapters() ReadOption {
	return func(o *readOpts) { o.chapters = true }
}

// WithCues keeps Container.Cues populated on the metadata-only path (they are
// normally consumed into Keyframes and dropped). Each CuePoint's ClusterPos is
// relative to Container.SegmentStart - together they let a caller seek straight
// to the cluster holding a given time, which is what cue-driven readers (e.g.
// on-demand HLS segmenting) need.
//
// The Cues are followed through the SeekHead when one indexes them and, when
// none does - no SeekHead at all, or a stale Cues pointer, which is how most
// real files are muxed - recovered with one bounded read back from EOF, the same
// fallback the full reader uses. The read stays head-only either way: no cluster
// walk. A file whose Cues sit further from the end than that window reports
// none.
func WithCues() ReadOption {
	return func(o *readOpts) { o.cues = true }
}

// WithWholeHead makes the metadata path walk the head to the first Cluster even
// once it has what it was asked for, so Container.ResyncedBytes counts every
// byte it had to pass over ahead of the media: the read otherwise stops at the
// last element it needs and says nothing of junk behind it. The elements it
// has no use for are skipped, not read.
func WithWholeHead() ReadOption {
	return func(o *readOpts) { o.wholeHead = true }
}

// WithoutTailScan turns OFF the bounded read back from EOF, so the metadata path
// resolves ONLY what the head gives it: an element the SeekHead points at, or one
// written before the first Cluster. It exists for the caller that must prove that
// property itself rather than merely obtain the data - ReindexInPlace's verifier,
// which refuses a patched index no SeekHead references (ErrIndexNotHeadDiscoverable)
// even though the reader would happily find it at the tail. Everyone else wants the
// fallback: it is what makes the metadata path agree with a full read.
func WithoutTailScan() ReadOption {
	return func(o *readOpts) { o.noTailScan = true }
}

// WithBitrate fills each track's Bitrate from the Matroska "BPS" tag (the per-track
// bitrate mainstream muxers write, which probers show as TAG:BPS - they leave their
// own bit_rate field N/A for Matroska, so this gives more than an external prober) on the
// metadata-only path. The default OpenMeta/ReadMeta stops before Tags, so
// Track.Bitrate is nil for Matroska; this option follows the head SeekHead straight
// to the Tags element (one seek, no Cluster scan) and reads only it - and when no
// SeekHead indexes the Tags, which is how most files are muxed, it recovers them
// from the trailing region with the same bounded read back from EOF that finds the
// Cues. The raw Tags stay nil, exactly the metadata contract; a full Read sets
// Bitrate regardless. No effect on MP4, whose Bitrate comes from btrt/esds and does
// equal the conventional bit_rate.
func WithBitrate() ReadOption {
	return func(o *readOpts) { o.bitrate = true }
}

// WithKeyframeIndex builds a COMPLETE video keyframe index for a Matroska that
// carries no Cues - every keyframe, every keyframe from a structural scan, not a
// sample. AFTER the head parse, and only when no Cues were found, it makes a
// single sequential structural pass over the Segment (cluster by cluster, no
// per-block seek), reading element headers and skipping block payloads by size  -
// no demux, no decode. Use it for the "no external fallback" path; use the
// cheaper WithSampledKeyframes when a coarse index suffices. Files with Cues are
// never scanned (the head-only Cues index is used).
func WithKeyframeIndex() ReadOption {
	return func(o *readOpts) { o.keyframeIndex = true }
}

// WithKeyframeWalk is WithKeyframeIndex on a file with Cues too: Cues may index only some keyframes (one a Cluster,
// say), so the same sequential pass lists every one in their place. It reads the whole Segment; the Cues stay
// Keyframes when the pass finds no video keyframe.
func WithKeyframeWalk() ReadOption {
	return func(o *readOpts) { o.keyframeIndex, o.keyframeWalk = true, true }
}

// defaultKeyframeSamples is the sample count WithSampledKeyframes uses for a
// non-positive n: enough Cluster timestamps for a usable seek index on a
// feature-length file without an unreasonable number of seeks.
const defaultKeyframeSamples = 200

// WithSampledKeyframes enables a bounded, coarse keyframe index for a Matroska
// that carries no Cues (so the head-only keyframe index would be empty). AFTER
// the head parse, and only when no Cues were found, it probes n evenly-spaced
// byte offsets in the Segment body, resyncing to the next Cluster at each and
// reading that Cluster's Timestamp - every Cluster start being a real seek point.
// n ≤ 0 uses defaultKeyframeSamples. The result is coarse-but-valid (one keyframe
// per sampled interval, deduplicated), bounded to about n seeks; it spares the
// caller an external-prober fallback. Files that already carry Cues never sample.
func WithSampledKeyframes(n int) ReadOption {
	if n <= 0 {
		n = defaultKeyframeSamples
	}
	return func(o *readOpts) { o.sampledKeyframes = n }
}

// WithInBandColourFallback enables a bounded in-band fallback. By default a
// read is head-only and never touches a cluster. With this option, AFTER the
// head parse, a video track whose stream description lives only in its first
// sample triggers a read of that sample:
//
//   - HEVC whose colour is absent from BOTH the container and the codec-private
//     SPS - an hvcC that holds no SPS, as streaming-style muxes write when
//     they keep the parameter sets in-band: the SPS is recovered and its colour
//     VUI parsed;
//   - AV1 whose container names no colour and whose av1C holds no sequence
//     header: the first temporal unit's is read;
//   - VP9 whose container names no colour, or with no vpcC in CodecPrivate -
//     how WebM is normally muxed: profile, bit depth, chroma subsampling and
//     colour (Profile, VideoBitDepth, PixelFormat, ColorRange, the colour
//     code points) come from the keyframe's uncompressed header;
//   - an HDR (PQ or HLG) HEVC or AV1 track whose static metadata is incomplete
//     in the container - no MasteringMetadata, or no MaxCLL/MaxFALL - as most
//     HDR10 muxes write it, keeping only the in-band copy (HEVC SEI 137/144, AV1
//     HDR_MDCV/HDR_CLL metadata OBUs): the missing part is filled from the first
//     sample, so Track.HDR - and the mdcv/clli an MP4 or fMP4 init carries - no
//     longer depend on which copy the muxer kept. The container wins per part;
//   - H.264 whose SPS allows field coding (frame_mbs_only_flag 0) and whose
//     container states no FlagInterlaced: within the first maxScanSamples
//     samples, ScanType becomes "interlaced" on proof -
//     a field-coded slice, a frame whose two fields have different picture
//     order counts, a picture timing SEI showing a field alone or stating an
//     interlaced ct_type, or top/bottom pic_struct on an MBAFF stream with no
//     sign of soft telecine. FieldOrder gets the order those state when they
//     all agree. Without proof both stay "".
//
// The cost is paid only for those tracks; files that carry the description in
// the header never read a frame. Each track reads its first sample, or up to
// maxScanSamples for the scan type, whatever the other tracks interleave; it
// gives up after maxInBandBlocks blocks of other tracks in a row, and the whole
// read stops at maxInBandTotalBlocks blocks.
func WithInBandColourFallback() ReadOption {
	return func(o *readOpts) { o.inBandColour = true }
}

// maxInBandBlocks bounds the wait for each track's next sample: a track still
// read gives up after this many blocks of other tracks in a row. The parameter
// sets sit in the first access unit, so this only matters for a late track.
const maxInBandBlocks = 128

// maxInBandTotalBlocks bounds the whole read: each track's own samples are
// bounded (one, or maxScanSamples) and so is each wait between them.
const maxInBandTotalBlocks = (maxScanSamples + 1) * maxInBandBlocks

// inBandScanHead is the head of a sample the HEVC and MPEG-2 scans read, where the SEI and the first picture header
// sit: a block of millions of NALs costs no more than its head. The H.264 scan walks the whole block, bounded.
const inBandScanHead = 16 << 10

// fillColourFromFirstSample is the WithInBandColourFallback worker. For every
// video track whose description is incomplete head-only - colour behind a bare
// hvcC (no in-record SPS), a VP9 profile with no vpcC, HDR10 static metadata the
// container does not carry - it reads that track's first sample and fills what
// the bitstream states. Best-effort: any failure (no such track, unreadable
// cluster, nothing usable in the frame) silently leaves the fields unset,
// exactly as before the option.
func fillColourFromFirstSample(ctx context.Context, r io.ReadSeeker, c *mkv.Container, o readOpts) {
	need := make(map[uint64]*mkv.Track)   // first sample still to read
	layers := make(map[uint64]*mkv.Track) // profile 7 tracks whose first sample is still to read
	type scanning struct {
		t    *mkv.Track
		s    scanner
		left int
	}
	scans := make(map[uint64]*scanning)
	for i := range c.Tracks {
		t := &c.Tracks[i]
		if o.inBandColour && NeedsInBandColour(t) {
			need[t.ID] = t
		}
		if o.inBandColour && needsInBandScan(t) {
			scans[t.ID] = &scanning{t: t, s: newScanner(t), left: maxScanSamples}
		}
		if o.dolbyVisionLayer && dovi.Layered(t) {
			layers[t.ID] = t
		}
	}
	var tails []layerTail
	defer func() { readLayerTails(r, tails) }()
	defer func() {
		for _, sc := range scans {
			sc.s.apply(sc.t)
		}
	}()
	if len(need)+len(scans)+len(layers) == 0 {
		return
	}
	if _, err := r.Seek(0, io.SeekStart); err != nil {
		return
	}
	br, err := NewBlockReader(r, c.Info.TimecodeScale)
	if err != nil {
		return
	}
	var sized []uint64 // a track read for its layer alone gives its first block's place, not its bytes
	for id := range layers {
		_, a := need[id]
		if _, b := scans[id]; !a && !b {
			sized = append(sized, id)
		}
	}
	if len(sized) > 0 {
		br.SetHeaderOnly(true)
		br.SetHeaderOnlyTracks(sized...)
	}
	waits := make(map[uint64]int) // blocks of other tracks since each track's last sample
	for i := 0; i < maxInBandTotalBlocks && len(need)+len(scans)+len(layers) > 0; i++ {
		if ctx.Err() != nil {
			return
		}
		blk, err := br.Next()
		if err != nil {
			return
		}
		if o.inBandColour {
			markHDR10Plus(c, blk)
		}
		for _, id := range activeTracks(need, scans, layers) {
			if id == blk.TrackNumber {
				waits[id] = 0
			} else if waits[id]++; waits[id] >= maxInBandBlocks {
				delete(need, id)
				delete(layers, id)
				if sc, ok := scans[id]; ok {
					sc.s.apply(sc.t)
					delete(scans, id)
				}
			}
		}
		if t, ok := need[blk.TrackNumber]; ok {
			delete(need, blk.TrackNumber) // first sample carries the parameter sets
			stated := *t
			applyInBandHeader(t, blk.Data)
			recordDerived(t, &stated)
		}
		if t, ok := layers[blk.TrackNumber]; ok {
			delete(layers, blk.TrackNumber)
			if blk.Data != nil {
				t.DolbyVision.EnhancementLayer = dovi.Layer(t, blk.Data)
			} else if !blk.Laced {
				tails = append(tails, layerTail{t: t, end: blk.DataOffset + blk.Size, size: blk.Size})
			}
		}
		if sc, ok := scans[blk.TrackNumber]; ok {
			n := min(len(blk.Data), sc.s.head())
			sc.s.feed(blk.Data[:n], n < len(blk.Data))
			if sc.left--; sc.left == 0 || sc.s.done() {
				sc.s.apply(sc.t)
				delete(scans, blk.TrackNumber)
			}
		}
	}
}

// markHDR10Plus sets HDR10Plus on blk's track when its additions hold HDR10+ dynamic metadata (ITU-T T.35).
func markHDR10Plus(c *mkv.Container, blk mkv.Block) {
	for _, a := range blk.Additions {
		if !mkv.IsHDR10Plus(a.Data) {
			continue
		}
		for i := range c.Tracks {
			if c.Tracks[i].ID == blk.TrackNumber && c.Tracks[i].Type == mkv.VideoTrack {
				c.Tracks[i].HDR10Plus = true
			}
		}
	}
}

// layerTail is a profile 7 track's first block, known by where it ends.
type layerTail struct {
	t         *mkv.Track
	end, size int64
}

// readLayerTails reads the last dovi.TailBytes of each block: a block of any size costs that much, and one whose RPU
// sits further from its end leaves the layer unstated. A source that reads at an offset is asked for just that span,
// which a remote one serves from what it already fetched or with one request of that size, its window left alone.
func readLayerTails(r io.ReadSeeker, tails []layerTail) {
	for _, lt := range tails {
		tail := make([]byte, min(lt.size, dovi.TailBytes))
		if readTail(r, tail, lt.end-int64(len(tail))) != nil {
			continue
		}
		lt.t.DolbyVision.EnhancementLayer = dovi.TailLayer(lt.t, tail)
	}
}

// readTail fills b from off: an exact read where r offers one, else a seek and a read.
func readTail(r io.ReadSeeker, b []byte, off int64) error {
	if ra, ok := r.(io.ReaderAt); ok {
		_, err := ra.ReadAt(b, off)
		return err
	}
	if _, err := r.Seek(off, io.SeekStart); err != nil {
		return err
	}
	_, err := io.ReadFull(r, b)
	return err
}

// activeTracks lists the tracks still read, each once.
func activeTracks[N, S any](need map[uint64]N, scans map[uint64]S, layers map[uint64]N) []uint64 {
	ids := make([]uint64, 0, len(need)+len(scans)+len(layers))
	for id := range need {
		ids = append(ids, id)
	}
	for id := range layers {
		if _, ok := need[id]; !ok {
			ids = append(ids, id)
		}
	}
	for id := range scans {
		_, a := need[id]
		if _, b := layers[id]; !a && !b {
			ids = append(ids, id)
		}
	}
	return ids
}

// NeedsInBandColour reports whether t is a video track whose stream
// description can only be completed from its first sample: an HEVC track with a
// hvcC that holds no SPS, an av1C that holds no sequence header, a VP9 track with no colour, or an HDR HEVC/AV1 track
// whose static metadata the container does not carry (see
// WithInBandColourFallback). Exposed so the mp4 package can drive the same
// fallback off its sample table; the H.264 scan type is NewInBandScan's.
func NeedsInBandColour(t *mkv.Track) bool {
	return needsInBandColour(t) || needsInBandHDR(t) || mayBeHLGBySEI(t)
}

// mayBeHLGBySEI reports an HEVC track the header says bt2020-10 (14): the
// transfer HLG advertises to legacy decoders, the real one travelling in an
// Alternative Transfer Characteristics SEI of the samples.
func mayBeHLGBySEI(t *mkv.Track) bool {
	return t.Type == mkv.VideoTrack && isHEVCCodec(t.Codec) && t.ColorTransfer != nil && *t.ColorTransfer == 14
}

// ApplyInBandColour fills t from its first sample: for HEVC, one
// length-prefixed access unit - the SPS VUI, an Alternative Transfer
// Characteristics SEI override if present, and the HDR10 static-metadata SEI
// messages; for VP9, the keyframe's uncompressed header - profile, bit depth,
// chroma subsampling, range; for AV1, the HDR10 metadata OBUs of the temporal
// unit. Only what the container left unknown is filled. Safe on any input;
// leaves the fields unset on failure.
func ApplyInBandColour(t *mkv.Track, frame []byte) { applyInBandHeader(t, frame) }

// needsInBandColour reports whether t is a video track whose description can
// only come from its first sample: no colour from the container, and a codec
// record that states none - a VP9 track (the keyframe header has it, and the
// profile no vpcC gave), an AV1 av1C with no sequence header, an hvcC with no SPS.
func needsInBandColour(t *mkv.Track) bool {
	if t.Type != mkv.VideoTrack {
		return false
	}
	if isVP9Codec(t.Codec) && t.Profile == "" {
		return true
	}
	if t.ColorTransfer != nil || t.ColorPrimaries != nil || t.ColorSpace != nil {
		return false
	}
	switch {
	case isVP9Codec(t.Codec):
		return true
	case isAV1Codec(t.Codec):
		return len(t.CodecPrivate) >= 4 && !privateStatesColour(t)
	case isHEVCCodec(t.Codec):
		return len(t.CodecPrivate) >= 23 && t.CodecPrivate[0] == 1 && !privateStatesColour(t)
	}
	return false
}

// privateStatesColour reports that the CodecPrivate holds the colour signalling itself, unspecified or not.
func privateStatesColour(t *mkv.Track) bool {
	bc := parseCodecColour(t.Codec, t.CodecPrivate)
	return bc != nil && bc.determined
}

// applyInBandHeader dispatches the first-sample parse on the codec: the colour
// description first (it may be what names the transfer), then the HDR10 static
// metadata for a track that turns out to need it.
func applyInBandHeader(t *mkv.Track, frame []byte) {
	// The walkers bound every length; this backstop keeps a frame they could not read from ending the read.
	defer func() { _ = recover() }()
	switch {
	case isVP9Codec(t.Codec):
		if h, err := ParseVP9KeyframeHeader(frame); err == nil {
			mergeBitstreamColour(t, vp9HeaderColour(h))
		}
		return
	case !needsInBandColour(t):
	case isAV1Codec(t.Codec):
		bc := &bitstreamColour{}
		parseAV1OBUs(frame, uint32(t.CodecPrivate[1]>>5), bc)
		mergeBitstreamColour(t, bc)
	default:
		applyInBandSPSColour(t, frame)
	}
	if mayBeHLGBySEI(t) {
		if tc, ok := atcTransferFromFrame(frame, hevcNALLen(t)); ok {
			t.ColorTransfer = &tc
		}
	}
	if needsInBandHDR(t) {
		applyInBandHDR(t, frame)
	}
}

func isHEVCCodec(codec string) bool {
	switch codec {
	case "hevc", "h265", "V_MPEGH/ISO/HEVC":
		return true
	default:
		return false
	}
}

// applyInBandSPSColour reads a length-prefixed HEVC access unit (prefix width
// from the hvcC's lengthSizeMinusOne) and fills the track's colour from it: the
// SPS VUI via the existing SPS parser, then an Alternative Transfer
// Characteristics SEI override if present.
func applyInBandSPSColour(t *mkv.Track, frame []byte) {
	nalLen := hevcNALLen(t)
	if sps := firstHEVCNAL(frame, nalLen, 33); len(sps) >= 3 { // 33 = SPS_NUT
		bc := &bitstreamColour{}
		parseHEVCSPS(h26x.RBSP(sps[2:]), bc) // strip the 2-byte NAL header
		mergeBitstreamColour(t, bc)
	}
	// The Alternative Transfer Characteristics SEI (payload type 147) is HLG's
	// standard compatibility signal: the SPS VUI advertises bt2020-10 (14) for
	// legacy decoders while the real arib-std-b67 (18) travels in this SEI. When
	// present it is authoritative for the transfer, exactly as mainstream decoders treat it.
	if tc, ok := atcTransferFromFrame(frame, nalLen); ok {
		t.ColorTransfer = &tc
	}
}

// hevcNALLen is the NAL length prefix size the hvcC states, 4 without one.
func hevcNALLen(t *mkv.Track) int {
	if len(t.CodecPrivate) >= 22 {
		return int(t.CodecPrivate[21]&0x03) + 1
	}
	return 4
}

// forEachHEVCNAL walks the length-prefixed NAL units of a frame (prefix nalLen
// bytes, big-endian), calling fn(nal_unit_type, nal) for each; fn returns true to
// stop. Malformed lengths end the walk.
func forEachHEVCNAL(frame []byte, nalLen int, fn func(nalType int, nal []byte) bool) {
	if nalLen < 1 || nalLen > 4 {
		return
	}
	for off := 0; off+nalLen <= len(frame); {
		n := int64(0) // compared in int64: off+n wrapped a 32-bit int
		for i := 0; i < nalLen; i++ {
			n = n<<8 | int64(frame[off+i])
		}
		off += nalLen
		if n < 2 || n > int64(len(frame)-off) {
			return
		}
		nal := frame[off : off+int(n)]
		off += int(n)
		if fn(int((nal[0]>>1)&0x3f), nal) {
			return
		}
	}
}

// firstHEVCNAL returns the first NAL of nal_unit_type want, with its 2-byte
// header intact, or nil.
func firstHEVCNAL(frame []byte, nalLen, want int) []byte {
	var found []byte
	forEachHEVCNAL(frame, nalLen, func(nt int, nal []byte) bool {
		if nt == want {
			found = nal
			return true
		}
		return false
	})
	return found
}

// atcTransferFromFrame returns the preferred_transfer_characteristics from an
// Alternative Transfer Characteristics SEI in any SEI NAL (prefix 39 / suffix 40)
// of the frame, or ok=false if none is present.
func atcTransferFromFrame(frame []byte, nalLen int) (transfer uint16, ok bool) {
	forEachHEVCNAL(frame, nalLen, func(nt int, nal []byte) bool {
		if nt == 39 || nt == 40 { // PREFIX_SEI_NUT / SUFFIX_SEI_NUT
			if tc, found := atcFromSEI(h26x.RBSP(nal[2:])); found {
				transfer, ok = tc, true
				return true
			}
		}
		return false
	})
	return transfer, ok
}

// atcFromSEI scans an SEI RBSP's messages for payload type 147 (Alternative
// Transfer Characteristics) and returns its single byte,
// preferred_transfer_characteristics.
func atcFromSEI(rbsp []byte) (transfer uint16, ok bool) {
	forEachSEIMessage(rbsp, func(pt int, payload []byte) {
		if pt == 147 && len(payload) >= 1 && !ok {
			transfer, ok = uint16(payload[0]), true
		}
	})
	return transfer, ok
}

// maxSEIValue bounds an SEI payload type or size: a run of 0xFF bytes summed past it is no SEI.
const maxSEIValue = 1 << 24

// readSEIValue reads an SEI ff-coded value (sum of 0xFF bytes plus the final
// byte), advancing *i. ok is false on truncation.
func readSEIValue(b []byte, i *int) (int, bool) {
	v := 0
	for *i < len(b) && b[*i] == 0xff {
		if v += 255; v > maxSEIValue {
			return 0, false
		}
		*i++
	}
	if *i >= len(b) {
		return 0, false
	}
	v += int(b[*i])
	*i++
	return v, true
}
