# Library Usage Guide

The complete API guide. New here? The **[recipes](recipes.md)** are a gentler,
task-first starting point (CLI and Go side by side).

## Package Overview

| Package | Import | Purpose |
|---|---|---|
| `mkv` | `github.com/gravity-zero/mkvgo/mkv` | Core types, FS port, EBML IDs |
| `mkv/reader` | `github.com/gravity-zero/mkvgo/mkv/reader` | Parse MKV files into `Container` |
| `mkv/writer` | `github.com/gravity-zero/mkvgo/mkv/writer` | Write `Container` to MKV bytes |
| `mkv/ops` | `github.com/gravity-zero/mkvgo/mkv/ops` | High-level operations |
| `mkv/subtitle` | `github.com/gravity-zero/mkvgo/mkv/subtitle` | SRT/ASS parsing, PGS/VobSub/DVB bitmap decoding |
| `matroska` | `github.com/gravity-zero/mkvgo/matroska` | Facade over the `mkv/*` packages |
| `mp4` | `github.com/gravity-zero/mkvgo/mp4` | MP4/MOV remux, probe, native editing and HLS/DASH packaging |
| `mkvgo` | `github.com/gravity-zero/mkvgo` | Entry points that take either container (`Mux`, `MuxOptionsFrom`, `EditInPlace`, `Diagnose`...) |
| `mkvhttp` | `github.com/gravity-zero/mkvgo/mkvhttp` | `http.Handler` over the on-demand plans |
| `httpfs` | `github.com/gravity-zero/mkvgo/httpfs` | FS port over HTTP Range |
| `s3fs` | `github.com/gravity-zero/mkvgo/s3fs` | FS port over S3 |
| `ebml` | `github.com/gravity-zero/mkvgo/ebml` | Low-level EBML codec |

`matroska` and `mp4` are the entry points for most use cases. The `mkv`, `mkv/reader`, `mkv/writer`, `mkv/ops` and
`mkv/subtitle` packages hold the building blocks under the facade: import them directly when you need capabilities it
does not expose (streaming, `NewWebMStreamWriter`). Until 1.0, any package may change between minor versions; the
CHANGELOG's Breaking section names each change.

Every function that takes options (`opts ...Options`) reads one value at most: pass the settings in one `Options`.
A second value is refused (`mkv.ErrTooManyOptions`) rather than ignored; `httpfs.New`, `httpfs.Hybrid`,
`mkvhttp.Handler` and `mkvhttp.FileHandler`, which return no error, panic on it where they are built, and their
`Checked` variants (`httpfs.NewChecked`, ...) return it instead.

Operations process the container incrementally -- they read and write block by block (or cluster by cluster) and never
hold the whole file in memory, so multi-gigabyte inputs run with bounded memory.

---

## Reading MKV Metadata

**From a file path:**
```go
import "github.com/gravity-zero/mkvgo/matroska"

c, err := matroska.Open(ctx, "video.mkv")
if err != nil { return err }

fmt.Println(c.Info.Title)
fmt.Println(c.DurationMs, "ms")

for _, t := range c.Tracks {
    fmt.Printf("#%d %s %s lang=%s\n", t.ID, t.Type, t.Codec, t.Language)
}
```

**From an io.ReadSeeker (in-memory, HTTP, etc.):**
```go
import "github.com/gravity-zero/mkvgo/mkv/reader"

c, err := reader.Read(ctx, myReadSeeker, "label.mkv")
```

**WebM or Matroska?** The two share every structure; the only thing that tells
them apart is the EBML header's `DocType`, and a prober that reports the demuxer
family (`matroska,webm`) cannot separate them. Every Matroska reader
(`Open`/`Read`, `OpenMeta`/`ReadMeta`, `ReadStream` - on the facade too, for a
forward-only reader such as stdin) fills it from the header in
the same pass, at no cost - the header is a few dozen bytes at the start of the
file:

```go
c.DocType            // "matroska", "webm", or "" when the header declares none (always "" for MP4)
c.DocTypeVersion     // 4 in what mkvgo writes; a source may declare less
c.DocTypeReadVersion // the minimum a reader must support
c.IsWebM()           // c.DocType == "webm"
```

`IsWebM` reads the declaration only. A file can declare `webm` and still carry a
codec outside the WebM profile - whether a given player copes with that is the
player's call, so the codec audit stays a separate step (`ValidateWebM`,
`IsWebMCodec`); `Validate` flags such a file with a `webm-codec-off-profile`
warning per track. The CLI prints it as `DocType` (`doc_type` in `-json`).

**Rewrites keep the declaration.** Every operation that writes a new file from
a source - `EditMetadata`, `RemoveTrack`, `AddTrack`, `MergeSubtitle`,
`MergeASS`, `Split`, `Join` - opens it with the DocType the source declared
(the in-place and copy paths, `EditInPlace`/`Reindex`/`Retime`, already carried
the header verbatim). A `webm` source stays `webm`, at
`DocTypeVersion` 4 (the version of `Colour`, `CueRelativePosition` and
other elements written, which RFC 9559 section 7 forbids understating;
`DocTypeReadVersion` stays 2), so a
rewrite never quietly turns a WebM file into one a browser classes as
Matroska. The one exception is an operation that ADDS a track outside the WebM
codec profile - an SRT or ASS subtitle, a track pulled from an MKV: the result
is then written as plain Matroska, because a `webm` declaration around such a
track is one a player will not trust. Tracks the source already carried are not
audited. `Join` follows its first source when every source declares the same
DocType, and writes Matroska when the sources disagree.

**Rewrites keep the tracks as stated.** `Track.Derived` holds what the reader
took from the codec bitstream where the container stated nothing (colour, display
size): a rewrite writes only what the source stated or an edit set, never the
derived values. `Track.Unmodeled` holds the TrackEntry, Video and Audio children
the writer has no field for, as read (`mkv.RawElement`), and a rewrite carries
them over. Both are filled by the Matroska reader and stay out of the JSON.

**Block-level access (frame iteration):**
```go
f, _ := os.Open("video.mkv")
defer f.Close()

br, err := matroska.NewBlockReader(f, c.Info.TimecodeScale)
if err != nil { return err }

for {
    block, err := br.Next()
    if err == io.EOF { break }
    if err != nil { return err }
    // block.TrackNumber, block.Timecode, block.Keyframe, block.Data
}
```

Laced blocks (real muxers pack fixed-rate audio as N frames under ONE stored
timecode) are delivered one frame at a time; with the track's DefaultDuration
known, frame i is stamped `blockTS + i×duration` (and `block.BlockTimecode`
keeps the lace's shared value). A sequential reader picks the durations up on
its own while walking over the Tracks element; a reader started mid-file
(`reader.NewBlockReaderAt`) never sees it, so pass them explicitly:

```go
br.SetTrackDefaultDurations(matroska.TrackDefaultDurations(c.Tracks))
```

Without a known duration every frame of a lace keeps the block timecode
(`Track.DefaultDurationNs` is 0 when the source declares none).

A walk can also be resumed at an exact BLOCK rather than at a cluster header.
`BlockReader.Pos` returns the position of the block `Next` just delivered, and
`reader.NewBlockReaderFrom` restarts a walk there - mid-cluster, reading nothing
ahead of it (the position carries the enclosing cluster's timestamp and end, so
the resumed blocks are stamped exactly as a full walk stamps them):

```go
pos := br.Pos()                  // where this walk stopped
br2, err := reader.NewBlockReaderFrom(f, c.Info.TimecodeScale, pos)
```

This is what keeps consecutive reads of one source from overlapping: the Cues
index can only name a CLUSTER, and a cluster usually spans several seconds - so
a consumer that reads one window after another (an HLS segment, a scan stride)
would re-read the whole cluster prefix each time. Handing the next walk the
block the previous one stopped on reads each byte once.

---

## Writing MKV Files

Write a `Container` to any `io.Writer`:

```go
import "github.com/gravity-zero/mkvgo/mkv/writer"

var buf bytes.Buffer
err := writer.Write(&buf, container)
```

`writer.Write` writes the metadata only (EBML header, Info, Tracks, Chapters, Attachments, Tags): no Clusters, Cues or
SeekHead, so the result is not a playable file. To write a file with frames, remux or mux from sources, or use
`writer.NewStreamWriter`.

---

## WebM Output

WebM is a constrained Matroska profile: the `webm` DocType and a small codec set (VP8/VP9/AV1 video, Vorbis/Opus audio,
WebVTT subtitles). On the reading side, `Container.DocType`/`IsWebM()` report what a file declares (see Reading MKV
Metadata).

Check whether a `Container` can be written as WebM:

```go
if err := matroska.ValidateWebM(container); err != nil {
    // Names each track whose codec is outside the WebM subset, or which is
    // missing mandatory init data (Opus OpusHead, Vorbis headers, AV1 av1C).
    return err
}
```

`matroska.WriteWebM` writes the `webm` DocType (version 4 when an AV1 track is present, else 2) plus Info and Tracks.
Like `writer.Write`, it writes metadata only -- no clusters.

For a complete, playable WebM with frames, remux a source file:

```go
err := matroska.RemuxToWebM(ctx, "in.mkv", "out.webm")
```

`RemuxToWebM` validates the codecs, copies every block verbatim into time-bounded `webm` clusters, and rejects sources
with non-WebM codecs. The output is a seekable file: it carries a Cues index and a SeekHead. Elements outside the WebM
subset (Chapters, Attachments, Tags) are dropped; list them beforehand with `matroska.WebMNonSubsetElements(container)`.

To write a WebM stream live (no source file), use `writer.NewWebMStreamWriter` -- the WebM counterpart of
`NewStreamWriter`.

---

## MP4 Remux

The `mp4` package remuxes between Matroska/WebM and MP4 (ISO base media file format) without transcoding. It is isolated
from the EBML core -- it shares no low-level code with `ebml`/`mkv`.

```go
import "github.com/gravity-zero/mkvgo/mp4"
```

### MKV/WebM → MP4

```go
err := mp4.RemuxToMP4(ctx, "in.mkv", "out.mp4")
```

Each track's compressed samples are copied verbatim into MP4 sample tables. Supported codecs:

- **Video:** H.264, HEVC, AV1, VP9 (`vp09`; the `vpcC` comes from the CodecPrivate or the first keyframe's header),
  MPEG-4 Part 2 (`V_MPEG4/ISO/ASP` as `mp4v`, the CodecPrivate its `esds` DecoderSpecificInfo).
- **Audio:** AAC, Opus, AC-3, E-AC-3, FLAC, MP3, DTS (incl. DTS-HD; carried as `mp4a`/`esds`), ALAC (`alac`, the
  24-byte ALACSpecificConfig), TrueHD (`mlpa`, its `dmlp` from the first access unit's major sync), PCM (under the
  QuickTime entries players read: `sowt` or `twos` for 16-bit mono or stereo up to 65535 Hz, else the version 2 `lpcm`
  entry, which states any depth from 8 to 64 bits, float, the channel count and the rate; one sample a frame). MPEG-4
  Part 2, ALAC, TrueHD and PCM are
  the codecs `RemuxFromMP4` reads back as they were; HLS and DASH refuse them as before (`codec not supported for MP4`),
  no player of a presentation decoding them. A PCM track is timed by its bytes, frame-exact.
- **Subtitles:** SRT and WebVTT are carried as `tx3g` timed text (see Subtitles below for `NativeWebVTT` and
  `FlattenStyledSubs`); PGS and VobSub are dropped, and so is ASS without `FlattenStyledSubs`.

By default an unsupported audio/video codec (e.g. MLP, Vorbis) aborts the remux, so the output never silently omits
content. Set `Options.SkipUnsupported` to drop such tracks instead; each dropped track is reported via `Options.OnDrop`:

```go
err := mp4.RemuxToMP4(ctx, "in.mkv", "out.mp4", mp4.Options{
    SkipUnsupported: true,
    OnDrop: func(d mp4.DroppedTrack) {
        log.Printf("dropped track %d (%s): %s", d.ID, d.Codec, d.Reason)
    },
})
```

Other behaviour:

- **B-frame** reordering is preserved via a signed `ctts` box.
- **Colour/HDR** code points are written as a `colr` (nclx) box, followed by `mdcv` (Matroska MasteringMetadata, only
  when complete: a partial element yields no box) and `clli` (MaxCLL/MaxFALL) when the source carries them - in its
  Colour element, or only in-band (HEVC SEI, AV1 metadata OBUs), read from the first sample - same boxes in the fMP4
  init of HLS/DASH/CMAF. The MKV writer carries the same fields back into the Colour element.
- **Chapters** are written both as a Nero `chpl` box and as a QuickTime chapter track linked from the media tracks with
  `tref`/`chap`. They are the default edition's: a Matroska file with several chapter editions keeps them apart,
  `Container.Chapters` holding the default one (EditionFlagDefault, else the first) and `Container.OtherEditions` the
  others, each with its UID and its default, hidden and ordered flags (JSON `other_editions`); a Matroska rewrite writes
  every edition back, `split` and `join` the default one only, no longer ordered. `Container.ChaptersEdition` is the
  UID and flags of the edition `Chapters` comes from. A chapter's languages, its titles in other languages, its hidden
  and enabled flags and what else mkvgo has no field for are kept as read in `Chapter.Unmodeled` and written back;
  `Title` is the last title. An edition is written as ordered only when every chapter states its end, which RFC 9559
  requires. A tag targeting an edition, chapter or attachment that an operation removes loses that target, and goes when
  it was the only one.
- `moov` is placed after `mdat` by default. Set `Options.FastStart` to write `moov` first, for progressive HTTP
  playback. A local source is read twice (a sizing pass computes the exact `moov`, then the file is written in one pass,
  with no temporary file and no copy of the `mdat`); a remote one is read once, its media through a temporary file next
  to the output.

Memory use scales with the sample count, not the file size: sample data is streamed to `mdat` while only the sample
tables are held in memory.

### MKV/WebM → fragmented-MP4 HLS

> For the full picture - the CMAF model, on-demand serving, ABR, security,
> trick-play, remote sources - see the **[streaming guide](streaming.md)**.
> This section is the API reference.

```go
err := mp4.RemuxToHLS(ctx, "in.mkv", "stream/", mp4.Options{SegmentMs: 6000})
```

Writes a fragmented-MP4 / CMAF presentation into the output directory, served through two manifests over the same
segments: HLS (`master.m3u8` + per-rendition media playlists) and DASH (`manifest.mpd`). Tracks are demuxed - the video
rendition (`playlist.m3u8`, `init.mp4`, `seg00001.m4s` …) plus one rendition per audio track (`audio1.m3u8`,
`init_a1.mp4`, `seg_a1_00001.m4s` …, an `EXT-X-MEDIA` AUDIO group / one MPD AdaptationSet each) - so multi-audio sources
get native language selection. Each `.m4s` is `styp` + `moof` + `mdat`; each init is ftyp + moov with `mvex`/`trex` and
empty sample tables (movie metadata - title and tags - rides on the video init; the cover art stays out of it, since a
player downloads the init before its first frame). `Options.SignedCompositionOffsets` writes a reordered video's
composition offsets signed, with no composition shift and no video edit list (the CMAF `cmf2` form), for players that do
not apply the video edit list and would show the picture late by the reordering depth; the default keeps non-negative
offsets and the edit list. See [streaming.md](streaming.md#composition-offsets-and-the-edit-list-----signed-offsets). No
transcoding - samples are copied verbatim, so the codec set matches `RemuxToMP4`.

Segments are cut on video keyframes at roughly `Options.SegmentMs` (default 6 s) and each is independently decodable, so
a player seeks by fetching the segment plus `init.mp4`. Text subtitle tracks (SRT, WebVTT, ASS/SSA flattened) become
segmented WebVTT renditions declared in the master playlist; bitmap subtitles are dropped (reported via
`Options.OnDrop`). This is the CMAF *copy rung* of an HLS ladder - the packaging; bitrate variants (real ABR) remain a
transcoder's job.

Memory is bounded regardless of file size: per-sample metadata is held in RAM (the same order the progressive muxer
holds) while sample bytes are streamed through one temp file per track and read back sequentially as the segments are
written.

### On-demand HLS (`mp4.PlanHLS`)

```go
plan, err := mp4.PlanHLS(ctx, "in.mkv", mp4.Options{SegmentMs: 6000})

// The declarative entry point: name → bytes + Content-Type. The name is
// exactly the URI a player requests, so an HTTP handler is one call:
data, mime, err := plan.Resource(ctx, "seg00042.m4s")
plan.Resources()                    // every servable name (playlists, init, segments, subtitles)

// Granular accessors when you want them:
plan.MasterPlaylist(); plan.MediaPlaylist(); plan.InitSegment()
data, err = plan.Segment(ctx, n)    // the n-th (0-based) media segment
vtt, err := plan.Subtitle(ctx, i)   // the i-th subtitle rendition as WebVTT
plan.NumSegments(); plan.SegmentName(n)
plan.Codecs()                       // each video and audio track with its RFC 6381 string
```

`plan.Codecs()` lists the plan's video and audio tracks, the video first, each as a `PlanCodec`: `TrackID`, `Type`,
`Codec`, and `RFC6381`, the string exactly as the master's `CODECS` writes it (`hvc1` or `hev1` prefix, tier, level and
constraint bytes for HEVC, read from the `hvcC` header). `Known` is false, and `RFC6381` empty, for a codec with no
string here, DTS for one: the master then leaves `CODECS` out of the variant whole, and the list still gives the video's
string to a caller that writes its own master. With `Options.DolbyVision` the string is that of the track as served.

A caller that packages a track without a plan asks for the same string by track, naming the sample entry it writes:

```go
s, known := mp4.CodecString(&track, "hvc1") // "hvc1.2.4.H153.B0", true
```

`entry` is `"hvc1"` or `"hev1"` (`"avc1"` or `"avc3"` for H.264) and replaces the other name of its pair at the head of
the string; `""` keeps the name this package would write, and a name of the other pair leaves the string alone, so one
value serves every track of a file. `known` is false, with an empty string, for a codec that has none (DTS), a missing
or short configuration record, VP9 without its record, or an `entry` that is none of the four. The track is described as
served: hand in the track as it stands after any Dolby Vision conversion.

```go
// A complete HLS server endpoint:
http.HandleFunc("/hls/", func(w http.ResponseWriter, r *http.Request) {
    data, mime, err := plan.Resource(r.Context(), path.Base(r.URL.Path))
    if err != nil { http.NotFound(w, r); return }
    w.Header().Set("Content-Type", mime)
    w.Write(data)
})
```

The zero-storage counterpart of `RemuxToHLS`. Sources may be Matroska/WebM or
MP4/MOV (sniffed). A Matroska plan performs a few bounded reads (the metadata
head with its Cues, the first and last clusters) and each `Segment(n)` seeks
its window through the Cues; an MP4 plan is **exact by construction** - the
moov sample table is the index, so every resource (master, DASH manifest,
I-frame playlist included) is byte-identical to the full pass, and `Segment`
reads just its samples' byte ranges. A server answers any HLS request in
milliseconds with nothing pre-generated; combined with an `httpfs` source,
only the ranges a viewer actually watches are ever transferred.

**One walk serves a whole instant.** A Matroska source interleaves its tracks
block by block, and in a real file every payload (a ~10 KiB video frame, a ~2 KiB
audio frame) is far under the reader's seek-vs-read threshold - so reading a
window for ONE rendition unavoidably reads it for all of them. A viewer pulls the
video segment and the audio segment of the same instant, which would read that
window twice to serve it once. The walk therefore frames **every rendition** of
the window it reads, and the siblings are already built when they are asked for:
requests that race (players fetch video and audio in parallel) share the single
walk. Measured across 34 real 1080p/2160p releases, a viewer's read amplification
halves on every one of them - from 2.1-3.7x down to 1.07-1.84x, and it holds
through a mid-film seek. The source is read once per viewer, not once per
rendition.

A window is held only while it is **in flight**: each rendition's bytes are freed
as they are delivered, and the window is dropped once a viewer has what a viewer
takes - its video and ONE audio track. Nobody fetches the second language or the
subtitles, so holding a window until every rendition is claimed would be waiting on
a request that never comes, and those leftovers would crowd out the windows about
to be collected. Retained media stays at ~0.5 MiB per plan.

`Options.WindowCacheBytes` is the net beneath that (a client that takes video and
never audio). Left at zero it is **derived from the source**: twice the largest
window, floored at 32 MiB - a fixed ceiling would be wrong for somebody by
construction (a 1080p window runs ~2 MiB, a high-bitrate 2160p one ~22 MiB), and
one smaller than a window evicts it before the player has collected its audio, so
the saving evaporates on exactly the biggest files. A negative value disables the
cache: requests that race on one walk still share it, a later one walks again. A miss - a seek, a cold plan, an evicted bundle - simply walks the source,
so serving stays stateless in effect and no request depends on another having
happened.

The fragments are built by the same code as `RemuxToHLS`, so when the Cues
index **every video keyframe** every resource is **byte-identical** to the
full pass (regression-tested) - pre-generated and on-demand serving mix
transparently. The plan cuts only where a cue points; the full pass sees every
keyframe. When the Cues skip keyframes, a boundary due on an uncued keyframe
moves to the next cue and the two presentations differ (a 13-minute file
with a keyframe every 2 s whose Cues hold 312 of its 390 keyframes plans 8 s
segments where the full pass cuts at 6 s: 117 segments against 130).
Grid-timed audio (a DefaultDuration, AAC's 1024-sample frames) is timed
window by window, by both the full pass and the plan: a window opens on its
first block's slot (no earlier than where the window before ends, when its
timecodes leave the grid), and ends where the next one opens. A run of stored
timecodes a frame ahead of the grid leaves the frames after it a frame late;
the window where the run ends gives that frame back, its frames from there
slightly shorter, and the audio after it is on its own timecodes again; a
segment served alone carries the same bytes whatever order the segments are
asked in. Measured on a run of +32 ms: hls.js and Shaka in Chrome, and
ExoPlayer, play the samples back to back and stay in sync with or without it;
Firefox follows the timestamps and keeps the audio up to about a frame late
past the window, as it did before this rule. Safari is not measured.
`HLSPlan.CueDensity()` reports what the plan cut on - the number of video cue
points, the widest gap between two of them and where it opens, the median
gap, the last one, and whether `SynthesizeIndex` built them (then every
keyframe is indexed). On that file: 312 cue points, `MaxGapMs` 4000 against
a `MedianGapMs` of 2000. A widest gap well above the median says keyframes
were skipped (an irregular GOP shows it too; only a walk proves it), and the
caller decides: `reindex` the file (Cues on every keyframe), or serve the
full pass.
`SynthesizeIndex` only stands in for Cues that are missing or hold no video
keyframe; it does not replace sparse ones. An MP4
plan reports `ok == false`: its sample table is the index, exact by
construction. Cover art and global tags ride in the
init segment (`WithAttachments`/`WithTags` reach them through the SeekHead,
still head-only). Text subtitle tracks are declared in the master playlist and
served as segmented WebVTT renditions (`subN.m3u8` + windowed `subN_00001.vtt`…,
plus the whole track as `subN.vtt`). Text blocks carry no cue index, so the
cues come from scanning the clusters - incrementally and bounded, with the
results cached in the plan: sequential playback advances a resumable prefix
scan (one bounded read per segment), and a far seek jumps through the segment
index to a bounded window, so any windowed request costs O(window) like a
video segment; only the whole-track `subN.vtt` costs a full pass. The seek
fast path assumes self-contained cues (explicit block durations, as real
muxers write); tracks with duration-less or over-long cues are served through
the always-exact prefix scan. The remaining difference: the master
`BANDWIDTH` (and the MPD's `bandwidth`) is estimated from cluster sizes, unless
`Options.MeasureBandwidth` reads the file once, as the plan is built, to declare
the full pass's own figures: both manifests are then byte-identical to its files
(about 10 s for a 2.3 GB film on a local disk, against 0.15 s for the estimate, so
cache the plan). The source must carry a Cues
index. The plan is immutable and safe for concurrent `Segment` calls.

Two serving-side repairs, nothing written to the source:

- **`Options.SynthesizeIndex`** - when the Cues are missing (or reference no
  video keyframes), the plan walks the clusters once instead of refusing:
  block headers only (`KeepTracks` + header-only, no payload bytes) and the
  video cue points are synthesized in memory, then serving proceeds exactly
  as with a real index. The walk is the one-time cost a persistent repair
  would pay anyway - and the only road to seekable on-demand playback for a
  source on a read-only mount. Cache the plan to pay it once. A corrupt
  cluster stream still refuses (repair or salvage first); `mkvgo reindex`
  remains the persistent fix.
- **`Options.AudioPresentationShift`** (`map[Track.ID]ns`, positive = the
  track's content starts late and is presented earlier - `AudioStartDelays`'
  values plug in directly) - cancels a constant A/V desync in the served
  segments: only the init segment's edit list moves, the samples are copied
  verbatim and every media segment is byte-identical with or without the
  shift. Re-plan with a new shift and the same source serves a different sync
  instantly. Over-shifts clamp to the presentation start; video tracks are
  ignored. `RemuxToHLS` honours it too (full pass and plan stay
  byte-identical for the same shift); `mkvgo retime` remains the persistent
  fix.
- **`Options.DamageBytes`** (CLI `--damage-bytes`) - how far past an
  unreadable element a window walk looks for the next Cluster before
  refusing the window, 64 MiB by default (`DefaultDamageBytes`): a damaged
  region shorter than that is passed over, a longer one is refused. See the
  salvage section below for what the windows around a region serve.
- **`Options.MaxMoovBytes`** - the largest moov box an MP4 source may
  declare, 256 MiB by default (`DefaultMaxMoovBytes`); a long movie's moov
  runs to tens of MB. A larger one is refused before any of it is read, so a
  remote server streaming a huge moov, or a sparse local file, cannot exhaust
  memory. Raise it for a source that genuinely needs more.

### Convert an audio codec at packaging time (`Options.FrameConverter`)

Some audio codecs a source carries - AC-3, E-AC-3 - no browser decodes. Rather
than transcode the file, `Options.FrameConverter` re-encodes each audio frame
as segments are packaged, so the presentation is served in a codec every
browser plays (FLAC) with nothing written to the source. It is an interface you
implement (mkvgo stays dependency-free - the decoder and re-encoder are yours):

```go
type FrameConverter interface {
    // (nil, nil) carries the track verbatim; otherwise a per-track converter.
    NewTrackConverter(track mkv.Track) (TrackConverter, error)
}
type TrackConverter interface {
    Convert(frame []byte) ([]byte, error)          // one frame in, one out
    OutputCodec() (codec string, codecPrivate []byte) // e.g. "flac" + its header
}

err := mp4.RemuxToHLS(ctx, "movie.mkv", "stream/", mp4.Options{
    SegmentMs:      6000,
    FrameConverter: myAC3ToFLAC, // offered every audio track; converts the ones it claims
})
```

The mapping is one frame in for one frame out (one AC-3 syncframe is 1536
samples, one FLAC frame at block size 1536 the same), so timing and segment
boundaries never move; only the bytes and the advertised codec change. When
`FrameConverter` is nil - the default - every frame is carried verbatim and the
output is byte-for-byte the unconverted presentation.

The full pass honours it: `RemuxToHLS` and `RemuxToABR`, from a Matroska or an
MP4 source, feed each track's frames through the converter in decode order -
the order a stateful decoder (inter-frame overlap) and re-encoder (a running
sample number) need. The on-demand plans (`PlanHLS`, `PlanABR`,
`PlanGrowingHLS`) refuse a converter for now, because they build segment
windows out of order and in parallel and a single shared converter cannot serve
them; per-window conversion with preroll is the next step. The progressive
`RemuxToMP4`/`RemuxFromMP4` ignore the option.

It is a library-only option: unlike the scalar options above it cannot be a CLI
flag or a wasm field, because the converter is code you inject, not a value -
the CLI and wasm can only enable a converter compiled in alongside them.

### Convert Dolby Vision profile 7 at packaging time (`Options.DolbyVision`)

A dual-layer profile 7 track carries a base layer, an enhancement layer and an RPU per picture; many players take
profile 8.1 or plain HDR10 only. `Options.DolbyVision` rewrites the samples on their way out, with no re-encode and the
base layer byte for byte:

```go
plan, err := mp4.PlanHLS(ctx, "film.mkv", mp4.Options{DolbyVision: mkv.DolbyVisionToProfile81})
```

- `mkv.DolbyVisionToProfile81`: a profile 7 track loses its enhancement layer and each RPU is rewritten as profile 8.1
  (residual off, quantizer removed, profile 8.1 display management matrices; the reshaping curves of a full enhancement
  layer become the identity). The track is then signalled as `dvvC` profile 8 with an HDR10 base, and the master
  playlist carries `SUPPLEMENTAL-CODECS="dvh1.08.LL/db1p"`.
- `mkv.DolbyVisionToBaseLayer`: a profile 7 or 8 track loses its enhancement layer and its RPU; no Dolby Vision box or
  playlist attribute is left.
- A track the value does not apply to (another profile, another codec, no Dolby Vision) is carried as stored.

What has been played: the base layer alone, from a real profile 7 film, in Chrome on an HDR display and on an Amlogic
hardware decoder. The profile 8.1 output has not been validated on any Dolby Vision device; its checks so far are
structural (RPU syntax and CRC, signalling, an outside decoder reading the base layer).

Sample sizes, `trun`/`stsz` entries, segment lengths and the configuration all describe the bytes written. A sample that
cannot be converted fails the call with a `*mkv.DolbyVisionError` (`Track`, `TimeMs`, `Reason`); it is never written as
stored in its place.

| Path | Behaviour |
|------|-----------|
| `RemuxToMP4`, `RemuxFromMP4` | converted; a fast-start pass reads the converted track's samples to size them |
| `RemuxToHLS`, `RemuxToABR` | converted; the track is buffered through a temp file instead of copied from the source |
| `PlanHLS`, `PlanABR` (Matroska source) | converted per window; segments are built in memory (`Open` falls back to `Resource`, `Stat` reports no size ahead), no I-frame playlist, and the master's `BANDWIDTH` and `AVERAGE-BANDWIDTH` stay the source's (see below) |
| `PlanHLS` (MP4 source), `PlanGrowingHLS` | refused with a message naming the alternative |
| `Mux`, `Merge`, `AddTrack`, `MergeSubtitle`, `Rewrite`, `EditMetadata`, `SetChapters`, `RemoveTrack`, `Split`, `Join`, `EditInPlace`, `RetimeTracks`, `HLSFromCMAF`, `DASHFromCMAF` | refused before anything is written: they move samples, or describe fragments, as stored. Convert first, then run them on the result |
| `ForEachBlock`, `WalkBlocks` | refused before the first callback: they hand out the stored bytes |
| `OpenMeta`, `ReadMeta`, `Diagnose`, `DeclaredSize`, `ForEachSample`, `VerifyContentHashes` | accepted and unchanged: they describe the source as stored (profile 7, its sample sizes), so one `Options` value can probe a file and then convert it |

Every refusal matches `mp4.ErrDolbyVisionUnsupported` (`errors.Is`), so a caller can fall back to another path. The zero
value, `mkv.DolbyVisionKeep`, changes nothing anywhere.

**How `BANDWIDTH` is computed.** For each media segment `k` of a variant, `bits(k)` is 8 times the bytes of the video
rendition's segment file plus the bytes of the heaviest audio rendition of the variant's audio group in that same
segment, container overhead included, and `rate(k) = bits(k) / duration(k)`. `BANDWIDTH` is the largest `rate(k)`,
rounded down; `AVERAGE-BANDWIDTH` is the sum of `bits(k)` over the sum of `duration(k)`. Subtitle renditions are not
counted. RFC 8216 (section 4.3.4.2) defines `BANDWIDTH` as the largest sum of the peak segment bit rates of a playable
combination of renditions, the peak segment bit rate of a playlist being the largest bit rate of any contiguous set of
segments lasting 0.5 to 1.5 times the target duration. The computation departs from it on two points:

- it measures each segment alone and no set of several: the result is never under the RFC's peak for one rendition, and
  is above it when the heaviest segment is shorter than half the target duration (often the last one), which the RFC
  only counts together with its neighbours;
- it adds video and audio segment by segment before taking the maximum, where the RFC adds each rendition's own peak:
  when the video and audio peaks fall in different segments the declared value is under the RFC's, by at most the spread
  of the audio rendition's segment rates.

**Bit rates of a converted plan.** A full pass computes both figures on the segment files it wrote. An on-demand plan of
a Matroska source has written nothing when it builds its master: `bits(k)` is then 8 times the byte span segment `k`
covers in the source, all tracks and the source's own overhead together, which still counts the enhancement layer and
the RPUs the conversion removes. Both figures stay upper bounds of what is served, and overstate it by the enhancement
layer's share. The HLS authoring specification for Apple devices asks the measured average of a VOD variant to stay
within 10 % of its `AVERAGE-BANDWIDTH` (item 1.26) and its measured peak within 10 % of its `BANDWIDTH` (item 1.27): a
converted plan whose real peak falls under 90 % of the declared figure is outside that tolerance. Package with
`RemuxToHLS`, or plan with `Options.MeasureBandwidth`, when the declared rates must be the measured ones.

To convert a file once and for all, `matroska.ConvertDolbyVision(ctx, src, dst, conv)` writes a Matroska file with the
same rules, its statistics and content-hash tags measured on the bytes written. The Matroska `Split`, `Join`, `Mux` and
the other `ops` take no conversion: they carry a track's layers as stored.

**MEL or FEL.** What a profile 7 enhancement layer holds decides what dropping it costs: nothing for a minimal layer
(MEL), the residual's picture detail for a full one (FEL).
`matroska.OpenMeta(ctx, path, matroska.WithDolbyVisionLayer())`, or
`mp4.OpenMeta(ctx, path, mp4.Options{DolbyVisionLayer: true})`, reads it from the first sample's RPU into
`Track.DolbyVision.EnhancementLayer` (`"MEL"`, `"FEL"`, or `""` when that sample has no readable RPU;
`enhancement_layer` in JSON). Only a track the container already states as profile 7 is read: the last 8 KiB of its
first sample, whatever the sample's size (on Matroska a walk of block headers finds it; about 25 KiB read in all on a
test file whose first block is 6 MiB). An RPU further than 8 KiB from the end of the sample leaves the field `""`, and
any other file costs nothing more. Over HTTP, `OpenMetaWithFS` on a Matroska source reads the head again from what it
already fetched and asks for the 8 KiB exactly: no request more when the first window (512 KiB) holds the file, one
request of 8 KiB for a larger first block, and one window more when attachments push the first cluster out of the head.
That reuse needs a strong `ETag`; without one the walk costs a window. It is the first sample's answer: a later RPU is
not looked at.

### Play while downloading (`mp4.PlanGrowingHLS`)

```go
plan, err := mp4.PlanGrowingHLS(ctx, "downloading.mkv", mp4.Options{SegmentMs: 6000})

added, err := plan.Refresh(ctx)   // scan any whole new clusters that landed
plan.NumSegments()                // grows as segments close
plan.MediaPlaylist()              // EVENT, no ENDLIST, until finalized

err = plan.Complete()             // or let Refresh auto-detect completion
plan.MediaPlaylist()              // now VOD + ENDLIST

// Resource/Segment/MasterPlaylist/InitSegment/NumSegments/Resources mirror
// HLSPlan, serving only segments fully covered by data seen so far.
data, mime, err := plan.Resource(ctx, "seg00003.m4s")
```

HLS over a Matroska/WebM source that may still be being **written** (a
download landing on disk): the media playlist is `EVENT`-typed and lengthens
as new whole clusters arrive, then finalizes to `VOD`+`ENDLIST` once the
source completes. This is VOD-to-live, not live ingest - no chunked transfer,
no LL-HLS, just a resumable cursor over a regular file.

**The EVENT->VOD contract.**
`#EXT-X-PLAYLIST-TYPE:EVENT` and no `#EXT-X-ENDLIST` while growing (append-
only, media sequence 0 forever - this is **not** a live sliding window: the
whole presentation is retained since the source is known to be finite).
`Complete()` - an explicit "the download finished" signal, since the source
itself may never write a trailer; a tail it cannot read (a damaged or
unknown-size cluster) closes the playlist on the segments published and is
returned, a source it cannot reach leaves the playlist open for another call -
or auto-detection during `Refresh` (a
Cues index now parses, or a known-size Segment element's declared end is
reached with its last cluster whole) switches to
`#EXT-X-PLAYLIST-TYPE:VOD` + `#EXT-X-ENDLIST` and fixes every duration
exactly (a tail peek over the last, previously-open segment, the same
derivation `PlanHLS` performs over a complete file).

**The partial-cluster rule.** A cluster whose header declares N bytes with
only M<N currently on disk is a partial trailing cluster: it is never
scanned, and the cursor stops right before it, retrying on the next
`Refresh`. A segment is only published once every cluster it draws from is
confirmed **whole** - this is the correctness-critical rule that makes the
byte-identity guarantee possible.

**Byte-identity guarantee.** A published segment's bytes are guaranteed
identical to what `PlanHLS`/`RemuxToHLS` would produce for the finished file:
`GrowingHLSPlan` does not reimplement segment building - it keeps an internal
`HLSPlan` whose bounds/offsets/tracks are extended in place as the cursor
scans further, and `Segment`/`Resource` delegate straight to the same
`HLSPlan.Segment`/internal segment builder `PlanHLS` uses. Segment numbering
is stable: a published segment's byte range never changes across later
`Refresh` calls or finalization. The init segment's duration fields
(mvhd/tkhd/mdhd/mehd) read 0 (the standard "unknown duration" live-HLS
convention - players time playback off each fragment, never off the init)
while growing, and the exact totals once finalized, at which point the init
is byte-identical to a `PlanHLS` build of the same, now-finished file.

**v1 limits**, explicit rather than silent:
- Matroska/WebM sources only (no growing MP4 yet).
- A video track is required - an audio-only growing plan is refused, matching
  `PlanHLS`'s own Matroska path.
- No subtitle renditions, no DASH manifest, no I-frame trick-play playlist.
- `Options.Encrypt`/`Options.CENC` are refused.
- Only known-size clusters are supported; an unknown-size (streamed) cluster
  is reported as an explicit error rather than mishandled.
- The source must already carry its EBML+Segment head and a Tracks element
  when `PlanGrowingHLS` is called (the downloader writes those first).

**Concurrency.** `Refresh` and `Resource`/`Segment` may run on different
goroutines (a server polling `Refresh` while requests hit `Resource`); every
exported method takes the plan's own lock for its whole body, so this is
safe by construction, at some cost to concurrent-request throughput.

`mkvgo serve-growing <file.mkv>` is this wired up as a CLI command (see
`docs/cli.md`); see `docs/streaming.md` for the "play while downloading" use
case in more depth.

### Trick-play (I-frame playlists)

`RemuxToHLS` emits `iframe.m3u8` (`EXT-X-I-FRAMES-ONLY`, declared in the master
as `EXT-X-I-FRAME-STREAM-INF`) whenever the presentation has video and is not
encrypted: one keyframe per segment, each a fragment of its own,
`iframeNNNNN.m4s` (the keyframe opening `segNNNNN.m4s`, behind a moof listing
it alone, so a player appends one after the other). Both MKV/WebM and MP4/MOV
sources get it, full pass and on-demand plan alike; the full pass writes the
fragments beside the segments, a plan reads each keyframe from the source
when asked and lists the names in `Resources()` (a Matroska plan once
`iframe.m3u8` was built).

```go
plan, _ := mp4.PlanHLS(ctx, "movie.mkv", mp4.Options{SegmentMs: 6000})
data, mime, err := plan.Resource(ctx, "iframe.m3u8")
frag, _, err := plan.Resource(ctx, "iframe00001.m4s")
```

**What serving costs: `HLSPlan.Stats()`.** A Matroska source interleaves its
tracks, so the plan reads a segment's window once and frames every rendition
of it from that one walk; the video and the audio a player asks for side by
side share it. `Stats()` returns the counters behind that, since the plan was
built: `WindowBuilds` (walks of the source), `WindowRebuilds` (walks of a
window this plan had already built - a second viewer on the same segment, a
rendition asked for after its window was collected or evicted),
`SharedRenditions` and `WaitedBuilds` (requests that cost no walk),
`Evictions` (windows the `Options.WindowCacheBytes` budget pushed out
uncollected) and `BuiltBytes` / `ServedBytes` / `DroppedBytes`. A rebuild is a
full read of the window: a plan whose `WindowRebuilds` grows with its audience
is reading its source more than once per viewer. An MP4-source plan reads each
rendition's samples on their own and counts nothing of the windows here.
`ServedBytes` is what `Resource` handed out whole (`Open`'s fallbacks
included); `StreamedBytes` is the rest `Open` handed out, counted as it is sent:
what `WriteTo`/`WriteRange` wrote (a range its part, a write cut short what
reached the writer, a handle opened and closed unwritten nothing), and a
resource `Bytes()` handed out whole, once (the plan cannot see what the caller
then writes of it; `Whole()` asks whether a handle holds its bytes without
counting them). A server that serves through `Open` sums the two
for what the plan served, against `SourceReadBytes` below. `ServedSegments`
counts the media segments handed out either way. `DamageSkips` and
`DamageRefusals` count the damaged regions the walks passed over and those
they refused (see the damage section further down).
`SourceReadBytes` is what the plan's requests have read from the source since
it was built (the build's own walks are not counted), cumulative and whatever
the source (Matroska or MP4, a local file or a custom FS): every window walk,
table, streamed segment and subtitle scan - the figure a server sums over its
live and evicted plans to know what it reads, where the process's own I/O
counters are out of reach. It is the sum of `WalkReadBytes`, what reading
windows took (a Matroska window's walk, its reads ahead or far, the checks
of foreign blocks, the subtitle cues), and `CopyReadBytes`, what writing
segments took (a streamed segment in the clear or AES-128, a CENC segment's
samples, an MP4 segment built whole, a remote MP4 window's shared read). An
MP4 source has no walk. The three count bytes asked of the source, not
physical reads: a local Matroska segment's copy re-reads from the page cache
what its walk just read and counts it again, so on a local file
`CopyReadBytes` says what the copies asked, not what the disk did.

```go
st := plan.Stats()
log.Printf("windows: %d walks, %d of them rebuilds, %d shared", st.WindowBuilds, st.WindowRebuilds, st.SharedRenditions)
```

**Serving a segment without holding it: `HLSPlan.Open`.** `Resource` hands
back a segment whole, and a slow client keeps those bytes alive until it has
read them - sixteen clients at 2 MB/s on a 57 Mbit/s UHD remux hold 900 MiB.
`Open` returns a handle instead: its `ContentType` and exact `Size` up front
(for Content-Length), and `WriteTo` / `WriteRange` that write the bytes from
the source as they go, through one pooled 256 KiB buffer. The first request
for a window walks it and keeps a small table - where each sample sits, the
timed `moof` - shared by every rendition and every client of that window. The
walk reads the whole window whatever it keeps (a frame of a 1080p film sits
under the reader's seek threshold, so block by block the walk reads through
every payload), so it keeps what it read: the video segment and each audio
segment of 2 MiB or less, each handed to the first `Open` that asks for it;
once a viewer has taken the video and one audio, the other languages are let
go (a second viewer, or a language switch, is copied from the file). Serving
the window then reads the source once: measured on a 1080p film, a viewer
taking video and one audio track read 2.56x the bytes served (the walk, then
the copies) and reads 1.21x (the window once, the other language and the
subtitles with it); on a 2160p remux with a TrueHD track and PGS subtitles,
3.17x down to 1.70x. A remote MP4's video segment reads the span of its window that holds the
window's audio too, in one request, and keeps that audio (every rendition)
for the window's audio segments, within the window budget, for 30 s and
until every rendition was served; an audio segment asked within 10 ms of its
window's video read waits for that read rather than asking the origin. A
window whose audio lies away from its video is read as before. Measured on a
NAS's MP4s behind an HTTP origin, 16 sequential viewers: 1.02 to 1.09 times
the file's size pulled from the origin, against 1.23 to 2.95 before.
A Matroska source has no index of its audio blocks: a light rendition's
segment asked for alone (a CDN in front fetches audio and video apart) walks
its window, the video with it - measured on a 1080p 20 Mbit/s source over
HTTP, 14.6 to 19.9 MiB from the origin for a 90 KiB audio segment, cold. An
MP4 source is asked only for its samples' ranges when they take 16 requests
or fewer. Only a network source keeps (a URL, a network mount, or
`Options.SourceAccess: SourceNetwork`): a local file's copy is read from the
page cache the walk just filled, so the 2.56x above is read calls, not disk
reads - measured with 16 sequential viewers, the disk read 1,387 MiB with or
without kept segments, and keeping them raised the peak memory from 30 MiB
to 600 MiB (a burst of first requests fills the budget, the collector
doubles it). The kept segments are budgeted process-wide, apart from
the table cache so that tables stay the few KiB of structure they were:
`SetWindowBytes(n)` caps the bytes held by tables and by handles not yet
written whole or closed (default 64 MiB), and a window built while the
budget is full is kept headers only, its segments copied from the file at
each write as before, counted in `Stats().KeptFallbacks` (served from the
walk's bytes: `KeptSegments`). A kept handle's `Bytes()` is nil: write it
and `Close` it, the budget comes back then. An MP4 source
needs no walk: its sample table, kept by the plan, already holds every
sample's timing and offset. The bytes equal `Resource`'s exactly, playlists
and init segments come back whole as before. An AES-128 segment (`Options.Encrypt`) streams too: its size is known
up front (PKCS#7 pads to the next 16-byte block), it is encrypted with CBC as
it is written, and a range is encrypted from the segment's start, what comes
before the range thrown away. A CENC segment (`Options.CENC`, cenc or cbcs)
streams as well: `Open` reads its video samples once to find their
subsamples and frame the `moof` (`senc`, `saiz`, `saio`), then each write
reads the samples again and encrypts them one at a time - memory bounded by
the largest sample - skipping the samples before a range. A plan that cannot
stream (an `Options.DolbyVision` conversion, an `Options.FrameConverter`, a track stored compressed, a custom `Options.FS` without `StreamFromFS`)
serves `Open` from memory and counts it in `Stats().StreamFallbacks`; an encrypted segment
is never served in the clear, and the pooled buffers that held its plaintext
go back zeroed. `mkvhttp.Handler` uses `Open` on its own; a write
that fails midway must end as a broken connection, never a short body a player
could take for a whole segment. The budget bounds the bytes kept, not the process's peak memory: the Go
collector lets the heap grow to about twice what is live, kept windows included, so the peak can reach about
twice the budget over the rest of the process. The caller bounds the peak with `GOMEMLIMIT`
(`debug.SetMemoryLimit`), as a server embedding mkvgo does: with the limit at the budget plus 64 MiB, 100
random requests a second on a remote source peaked at 130 MB (MP4) and 142 MB (Matroska) instead of 137 and
191, at the same CPU per request; `GOGC=25` peaked lower but cost 10 % more CPU per Matroska request.

**How the source is read: `Options.SourceAccess`.** A streamed segment is read
one way from a local disk and another across a network. Local: the byte ranges
a segment or a Matroska window's walk will read are asked from the kernel
first (posix_fadvise WILLNEED, in pieces of the larger of the device's read_ahead_kb and max_sectors_kb, 128 KiB when unknown; Linux amd64 and arm64 only), so
a cold disk serves them in parallel. Network: nothing is asked ahead (it
would fetch whole ranges across the network), an audio segment's reads go out
together (8 at a time, into one buffer of at most 4 MiB), and a Matroska
window's light audio is kept with the walk that reads it. `SourceAuto`, the
default, decides from the source: a network mount (NFS, SMB, 9p, Ceph, AFS, or
a FUSE mount of a network kind - rclone, sshfs, s3fs, gcsfuse, davfs... - told
by its subtype in mountinfo; a mergerfs pool is local) or a source that is no
local file is a network one. Mounts are told apart on Linux amd64 and arm64 only: elsewhere every OS file is local (an SMB share included) and nothing is asked ahead; set `SourceNetwork` there. `SourceLocal` and `SourceNetwork` impose it.

**A plan is bound to the file it was built on: `mp4.ErrSourceChanged`.** The
plan's offsets are the source's; read against another file they yield that
file's bytes under the old names and ETags. Every read of the source for a
media segment (`Open`, `Resource`, `Segment`) or a subtitle resource (`.vtt`,
whole or windowed) is bound to the file the plan saw when built, and a
mismatch ends the call with an error that
`errors.Is(err, mp4.ErrSourceChanged)` (the same value as
`mkv.ErrSourceChanged`) matches:

- A local file is verified on the open file itself at every read (`fstat`:
  size, mtime and the OS file identity, so a file renamed over the source
  with the same size and mtime counts as changed; a chmod, a chown or a hard
  link of the source does not): no byte of another file is ever copied. Its path is also stat'ed before a request, at
  most once a
  second per plan, so a change is usually refused before the status line
  goes out; within that second it is caught by the read's `fstat`, and a
  streamed segment then ends as a cut connection. On a network mount the
  path stat is a round trip: per served segment, open + `fstat` measured
  1.8 ms and open + `fstat` + path stat 2.6 ms on an SMB share mounted in
  WSL (35 µs either way on a local disk).
- Once seen, the change is final for the plan: every later media or
  subtitle request answers `ErrSourceChanged` before reading anything.
- A source whose FS declares an identity (`mkv.FileIdentity` on its
  `FileInfo`: `httpfs` and `s3fs` give the object's ETag, else its
  `Last-Modified`) and whose reader takes a pin (`mkv.PinnedReader`) has
  every read asked for that version (`If-Match` on an ETag,
  `If-Unmodified-Since` on a date) and refused when the response does not
  carry that validator: a replaced object answers `412` or a different
  validator, nothing of it is returned, and no `Stat` is made per request -
  the reads verify the source themselves. How far that goes depends on the
  identity (`FileIdentity.Strong`): a strong ETag rules out two versions
  mixed only if the server derives it from the bytes - S3 and MinIO do (an
  MD5), nginx and Caddy do not: theirs come from size and mtime, and a file
  replaced with the same size and mtime keeps its ETag (measured: the new
  bytes are read under the old ETag). A `Last-Modified` date does not tell
  apart two versions written within its second.
- Any other FS is checked with one `DoStat` per request against the size,
  mtime and identity recorded at build.
- A plan that could not stat its source when built, and a growing source
  (`PlanGrowingHLS`, whose file changes by design), are never checked.

The contract for a server holding plans in a cache:

- The error is final for that plan: it never serves a media or subtitle
  segment again. Playlists, the init segment and the DASH manifest, built
  once, still come back - they are not evidence the source is intact.
- Drop the plan and build a new one over the same path (`PlanHLS`); the new
  plan's resource names are the same, so a player already on the playlist
  carries on. `mkvhttp.Handler` answers it as any resolver error (`502`) or,
  once the status line is out, cuts the connection; a server that wants to
  rebuild on its own calls `Open`/`Resource` itself.
- `plan.SourceID()` names what the plan's URLs serve: the source (size,
  mtime, identity), the packaging (its playlists and init segments, so the
  options that shape them: segment duration, tracks, encryption) and the
  mkvgo version that cuts the bytes, hashed once per plan (78 µs on a
  1082-segment film, then free). The streamed segments' weak ETag carries
  it. A segment name alone does not: `seg00042.m4s` of a replaced source is other bytes
  under the same URL, which is why `mkvhttp` serves segments `no-cache` by
  default. Mount the handler under the SourceID (`/hls/<SourceID>/...`) and a
  replaced file gets new segment URLs; only then is
  `mkvhttp.Options{Immutable: true}` safe. SourceID changes with the file
  exactly as far as its identity does: not across an in-place rewrite of a
  local file that restores the mtime, nor across a same-size, same-mtime
  replacement behind nginx or Caddy.
- Not caught: those two cases, and a server that sends neither an ETag nor
  a `Last-Modified` (then only the size is compared).

```go
h, err := plan.Open(ctx, "seg00042.m4s")
if err != nil { return err }
defer h.Close()
w.Header().Set("Content-Length", strconv.FormatInt(h.Size(), 10))
if _, err := h.WriteTo(ctx, w); err != nil { panic(http.ErrAbortHandler) }
```

`plan.Stat(ctx, name)` (an `HLSPlan`, a `ConcatPlan` or an `ABRPlan` for their parts' and variants' segments) says what
`Open` would hand out - size, ETag, content type - without handing it out: no
segment is counted served and none the walk kept is taken, so a HEAD or a revalidation leaves it to the GET. Its
Playlists, init segments and subtitles are built and described under their bytes' strong ETag (`ok` true). `ok` is
false where only `Open` can tell: a media segment of a plan that cannot stream or of a compressed track, a CENC segment,
or a network source's light audio, which `Open` hands out whole. Every plan's error for a name it
does not serve (an unknown name, a segment or rendition out of range, a playlist it does not offer) matches
`mp4.ErrNoResource`: a server answers 404 there, 502 for the rest.

**Bounding memory under load: `mp4.SetMaxConcurrentWalks`.** A window in
flight holds its media - 6 to 10 MiB of 1080p, ~15 MiB of 20 Mbit/s 2160p -
from the start of its walk until the segment is sent. Nothing in a plan bounds
how many windows the process builds at once, so when the CPU saturates and
requests queue, memory follows the queue. `SetMaxConcurrentWalks(n)` caps the
walks in flight across every plan of the process; the others wait their turn
(or give up with their context), and memory is bounded by n windows.
`WalksInFlight()` reports the current count, `Stats().SlotWaits` how many of
a plan's walks had to queue. Zero lifts the cap.

**Set it in every server.** The default is no cap, which keeps a single
process's behaviour unchanged but lets a burst of first requests hold as many
windows as there are requests. Measured on the buffered path, 300 simultaneous
cold requests for 300 distinct windows: a 4 Mbit/s 1080p film peaks at 2.1 to
2.7 GiB of heap without a cap and 205 MiB with a cap of 8; a 4 Mbit/s 2160p
encode at 2.3 to 2.7 GiB without, 138 MiB with. A cold window also reads from
the cued cluster before its boundary (audio stored ahead of the video would
otherwise be missed), so a burst of cold windows reads more than the windows
it serves; the cap bounds that too. A cap of `runtime.GOMAXPROCS(0)` costs
nothing on throughput (a walk is CPU-bound once its bytes are in the page
cache) and bounds the heap to that many windows whatever the number of
viewers; a process serving one slow spindle gains nothing from more walks than
the disk can feed. `mkvgo serve --max-walks N` is the same setting on the
command line.

```go
mp4.SetMaxConcurrentWalks(runtime.GOMAXPROCS(0)) // in main(), before the first plan
```

**Subtitles without walking the file: `Options.SubtitleIndex`.** A Matroska
file indexes its video, not its subtitles: to serve a WebVTT segment the plan
walks the clusters around it - and the video in them. The first subtitle
segment after a start or a seek reads two to four minutes of the file (92 MiB
on a real 1080p film, 244 MiB on a 2160p one), and the whole-track `subN.vtt`
reads the film. Hand the plan the index `matroska.BuildSubtitleIndex` builds
once per file (a few tens of KiB, stored by you) and it seeks straight to the
track's blocks: the same WebVTT, for a few kilobytes read.

```go
ix, _ := matroska.BuildSubtitleIndex(ctx, "movie.mkv", nil)   // once; keep ix.MarshalBinary()
plan, _ := mp4.PlanHLS(ctx, "movie.mkv", mp4.Options{SegmentMs: 6000, SubtitleIndex: ix})
```

An index whose size, Segment UID or timecode scale is not this file's is set
aside at build, and the plan falls back on the source's Cues as if none were
given; a track the index does not cover, or a position that does not hold the
block it recorded, is served by the walk. Either way it costs its saving, never
a wrong cue. `plan.Stats()` says which path served (`SubtitleWalks`,
`SubtitleIndexedBlocks`).

Without an index, the plan first looks at the source's own `Cues`: muxers cue
every block of a subtitle track with its position inside the cluster, which is
the whole index, read already when the plan was built. A track is served from
it only when the Cues are verified complete - its cue count matches a trusted
`NUMBER_OF_FRAMES` statistic - because a track cued in part would lose cues
silently where the walk finds them all; the others walk as before. The
positions settle on the track's first request, one cluster header read per cued
cluster, and each block read is checked against its cue like an index's. The
plan counts both outcomes (`SubtitleCueIndexed`, `SubtitleCueUnverified`);
`matroska.SubtitleIndexFromCues` is the same derivation for your own use.

With neither, the subtitle renditions take their cues from the window walks:
a walk reads every block of the clusters it covers, the subtitles' included,
so a cluster a walk read whole is not walked again for its subtitles. When the
segments are written from the source, a subtitle request builds the window
tables it lacks itself, and the video then serves from the same walks: a viewer
playing the video with a subtitle reads a local file about once (113 % of what
was served over 100 segments of a real 1080p episode, 213 % walking; three
subtitles cost what one does). A network source keeps the segments its walks
read under the window budget, which a subtitle ahead of the video can outrun:
those are fetched again, and the source still gives about half what it did
(1.30 GB asked for 30 segments with three subtitles, 666 MB now, 333 MB without
them). The tables run up to a minute
past the request, where the walk's strides stop. A window longer than a minute
and the last window, whose walk runs to the end of the file, are not built for
a subtitle; their clusters, any cluster no walk read whole and any past a
damaged region are walked as before. `SubtitleHarvestedClusters` counts the
clusters served from the walks.

**Plan-time cost.** An MP4 plan builds `iframe.m3u8` eagerly, at `PlanHLS`
time: the moov sample table already has every segment's exact sample count,
sizes and sync flags, so it costs nothing extra. A Matroska plan instead
builds it **lazily** -- the first `Resource(ctx, "iframe.m3u8")` call performs
a one-time, cached pass over the video track and every later call is served
from that cache -- so `PlanHLS` itself keeps its usual few bounded reads
regardless of whether trick-play is ever requested. The lazy pass walks the
video track's block headers only (size, timecode, sync flag) via a
structure-only `BlockReader` mode (`SetHeaderOnly`) that seek-skips an
unlaced block's payload instead of reading it -- real muxers never lace
video, so this is the effective cost for real content: bounded by the
video track's block *count*, never by any payload volume (a video track
stored compressed is read whole, to size its frames inflated). The result is
byte-identical to `RemuxToHLS`'s `iframe.m3u8` for the same source and
`SegmentMs`, and so are the fragments. The master, built before that pass,
declares the I-frame stream's `BANDWIDTH` as an upper bound, the bit rate of
the plan's peak segment (each I-frame lies inside its segment, over the same
duration); `RemuxToHLS` and an MP4 plan declare the exact value.

### Virtual Edit Layer (`Options.KeepTracks`)

```go
// One source file → many virtual versions, no copy, no re-mux:
vf,  _ := mp4.PlanHLS(ctx, "movie.mkv", mp4.Options{SegmentMs: 6000, KeepTracks: []uint64{1, 2}})    // "VF only"
vo,  _ := mp4.PlanHLS(ctx, "movie.mkv", mp4.Options{SegmentMs: 6000, KeepTracks: []uint64{1, 4, 9}}) // VO + English subs
```

`KeepTracks` restricts a presentation to a subset of the source's tracks, by `Track.ID`
(the Matroska TrackNumber; for an MP4/MOV the track's position 1, 2, ... among the tracks `mp4.OpenMeta` lists, not its
`tkhd` track ID). `PlanHLS`/`RemuxToHLS`/`RemuxToABR` then package only those tracks - the
dropped renditions are simply never built, so a self-hosted server serves "VF
only", "VO + English subs", "clean" (drop a logo/forced track) or a chosen
camera angle from one file, at zero storage and near-zero latency to switch
versions (just a different plan). At least one video track must be kept (HLS
needs video); the on-demand plan applies the same subset byte-identically to the
full pass. It composes with `VideoOnly` and rides through `RemuxToABR` per
variant.

### Subtitle resync (`Options.SubtitleOffsetMs`)

```go
mp4.Options{SubtitleOffsetMs: -350} // subtitles 350ms earlier, no file rewritten
```

Shifts every text-subtitle cue's timing by this many milliseconds (negative
allowed) in every WebVTT output `RemuxToHLS`/`PlanHLS` emit -- full pass
(`subN_*.vtt` files and playlists) and on-demand plan resources alike, MKV and
MP4 sources alike. A cue whose shifted end lands at or before 0 is dropped; a
cue straddling 0 is clamped to start at 0. Segment/window boundaries for the
windowed `subN_%05d.vtt` playlists are evaluated **after** the shift, so a cue
lands in whichever segment its new timing puts it in and the on-demand plan
stays byte-identical to the full pass for the same offset. `0` (the default)
reproduces today's output exactly -- a pure regression guard.

This is a per-session, virtual resync: no file is touched, and a server can
re-plan with a different offset instantly (e.g. per-viewer subtitle delay
preference). It only affects the WebVTT rendition pipeline `RemuxToHLS`/
`PlanHLS` build; `RemuxToMP4`/`RemuxFromMP4`'s native `tx3g`/`wvtt` subtitle
tracks are a separate, muxed-into-the-container code path this option does
not touch -- and HLS itself never takes that path, since it always carries
subtitles as their own WebVTT rendition.

### Chapter markers (`Options.ChapterMarkers`)

```go
mp4.Options{ChapterMarkers: true}
```

Opt-in (off by default). When the source carries chapters, `RemuxToHLS`/
`PlanHLS` expose them as navigable markers: one `#EXT-X-DATERANGE` per
chapter in the video media playlist (`START-DATE` from a fixed zero epoch +
the chapter's start offset, `DURATION` in seconds, `X-CHAPTER-TITLE` the
escaped title), and one `<Event>` per chapter in a `<EventStream>` on the DASH
manifest's `<Period>` (millisecond `presentationTime`/`duration`, the title as
the event body). Neither form touches the media: segments are byte-identical
whether the option is on or off, and both forms are byte-identical between
`RemuxToHLS` and `PlanHLS` for the same source and option. A source with no
chapters emits nothing extra either way.

### Thumbnails / storyboards (`matroska.ExtractKeyframeSample`)

```go
ks, err := matroska.ExtractKeyframeSample(ctx, "movie.mkv", 12*60*1000+30*1000)
// ks.PtsMs (the actual keyframe time), ks.Codec, ks.Ext (".h264"/".hevc"/".ivf"),
// ks.Data - Annex-B with parameter sets prepended (H.264/HEVC) or IVF (VP8/VP9/AV1)
```

Seeked through the Cues (bounded reads - works over `httpfs` too), never
decoded: pipe `ks.Data` to a decoder (`ffmpeg -i - -frames:v 1 thumb.jpg`) for
the image. For a whole storyboard use the batch form below: a loop of this
call re-reads the metadata and the Cues once per thumbnail.

### The frame a seek keeps (`matroska.FirstVideoFrameAtOrAfter`)

```go
ft, err := matroska.FirstVideoFrameAtOrAfter(ctx, "movie.mkv", 36_000)
// ft.PtsMs: the earliest frame presented at or after 36.000 s (36036 on a 24000/1001 source)
// ft.TrackID, ft.FrameRate (the track's declared rate, 0 when it declares none)
```

The earliest frame of the first video track presented at or after an instant: the frame an accurate seek to that instant
keeps. The minimum is taken in presentation order, so with B-frames it is not the first block the file stores at or
after the instant: the 16 video frames stored after that one are read too, the most a decoder's picture buffer holds
back. On a Matroska/WebM the read is the head and the Cues, then block headers from the cued keyframe at or before the
instant (no payload is decoded or handed out); on an MP4/MOV the answer comes from the sample tables. The time is the
stored one, in milliseconds. `errors.Is` tells the cases it cannot answer: `ErrNoKeyframeIndex` (a Matroska without
Cues), `ErrNoVideo`, `ErrNoFrameAtOrAfter` (the instant is past the last frame).

### Trickplay strips (`matroska.ExtractKeyframes`, `matroska.WriteKeyframeStream`)

```go
sel := matroska.KeyframeSelect{EveryMs: 7000} // or TargetsMs: []int64{...}

// A keyframe-only Matroska stream, straight into one decoder:
cmd := exec.CommandContext(ctx, "ffmpeg", "-copyts", "-f", "matroska", "-i", "pipe:0",
	"-fps_mode", "passthrough", "-vf", "scale=320:-1,showinfo,tile=5x5", "-c:v", "libwebp", "sprite_%03d.webp")
stdin, _ := cmd.StdinPipe()
cmd.Start()
st, err := matroska.WriteKeyframeStream(ctx, "movie.mkv", sel, stdin)
stdin.Close()
cmd.Wait()
// st.Samples pictures come out of the decoder, at st.PtsMs, in that order.

// Or one sample at a time (Annex-B / IVF in s.Data, as ExtractKeyframeSample):
st, err = matroska.ExtractKeyframes(ctx, "movie.mkv", sel, func(s *matroska.KeyframeBatchSample) error {
	// s.Data and s.Payload are reused after the call: copy what you keep.
	return nil
})
```

The batch form of `ExtractKeyframeSample` for scrubbing strips: one metadata +
Cues read, one source handle, one block reader whose window is reused from
keyframe to keyframe, offsets visited in ascending order, each keyframe
payload read once. MKVGo parses, selects and extracts; decoding and scaling
stay the decoder's job.

Matroska/WebM and MP4 (progressive or fragmented) are both taken - the source
is sniffed. For an MP4 the sync samples of the first video track stand for
the cues (`mp4.VideoSyncSamples`): the sample table gives each one's exact
byte range, so each keyframe is one read of exactly its bytes; the movie
header (and a fragmented file's fragment headers) is the metadata read.

**Selection** - on the video track's cues only (subtitle cues are not seek
points for the picture), or an MP4's sync samples:

- `EveryMs > 0`: the first cued keyframe at or after `StartMs`, then the first
  one at least `EveryMs` after the previous one **kept** - what
  `select='isnan(prev_selected_t)+gte(t-prev_selected_t,N)'` does over
  `-skip_frame nokey`. A cue that is skipped leaves the next cue candidate for
  the same slot.
- `TargetsMs`: the cued keyframe at or before each time (the first one for a
  time before it), any order, duplicates collapsed.
- `StartMs`/`EndMs` bound the cue times kept (`EndMs` 0 = to the end).

**Guarantees**

- `PtsMs` is the block's presentation time in ms; samples are emitted strictly
  ascending, and `KeyframeStats.PtsMs` lists them.
- Every sample is a picture a decoder can start on, checked on its bitstream
  and not only on the Matroska keyframe flag: H.264 IDR or all-I slices
  (`AccessIDR`, `AccessIntra`), HEVC IRAP (`AccessIDR`, `AccessCRA`,
  `AccessBLA`), VP8/VP9/AV1 shown key frames (`AccessKey`). A cue that lands on
  anything else is counted in `Skipped`, never emitted.
- The samples decode **back to back**, in order, one picture each. Keyframes
  picked seconds apart break the counters a decoder keeps across pictures when
  they are not IDR: an HEVC CRA's picture order count, an H.264 open-GOP I
  picture's `frame_num` and POC. Fed as is, FFmpeg outputs them out of order
  and drops or duplicates some (measured: 740 pictures out of 795 CRA samples,
  15 out of 18 open-GOP samples - FFmpeg's own `-skip_frame nokey` decode of
  the source has the same failure). So those fields are rewritten in place,
  same width, nothing else touched: HEVC `slice_pic_order_cnt_lsb` of
  CRA/BLA slices; H.264 `frame_num` and (POC type 0) `pic_order_cnt_lsb` of
  non-IDR slices. `Payload`/`Data` therefore carry these headers, not the
  source block byte for byte (`Offset`/`Size` locate the source block). An
  H.264 field-coded non-IDR keyframe, or a slice naming a parameter set the
  stream never carried, is skipped.
- AV1: a temporal unit without its own sequence header OBU gets the `av1C` one.
- The stream holds the video track alone with the source's codec private data,
  dimensions, Colour (with mastering metadata and content light level) and Dolby
  Vision configuration; payloads are written decompressed (no
  `ContentEncoding`). In-band data stays in the frame (a Dolby Vision RPU NAL
  is), Matroska `BlockAdditions` are not carried.
- Verified with `scripts/keyframes_verify.sh`: one decoded picture per sample,
  in order, each identical (checksum) to the picture a full decode of the
  source shows at that PTS - H.264 IDR and open-GOP, HEVC 10-bit CRA, HDR10,
  Dolby Vision 7.6, VP8, VP9, AV1 10-bit.

**Errors** (`errors.Is`): `ErrNoKeyframeIndex` (no video cues - a `reindex`
adds them), `ErrNoVideo`, `ErrUnsupportedCodec` (H.264, HEVC, VP8, VP9, AV1
only). An error from `fn` or from `w` stops the walk and is returned as is;
so is `ctx`'s, checked between keyframes.

**Streaming** - `WriteKeyframeStream` writes the header with the first cluster
and then one `Write` per cluster as soon as its keyframe is read; a `Write`
that blocks (a paused decoder) holds the walk, with no timeout. Nothing is
buffered beyond one keyframe, and `w` is never closed. Pass `-copyts` to FFmpeg:
without it the PTS it prints are rebased on the first sample's.

**I/O** - `KeyframeStats` reports `BytesRead`/`Reads`/`Seeks` on the source
handle (what was asked of the FS) and `MetaBytesRead` for the metadata read;
`MedianCueGapMs` says how dense the index is. A keyframe deep in its cluster
(a `CueRelativePosition` past 64 KiB) is read from its own position, not from
the cluster start. Over `httpfs`, the walker hints each keyframe's expected
range (`mkv.RangeHinter`); hints only widen requests, so give the `httpfs.FS`
a small `WindowSize` (16 KiB) for this job.

Measured against a loop of `ExtractKeyframeSample` over the same selection
(`go test ./mkv/ops/ -run TestKeyframesRealFileReport`, 7 s, cold local disk):

| source | keyframes | bytes read | reads / seeks / opens | CPU | allocated | wall |
|---|---|---|---|---|---|---|
| 1080p H.264, 5 GB | 781 | 475 MB → 61 MB | 4680 / 3905 / 1562 → 1560 / 785 / 2 | 1.32 s → 0.08 s | 1.93 GB → 3.6 MB | 1.38 s → 0.38 s |
| 2160p HEVC HDR10, 9 GB | 795 | 501 MB → 80 MB | 4749 / 3975 / 1590 → 1573 / 799 / 2 | 1.41 s → 0.09 s | 2.0 GB → 6.9 MB | 1.40 s → 0.38 s |

Over HTTP (`httpfs`, 16 KiB window, local server adding 20 ms per request), on
the 1080p file: 7743 requests / 511 MB / 2 min 44 s → 826 requests / 96 MB /
17.2 s. With the default 512 KiB window the batch makes 783 requests but
fetches 410 MB. A 6 GB 2160p MP4: 379 keyframes in 379 reads of 79 MB, plus a
1.6 MB movie header.

### Single-file byte-range serving

`Options.SingleFile` packs each rendition into one progressive file (init +
`sidx` + all CMAF fragments): the HLS playlists reference it with
`EXT-X-BYTERANGE` and the DASH manifest switches to the on-demand profile
(`SegmentBase`/`indexRange`). The embedded fragments are byte-identical to
the segmented mode's `.m4s` files. `RemuxToHLS`/`RemuxToABR` only;
incompatible with `Encrypt` and `CENC`.

### ABR light (`mp4.RemuxToABR`)

```go
err := mp4.RemuxToABR(ctx, []string{"1080p.mkv", "720p.mkv"}, "stream/", mp4.Options{SegmentMs: 6000})
```

Packages pre-encoded quality variants (best first) into one multi-variant HLS
master - the packaging half of ABR, no transcoding. The first source is the
reference (audio + subtitles for every variant, from `v1/`); the others are
packaged `Options.VideoOnly`. Every variant gets its real
`BANDWIDTH`/`RESOLUTION`/`CODECS` in the top `master.m3u8`. Sources should share
GOP cadence for seamless switching. A combined **DASH** `manifest.mpd` (one
video AdaptationSet, a Representation per variant) is written at the top level
too **when the variants are segment-aligned** (DASH shares one SegmentTimeline
across a switch set); otherwise only each variant's own `v{k}/manifest.mpd` is
written. Variants may be Matroska/WebM or progressive/**fragmented** (CMAF)
MP4 - a pre-encoded ladder already in fragmented MP4 is read directly.

#### Block-ordered sources

A source laid out in single-track blocks (a two-input remux with a large
interleave delta writes minutes of video, then the same minutes of audio)
puts the audio of an instant megabytes past its video. The plan's first walk
into such a region still traverses the block to reach every track, but it
records where each track's window opens; from the next window on, tracks that
open far apart (further than a window's worth of bytes, in different clusters)
are read as one short walk each from their own block - the same bytes as the
linear walk, and as `RemuxToHLS`. Measured: 46x the file read for 9-minute
blocks before, 2.2x after; interleaved sources keep their single walk (1.04x).
A seek into an unvisited region pays one traversal. The master's `BANDWIDTH`
(and the MPD's `bandwidth`), estimated from the bytes between two video
keyframe clusters, is guarded against this layout too: a span past three
times the median rate is checked in the file (its cluster headers - a
timestamp stepping back marks the foreign block) and, when confirmed,
replaced by the segment's worth at the median rate with the removed bytes
handed back to every segment at their average rate; measured within 0.4 % of
the full pass on a real block-ordered file, unchanged on interleaved ones.

### On-demand ABR (`mp4.PlanABR`)

```go
plan, err := mp4.PlanABR(ctx, []string{"1080p.mp4", "720p.mp4"}, mp4.Options{SegmentMs: 6000})
data, contentType, err := plan.Resource(ctx, "v2/seg00042.m4s")
```

The on-demand counterpart of `RemuxToABR` (as `PlanHLS` is to `RemuxToHLS`):
nothing is pre-generated. `plan.Resource(ctx, name)` builds `"master.m3u8"`,
`"manifest.mpd"` (the combined DASH manifest, present only for segment-aligned
variants) or any `"v{k}/<name>"` when asked, byte-identical to the file
`RemuxToABR` would have written; `plan.Resources()` lists them all. One handler serves the whole
ladder - ideal for a per-request media server, and with an httpfs source each
variant transfers only the ranges a viewer watches. In the browser, the WASM
`openABR(inputs[])` exposes the same over `Uint8Array` or `Blob` variants (see
wasm.md).

### DASH manifest over external CMAF fragments (`mp4.DASHFromCMAF`)

```go
mpd, err := mp4.DASHFromCMAF(ctx, mp4.CMAFPresentation{
	Video: []mp4.CMAFRepresentation{
		{Dir: "stream/v1", Init: "init.mp4", Segments: segs1, URLPrefix: "v1/"},
		{Dir: "stream/v2", Init: "init.mp4", Segments: segs2, URLPrefix: "v2/"},
	},
	Audio: []mp4.CMAFRepresentation{
		{Dir: "stream/a1", Init: "init.mp4", Segments: segsA, URLPrefix: "a1/"},
	},
})
```

The multi-rung `manifest.mpd` for CMAF fragments an **external encoder**
already produced - `init.mp4` + `.m4s` media segments per quality rung, with
optional audio renditions - without re-packaging or copying anything. Each
`CMAFRepresentation` names its files (`Dir`, `Init`, `Segments` in playback
order) and how the manifest references them (`URLPrefix`, then
`Options.RewriteURL` as for every other URI); everything else is read from the
files: codecs (RFC 6381 strings from the init's sample entries), dimensions,
frame rate, sample rate, language, each track's native timescale, and the
exact tick span of every segment (`tfdt` + `trun` durations from the `moof`;
`mdat` is never read). `ID` and `Bandwidth` are optional overrides; the
default bandwidth is the peak segment bitrate from the file sizes, as the
packager's own manifests report.

`Video` is the switch set - one AdaptationSet, one Representation per rung,
best first. It is **validated before anything is emitted**: every rung must
have the same segment count, every segment N must cover exactly the same
time span in every rung (compared in ticks across differing timescales, no
tolerance), and every rung must carry the same kinds of tracks. A mismatch is
an error naming the rung, the segment and both spans, with the remedy
(re-encode on the same fixed GOP and forced keyframe times, or publish each
rung as its own manifest) - a DASH player switching quality fetches segment N
of the new rung expecting it to cover the same time as segment N of the old.
The AdaptationSet then carries `segmentAlignment="true"`, and
`startWithSAP="1"` when every segment opens on a sync sample. Each `Audio`
entry is its own AdaptationSet (audio is selected by language, not switched).
A rung whose init carries both a video and an audio track (muxed segments) is
described as such, its `codecs` listing both.

Segment names that count up by one (`seg00001.m4s`, `seg00002.m4s`, …) are
addressed with a `SegmentTemplate` (`$Number%05d$`, `startNumber`) under the
`isoff-live` profile; any other naming with a `SegmentList` of explicit
`SegmentURL`s under `isoff-main`. Either way the timeline is an explicit
`SegmentTimeline` in the track's timescale, run-length encoded. Segments out
of order or overlapping, a segment with no `moof` for the track, a truncated
box, an init without `mvex`, a missing file - each is refused with the
representation and file named. Encryption is not described
(`Options.CENC`/`Options.Encrypt` are ignored). CLI: `mkvgo cmaf-mpd`.

`mp4.HLSFromCMAF(ctx, p, opts...)` is the HLS side of the same
`CMAFPresentation`: it returns the playlists keyed by file name -
`"master.m3u8"` (audio group + one `EXT-X-STREAM-INF` per rung with its real
`BANDWIDTH`/`RESOLUTION`/`FRAME-RATE`/`CODECS`) and `"<id>.m3u8"` per
representation (`EXT-X-MAP` on the init, one `EXTINF` per segment from the
same tick spans) - all meant for the directory the DASH manifest sits in, so
one `URLPrefix` serves both. HLS carries one playlist per rung and has no
shared timeline, so it does not require the rungs to be segment-aligned (a
switch realigns on the next segment); every representation is still checked
on its own. The first audio representation is `DEFAULT=YES` (an external
init's track flags say "enabled", not "default"). CLI: `mkvgo cmaf-hls`.

Across every DASH manifest mkvgo writes (`RemuxToHLS`, `RemuxToABR`/`PlanABR`,
single-file, `DASHFromCMAF`) and every HLS master, a track's language is its
`Track.ResolvedLanguage()` - the BCP-47 tag (`elng` box, Matroska
`LanguageBCP47`) when present, else the legacy three-letter code, and no
`LANGUAGE`/`lang` when the track stores neither (the Matroska default "eng"
is `Container.TrackLanguage`, what the probe JSON reports) - and each
audio Representation carries an `AudioChannelConfiguration` element when the
channel count is known: the Dolby scheme
(`tag:dolby.com,2014:dash:audio_channel_configuration:2011`, channel mask of
the conventional layout, e.g. `F801` for 5.1) for AC-3/E-AC-3, the MPEG scheme
(`urn:mpeg:dash:23003:3:audio_channel_configuration:2011`, the count) for every
other codec, and the count too for a Dolby channel count with no single
conventional layout (7). Every audio and subtitle AdaptationSet also carries a
`<Label>` with the track name when it has one (the HLS master's `NAME`), and
every audio Representation its real `bandwidth` (from its samples, else the
container's `BPS`/`btrt` figure, 0 only when unknown). On the HLS side each
`EXT-X-MEDIA` audio rendition declares `CHANNELS` when the count is known.

Every manifest - `to-hls`, the on-demand plan, ABR, concat, `HLSFromCMAF`, the
DASH MPDs - says the same of a track, from one set of helpers
(`mp4/manifest_attrs.go`):

- Audio groups: one HLS audio group per codec, Atmos apart (`aud-ac-3`, `aud-mp4a.40.2`, `aud-ec-3-joc`)
  when every language is in every group - a player chooses among the group its
  variant names (`AUDIO`, RFC 8216 4.3.4.2), so a French AAC beside an English AC-3 stays one group `aud`
  - one variant per group whose `CODECS` names the video and that group's
  codecs, and whose `BANDWIDTH` counts the video and the heaviest audio track
  of that group; one `DEFAULT=YES` per audio group, at most one in the
  subtitle group; every `NAME` unique in its group (" 2", " 3" on a collision).
- Source track: every audio and subtitle `EXT-X-MEDIA` carries
  `X-MKVGO-TRACK="<n>"`, the identifier the source file gives the track - the
  Matroska TrackNumber, the MP4 `tkhd` track_ID, `Track.FileTrackID` in the
  probe - a client attribute players ignore (RFC 8216). It is read from the
  file, never assigned: the same whatever mkvgo keeps or drops and whatever
  its version (an MP4's `Track.ID` is its position, 1, 2, ..., among the tracks
  `mp4.OpenMeta` lists, and shifts when that list changes). An integrator pairs a rendition
  with its own track by it, whatever the `NAME` or the group. `HLSFromCMAF`
  has none: each of its representations is a file of its own. The DASH
  video Representation's `bandwidth` is the video alone.
- Video range: `VIDEO-RANGE=PQ` or `HLG` from the transfer characteristics or
  the Dolby Vision base layer (SDR, the default, is left unsaid); the DASH
  video AdaptationSet carries the CICP `SupplementalProperty` elements
  (`ColourPrimaries`, `TransferCharacteristics`, `MatrixCoefficients`). A
  cross-compatible Dolby Vision stream (bl_signal_compatibility_id 1, 2 or 4: profile 8.1, 8.2, 8.4, 10.1, 10.2, 10.4) adds
  `SUPPLEMENTAL-CODECS`, e.g. `"dvh1.08.06/db1p"`.
- Dispositions: `CHARACTERISTICS` in HLS (audio description, hard of hearing,
  SDH subtitles; a forced subtitle says `FORCED=YES`; HLS defines no
  characteristic for a commentary), `Accessibility` and `Role` in DASH (`main`,
  `commentary`, `description`, `caption`, `forced-subtitle`, `subtitle`).
- Dolby Atmos (E-AC-3 JOC, read from the stream's `addbsi` and written into
  the `dec3`): `CHANNELS="16/JOC"` (the object complexity index) in HLS, the
  `tag:dolby.com,2018:dash:EC3_ExtensionType:2018` property in DASH.

A `CMAFPresentation` with `Audio` only (no `Video`) is valid for both
functions: an audio-only manifest, one AdaptationSet per representation in
DASH, one audio-only variant per representation in the HLS master.

### Forensic A/B session watermarking (`mp4.PlanWatermark`)

```go
wm, err := mp4.PlanWatermark(ctx, "titleA.mkv", "titleB.mkv", mp4.Options{SegmentMs: 6000})
seg, err := wm.Segment(ctx, n, sessionBit(n)) // A or B for this viewer
```

Two GOP-aligned encodes of one title (A and B, encoded so their segment
boundaries, timeline and decoder config match but their samples differ
imperceptibly) are served as ONE ordinary HLS presentation whose per-segment
bytes are drawn from A or B according to a per-viewer bit pattern. A leaked
copy - even re-recorded off a screen and re-compressed - then carries a binary
signature identifying the session that played it. No re-encode: `PlanWatermark`
verifies the two variants are spliceable (identical init, same segment count and
durations) and routes each segment to A or B; the manifest is identical for
every viewer, so one plan serves everyone and only the per-segment A/B bit
differs. `wm.SegmentForPattern(ctx, n, pattern)` reads bit n of a session's code
directly (LSB-first per byte). `wm.Resource(ctx, name)` serves, by the name the
playlists give it, what every session shares: the playlists, the init segments,
the audio and subtitle renditions and the I-frame stream the master names (a
video segment is refused there: it has a variant). `ForensicPlan` has the same
method.

mkvgo supplies the mechanism; the **code assignment** - which session gets which
pattern, and collusion-resistant codes (e.g. Tardos) so colluding leakers cannot
erase or frame - is policy the caller owns and passes in at serve time. The WASM
`openWatermark(a, b)` and the CLI `watermark-segment` expose the same. Encryption
is not combined with watermarking in this version (encrypt the served bytes at
the edge).

### Single-source forensic watermarking (`mp4.PlanForensic`)

**Experimental session marking, robust neither to collusion nor to
re-encoding.** Which frame variant B drops is decided without a key: a lone
viewer holding variant A segments derives their B with the same rule and
erases the pattern, and viewers comparing their segments see which carry a
bit. It tells honest sessions apart; it does not trace a leak by a viewer who
means to hide it.

```go
fp, err := mp4.PlanForensic(ctx, "title.mkv", mp4.Options{SegmentMs: 6000})
seg, err := fp.Segment(ctx, n, sessionBit(n)) // A, or the derived B
carrier, err := fp.Distinct(ctx, n)           // does segment n carry a bit?
```

`PlanWatermark` needs two encodes; `PlanForensic` derives variant B from ONE
source, with no encoder: each variant-B segment has a single disposable H.264
frame removed at the sample level (`nal_ref_idc == 0` - a frame nothing
references, so decoding stays clean and the viewer sees at most a one-frame
hold). The removal is timing-compensated - the dropped sample's duration is
absorbed by its predecessor - so the manifest, the `#EXTINF` durations and the
decode timeline of every following segment are byte-identical to variant A's.
The difference lives in the coded samples and survives a remux; it does not
survive a re-encode (that robustness class needs a perceptual watermark, out
of scope for a muxer).

Not every segment is a carrier: `Distinct(ctx, n)` reports whether segment n's
variants differ (a segment with no disposable frame yields no bit); a reliable
signature wants a healthy number of carriers, so fall back to the two-encode
`PlanWatermark` when a source reports few. H.264 only in this version.
The serve surface mirrors `WatermarkPlan` (`Segment`, `SegmentForPattern`), so
swapping between the two is a construction-site change. The WASM
`openForensic(input)` and the CLI `forensic-segment` expose the same.

`mp4.DropNonRefSample(segment)`, the building block, is deprecated: exported,
it hands anyone holding a variant A segment the variant B, which erases the
mark. Serve through `ForensicPlan`.

### Gapless multi-file sessions (`mp4.RemuxConcatToHLS` / `mp4.PlanConcat`)

```go
err := mp4.RemuxConcatToHLS(ctx, []string{"ep01.mkv", "ep02.mkv", "ep03.mkv"}, "stream/", mp4.Options{SegmentMs: 6000})

plan, err := mp4.PlanConcat(ctx, []string{"ep01.mkv", "ep02.mkv", "ep03.mkv"}, mp4.Options{SegmentMs: 6000})
data, contentType, err := plan.Resource(ctx, "p1/seg00042.m4s")
```

Plays several sources - e.g. consecutive episodes - as one continuous HLS
session: a single `master.m3u8`/`playlist.m3u8`/`audioN.m3u8`[/`subN.m3u8`]
spanning every source, with no player reload and no session boundary. This is
the concatenation twin of `RemuxToABR`/`PlanABR`: a composition of per-source
`HLSPlan`s, not quality variants of the same content.

Each source packages into its own `p0/`, `p1/`, `p2/` … exactly like
`RemuxToHLS`/`PlanHLS` would on its own: no re-timestamping, no copy. The
concatenated playlists reference those parts' segments directly, with
`EXT-X-DISCONTINUITY` marking each boundary - HLS's own "new timeline starts
here" signal, and the reason a part's segments stay byte-identical to its own
standalone packaging whether played concatenated or alone.

**Compatibility contract.** Every source must share the same video codec
family (same RFC 6381 codec string prefix) and the same kept-audio layout
(count, codec, language, in order); `RemuxConcatToHLS`/`PlanConcat` check this
from track metadata alone, before anything is written or planned, and refuse
with a precise error listing every mismatch otherwise. Subtitles are softer:
they ride along only when every source exposes the same rendition layout
(count/language/name/forced) - checked via `Options.OnDrop` otherwise, leaving
the video/audio concatenation intact. Where subtitles do ride along, their
cue times are shifted onto the concatenated timeline by the cumulative
duration of the sources before them - the one place concat rewrites content,
since WebVTT cue times (unlike the CMAF fragments) are not reset by
`EXT-X-DISCONTINUITY`.

`ConcatPlan.Resource(ctx, name)` builds `"master.m3u8"`, `"playlist.m3u8"`,
`"audio{j}.m3u8"`, `"sub{j}.m3u8"`/`"sub{j}.vtt"`, or any `"p{k}/<name>"`
(`k` 0-based) for a specific part's own resource, byte-identical to the file
`RemuxConcatToHLS` would have written; `ConcatPlan.Resources()` lists them
all. `ConcatPlan.Open(ctx, name)` returns the same bytes through a
`ResourceHandle` (exact `Size` first, then `WriteTo`/`WriteRange`): a
`"p{k}/<name>"` resource is part k's own `HLSPlan.Open`, so its media segments
stream from that part's source, while the concatenated playlists and the
shifted subtitles come back whole; `mkvhttp.Handler` uses it on its own.
`ConcatPlan.NumParts()`/`ConcatPlan.Part(k)` expose the underlying
per-source `HLSPlan`s directly.

**v1 limits.** `Options.Encrypt`, `Options.CENC` and `Options.SingleFile` are
refused explicitly (under CENC every part would restart its sample IVs under
the same key). No combined DASH manifest is emitted: DASH shares one
`SegmentTimeline` per AdaptationSet, and independent per-part timelines have
nothing to share it over (the same non-aligned rationale as `RemuxToABR`'s
combined manifest). No combined I-frame playlist either; each part's own
trick-play, if any, is not carried forward into the concatenated session.

### Non-goals of the streaming stack (evaluated)

Two features were evaluated and deliberately not implemented:

- **LL-HLS (low-latency HLS).** Partial segments, blocking playlist reloads
  and preload hints exist to shave seconds off a *live* glass-to-glass
  latency. mkvgo packages *files* (VOD): every playlist is `PLAYLIST-TYPE:
  VOD` with `ENDLIST`, where LL-HLS mechanics add complexity and change
  nothing for the viewer. A live ingest pipeline (encoder → packager) is a
  different product; the CMAF fragment builders here would be reusable if
  one ever existed.
- **Multi-period DASH.** Periods model *discontinuities* (ad insertion,
  splicing). Mapping chapters onto periods forces players to tear down and
  rebuild decoders at every chapter mark - worse seeking for zero viewer
  benefit. Chapters are already carried in the progressive MP4 remux
  (`chpl` + QuickTime chapter track); players read chapter UIs from there,
  and DASH VOD stays single-period.

### Securing HLS delivery

```go
opts := mp4.Options{
    Encrypt: &mp4.HLSEncryption{
        Key:    key,                                  // 16 bytes; never written to the output
        KeyURI: "https://api.example.com/key?title=42", // what EXT-X-KEY advertises
    },
    RewriteURL: func(name string) string {            // URL templating / token signing
        mac := hmac.New(sha256.New, secret)
        mac.Write([]byte(name + expiry))
        return name + "?e=" + expiry + "&sig=" + hex.EncodeToString(mac.Sum(nil))
    },
}
```

`Encrypt` AES-128-encrypts every media segment (whole-segment CBC, PKCS#7,
IV = segment sequence - RFC 8216) in both `RemuxToHLS` and `PlanHLS`; the two
modes produce identical ciphertext. Init segments and subtitles stay clear;
the DASH manifest is withheld (AES-128 is an HLS mechanism). The key is only
ever advertised (`KeyURI`), never stored - authenticating that endpoint is the
server's access control.

**Key rotation** (compartmentalization: a leaked key decrypts only the periods it serves). Set `RotateEverySegments` and
a `Keys`
`[]HLSKey` list instead of the single `Key`: the key changes every N segments,
cycling through `Keys`, so a leaked key decrypts only the periods it serves
rather than the whole video. The media playlist then carries a fresh `EXT-X-KEY` at
each boundary and each segment is encrypted with its period's key. The schedule
is a pure function of the segment index, so `RemuxToHLS` and `PlanHLS` still
agree byte for byte.

```go
Encrypt: &mp4.HLSEncryption{
    RotateEverySegments: 10, // new key every 10 segments, cycling through Keys
    Keys: []mp4.HLSKey{
        {Key: keyA, KeyURI: "https://api.example.com/key/a"},
        {Key: keyB, KeyURI: "https://api.example.com/key/b"},
    },
},
```

`RewriteURL` rewrites every URI the playlists and the MPD reference. Resource
names stay canonical: the server strips its decoration (query token, prefix)
before calling `plan.Resource(ctx, name)`, and verifies the signature - the
hook makes every segment URL individually signed and expirable.

### Common Encryption (CENC)

```go
opts := mp4.Options{
    CENC: &mp4.CENCOptions{
        Scheme: "cenc",                        // or "cbcs"
        Key:    key,                            // 16 bytes; never written to the output
        KeyID:  kid,                            // 16 bytes; tenc's default_KID
        IV:     iv,                             // cenc: 8 or 16 bytes (a 16-byte IV's last 8 bytes at most ffffffff00000000); cbcs: 16 (a full AES block)
        KeyURI: "https://api.example.com/key",  // what an EME-capable player resolves via its DRM path
        PSSH:   [][]byte{myPSSHBox},            // optional, copied verbatim into the init's moov
    },
}
```

Sample-level Common Encryption (ISO/IEC 23001-7) for the fMP4/HLS/DASH
pipeline: packaging only, with a caller-supplied key -- no license server, no
DRM handshake.

**One key per content.** Give each content its own `Key` and `KeyID`, and a
new pair when its file is rewritten (a reindex, a remux): mkvgo keeps the IVs
of one content apart, it cannot see the others. Under `"cenc"` two contents
sharing a key share IVs wherever their samples sit at the same place in their
files, and that keystream reuse leaks plaintext; a different base IV alone
does not prevent it. Keeping the pairs is the key store's job, as in any DRM.

Two schemes:

- **`"cenc"`** -- AES-CTR, a per-sample Initialization Vector (the caller's base
  IV plus where the sample's bytes sit in the source -- the same place for
  `RemuxToHLS`, `Resource` and `Open`, whatever order the segments are asked in,
  so a sample's ciphertext is the same between them). One place holds one
  sample, so no two different samples of a track share an IV. Every track
  shares the key, so each track but the video adds its own value to the IV's
  top byte, and each ABR variant past the first its index times 2^48: no two
  samples of a presentation share an IV. A sample with no place in the source
  (a frame an `Options.FrameConverter` converted), or one 2^48 bytes or more
  into it, is refused: package such a source with `"cbcs"`. No pattern: every
  protected byte is encrypted.
- **`"cbcs"`** -- AES-CBC with a constant IV and, on video, a
  1-encrypted:9-clear 16-byte-block pattern per NAL unit's protected region
  (CBC state resets at each NAL); audio has no pattern (whole sample
  encrypted). A trailing partial block (< 16 bytes) is always left clear.

Subsample encryption (video) keeps the bytes a decoder/CDM must read in the
clear and protects the rest, per each codec's convention:

- **H.264/HEVC** (length-prefixed NALs, the length field size taken from the
  CodecPrivate): a NAL unit that is not a coded slice (parameter sets, SEI,
  access unit delimiter, Dolby Vision RPU) stays clear whole; a slice keeps its
  length field, NAL header and slice header clear and its slice data protected
  (ISO/IEC 23001-7 3rd edition, CMAF). Under `cenc` a slice's protected bytes
  are a whole number of 16-byte blocks, the remainder joining the clear bytes
  in front; under `cbcs` they start right after the slice header. A slice
  header is read against the parameter sets of the CodecPrivate, then those the
  segment carries in band, in decode order - per segment, so a segment packaged
  alone reads what a full pass reads: a parameter set redefined in band must be
  repeated with the next segment's keyframe (encoders that redefine them do).
  Slice groups (FMO), multi-layer HEVC and the HEVC screen content profile are
  refused.
- **AV1**: the OBU header, its leb128 size and the `frame_header_obu()` bits
  (rounded up to a byte) stay clear, the tile data is protected. Combined
  `OBU_FRAME` is handled by parsing `frame_header_obu()` against the segment's
  sequence header (a per-segment stateful parse - the segment opens on a
  keyframe carrying the sequence header). `OBU_TILE_GROUP` payloads are
  protected whole (single-tile assumption).
- **VP9**: each frame's uncompressed header stays clear, the compressed header
  and tile data are protected; a superframe index is clear. Inter frames that
  reuse a reference frame's dimensions are resolved from the segment keyframe
  (per-segment stateful parse).

AV1 and VP9 decrypt and decode in a real EME player (verified with Shaka Player +
Clear Key in headless Chromium). H.264 and HEVC decrypt to the source's exact
packets under both schemes, on several encoders' output. Their current layout
(slice headers clear, since 0.61.0) is played back with Clear Key: H.264
cenc/cbcs in Chrome and Firefox; HEVC cenc/cbcs only in Chrome on Windows (GPU
decoding), Firefox not tested (browser limit). Nothing is proven on FairPlay or
on hardware CDMs. AV1/VP9 fail loud rather than mis-protect on
the frame constructs the parsers do not yet cover (e.g. multi-tile tile groups,
some AV1 short-signalled reference frames), so a stream that cannot be split
correctly is refused, never served clear-but-signalled-protected. Audio (and
any non-subsample codec) is encrypted whole-sample. The init segment's
sample entry is wrapped `avc1`/`hvc1`/`mp4a`/… → `encv`/`enca` with a `sinf`
box (`frma`/`schm`/`schi`>`tenc`); each fragment carries `senc`/`saiz`/`saio`
describing the per-sample auxiliary information.

Signaling: HLS media playlists (video and audio) carry `EXT-X-KEY`
(`METHOD=SAMPLE-AES-CTR` for cenc, `METHOD=SAMPLE-AES` for cbcs,
`KEYFORMAT="identity"`); no I-frame playlist is emitted (its fragments would
carry keyframes in the clear). Unlike `Encrypt`, a CENC presentation
still gets a `manifest.mpd`, with a `ContentProtection` element
(`urn:mpeg:dash:mp4protection:2011`, carrying `cenc:default_KID`) on the video
and audio AdaptationSets.

Mutually exclusive with `Encrypt` and (in this version) `SingleFile`.
`KeyURI` is required: left empty, the plan is refused, since the only
fallback is a `data:` URI embedding `Key`, the raw key in the playlist text.
`InlineKey: true` asks for that fallback on purpose, for local testing.

### MP4 → MKV

```go
err := mp4.RemuxFromMP4(ctx, "in.mp4", "out.mkv")
```

Reads `avc1`/`avc3`, `hvc1`/`hev1`, `av01`, `vp09`, `mp4v` (MPEG-4 Part 2 → `V_MPEG4/ISO/ASP`, its `esds`
DecoderSpecificInfo the CodecPrivate), `mp4a` (AAC, MP3 or DTS, by `esds` object type), `Opus`, `ac-3`, `ec-3`, `mlpa`
(TrueHD → `A_TRUEHD`), `alac` (→ `A_ALAC`, the 24-byte ALACSpecificConfig), `fLaC`, `tx3g` (→ SRT) and `wvtt` (→
WebVTT). Every configuration record is carried in the form the target container specifies, never as the source's: a
`vp09` entry's `vpcC` becomes the Matroska VP9 Codec Feature Metadata records (profile, level, bit depth, chroma; its
colour goes to the Colour element), `dOps` becomes an `OpusHead`, `dfLa` gets its `fLaC` marker back; the reverse remux
turns an `OpusHead` into a `dOps`, feature metadata or a missing CodecPrivate into a `vpcC` derived from the first
keyframe, and refuses a CodecPrivate that is not the record its box would claim (an Annex-B parameter-set stream where
an `avcC` is expected, a bare OBU where an `av1C` is) rather than wrap it and produce an MP4 no player decodes. An
`avcC`/`hvcC` that carries no parameter sets (they travel in the samples) is declared as such: the sample entry and
codec string are `avc3`/`hev1`, not `avc1`/`hvc1`. Colour code points, chapters, the movie title (`udta/meta/ilst/©nam`
→ `Info.Title`), the other global tags (`©ART`/`©alb`/`©gen`/… → `Tags`) and per-track names (`udta/name`, else an
`hdlr` name that is not a muxer's default → `Track.Name`; the `hdlr` name itself is `Track.HandlerName`, the probe
JSON's `handler_name`, and a muxer's default is never a title: a control character, the track type's fourcc, a `Handler`
or `Handle` suffix, a single word tagged with `@` or `#`, a bare media word such as `Video`, a known tool name - a title
with spaces, as HandBrake writes them, stays one) round-trip back to Matroska - and back out to MP4 with `RemuxToMP4`.
Audio decodes bit-identically across the round trip for AAC/AC-3/E-AC-3/FLAC; Opus and MP3 stay in sync (the Opus
pre-skip travels as the edit list <-> `CodecDelay`, like AAC; MP3's delay is handled by the decoder from the bitstream).
PCM entries (`twos`, `sowt`, `raw `, `in24`/`in32`/`fl32`/`fl64` with the `enda` byte order, `ipcm`/`fpcm` by their
`pcmC`, the QuickTime version 2 `lpcm`) become `A_PCM/INT/BIG`, `A_PCM/INT/LIT` or `A_PCM/FLOAT/IEEE` with the bit
depth, their one-frame samples gathered into blocks of at most 1024 frames that never cross a chunk - the packets the
mainstream demuxer reads such a track in, so the remux is packet-identical. The one rule of every remux, in both
directions: an audio or video track Matroska cannot carry - an encrypted one (`encv`/`enca`; `Track.Encryption` names
the scheme), a sample entry with no Matroska form (MPEG-H, AC-4, IAMF, AMR, a PCM layout Matroska has no form for;
MPEG-4 Part 2, TrueHD and ALAC are carried, as the mainstream muxer carries them, and `RemuxToMP4` writes them back),
one whose configuration is not what its codec needs - fails the remux by name unless `Options.SkipUnsupported` drops it
(reported via `OnDrop`); a subtitle track it cannot carry (TTML `stpp`, VobSub, an encrypted one) never fails the
remux and is dropped with its reason, like `RemuxToMP4` drops ASS or PGS; non-audio/video/subtitle tracks and still
pictures are dropped. A fragmented source's duration is its `mehd`'s, else the end of its latest track, a track ending
where it starts plus what its fragments' samples last (one whose first sample carries a composition offset, without an
edit list, starts that much after zero); a source without samples (an initialisation segment) is refused. An
incomplete source (its `moov` intact, its sample tables placing media past the end of the file) remuxes what arrived and
is reported once through `Options.OnTruncated` (`Truncation`: the file size, how far the media that arrived plays, the
declared duration), so a caller can tell that output from the whole file's. `RemuxToMP4` and `RemuxToHLS` report the
same way a Matroska that stops before the end its Segment declares (a Segment of unknown size declares none), and
`RemuxToHLS` an MP4 cut short.

#### Subtitles

`RemuxToMP4` never lets a subtitle block the remux:

- **SRT** (`S_TEXT/UTF8`) and **WebVTT** (`S_TEXT/WEBVTT`, and the WebM-era `D_WEBVTT/*` ids) are carried as `tx3g`
  timed text by default - the only MP4 subtitle form read universally. Inline markup is stripped.
- **`Options.NativeWebVTT`** carries WebVTT losslessly as native `wvtt` (ISO/IEC 14496-30) instead: cue settings and
  markup are preserved and Apple/Safari/CMAF read it, but many mainstream demuxers do not - so it is opt-in.
- **`Options.FlattenStyledSubs`** carries ASS/SSA (no native MP4 form) as `tx3g`, stripping the dialogue framing and
  override tags. Lossy: styling/positioning/karaoke is discarded. Without it, ASS/SSA are dropped (reported via
  `OnDrop`).
- Bitmap subtitles (PGS/VOBSUB) have no MP4 timed-text form and are dropped.

`Options` also carries `FS` (custom filesystem) and `Progress` (callback), like the other operations. A fully-specified
call:

```go
err := mp4.RemuxToMP4(ctx, "in.mkv", "out.mp4", mp4.Options{
    FastStart:       true, // moov before mdat (progressive HTTP)
    SkipUnsupported: true, // drop e.g. Vorbis instead of failing
    Progress: func(done, total int64) {
        fmt.Printf("\r%d / %d bytes", done, total)
    },
    OnDrop: func(d mp4.DroppedTrack) {
        fmt.Printf("dropped track %d (%s): %s\n", d.ID, d.Codec, d.Reason)
    },
})
```

`RemuxFromMP4`, `ForEachBlock` and `WalkBlocks` report every track they leave out through `Options.OnDrop`, one
`DroppedTrack` (`mkv.DroppedTrack`: the MP4's own track ID, type, codec, reason) each, subtitles Matroska has no form
for and non-media tracks (cover art, timecode) included: the callback is the list of what the output lacks.
`Options.Strict` fails them by name on any such track instead, whatever `SkipUnsupported` says. A probe says the same
ahead of time: `Track.Unsupported` on an MP4 track is the reason the remux would drop or refuse it by, `""` for one it
carries.

The other direction follows the same rule: `RemuxToMP4`, `RemuxToHLS` and its variants, `PlanHLS` and the growing plan
report every Matroska track they leave out through `Options.OnDrop` (a subtitle the output has no form for, a secondary
video track in HLS, an encrypted or unsupported codec under `SkipUnsupported`), and `Options.Strict` fails them by name
on any of them. HLS no longer reports an ASS track dropped with the MP4 reason while carrying it as a WebVTT rendition:
a target reports its own drops only. `Split`, `Join`, `Mux`, `Merge`, `MergeSubtitle` and the concatenations
(`RemuxConcatToHLS`, `PlanConcat`) follow the same rule for the non-media tracks and the subtitles they leave out, so
`Strict` means one thing across the package. `mp4.TracksCarriage(c, opts...)` says ahead of time, per track and per
target (`Carriage.MP4`, `Carriage.HLS`: `""` or the reason), what the two would do, by running their own planning
head-only.

The same two operations are exposed on the CLI as `mkvgo to-mp4` and
`mkvgo from-mp4` (see [cli.md](cli.md)).

### Probe MP4 metadata (no remux)

To read an MP4's codecs, colour, chapters and duration without converting it, use the metadata-only probe - the
counterpart of `matroska.OpenMeta` for MKV. It parses only the `moov` box and never reads sample data (`mdat`) - except
the titles of a QuickTime chapter track when the file has no `chpl`, contiguous samples in one read - or writes an
output file, so it is fast and bounded regardless of file size - the path to use when indexing or scanning a library.

```go
c, dropped, err := mp4.OpenMeta(ctx, "video.mp4")  // *mkv.Container, []mp4.DroppedTrack
fmt.Println(c.DurationMs, "ms")
for _, t := range c.Tracks {
    fmt.Printf("  #%d %s %s %s default=%v\n", t.ID, t.Type, t.Codec, t.Language, t.IsDefault)
}
for _, d := range dropped { // cover art / non-media tracks not in c.Tracks
    fmt.Printf("  dropped (file track %d) %s: %s\n", d.ID, d.Codec, d.Reason)
}
```

A dropped track's `ID` is the file's own `tkhd` track ID, where a `c.Tracks` entry's `ID` is its position (1, 2, ...) and
its `FileTrackID` the `tkhd` track ID: match a dropped track against `FileTrackID`, not `ID`.

The second return value lists tracks present in the file but not in `c.Tracks` - cover art / attached pictures and
non-media tracks (hint, timecode, metadata) - so a probe can account for every stream probers report; it is nil when
every track was carried. Every media track is in `c.Tracks`, whatever `RemuxFromMP4` can do with it: a track of a codec
mkvgo cannot carry is described by its raw fourcc (`Track.Codec`) with what its entry states (language, duration,
channels and rate, picture size), and a protected entry (`encv`/`enca`) is read through its original format with
`Track.Encryption` naming the scheme (`cenc`, `cbcs`); the probe never depends on the remux's capabilities.

`OpenMetaWithFS(ctx, path, fs)` runs it against a custom filesystem, and `ReadMeta(ctx, r, path)` reads from an
`io.ReadSeeker` (the `moov` box may sit after the media, so seeking is required). Info, Tracks, Chapters, DurationMs and
(for MP4) file-level Tags / `Info.Title` are populated; `Attachments` holds the `covr` cover art when the file has one, and Cues are left nil. The probe and `RemuxFromMP4`
build their metadata from the same code, so they report identical tracks, chapters and duration. Two readings differ
from a prober's on purpose. The duration is the presentation the file states - an edit list's segments when one is
present, else the media - and does not add a stream's start offset (a video track whose first frame shows at 0.12 s
through its composition offsets lasts what its samples cover; a prober adds the 0.12 s). A track with several sample
descriptions of different sizes (a resolution change inside the stream) reports the first one's width and height, the
description its first samples use; a prober reports what it decoded.

#### Track metadata fields

Each `Track` carries the stream metadata probers report, read head-only from the container headers and codec
configuration (no frame decode). Most map directly to a standard prober stream field; the derived display strings are
helper methods, mirroring `ColorSpaceName()` etc.

| `Track` field / method | conventional prober field | Source |
|---|---|---|
| `Codec` / `CodecLongName()` | `codec_name` / `codec_long_name` | container codec id. `Codec` keeps mkvgo's own short names (`srt`, `pgs`, `vfw`...) and the raw Matroska CodecID where it has none; `Track.FFprobeCodecName()` gives the prober's `codec_name` for the track, resolving what the CodecID alone cannot say - a `V_MS/VFW/FOURCC` track by its FourCC, PCM by its bit depth - and returns the raw CodecID, never a guess, for what it cannot resolve. `FFprobeCodecName(name)` is the same lookup by name only; `Container.TrackCodecName(t)` adds what only the container knows: an MP4 timed-text (`tx3g`) track, which mkvgo reads as `srt`, is `mov_text` (the probe JSON's `codec_name`). |
| `Language`, `LanguageBCP47` | `tags:language` | `mdhd`/`elng`, Matroska language |
| `Container.TrackLanguage(t)` / `Track.ResolvedLanguage()` | `tags:language` | Two resolutions of the same elements. Both take `LanguageBCP47` over `Language`. `Container.TrackLanguage` also applies the Matroska default (RFC 9559: a Matroska or WebM track that stores neither is "eng"); it is the probe JSON's `resolved_language`, what a prober reports. `Track.ResolvedLanguage()` returns only what the file stores, "" otherwise. The HLS and DASH manifests use `ResolvedLanguage()`: a track that declares no language is often not English (a muxer that omits the element writes it for any language), and a `LANGUAGE="eng"` the file never stated would make a player that looks for English pick it; without the attribute the language is unknown, which is what the file says. `LanguagePresent` tells the two cases apart |
| `IsDefault`, `IsForced` | `disposition` | `tkhd` flags / DASH-role `kind`; Matroska flags |
| `DurationMs` | per-stream `duration` | MP4 `mdhd` (per-track; 0 for Matroska) |
| `Bitrate` | `bit_rate` | MP4 `btrt` / esds `avgBitrate` |
| `Width`, `Height` | `width`, `height` | sample entry / `PixelWidth` |
| `DisplayAspectRatio()`, `SampleAspectRatio()` | `display_aspect_ratio`, `sample_aspect_ratio` | MP4 `pasp` / Matroska `DisplayWidth` / H.264-HEVC VUI `aspect_ratio_info` (bounded rational reduction, prober-conventional) |
| `Rotation` | Display Matrix side data, which counts counterclockwise: `-Rotation` folded into [-180, 180) (`Rotation` 270 is side data 90, 90 is -90, 180 is -180) | MP4 `tkhd` matrix or Matroska `ProjectionPoseRoll` (which counts counterclockwise): the degrees **clockwise** (0/90/180/270) the decoded picture turns to display upright. Every remux writes it back: the `tkhd` matrix of MP4 and fMP4 init segments, `ProjectionPoseRoll` in MKV |
| `HFlip` | a Display Matrix whose first column is negated (`-display_hflip`); a vertical mirror is `HFlip` with `Rotation` 180 | a `tkhd` matrix with a negative determinant, or a Matroska pose with `ProjectionPoseYaw` 180 (horizontal) or `ProjectionPosePitch` 180 (vertical); the roll then counts the other way. The picture is mirrored, then turned `Rotation` degrees clockwise. Every remux writes it back: the same `tkhd` matrix, or `ProjectionPoseYaw` 180 with the roll |
| `FrameRate` | `r_frame_rate` | MP4 `stts`: the constant rate its deltas describe (deltas one tick apart, as 24 fps on a millisecond timescale, read as samples over ticks), snapped to a standard rate when one fits, else the delta most of its frames have / Matroska `DefaultDuration` |
| `EstimatedFrameRate` | `r_frame_rate` | Matroska without `DefaultDuration`: the rate the codec header in the CodecPrivate states (H.264/HEVC SPS VUI timing, MPEG-2 frame_rate_code), which wins over the rest; else NUMBER_OF_FRAMES / DURATION from the track's statistics tags when the read has them (snapped to a standard rate within 2e-4), else the one standard rate (23.976 to 120) the first video block timestamps fit, a frame to a grid slot, read only from bytes the head read already holds (the first HTTP response, a WebAssembly Blob window already read, the read buffer of a local file); nil when they fit none or several, as 24 and 23.976 on a few frames. `FrameRate` stays nil, so nothing written from the track (DefaultDuration, sample durations, `FRAME-RATE`) takes the estimate. The probe JSON reports it as `frame_rate` with `frame_rate_estimated: true` |
| `AvgFrameRate()` | `avg_frame_rate` | frame count ÷ duration (MP4 video; 0 for Matroska) |
| `FrameCount` | `nb_frames` | MP4 `stsz` count (0 for Matroska) |
| `Profile`, `Level` | `profile`, `level` | SPS (H.264 qualified by the constraint_set flags: `Constrained Baseline`, `Constrained High`, the `Intra` profiles) / hvcC / av1C; AAC `Profile` from the AudioSpecificConfig (`LC`, `HE-AAC`, `HE-AACv2`, `Main`, `LTP`...); a declared level outside the codec's level table (H.264 `level_idc`, HEVC `general_level_idc`, AV1 `seq_level_idx` 24..30) reads as absent; VP9: the CodecPrivate when the container carries one - a `vpcC`, or the Matroska VP9 Codec Feature Metadata records mkvmerge writes - else `Profile` from the keyframe header (in-band option) and `Level` derived from the picture size (`mkv.VP9Level` - VP9 carries no level in the bitstream, the value is what mkvgo's own MP4 remux declares in the `vpcC`; a declared level outside the level table is ignored the same way) |
| `PixelFormat` | `pix_fmt` | chroma subsampling + bit depth (SPS / av1C / vpcC) |
| `ScanType` | (scan type: `progressive` / `interlaced`) | Matroska `FlagInterlaced` / H.264 `frame_mbs_only_flag` = 1 gives `progressive`, 0 gives nothing (it allows field coding, a progressive stream may carry it) unless the in-band option finds proof in the samples / HEVC `general_progressive_source_flag`+`general_interlaced_source_flag` (hvcC header, so head-only even with an in-band SPS; both or neither set = unknown, unless the SPS VUI says every picture is a field, `field_seq_flag`, which is `interlaced`) / MPEG-2 `progressive_sequence` 1 in a CodecPrivate sequence extension (`progressive`) / `progressive` for VP8, VP9 and AV1 when the container states nothing - those codecs have no interlaced coding at all. Says how the pictures are coded, not which field comes first |
| `FieldOrder` | `field_order` | `progressive`, or `tt`/`bb`/`tb`/`bt` from the Matroska `FieldOrder` element (prober names: the first letter is the field stored first, so 9 is `tb` and 14 is `bt`), or `tt`/`bb` from an H.264 track's samples under the in-band option; `""` when the order is not stated. An order the source does not state is never invented. JSON persisted by releases before 0.31.0 carried `"interlaced"` in `field_order`; `Track.UnmarshalJSON` reads it back as `ScanType` (`ScanTypeOf` does the same for a value held elsewhere) |
| `VideoBitDepth` | bit depth | `colr`/Colour or codec bitstream |
| `ColorSpaceName()`, `ColorTransferName()`, `ColorPrimariesName()`, `ColorRangeName()`, `IsHDR()` | `color_space`/`color_transfer`/`color_primaries`/`color_range` | `colr` (nclx/nclc) / Matroska Colour / SPS VUI |
| `HDRFormat()` | (classification) | one word for the tonemap-or-direct-play decision: `dolby-vision` \| `hdr10` \| `hlg` \| `sdr`, `""` when unknown. DoVi profile 8 classifies by its base layer (`bl_signal_compatibility_id` 1/2/4 → hdr10/sdr/hlg - it plays without a DoVi decoder); only profiles that need the DoVi path report `dolby-vision` |
| `DolbyVision` | side data | MP4 `dvcC`/`dvvC` box / Matroska `BlockAdditionMapping` |
| `HDR10Plus`, `BlockAdditionMappings` | HDR10+ side data | Matroska `BlockAdditionMapping` of type ITU-T T.35 (4), or under `WithInBandColourFallback` a block whose additions hold HDR10+ (T.35 `B5 003C 0001`); the other mappings (alpha, T.35, timecode) as read, written back by every rewrite. HEVC's in-band HDR10+ SEI is not read |
| `HDR` (`MaxCLL`/`MaxFALL`, `MasteringDisplay`) | side data (Content light level / Mastering display metadata) | Matroska Colour `MaxCLL`/`MaxFALL`/`MasteringMetadata` / MP4 `clli`/`mdcv` |
| `StereoMode` (`StereoModeName()`), `Projection` | Stereo 3D / Spherical Mapping side data | Matroska `StereoMode`/`Projection` / MP4 `st3d`/`sv3d` |
| `Bitrate` | `bit_rate` | MP4 `btrt`/`esds` / Matroska `BPS` tag |
| `HearingImpaired`, `VisualImpaired`, `TextDescriptions`, `Original`, `Commentary` | `disposition.*` | Matroska Flag* elements (Matroska only); every rewrite writes them back from the fields, a true one as the element, a false one as no element, so a callback that clears one clears it in the output |
| `Channels` / `ChannelLayout()` | `channels` / `channel_layout` | codec config (HE-AACv2 PS counted) |
| `SampleRate`, `OutputSampleRate`, `EffectiveSampleRate()` | `sample_rate` | sample entry / Matroska; SBR output rate from the AAC ASC (both containers - a Matroska muxer rarely writes `OutputSamplingFrequency`) or `OutputSamplingFrequency`; channels and core rate from the ASC when the container omits them |

A few cases are genuinely not readable head-only (the data lives only in the media frames, so a prober must decode a
frame to see it): implicit in-band SBR / Parametric Stereo, and colour carried only in an in-band SPS. In those the
probe reports the header value (e.g. the AAC core rate) rather than guessing. See the [CHANGELOG
notes](../CHANGELOG.md).

**Block additions.** `Block.Additions` holds a BlockGroup's `BlockAdditions`, each `BlockMore` as `{ID, Data}` (`ID` its
`BlockAddID`, 1 when absent): a VP8/VP9 alpha plane (1), ITU-T T.35 metadata such as HDR10+ (4), a WebVTT cue's
settings, identifier and comments (1, settings on the first line). The writer writes a block with additions as a
`BlockGroup` (never laced), so every rewrite - reindex, edit, track removal, merge, split, join - keeps them, with the
track's `BlockAdditionMappings`. `Block.Unmodeled` does the same for the group's `CodecState` and non-zero
`ReferencePriority`, as read. Converting WebVTT carries the cue settings onto the WebVTT timing line (`to-hls`, the
`.vtt` extraction) and into the native `wvtt` sample's `sttg` and `iden` boxes. MP4 has no standard place for a VP9
alpha plane or VP9 HDR10+ metadata: to-mp4 and the CMAF packaging do not carry them.

**Colour determinacy.** `Track.ColourDetermined` reports whether the colour was actually read from a source - the
container Colour element, an MP4 `colr` box, or the codec bitstream's colour signalling (H.264/HEVC VUI, AV1
`color_config`, VP9 `vpcC`) - *even when it resolves to "unspecified"* (every `Color*` left nil). It lets a caller tell
a confirmed-SDR/unspecified stream (`true`, no colour values) from one whose colour could not be read at all (`false`):
only the latter warrants a fallback. A 10-bit SDR stream whose SPS says `colour_description_present_flag = 0` is
`ColourDetermined == true` with nil `Color*` - confirmed SDR, not "unread".

**HDR10 static metadata.** `Track.HDR` (`*HDRStaticMetadata`) carries the Content Light Level (`MaxCLL`/`MaxFALL`,
cd/m²) and the SMPTE ST 2086 Mastering Display colour volume (`MasteringDisplay`: R/G/B + white-point CIE 1931
chromaticities and the luminance range) - the side data probers report for HDR10. Read head-only from the Matroska
Colour element (`MaxCLL`/`MaxFALL` + `MasteringMetadata`) or the MP4 `clli`/`mdcv` boxes (whose fixed-point,
G,B,R-ordered values are normalised to the Matroska units), nil when absent. Independent of `IsHDR()` (transfer-based
detection) and `DolbyVision`.

**In-band fallback (opt-in).** Some streaming-style HEVC muxes keep the SPS in-band (a bare hvcC with no parameter sets)
and write no container colour, so a head-only probe sees no colour at all. Passing the in-band option makes the probe -
only for such a track - read its first sample, parse the SPS VUI, and apply an Alternative Transfer Characteristics SEI
override (HLG's `bt2020-10` → `arib-std-b67` compatibility signal). An HEVC track the header declares `bt2020-10` is
read for that SEI alone, since it is how HLG travels. An hvcC whose arrays hold no SPS is read the same way, and so is
an **AV1** track whose container names no colour and whose `av1C` holds no sequence header: the first temporal unit's
gives the colour, bit depth and level. The same option covers **VP9 whose container names no colour** - no `vpcC` (how
WebM is normally muxed), or the Matroska feature records, which state a profile but no colour: the keyframe's
uncompressed header is the only place the stream says them, so the probe reads that one sample and fills `Profile`
(`"Profile 0"`..`"Profile 3"`, the prober spelling), `VideoBitDepth`, `PixelFormat`, `ColorRange`, and the colour its
`color_space` names where the named standard fixes the code points beyond doubt: BT.709, SMPTE 170M/240M and sRGB fill
primaries, transfer and matrix; BT.601 fills matrix and transfer (its primaries differ between the 525- and 625-line
variants); **BT.2020 fills primaries and matrix but never the transfer** - a VP9 HDR stream is BT.2020 with PQ or HLG,
which the header cannot express and only the container states, so `ColorTransfer` stays nil there unless the container
says. `unknown` fills nothing, and counts as read (`ColourDetermined`): the stream has no colour to state. The container
Colour element wins per field as always. The same option completes the **HDR10 static metadata** of a PQ or HLG HEVC/AV1
track whose container carries no MasteringMetadata or no MaxCLL/MaxFALL - how most HDR10 muxes write it, keeping only
the in-band copy: the first sample's SEI messages (HEVC `mastering_display_colour_volume` 137 /
`content_light_level_info` 144) or metadata OBUs (AV1 `HDR_MDCV` / `HDR_CLL`) fill `Track.HDR`, each part only where the
container said nothing. It also settles the **scan type of an H.264 track** whose SPS allows field coding
(`frame_mbs_only_flag` 0) and whose container states no `FlagInterlaced`, from the first 16 samples of the track - on
Matroska whatever the other tracks interleave between them, a track giving up after 128 blocks of other tracks in a row;
on MP4 located through the sample table, contiguous samples read in one run, 16 KiB of each and 1 MiB in all. A record
with no SPS (`avc3`) is read with the SPS the samples carry, and one that codes frames only makes the track
`progressive`, as it would in the header. An **HEVC** track the header leaves open is read the same way: an in-band SPS
with `field_seq_flag`, or a picture timing SEI that says a picture is interlaced (`source_scan_type` 0) or a field
(`pic_struct` 1, 2, 9-12), makes it `interlaced` - never a picture whose `source_scan_type` says progressive - and
`pic_struct` 3-6 and 9-12 give the order. An **MPEG-2** track the container leaves open is read from the sequence header
its first sample carries (muxers often write no CodecPrivate): `progressive_sequence` 1 makes it `progressive`; a field
picture, or a frame with `progressive_frame` 0, makes it `interlaced`, with the order from `top_field_first` or the
first field of a pair; a progressive frame repeating a field (soft telecine) proves nothing. `ScanType` becomes
`interlaced` on proof: a field-coded slice (`field_pic_flag` 1); a frame whose two fields have different picture order
counts (`delta_pic_order_cnt_bottom`, or `offset_for_top_to_bottom_field` with pic_order_cnt_type 1); a picture timing
SEI that shows a field alone (`pic_struct` 1/2) or says `ct_type` interlaced; or `pic_struct` top-bottom/bottom-top
(3/4) on an MBAFF stream, unless a sample shows soft telecine (`pic_struct` 5/6) or `ct_type` progressive. `FieldOrder`
gets `tt`/`bb` when every sample that states an order agrees: the field picture order counts (the decoding order with
pic_order_cnt_type 2), the frame's bottom-field offset, or `pic_struct`. Without proof both stay `""` - a frame whose
two fields share an instant proves nothing, MBAFF included. It is off by default on the probe; tracks that already carry
the description in the header read no frame. The remux and plan entry points (`RemuxToMP4`, `RemuxToHLS`, `PlanHLS`,
`PlanGrowingHLS`, and their MP4-source counterparts) always apply it, so the `colr`/`mdcv`/`clli` they write describe
the stream whichever copy the source muxer kept.

```go
// MKV (Open and Read take the same options as OpenMeta)
c, _ := matroska.OpenMeta(ctx, "video.mkv", matroska.WithInBandColourFallback())
// MP4
mc, _, _ := mp4.OpenMeta(ctx, "video.mp4", mp4.Options{InBandColour: true})
```

CLI counterpart: `mkvgo probe -in-band <file>` (also `info`, `tracks`), which shows the colour and `hdr10:` line the
remux and plan entry points will write.

**Per-track bitrate (opt-in).** Mainstream muxers write a per-track `BPS` tag - the per-track bitrate probers surface as
`TAG:BPS` (their own `bit_rate` field stays `N/A` for Matroska, so this gives *more* than an external prober; for MP4
`Track.Bitrate` comes from `btrt`/`esds` and *does* equal the conventional `bit_rate`). The metadata probe normally
stops before the Matroska `Tags` element, so `Track.Bitrate` is nil for MKV. Passing the bitrate option follows the head
`SeekHead` straight to the `Tags` element - one seek, no Cluster scan, since the muxer references `Tags` from the head -
and fills `Track.Bitrate` from `BPS`, matching a full `Read`:

```go
c, _ := matroska.OpenMeta(ctx, "video.mkv", matroska.WithBitrate())
```

### Keyframe index (head-only)

To align `-c copy` HLS/DASH segments on source keyframes without a full packet scan, read `Container.Keyframes` - the
metadata probe fills it in the same pass, no separate call or second open:

```go
// MKV/WebM: filled from the Cues index in the normal metadata pass.
c, err := matroska.OpenMeta(ctx, "video.mkv")
ks := c.Keyframes                                  // []int64 ms, ascending, de-duplicated

// MKV/WebM with no Cues: build the complete index in-process (no external prober).
c, _ = matroska.OpenMeta(ctx, "no-cues.mkv", matroska.WithKeyframeIndex())
ks = c.Keyframes

// Cues may index only some keyframes (one a Cluster): walk the Segment for every one.
c, _ = matroska.OpenMeta(ctx, "video.mkv", matroska.WithKeyframeWalk())
ks = c.Keyframes

// MP4: opt-in, since building the sample table dominates the parse on a long movie.
c, _, err = mp4.OpenMeta(ctx, "video.mp4", mp4.Options{Keyframes: true})
ks = c.Keyframes
```

`Keyframes` holds the video track's keyframe presentation timestamps in milliseconds. MKV/WebM fills it from the `Cues`
element reached via the `SeekHead` (one seek, no `Cluster` scan) in the normal metadata pass, and a full `matroska.Read`
exposes it too. MP4 derives it from the `stss`/`stts`/`ctts` sample tables with the edit list (`elst`) applied as
mainstream demuxers do - but only when `Options{Keyframes: true}` is set, because expanding the sample table is the
dominant cost of parsing a long movie's `moov`; the default `mp4.OpenMeta` reads only the box headers and leaves
`Keyframes` nil. It is nil when the source has no usable index.

**Metadata read options on the facade.** `OpenMeta`/`ReadMeta` take the same options as `reader`: `WithBitrate`,
`WithTags`, `WithChapters`, `WithAttachments`, `WithoutAttachmentData` (payloads left on disk: `Data` nil,
`DataPath`/`DataOffset`/`Size` set), `WithCues` (the cue points with their cluster positions; `CuePoint.TimeMs` is
milliseconds - the reader converts the stored `CueTime`, which the file holds in `TimecodeScale` units, so it compares
directly against every other millisecond the API returns. Before this was fixed the field held the raw units, which
differ from milliseconds on any file whose timebase is not the 1 ms default: if your code compensated for that by
scaling the value yourself, remove the compensation - the type never changed, so nothing will fail to compile and
nothing will fail a test), `WithoutTailScan`, `WithWholeHead` (the head is walked to the first Cluster even once the
read has what it asked for, skipping what it has no use for, so `Container.ResyncedBytes` counts the bytes passed over
behind the last element it needed: a head read otherwise stops there), `WithInBandColourFallback`,
`WithDolbyVisionLayer` (MEL or FEL of a profile 7 track, from its first sample), `WithFrameRateReads` (the frame-rate
estimate of a track without DefaultDuration may read the block headers it needs in the first 512 KiB, one exact read
each; off by default), `WithInBandChannels` (the channel count each AC-3, E-AC-3 and AAC stream states - first frame
header, AudioSpecificConfig - in `Track.StreamChannels`, with `Track.ChannelsMismatch` set when it contradicts the
container's `Channels`; one read per AC-3/E-AC-3 track, of its first block: a stream whose configuration changes
mid-file, a TV capture opening on a stereo advert, can state fewer channels than the container, and which to trust is
the caller's choice; the remux and packaging entry points read it themselves and announce the stream's count - the
AudioSampleEntry, HLS `CHANNELS`, DASH `AudioChannelConfiguration` - so the announced count matches the decoder
configuration the same init carries), `WithSampledKeyframes`, `WithKeyframeIndex` - so a caller never needs the
`mkv/reader` package to read head-only what it wants. A library scan that lists chapters, tags and attachments wants
`OpenMeta(ctx, path, WithChapters(), WithTags(), WithAttachments(), WithoutAttachmentData())`, not `Open`: `Open` reads
every attachment payload. On a file carrying 13 chapters and a 760 KB font, `Open` allocates 825 KB in 160 µs, the
`OpenMeta` call above 13 KB in 16 µs with the same chapters, tags and attachment list; `LoadAttachmentData` then reads
one payload on demand.

**Cues-less Matroska.** Some muxers ship MKV/WebM with no `Cues`, so `Keyframes` is nil after the head-only pass. Rather
than fall back to an external probe, two opt-in options recover it: `WithKeyframeIndex()` builds the **complete** index
(every keyframe) in one sequential read-ahead pass over the Segment - header-only, no demux/decode, video keyframes only
(SimpleBlock keyframe flag, or a BlockGroup with no `ReferenceBlock`); `WithSampledKeyframes(n)` is the cheaper coarse
variant (one keyframe per sampled interval). Files that already carry `Cues` are never scanned. The CLI `keyframes`
command uses `WithKeyframeIndex()` automatically.

### Subtitles to WebVTT

To serve a text subtitle as WebVTT without forking an external converter, extract straight to an `io.Writer` (e.g. an
HTTP response):

```go
// Embedded track (by Container.Tracks ID), MKV/WebM or MP4:
err := ops.ExtractSubtitleWebVTT(ctx, "movie.mkv", trackID, w)
err = mp4.ExtractSubtitleWebVTT(ctx, "movie.mp4", trackID, w)

// External sidecar (.srt / .ass / .ssa / .vtt):
err = subtitle.FileToWebVTT("subs.fr.srt", w)

// The same sidecar from a reader the caller opened (a remote source), its extension saying the format:
err = subtitle.ReaderToWebVTT(r, ".srt", w)
```

S_TEXT/UTF8 (srt) and S_TEXT/WEBVTT pass through; S_TEXT/ASS and `.ass` files are flattened to plain text (override tags
dropped, `\N`/`\h` converted). Cue ends come from the BlockDuration / sample duration; a cue that states none ends once
read (`subtitle.ReadingMs`: 17 characters a second, between 1 and 7 s), at the next cue that starts after it or at the
media's end, whichever comes first - the same rule in SRT, ASS and WebVTT extraction, in HLS (whose last segment bounds
the last cue instead of the media's end) and in a remux to MP4. A `<` that no `>` closes is read as text. The
lower-level pieces - `subtitle.Cue`, `WriteWebVTT`, `SRTToCues`, `ASSToCues`, `SettleCueEnds`, `CueEndMs`, `ReadingMs`,
and the older fixed-default `ResolveCueEnds` - are exported for custom pipelines.

A Matroska track whose blocks the source's own Cues all name - their count matches a trusted `NUMBER_OF_FRAMES`
statistic, the guard `SubtitleIndexFromCues` reports as verified - is read where the Cues put it: the metadata, one
header per cued cluster and the subtitle blocks, not the file. Cues naming only some of the blocks, none of them, a file
without the statistic, an indexed block that does not hold what the Cues say, or one in a damaged region, all leave the
extraction to the walk, so no cue is ever dropped for the index's sake; the WebVTT is the same either way. A statistic
is trusted only when its `_STATISTICS_WRITING_APP` is the file's `WritingApp` (and its `_STATISTICS_WRITING_DATE_UTC`,
when present, the file's date) and it states a `DURATION`: tags a later tool left stale are not believed, but a count
that lies in agreement with Cues that name only part of the blocks would be. A file whose statistics state `DURATION`
alone, without `NUMBER_OF_FRAMES`, always has its subtitles take the walk. A source that stops before the end its
Segment declares (a download not finished) writes the cues it holds, then returns an error matching
`ops.ErrSourceTruncated` (`matroska.ErrSourceTruncated`) that says how far they reach: keep the output, or extract again
once the file is complete.

#### A damaged region

Every Matroska subtitle read - `ExtractSubtitle`, `ExtractASS`,
`ExtractSubtitleWebVTT`, `ForEachSubtitleBitmap`, `ForEachSubtitlePGS`,
`ForEachSubtitleBlock`, their `From` forms, `BuildSubtitleIndex` and
`SubtitleIndex.Resolve` - passes over a damaged region
(a zeroed stretch, bytes a download never received) when the next Cluster lies
within `Options.DamageBytes` of it, 64 MiB by default (`mkv.DefaultDamageBytes`),
as the on-demand HLS windows do. The cues inside the region are lost and the
rest of the track is delivered; a bitmap cue the region left on screen ends
with the default duration (or at the start of the cluster the region begins
in) instead of lasting until the next cue past it. The bitmap reads lose the
same way, alone, a block that reads but does not decode. Each region is reported once
through `Options.OnSkip`, with its byte range and the timestamps of the
clusters around it. A longer region fails the read with
`reader.ErrDamagedRegion`, and a negative `DamageBytes` refuses any damage.

```go
err := matroska.ForEachSubtitlePGS(ctx, "movie.mkv", trackID, fn, matroska.Options{
    OnSkip: func(r matroska.DamagedRange) { log.Printf("subtitles lost over %d-%d ms", r.ApproxStartMs, r.ApproxEndMs) },
})
```

#### Serving a Matroska subtitle track without walking the file

An MP4 extraction is near-instant because the sample table already records where
every sample of every track is. Matroska has no equivalent: its `Cues` index the
video track, so reaching one subtitle track's blocks means walking every block
header in the file. `SubtitleIndex` is that missing table, built once and served
many times:

```go
// Once per file - one full pass, the same one a direct extraction makes.
ix, err := matroska.BuildSubtitleIndex(ctx, "movie.mkv", nil) // nil = every subtitle track
blob, err := ix.MarshalBinary()                               // store these bytes wherever

// Later, per request - seeks straight to the blocks.
var ix2 matroska.SubtitleIndex
err = ix2.UnmarshalBinary(blob)
err = matroska.ExtractSubtitleWebVTTFrom(ctx, "movie.mkv", trackID, &ix2, w)
```

**From the Cues, without the pass.** Muxers cue every block of a subtitle
track - time, cluster and position inside the cluster - which is exactly what
an entry records. `SubtitleIndexFromCues` reads the metadata only and derives
the index from them; `Resolve` then reads one cluster header per cued cluster
(a few bytes each, no payload) and the index serves and marshals like a built
one. The guard is per track: a track's cue count must match its trusted
`NUMBER_OF_FRAMES` statistic to be reported verified - a muxer that cued some
of the blocks, or none, leaves the track to `BuildSubtitleIndex`, and so does a
file without the statistic; the caller decides.

```go
ix, verified, err := matroska.SubtitleIndexFromCues(ctx, "movie.mkv", nil)
for _, id := range ix.Tracks() {
	if !verified[id] { /* build this one with BuildSubtitleIndex, or accept the risk */ }
}
err = ix.Resolve(ctx, "movie.mkv") // one small read per cued cluster
```

Measured on a 15.8 GB 2160p source with eight subtitle tracks (12.2 M blocks),
cold cache, local SSD: the build takes 15.2 s and marshals to 152 KiB for all
eight tracks (46 KiB for the four text ones); serving then takes 19 ms for an
82-block track and 310 ms for a 1348-block one, against 14.5-14.9 s for the
walking extractor - byte-identical output either way.

Those are SSD figures and they do not transfer: the build is one sequential pass
over the whole source, so it tracks the storage underneath - on a spindle or a
network mount, expect it several times slower. What does transfer is the shape.
The build is paid once per file and parses no payload (headers only) - which is
what keeps its memory flat, NOT what makes it fast: skipping a payload does not
stop the storage from having fetched it, and measured over a network mount the
build still pulls the whole file across (see the read-amplification figures
below). Serving afterwards reads a few blocks, so that half stays in the
milliseconds wherever the file lives. Measure the build on the hardware that
will run it, not on this number.

On a cache miss there is nothing to combine: building the index and then serving
from it costs the same single pass an extraction costs - marginally less, since
the build reads no payload where the walking extractor reads the requested
track's. Build, then serve.

mkvgo builds, encodes and decodes an index; it never stores one. Where the bytes
live and when they are discarded is the caller's, so `MarshalBinary` /
`UnmarshalBinary` (the stdlib `encoding.BinaryMarshaler` pair) is the whole
interface - mkvgo never learns an index's origin. It is not a trust boundary
either: an index carries a fingerprint of its source (size, Segment UID,
timecode scale), checked before anything is read, and every block read back must
carry the track number and timecode the index recorded. A mismatch returns
`ErrIndexStale` rather than following a stale offset to whatever now sits there:
a fingerprint mismatch before anything is read, a block mismatch when that block
is reached. The WebVTT and slice forms then return no cue; a `ForEach` form's
callback has already seen the blocks before it. A track missing from a partial index returns
`ErrTrackNotIndexed`.

Pass explicit track IDs to index a subset. Indexing the bitmap (PGS) tracks
alongside the text ones costs the same walk and ~107 KiB more on the wire, so
the choice is only about what the store carries; a caller that only ever serves
WebVTT can name the text tracks and skip the rest. `Tracks()`, `Blocks(id)` and
`SourceSize()` report what an index covers. CLI: `mkvgo subtitle-index`.

### Bitmap subtitles as cues, whatever the codec

A bitmap subtitle track - PGS on a Blu-ray rip, VobSub on a DVD rip, DVB on a
broadcast capture - comes out as timed pictures through one call, which picks
the decoder from the track's codec:

```go
// Walking the file:
err := matroska.ForEachSubtitleBitmap(ctx, "movie.mkv", trackID, func(c matroska.BitmapCue) error {
    return png.Encode(w, c.Image) // c.StartMs, c.EndMs, c.X, c.Y, c.ScreenW, c.ScreenH, c.Forced
})

// Served from a SubtitleIndex: a seek per block instead of a pass over the file.
err = matroska.ForEachSubtitleBitmapFrom(ctx, "movie.mkv", trackID, ix, fn)
```

`BitmapCue` is the type `PGSCue` names. One cue's picture is alive at a time;
a cue that shows the same picture as an earlier one (a DVB region, a PGS
object, that did not change) is handed the same image, so treat `Image` as
read-only.
A cue starts where its display set takes effect and ends, in this order: where
the stream says (a VobSub stop command), at the duration the muxer wrote for
its block, or where the next display set begins - in every case no later than
a DVB page's time-out, and 3 s after its start for a last cue nothing closes.
A display set of several pictures (two PGS windows, two DVB regions) is one cue, composited
on the smallest rectangle that holds them. A block that reads but does not
decode - its payload does not decompress, its bytes are not what the codec
reads, its pictures cannot be composited - is lost alone: the cue on screen
ends at the block's time, the decoder starts afresh, the block is reported
through `Options.OnSkip` and the read goes on. The `DamagedRange` of such a
block carries its byte range, its time and, in `Err`, the decoder's error;
`Err` is nil for a damaged region, bytes the read jumped over. A
DVB decoder that starts afresh holds no region and no colour table, so nothing
shows until the stream's next acquisition point or mode change. With a
negative `Options.DamageBytes`, which refuses any damage, such a block fails
the read by its time. An error the callback returns and a cancelled context
always stop it. A text track is refused by name, as
is a bitmap codec without a decoder here. `ForEachSubtitlePGS` and its
siblings below are the same read for a track that must be PGS. CLI: `mkvgo
extract-subtitle -format png`, with `-index` for the indexed form.

The read under it is exported for a consumer that decodes on its own:

```go
err := matroska.ForEachSubtitleBlockFrom(ctx, "movie.mkv", trackID, ix, func(b matroska.SubtitleBlock) error {
    if b.Lost { // a damaged region was passed over, from b.TimeMs: reset a stateful decoder
        return nil
    }
    // b.TimeMs, b.DurationMs, b.Data: the payload as the codec reads it, a compressed track decoded
    return nil
})
```

`ForEachSubtitleBlock` walks the file and `ForEachSubtitleBlockFrom` seeks
where the index recorded each block, for a subtitle track of any codec. Served
from an index, the read checks that the index describes the file (size,
Segment UID, timecode scale) and that every block carries the track and the
time recorded, or returns `ErrIndexStale`; a track the index does not cover is
`ErrTrackNotIndexed`. The blocks are always served from the first: a bitmap
codec's state spans blocks.

### Bitmap subtitles: PGS

Blu-ray rips carry their subtitles as `S_HDMV/PGS`: not text, but a stream of
palettized pictures with the screen position each is drawn at. There is nothing
to convert to WebVTT - a PGS cue has no characters in it, only pixels - so the
extractor hands back images and rectangles and stops there:

```go
// Walking the file, or served from the same SubtitleIndex the text tracks use:
cues, err := matroska.ExtractSubtitlePGS(ctx, "movie.mkv", trackID)
cues, err = matroska.ExtractSubtitlePGSFrom(ctx, "movie.mkv", trackID, ix)

// The bounded form - one picture alive at a time:
err = matroska.ForEachSubtitlePGSFrom(ctx, "movie.mkv", trackID, ix, func(c matroska.PGSCue) error {
    return png.Encode(w, c.Image) // c.StartMs, c.EndMs, c.X, c.Y, c.ScreenW, c.ScreenH, c.Forced
})
```

**The index needs nothing new.** `BuildSubtitleIndex` selects tracks by TYPE and
never by codec, so an index built by any release since the feature landed
already holds a bitmap track's blocks, PGS, VobSub or DVB: serving one costs a seek, not a rebuild,
and the wire format is unchanged.

**Which entry point.** The index is not the answer to every extraction, and it
does not make a FIRST extraction faster. It costs one full pass, which is what
any extraction costs, and an external tool pays that pass only once too - it can
write several tracks from a single read, so "one pass here against one pass per
track there" is not the trade. Measured over SMB, four films aggregated, one
text track each, both sides decoding and converting to WebVTT:

    round 1 (mkvgo first)    mkvgo 170.3 s    external 171.1 s
    round 2 (external first) mkvgo 170.3 s    external 174.9 s
    bytes on the wire        16.26 GB         16.27 GB

They are the same, and the equal byte counts say why: both read the whole file
once, so neither can be faster. Extracting three bitmap tracks from one file in
a single shot is the same story - 39.2 s against 39.4 s, 104.6% of the file on
the wire either way.

The rule that falls out of this is blunt: **build an index only when you will
extract two or more tracks from the file.** Below that it is a pass you did not
need. On one real library of 1503 files, 24% carry no text subtitle track at
all, 15% carry exactly one - where indexing is a net loss - and 61% carry two or
more, where it wins. "Do not always index" is not a theoretical caution at that
ratio.

So use the walking extractor for a file read once or for a single track, and
reach for the index for what it actually buys: it PERSISTS. The pass is paid once, and every later
request against that file is a seek instead of a pass. What that seek costs
scales with the number of blocks and with how far apart they sit, NOT with the
payload it returns - it is dominated by round trips, not bytes:

    3.9 GB source     2 cues 0.01 s      1584 cues  0.28 s
    70.0 GB source   12 cues 0.13 s      1843 cues 20.11 s   (0.09% of the file)

Twenty seconds is not free, but it is against 493 s for the pass it replaces.
The win is reuse across requests - not the first extraction, and not track
count.

**A mount whose readahead is misconfigured will dominate everything below.**
Before treating any of these numbers as a property of mkvgo, check the mount. On
the CIFS mount these figures come from, `read_ahead_kb` was **8192** against a
negotiated `rsize` of **4096** - the kernel speculatively fetching 8 MiB behind
every read, twice the largest read the protocol will issue. A header-only walk
reads a 256 KiB window and seeks about 11 MB on, so nearly all of that 8 MiB is
thrown away; and it is not only the walk that pays. A bare `read()` loop with no
mkvgo in it at all runs at 76 MB/s on that mount and at 146 MB/s with readahead
suppressed, so EVERY sequential reader on it - an external transcoder included -
is paying the same tax. Fixing the mount (root: `echo 4096 >
/sys/class/bdi/cifs-<n>/read_ahead_kb`) helps every reader and is the right
repair.

What follows is the per-process workaround for when you cannot change the mount.
It is not an optimization mkvgo brings; it is a way to opt out of someone else's
misconfiguration. mkvgo needs no option for it - `Options.FS` already lets a
caller hand it a descriptor of its choosing:

```go
opts := mkv.Options{FS: &mkv.FS{Open: func(p string) (mkv.ReadSeekCloser, error) {
    f, err := os.Open(p)
    if err != nil {
        return nil, err
    }
    // POSIX_FADV_RANDOM over the whole file. Linux only - guard it with a
    // build tag, and skip it for local disks (see the caveat below).
    _, _, e := syscall.Syscall6(syscall.SYS_FADVISE64, f.Fd(), 0, 0, 1, 0, 0)
    if e != 0 {
        f.Close()
        return nil, e
    }
    return f, nil
}}}
ix, err := matroska.BuildSubtitleIndex(ctx, path, nil, opts)
```

Measured on a 70.0 GB source over SMB 3.1.1 (rsize 4 MiB, cache=strict), the
same index out of both (3702 blocks, byte-identical):

    default readahead   493 s    17.4% -> 79.3% of the file crossed the wire
    FADV_RANDOM         395 s                17.4%

That is 4.6x less traffic and 20% less wall clock, and a plain sequential read
of the same mount goes from 76 MB/s to 146 MB/s under the same hint.

CAVEAT, and it decides whether you should use this: that is one network mount,
with a readahead set to twice its own read size. What the hint does elsewhere
was checked rather than assumed, and the answer so far is "nothing": on a local
9p/drvfs mount the same read loop ran at 160.9 vs 156.7 MB/s and 152.1 vs 151.5
MB/s with and without it - inside the noise, in both directions. So the hint has
not been observed to HURT anywhere; it has simply not been observed to help on
anything but the misconfigured mount. Nobody has measured it against a real
block device, which is where kernel readahead earns its keep and where it could
still cost you. Measure it on the storage you actually run on, and look at
`read_ahead_kb` before you reach for the workaround at all.

Two things that look like optimizations and are not, both measured and both
rejected: coalescing neighbouring block reads (the blocks of a subtitle track
sit a median 11.5 MB apart, so a 4 MB coalescing window removes 28% of the
requests while reading 9x the bytes), and serving the index concurrently (1 to
32 readers moves a scattered read from 10.4 ms to 8.25 ms, per-worker handles
change nothing, and the sequential serve already beats that floor by reading
neighbouring blocks inside one window).

(Timings on a network mount vary by up to 2x run to run on the same file, so
these are round totals over four films, with the tool order swapped between
rounds. Never conclude from a single file. Note also that the same 39 s of
bitmap extraction decodes every cue to a picture, where an external `-c:s copy`
only moves compressed packets - equal time, unequal work.)

**The build pass is not cheap, and "header-only" does not make it so.** It reads
no payload INTO MEMORY, which is what bounds its RSS - but that is not what
bounds its time. Measured with the kernel's own counters, application reads
against bytes actually pulled from the storage:

    4.50 GB 2160p source    app 91.7%    wire 104.3%    x1.14
    70.0 GB 2160p source    app 15.5%    wire  79.3%    x5.1

The walk really does skip, and on a large-block source it skips most of the file
- but seeking over a payload does not stop the client from having fetched it,
and the readahead it wastes grows with how much it skips. Both ends of that
range cost a near-full read of the file. So budget the build as "one full pass",
whatever its skip ratio, and never infer the bytes moved from the bytes read.

**Prefer the `ForEach` form.** A `PGSCue` owns a decoded bitmap, and the slice
form holds every one of them at once. Subtitle pictures run to roughly 1920x150
pixels, or about 1.2 MB of NRGBA each, so a feature-length track of ~1500 cues
is on the order of 1.7 GB - past mkvgo's whole budget. (That is arithmetic from
typical dimensions, not a measurement.) The streaming form keeps one picture
alive, so writing a whole track out costs a few MB.

**Details that bite.** `Image` is `*image.NRGBA`, not `*image.RGBA`: a PGS
palette carries straight alpha, while Go's `image.RGBA` is alpha-premultiplied
by convention, so straight values stored there would draw and encode wrong.
`ScreenW`/`ScreenH` is the disc's subtitle plane, which is not necessarily the
video track's size - scale by that, not by the video's width and height.
`Forced` is per cue, not per track: one PGS track routinely mixes forced signs
with normal dialogue, so the track's own forced flag cannot answer the question.
Cue ends come from the `BlockDuration` when the muxer wrote one, otherwise from
the next display set (PGS ends a subtitle with an empty composition), falling
back to 3 s for a last cue the track never closed.

Feed blocks in file order from the start of the track. PGS state - palettes and
pictures - spans display sets within an epoch, so a decoder started in the
middle can meet a composition whose picture was defined in a block it never
read; those objects are skipped rather than invented. `subtitle.PGSDecoder` is
the block-level decoder underneath, exported for callers that drive their own
read loop (`Decode` per block, `Reset` when seeking).

**Caching decoded pictures costs LESS than caching the stream they came from.**
Worth knowing before designing a subtitle cache, because the intuition runs the
other way. Measured on two full PGS tracks of one disc, the same cues stored
three ways:

    undecoded PGS stream (.sup)   21.0 MB   28.6 MB
    PNG, truecolour RGBA           9.4 MB   13.4 MB
    PNG, indexed palette           6.3 MB    8.8 MB

(PNG at maximum compression; the encoder's default costs about 4% more, and the
CLI keeps the default because the palette is what does the work - re-indexing
alone accounts for a 51% drop on a second film, the compression level for 3%.)

The format's run-length coding compresses worse than PNG's, and the stream
repeats its palette and window segments for every display set. So a cache of
decoded pictures is a third of the size AND free to serve, where a cache of the
raw stream must be decoded again on every request. `subtitle.Paletted` does the
re-indexing - a PGS cue never holds more than 256 colours, so it always fits -
and the CLI uses it.

The decoder was written from the format description; mkvgo is MIT and links no
third-party subtitle decoder. Out of scope by design: no OCR, no sprite sheet,
no WebVTT rendering - which player-side packaging a bitmap track gets is the
consumer's decision, not an extractor's. CLI: `mkvgo extract-subtitle -format
png -o <dir>` writes one PNG per cue plus a `cues.json` manifest for a bitmap
track of any of the three codecs, driven by the streaming form; `-format pgs`
does the same for a track that must be PGS.

### Bitmap subtitles: VobSub and DVB

DVD rips carry `S_VOBSUB` and broadcast captures `S_DVBSUB`: pictures again,
in two more codecs. `subtitle.VobSubDecoder` and `subtitle.DVBSubDecoder` are
block-level decoders with the shape of `subtitle.PGSDecoder`, the ones
`ForEachSubtitleBitmap` drives, for a caller with its own read loop: built from the
track's CodecPrivate, fed the track's blocks in file order, `Reset` when the
read skips blocks. Both return `[]subtitle.BitmapDisplaySet`, which is the
type `PGSDisplaySet` names, so one consumer serves the three codecs: pictures
in straight-alpha `*image.NRGBA`, each with its position on the subtitle
plane (`ScreenW`/`ScreenH`), and a set with no object where the screen clears.

```go
// VobSub: a unit is one block, or several when a muxer cut it; it is dated by the block that starts it.
dec, err := subtitle.NewVobSubDecoder(track.CodecPrivate)
var unitTime int64
for each block of the track {
    data, err := track.DecodePayload(block.Data) // a track stored compressed
    if !dec.Continues(data) {
        unitTime = block.Timecode
    }
    sets, err := dec.Decode(data)
    for _, ds := range sets {
        start := unitTime + ds.Delay.Milliseconds()
        // ds.Objects: X, Y, Forced, Image; none = the screen clears at start
    }
}

// DVB: a block is a display set, shown at the block's time.
dvb := subtitle.NewDVBSubDecoder(track.CodecPrivate)
for each block of the track {
    data, err := track.DecodePayload(block.Data)
    sets, err := dvb.Decode(data)
    for _, ds := range sets {
        // ds.Objects at block.Timecode; none = the screen clears
    }
}
```

What differs from PGS:

- **VobSub** reads its 16 colours and its plane size from the CodecPrivate (the
  header of a `.idx` file); a header without its `size:` line is refused, its
  pictures having no place on the screen. One without its `palette:` line (an
  old `.idx`, whose palette stayed in the `.ifo` beside it) is read, each
  picture drawn in greys from black to white in the order of the pixel values
  it shows: the text reads, its colours are not the disc's. A block is one
  subpicture unit and gives one set, which
  carries its own timing: `Delay` before the picture shows and `Duration`
  until its stop command, zero when the unit has none (the block's duration or
  the next block then ends it). `Forced` is the unit's forced-display command.
  A unit a muxer spread over several blocks comes out with the block that
  completes it, and its time is the first block's: `Continues`, asked ahead
  of each `Decode`, tells whether the block is the rest of a unit or starts
  one. A block that is a whole unit of its own never completes the one before,
  which is dropped, and so starts one. A stop at
  the date of the start gives an empty set. Colour and contrast changes
  within a picture (command `0x07`) are not applied.
- **DVB** keeps regions, their pixels and the colour tables between blocks: a
  display set sends only what changed, until a page composition declares a
  mode change or an acquisition point. A set's objects are the regions on
  screen, one picture each; a region is read once for as long as it shows the
  same thing, its placements and the display sets that follow sharing the
  picture until its pixels or its colours change (the PGS decoder keeps an
  object's picture the same way): treat the images as read-only. The CodecPrivate names the
  service's composition and ancillary pages, the segments of other pages being
  ignored; with one too short to name them every page is decoded. 2, 4 and
  8-bit pixels, map tables, the default colour tables and the display
  definition (plane size, window) are read; character objects are not drawn.
  `Forced`, `Delay` and `Duration` are never set: a set ends where the next
  one begins. `Timeout` is the page's time-out, whole seconds after which a
  set nothing replaced leaves the screen: a bound, not a duration.
- Both cut each picture down to its visible pixels, `X`, `Y` moving with the
  cut, and leave a picture with no visible pixel out of its set: a region that
  was only erased reads as a clear.

Both bound what a block can cost, as the PGS decoder does: a picture or a
region is at most 4096 pixels a side, a DVB block fills and draws at most two
such planes (a full-size region and its picture) plus 1 Mi pixels, an epoch's regions hold at most 16 MiB; past a bound, as on any
malformed block, `Decode` returns an error and the next block is decoded
normally. A DVB block refused part-way returns, with the error, the sets it
completed ahead of it and the one it was composing; bytes that are no segment,
or a pixel-data block of an undefined type, end what they are in without an
error.

### Bitmap subtitles beside the video: .idx/.sub and .sup

The same pictures also travel as files of their own: VobSub as a `.idx` and
a `.sub`, PGS as a `.sup`. One call gives them as cues, timed and ended by the
rules of `ForEachSubtitleBitmap`:

```go
// A .sup, or a VobSub pair named by its .idx or its .sub (the other beside it, same name);
// the stream picks the .idx's language by its position, from 0.
err := matroska.ForEachSubtitleBitmapFile(ctx, "movie.idx", 0, func(c matroska.BitmapCue) error {
    return png.Encode(w, c.Image) // c.StartMs, c.EndMs, c.X, c.Y, c.ScreenW, c.ScreenH, c.Forced
})
```

A unit or a display set that does not decode is lost alone and reported
through `Options.OnSkip` with its time and error and no byte range
(`StartOffset` and `EndOffset` -1), unless a negative `Options.DamageBytes`
refuses it. A file the reader cannot go through to its end - a `.sup` cut in a
segment, a unit the `.sub` holds in part - gives the cues ahead of the fault,
then its error. CLI: `mkvgo extract-subtitle movie.idx -o <dir>`.

Under it, two readers turn the files into what the decoders take, one unit or
display set at a time, so a whole file is never held.

```go
ix, err := subtitle.ParseVobSubIndex(idxFile)       // the .idx: header, languages, times
dec, err := subtitle.NewVobSubDecoder(ix.Header)
err = ix.ForEachUnit(subFile, 0, func(timeMs int64, unit []byte) error {
    sets, err := dec.Decode(unit)                    // as for a Matroska block
    return err
})

pgs := subtitle.NewPGSDecoder()
err = subtitle.ForEachSUPDisplaySet(supFile, func(timeMs int64, set []byte) error {
    sets, err := pgs.Decode(set)
    return err
})
```

`VobSubIndex.Streams` lists the languages of the pair (`Language`, `Name`,
`Index`) and, for each, the time and the position of every subpicture, the
`delay:` and `time offset:` lines applied. `ForEachUnit` reads the `.sub` (an
MPEG-2 program stream, through an `io.ReaderAt`) and gathers each unit from
the packets of its language; an index entry that points into the unit before
it, or at the end of the `.sub`, is passed over, and a unit the `.sub` holds
only in part is an error. `ForEachSUPDisplaySet` gives each display set at the
presentation time of its composition segment; a file cut inside a segment gives
the sets ahead of it, then an error, and one that ends between two segments
gives its last set as it stands.

---

## Editing MP4/MOV natively

The `mp4` package edits MP4/MOV files without going through Matroska. Every operation copies the samples and sample
descriptions (`stsd`, with every codec, colour, HDR and Dolby Vision box) byte for byte and writes only new tables.
Track numbers are the probe's (`mp4.OpenMeta`): a trak the probe does not list (timecode, chapter text) is never
counted. Fragmented MP4 is refused (remux it to a progressive MP4 first: `from-mp4`, then `to-mp4`), and so is an
encrypted track (`saio` points into the file and would be orphaned).

```go
// In place: the moov alone is rewritten, whatever the file size.
err := mp4.EditInPlace(ctx, "movie.mp4", func(c *mkv.Container) {
    c.Info.Title = "Movie"
    c.Tracks[1].Language = "fre"
    c.Tracks[1].IsForced = true
    c.Chapters = []mkv.Chapter{{ID: 1, Title: "Intro", StartMs: 0}, {ID: 2, Title: "Act 1", StartMs: 90_000}}
})

// Into a new, fast-start file.
err = mp4.EditMetadata(ctx, "in.mp4", "out.mp4", func(c *mkv.Container) { c.Info.Title = "Movie" })
err = mp4.SetChapters(ctx, "in.mp4", "out.mp4", chapters)
err = mp4.RemoveTrack(ctx, "in.mp4", "out.mp4", []uint64{3})
err = mp4.Rewrite(ctx, "in.mov", "out.mov") // fast start, free space and retired moovs dropped

parts, err := mp4.Split(ctx, mkv.SplitOptions{SourcePath: "in.mp4", OutputDir: "parts", ByChapters: true})
err = mp4.Join(ctx, parts, "joined.mp4")

err = mp4.Mux(ctx, mkv.MuxOptions{OutputPath: "out.mp4", Title: "Movie", Tracks: []mkv.TrackInput{
    {SourcePath: "video.mp4", TrackID: 1, IsDefault: true},
    {SourcePath: "audio.mov", TrackID: 1, Language: "fre", IsDefault: true},
}})
err = mp4.Merge(ctx, mkv.MergeOptions{OutputPath: "out.mp4", Inputs: []mkv.MergeInput{{SourcePath: "a.mp4"}, {SourcePath: "b.mp4", TrackIDs: []uint64{2}}}})
err = mp4.AddTrack(ctx, "in.mp4", "out.mp4", mkv.TrackInput{SourcePath: "commentary.m4a", TrackID: 1, Language: "eng", Name: "Commentary"})
err = mp4.MergeSubtitle(ctx, "in.mp4", "subs.srt", "out.mp4", "fre", "Français")
```

- **What an edit may change**: the title, the file-level tags (`TITLE`, `ARTIST`, `ALBUM`, `DATE_RELEASED`, `GENRE`,
  `COMMENT`, `ENCODER`, `COMPOSER`, `DESCRIPTION` → iTunes `ilst`), the chapters (at most 255, each titled with at most 255 bytes, starting in
  strictly ascending order within the movie, no sub-chapters nor a link to another segment: a Nero `chpl` plus the QuickTime chapter track Apple players read,
  a chapter-image track left in place; an open last chapter ends with the movie) and each track's `Language` (the
  3-letter ISO 639-2 code `mdhd` holds), `LanguageBCP47` (an `elng` box, checked for a BCP-47 shape;
  `mp4.LanguageFields("pt-BR")` gives both fields, `por` and `pt-BR`: a 2-letter language becomes its ISO 639-2/T code,
  the one `mdhd` is specified with, and a 3-letter code given is never rewritten), `Name` (`udta/name` and the `hdlr`
  name), `IsDefault` (`tkhd` enabled flag: a track that is not enabled is one some players do not play) and `IsForced`
  (a DASH-role `kind` box). A new `Language` alone drops the `elng` tag, which described the old language. Any other
  change is refused by field name before anything is written, and so are chapters or tags an MP4 cannot hold as given (a
  tag targeting a track, an edition, a chapter or an attachment, one outside the list, given twice, binary, with a language or nested tags; a title and a `TITLE`
  tag set apart). An MP4 tag applies to the whole file, so a Matroska target level (`TRACK`, `ALBUM`...) is not stored, but for a
  series: the `TITLE` of a tag at level 70 is stored as the show (`tvsh`), the `PART_NUMBER` of one at level 60 as the
  season (`tvsn`) and of one at level 50, or with no level, as the episode (`tves`), whole numbers both. An MP4 that
  holds these atoms reads back with a `COLLECTION` tag at level 70 and a `SEASON` tag at level 60 after the file's own.
  A `chpl` stores chapter starts only: the last chapter ends with the movie, which a merged track running longer
  lengthens. A MOV's QuickTime text atoms (`udta/©nam`…) are read, and replaced rather than duplicated.
- **`EditInPlace`** is crash-ordered like `RetimeTracks`: the new moov (behind a small `mdat` holding the chapter titles
  when the chapters change) is appended and synced, then the old one becomes a `free` box with a 4-byte flip. A
  faststart file is no longer faststart afterwards; `Rewrite` (or `to-mp4`) compacts it. When chapters are replaced, an
  `mdat` that held only the old titles is retired to a `free` box too. An edit that changes nothing the file stores
  writes nothing; a file that grew meanwhile is refused, and an append that fails is cut off again, so the file stays as
  it was.
- **`Split`** follows `matroska.Split` (ranges, `ByChapters`, `EveryMs`, `Pattern` defaulting to `part_%03d.mp4`,
  `{title}`): a part opens on the first video keyframe at or after its start and stops at the first one at or after its
  end; every range and the name pattern (one file name, its only verb the part number) are checked before the first part
  is written; a chapter starting at the very end is skipped. Part names never collide, case aside. Each part gets a
  recomputed edit list on a movie timescale fine enough to state it exactly, so the audio stays in sync with the picture
  (a source's audio delay survives in the first part, the encoder priming stays hidden). The first AAC frames of a part
  after the first decode slightly differently, as with any cut without re-encoding. With an open-GOP stream (HEVC CRA),
  the leading pictures of a cut's keyframe stay with the next part, hidden by its edit list since they cannot be decoded
  there; the earlier part still lasts up to the cut, its last picture held, and `Join` gives them back. A subtitle cue
  on screen at a cut opens the next part too, for the time it has left. A chapter holding no keyframe is refused by name
  under `ByChapters`, with a split by time or a chapter move as the way out, except one starting after the last
  keyframe, which stays in the part before (MKV and MP4). The parts are chained by `org.mkvgo` freeform tags in the
  movie's `udta` (`SPLIT_UID`, `SPLIT_PREV`), MP4's stand-in for Matroska's `PrevUID`: each names its cut, so two splits
  of one source at other cuts never chain.
- **`Join`** concatenates files with the same streams: the same tracks, timescales and sample descriptions as a decoder
  reads them (the bitrates each file declares, `btrt` and the `esds` rates, aside), refused by name otherwise. A file
  whose movie header leaves its length unset (0 or all ones, a recorder still writing) is measured by its tracks. Each
  file starts where the previous one's presentation ends: the priming and the end padding an edit list hides are not
  replayed at the seams, so the timeline does not drift; a subtitle gap is filled with an empty cue, an audio gap up to
  500 ms by holding the last sample, and a longer audio gap is refused (players drift past it; join such files as MKV).
  A video whose edit list hides frames at a seam (a file cut by stream copy past a keyframe) is refused: a join would
  have to show them or orphan the frames that depend on them; join such files as MKV. Joining the parts of a split gives
  back the source's samples and timing exactly: only between parts the split linked is a chapter cut at the seam made
  whole again and a cue carried over a cut kept once. The output keeps at most 255 chapters and carries no link tag.
- **`Mux` / `Merge` / `AddTrack` / `MergeSubtitle`** take every input from MP4/MOV sources; `Mux` also takes every
  source `matroska.Mux` takes (Matroska/WebM, elementary streams, text subtitle files). With no MP4/MOV among its
  sources, `Mux` writes the merged blocks the way `RemuxToMP4` writes a Matroska file's, in its layouts: `moov` last
  or, under `Options.FastStart`, first, the local sources read twice (a lone Matroska file sized by its block headers)
  with no temporary file, a remote one read once, the media through a temporary file next to the output; with both
  kinds of sources, the other tracks are written that way into a
  temporary MP4 next to the output, which then joins the MP4/MOV sources, whose tracks keep their sample entries, edit
  lists and samples byte for byte. The temporary files are removed on every exit. A track that cannot go into an MP4 is
  refused by its place in `Tracks`, or under `Options.SkipUnsupported` dropped and reported through `OnDrop` with that
  place as its ID. Tags an MP4 cannot store (targeting a track, an edition, a chapter or an attachment, with no MP4 counterpart, given twice, binary or nested)
  are left out as `RemuxToMP4` leaves them, a tag's language is not kept, and `Options.Strict` refuses the first one
  left out. `Mux` and `AddTrack` also take a subtitle file as a `TrackInput` source, and `MergeSubtitle` adds one: SRT
  or WebVTT carried as plain `tx3g`, ASS/SSA flattened to plain text under `Options.FlattenStyledSubs` and refused
  without it, the format told by the file's content. A mux of subtitle files alone is refused. `Language`/`Name`
  override when set, `IsDefault` always, `IsForced` when not nil (as `matroska.Mux`); `Mux` takes its title, tags and
  chapters from `MuxOptions`, the others from the first input. The media is interleaved by decode time across the
  sources. Track references between sources are dropped and the chapter track rebuilt; the traks a merge or add-track
  leaves out (timecode, chapter images) are reported through `OnDrop`; a MOV track entering an MP4 gets its language and
  handler name in their ISO form, an MP4 track entering a MOV its handler name as a Pascal string. The output's movie
  timescale is a common multiple of the sources' (the larger one past 2^30), so every edit list stays exact. The
  gathered tracks are regrouped by type whatever group each source gave them (`tkhd` alternate group: audio 1, subtitles
  3, video and the chapter track 0), as `to-mp4` writes them, so Apple players offer every audio language. An MP4
  carries one attachment, a cover image (JPEG/PNG, up to 32 MiB), which `Mux` writes as the output's `covr` whatever its sources, an
  MP4/MOV source's own cover included (`MuxOptionsFrom` lists it); it refuses any other. Given no `Attachments`
  (nil), the cover of the first MP4/MOV source that holds one is kept, as `matroska.Mux` keeps it as an attachment
  of a Matroska output; an empty list writes no cover.
- Outputs are fast start (`ftyp`, `moov`, `mdat`), 64-bit chunk offsets past 4 GiB. Every output carries the (first)
  source's top-level user data (`uuid` XMP, `udta`, `pnot`, a `meta` addressing nothing by offset). A write that fails
  removes its output (a split writes its parts one by one: one that fails keeps those before it); an output that is one
  of the inputs is refused. An output written from a hashed MP4 (`to-mp4 --hash`) hashes its own tracks, at the cost of
  one more read of its media, so `VerifyContentHashes` passes on split parts and reordered muxes. Damaged tables (a
  sync, composition or chunk table cut short) are refused rather than guessed, and a forged file cannot make a cut
  expand its tables past the sample budget. `Options.Progress` and `Options.OnDrop` (a timecode or other non-media trak
  that a split, join or mux does not carry) apply.

The root package routes `mkvgo.EditInPlace` to `matroska.EditInPlace` or `mp4.EditInPlace` from the file's first bytes,
like `mkvgo.RetimeTracks`.

## Mux / Demux

**Mux** -- combine tracks from multiple sources:

```go
err := matroska.Mux(ctx, matroska.MuxOptions{
    OutputPath: "output.mkv",
    Tracks: []matroska.TrackInput{
        {SourcePath: "video.mkv", TrackID: 1},
        {SourcePath: "audio.mkv", TrackID: 1, Language: "eng", Name: "Stereo", IsDefault: true},
    },
    Title:       "My movie",   // optional
    Chapters:    chapters,     // optional
    Tags:        tags,         // optional
    Attachments: attachments,  // optional
})
```

Mux writes the metadata you pass (title/chapters/tags/attachments) as-is; it
does not read any of it from the sources, but for the cover of an MP4/MOV
source, kept when `Attachments` is nil (an empty list writes none).
`MuxOptionsFrom`, below, is what carries a file's own metadata into a mux. `MuxingApp`/`WritingApp` in the
output are `"mkvgo"`. The output also carries convention per-track
statistics tags (`BPS`, `DURATION`, `NUMBER_OF_FRAMES`, `NUMBER_OF_BYTES`)
accumulated during the stream - `WithBitrate()` reads them back head-only.

`TrackInput.Language` and `Name` replace the source track's when set, `IsDefault` always, `IsForced` when not nil (a
`*bool`: nil keeps the source's forced flag).

`MuxOptions.Edit` sets what `TrackInput` does not reach - the hearing-impaired, visual-impaired, text-descriptions,
original or commentary flag - on the output's metadata before it is written:

```go
opts.Edit = func(c *matroska.Container) {
    c.Tracks[1].HearingImpaired = true // output track 2
    c.Tracks[1].Commentary = true
}
```

Edit runs with `EditMetadata`'s rules, after the `TrackInput` overrides: it sees the output's tracks in output
numbering, the title, the chapters, the attachments and your tags (not the statistics, measured during the write), and
what it leaves is what is written. It may not add, remove or renumber a track: choose and order tracks through `Tracks`.
A refused Edit writes nothing and leaves a file already at the output path untouched. `mp4.Mux` runs it too, and refuses
by field name a change an MP4 cannot store (only the title, the tags, the chapters and each track's language, name,
default and forced flags).

**MuxOptionsFrom** -- start from a file, change several things, write once. This is the edit session of the library:
where chaining `RemoveTrack`, `AddTrack`, `AddAttachment` and `EditMetadata` rewrites the media once per call and
leaves an intermediate file each time, `MuxOptionsFrom` then `Mux` writes the result in one pass.

```go
opts, err := mkvgo.MuxOptionsFrom(ctx, "in.mkv") // or matroska.MuxOptionsFrom / mp4.MuxOptionsFrom
if err != nil {
    return err
}
// opts.Tracks: every track of in.mkv, in its order. Remove one by its ID (the one `mkvgo tracks` lists):
opts.Tracks = slices.DeleteFunc(opts.Tracks, func(t matroska.TrackInput) bool { return t.TrackID == 3 })
// Add tracks from other files, of any kind Mux takes:
opts.Tracks = append(opts.Tracks,
    matroska.TrackInput{SourcePath: "dub.mp4", TrackID: 2, Language: "ara", Name: "Arabic"},
    matroska.TrackInput{SourcePath: "subs.ass", Language: "ara"},
)
// Reorder: the output's tracks follow the slice, numbered 1, 2, 3... in that order.
// Here the last track added moves to the second place:
last := opts.Tracks[len(opts.Tracks)-1]
opts.Tracks = slices.Insert(opts.Tracks[:len(opts.Tracks)-1], 1, last)
opts.Title = "My movie"
cover, err := matroska.AttachmentFromFile(ctx, "cover.jpg")
if err != nil {
    return err
}
opts.Attachments = append(opts.Attachments, cover)
opts.OutputPath = "out.mkv" // .webm, .mp4 or .mov with mkvgo.Mux: the name picks the container
err = mkvgo.Mux(ctx, opts)
```

Choose tracks by `TrackID` (and `SourcePath`), not by their place in the slice: `opts.Tracks[:2]` keeps whatever the
first two tracks of the file happen to be and drops every other one without a word, and
`append(opts.Tracks[:2], ...)` also writes over the rest of the slice it was cut from. The
[README](../README.md#edit-a-file-in-one-write-muxoptionsfrom--mux) holds this example as a complete program;
`mkvgo edit` with `remove`, `order`, `add_tracks` or `attachments` is the same mux from the CLI
([cli.md](cli.md#edit)).

A source of `matroska.Mux` and `AddTrack` is told by its content: a Matroska/WebM file, an MP4/MOV, a text subtitle file
(SRT, ASS/SSA, WebVTT), one of the files `Demux` writes (ADTS `.aac`, AC-3 `.ac3`, E-AC-3 `.eac3`, MPEG audio
`.mp3`/`.mp2` (the padding an encoder's Xing/LAME frame counts after the audio becomes the `DiscardPadding` of the last
blocks, the samples it counts ahead of the audio the track's `CodecDelay`, which `mp4.Mux` skips with the track's edit
list), DTS `.dts`, TrueHD and
MLP, FLAC, Ogg Opus, Vorbis or Theora, WAV, ALAC in CAF, IVF (VP8, VP9, AV1), raw H.264 `.h264` and HEVC `.hevc`, a
bare AV1 stream `.obu`, MPEG-4
Part 2 `.m4v`, MPEG-1 and MPEG-2 video, Motion JPEG `.mjpeg` (its images followed segment by segment, timed by
`TrackInput.FrameRate`, which it requires), WavPack `.wv` (a hybrid file is read as its lossy stream, and refused when
its `.wvc` correction file is beside it, the extension in any case, which the mux would lose), PGS `.sup`), or a VobSub `.idx` with its `.sub` of
the same name beside it (one track per subtitle stream of the `.idx`, numbered from 1 in its order). A raw video file
carries no times: its frames are timed by the frame rate the stream states, in display order rebuilt from the stream (a
variable-rate source comes back on that constant grid), and a stream that states none is refused until
`TrackInput.FrameRate` gives it, read as the fraction the number names (23.976, 23.98 and 29.97 are 24000/1001 and
30000/1001, the NTSC rates; any other is taken to the thousandth); An H.264 stream coded as fields gives a block a
field, as the other muxers write it: each lasts half a frame, the keyframe is the first field of an IDR picture alone, a
stream that opens on a field is clocked in fields (`DefaultDuration` half a frame, 50 a second at 25 frames), and one
that opens on a frame keeps the frame clock, a field pair in it taking one frame's time. A frame rate given in
`TrackInput.FrameRate` stays in frames per second. HEVC coded as fields is refused. Muxed to an MP4 from blocks, an
H.264, HEVC or AV1 raw stream whose frame does not last whole milliseconds gets a media timescale and frame durations
that state its rate exactly (24000 and 1001 for 24000/1001, which `FrameRate: 23.976` also stands for), not durations
rounded to the millisecond; a Matroska output keeps its millisecond times. An H.264 or HEVC file that does not open on a
keyframe (a stream cut inside a group of pictures) is taken from its first keyframe: what comes before cannot be
decoded, and the bytes left out are reported through `Options.OnSkip` once the mux has succeeded, as a `DamagedRange`
from 0 to the keyframe's offset; a file that holds no keyframe is refused. A file that lost a keyframe further on - its
pictures then display before ones already timed - is read on from its next keyframe when it is muxed alone: the span
left out is reported the same way, as a `DamagedRange` whose `StartOffset` is past 0, and since a raw stream carries no
times, the pictures after the span are advanced by the duration that is missing, with no gap. Muxed with any other track
(`Mux` with several inputs, `AddTrack`), such a file is refused with `ErrSourceGap` (an `ErrSourceTruncated` to
`errors.Is`), the file and the byte named: its pictures would play early against the other tracks. Mux it alone, or use
the complete file. A `.sup` and a `.m4v` are taken on their extension, and so is a raw H.264 or HEVC file that opens on no parameter set (`.h264`, `.264`, `.avc`, `.hevc`, `.h265`, `.265`); the others are told by content, whatever their name.
`matroska.TrackInput{SourcePath: "subs.ass", Language: "fre"}` adds the track `MergeASS` adds, in the mux's one write; a
WebVTT file keeps its header, and each cue its settings and identifier. An ASS/SSA file gives its header through the
`[Events]` format line and its `Dialogue:` lines: its `Comment:` lines and the sections after `[Events]` (`[Fonts]`,
`[Graphics]`) are not carried, in a mux as in `MergeASS`. `TrackID` 0 takes the only track of a source that holds one; a
source with several is refused until the ID is given. `MergeSubtitle` reads SRT, ASS/SSA and WebVTT alike. A subtitle
file is read whole, and refused past 64 MiB. An elementary file is read a frame at a time, once: a Matroska output
states its duration again after the last block (`mp4.Mux` reads the file once more beforehand, an MP4 stating its length
ahead of its samples). It carries no start time, so its track starts at 0, and one cut short inside a frame is refused;
a Matroska source that stops inside its media is refused too, both with `ErrSourceTruncated`. Such a refusal comes while
the output is being written: nothing is left at the output path, and a file already there is kept, except with an
`Options.FS` that writes the output in place, where it is removed. An MP4/MOV gives the tracks, frames and times its
remux to Matroska (`mp4.RemuxFromMP4`) writes: its `TrackID`s are the IDs `mp4.OpenMeta` lists the tracks under (1, 2,
... in the file's order, the ones `mkvgo tracks` shows and `mp4.Mux` takes), not the MP4's own track IDs; asking for a
track the remux leaves out names it with the reason. `mp4.OpenBlocks` is that remux as a pull stream: `Container()`,
then `Next()` until `io.EOF`, the sample tables and one sample held. An `OutputPath` ending in `.webm` (any case) writes
a WebM: a track outside the WebM codecs, or an attachment, is refused before the output is created; any other path
writes a Matroska. WebVTT is the only subtitle a WebM carries, so a mux to `.webm` converts the text ones: an SRT track
(a `.srt` file, or an SRT track of a Matroska or MP4 source) becomes `S_TEXT/WEBVTT` with the minimal `WEBVTT` header,
each cue at its own time and duration, its text with `&`, `<` and `>` escaped (no `-->` survives), the `<b>`, `<i>`,
`<u>` tags kept, `<font>` tags dropped and blank lines removed; an ASS/SSA track is flattened to plain WebVTT text the
way `mp4.Options.FlattenStyledSubs` flattens it for an MP4 only under `matroska.Options.FlattenStyledSubs` (styling,
positioning and karaoke are lost), and refused without it, naming the option; a WebVTT track goes as it is, and bitmap
subtitles (PGS, VobSub) stay refused. A `.mkv` output carries every subtitle as it is, the option or not. The chapters
and tags `MuxOptions` names are written to a WebM as given, where `RemuxToWebM` leaves a source's out: a mux writes what
it is asked, a remux what the WebM subset defines.

`MuxOptionsFrom` fills the options that mux the file again as it is: each track with its language, name and default
flag, the title, the chapters, the attachments (not loaded, copied from the source at write time) and the tags, less the
statistics and content hash a mux measures for itself. `OutputPath` is left empty. The forced flag is not in the
options: `TrackInput.IsForced` stays nil, which keeps the source's. A tag that targets a track you drop
stays in `opts.Tags`: remove it there. `matroska.MuxOptionsFrom` reads a Matroska/WebM, `mp4.MuxOptionsFrom` an
MP4/MOV, `mkvgo.MuxOptionsFrom` either.

The root package gives the same pair whatever the container: `mkvgo.MuxOptionsFrom(ctx, "in.mp4")` reads a Matroska/WebM
or an MP4/MOV, told by its content (`mp4.MuxOptionsFrom` for the latter, which lists the file's cover, its `covr`, as
its one attachment, `cover.jpg` or `cover.png` as `OpenMeta` names it, its payload in memory: both engines keep it), and
`mkvgo.Mux(ctx, opts, mkvgo.Options{Matroska: ..., MP4: ...})` picks the engine from the output's name: `.mp4`, `.m4v`,
`.m4a`, `.m4b` and `.mov` go to `mp4.Mux`, any other name to `matroska.Mux` (a `.webm` is written as WebM).
`mkvgo.WritesMP4(path)` is that rule. `mkvgo.MuxOptionsFrom` reads its source through one file system from the
first byte on: `Options.Matroska.FS` when set, `Options.MP4.FS` otherwise; with both set, the engine the content
picks reads through its own. `mkvgo.Options.FlattenStyledSubs` sets that option
for both engines, `SkipUnsupported` sets `mp4.Options.SkipUnsupported` alone (a `.webm` output still refuses a track outside WebM), and `mkvgo.ErrSourceGap` is the error both return. A track answers to the same `TrackID` in both engines, and both take the same
sources: a Matroska source goes to an MP4 output too.

**Demux** -- extract tracks, each as the file its codec's tools read:

```go
err := matroska.Demux(ctx, matroska.DemuxOptions{
    SourcePath: "video.mkv",
    OutputDir:  "./streams/",
    TrackIDs:   []uint64{1, 2},  // empty = all tracks
})
```

The source is a Matroska/WebM or an MP4/MOV (sniffed from its first bytes): an MP4's tracks and blocks are those
`RemuxFromMP4` would write (`mp4.WalkBlocks`), so its streams come out the same as the remuxed Matroska's, and byte for
byte the raw ADTS or Annex-B stream a stream copy extracts; a track the MP4 remux cannot carry (an encrypted track, a
sample entry Matroska has no form for) follows the remux's rule: the demux fails by its name, unless
`DemuxOptions.SkipUnsupported` drops it (the CLI's `--skip-unsupported`) or `TrackIDs` names other tracks; a subtitle it
cannot carry is dropped with its reason either way, and named in `TrackIDs` the track fails whatever `SkipUnsupported`
says. Every track dropped, subtitles included, is reported through `DemuxOptions.OnDrop` as a `DroppedTrack` (the file's
own track ID, type, codec, reason; the CLI prints `dropped track N (codec): reason` on stderr), and
`DemuxOptions.Strict` (`--strict`) fails the demux by name on any of them instead. The IDs, in `TrackIDs` as in the file
names, are the tracks' `Track.ID`, the ones `mp4.OpenMeta` and `tracks` list and `Mux` takes: a track answers to the
same ID in every operation, and a track the remux drops does not shift the others. A dropped track is reported by the
file's own track ID (`DroppedTrack.ID`, the `Track.FileTrackID` of a listed track), the one identifier a track outside
the list has; the two differ only in a file that numbers its tracks otherwise than 1, 2, 3 or holds a non-media track
before a media one. An edit list's leading trim (an AAC encoder's priming) has no place in a raw stream, as in every
tool's. `DemuxOptions.NoOverwrite` refuses the demux before anything is written when a file is already at an output name
(the CLI sets it unless `-f`). Each track lands in `OutputDir/<trackID>.<ext>` in its codec's format: AAC as ADTS
(`.aac`, the header from the AudioSpecificConfig), H.264 and HEVC as Annex-B with the parameter sets ahead of every
keyframe (`.h264`, `.hevc`), VP8, VP9 and AV1 in IVF (`.ivf`, each frame with its time; an AV1 frame is a temporal
unit opened by its temporal delimiter), MPEG-4 Part 2 behind its headers (`.m4v`), Opus, Vorbis and Theora in Ogg (`.opus`, `.ogg`, `.ogv`), FLAC with
its STREAMINFO (`.flac`), ALAC in CAF with its magic cookie and packet table (`.caf`), PCM in WAV (`.wav`), PGS as
`.sup`. WavPack goes out as a `.wv` file, each block behind the header Matroska left out (a hybrid track is the lossy
stream it is; one whose blocks carry their correction data, as BlockAdditions, is refused: that data has no place in the
one file). MPEG audio (`.mp3`, `.mp2`), AC-3 (`.ac3`), E-AC-3 (`.eac3`), DTS (`.dts`), TrueHD (`.truehd`), MLP (`.mlp`), MPEG-1/2 video (`.mpeg1video`, `.mpeg2video`) and Motion JPEG (`.mjpeg`, which `Mux` reads back only with `TrackInput.FrameRate`) go out as stored, frame after
frame: the file their tools read. An MP3 track's frames follow an Info frame, which a decoder passes over: it counts
the frames and, when the track has a `CodecDelay` or its last blocks a `DiscardPadding`, states the samples to skip
ahead of the audio and to drop from its end, which `Mux` reads back; a track that opens on its encoder's own Info
frame keeps that one alone. Any other codec, and a track lacking what its format needs, goes out as a Matroska
file holding that one track (`<trackID>.mkv`: its times, an index, its duration), which `Mux` reads back. Every track
under `DemuxOptions.Raw` keeps the payloads as stored in `<trackID>.<codec>` - the codec being mkvgo's short name, or
the name the CodecID resolves to when it has none (`theora`), or the CodecID itself when nothing resolves it. `Demux`,
`Mux` and `RemuxToWebM` leave no file under their output names when they fail; `Mux` reads its sources before creating
the output, so a request naming a missing file or track leaves a file already at the output path untouched.

**Merge** -- combine all tracks from multiple MKVs:

```go
err := matroska.Merge(ctx, matroska.MergeOptions{
    OutputPath: "combined.mkv",
    Inputs: []matroska.MergeInput{
        {SourcePath: "video.mkv"},
        {SourcePath: "audio.mkv", TrackIDs: []uint64{1}},
    },
    Progress: func(processed, total int64) {
        fmt.Printf("%.1f%%\n", float64(processed)/float64(total)*100)
    },
})
```

Merge's metadata policy is first-wins: the output's title, chapters, tags and
attachments come from the first input only; the other inputs contribute
tracks, not metadata.

---

## Editing

Each operation below reads its source and writes a new file. To make several changes at once - tracks removed, ordered
and added, attachments, title, chapters, tags - in a single write, use [`MuxOptionsFrom` then `Mux`](#mux--demux).

### Full rewrite (edit + copy clusters)

```go
err := matroska.EditMetadata(ctx, "input.mkv", "output.mkv",
    func(c *matroska.Container) {
        c.Info.Title = "New Title"
        for i := range c.Tracks {
            if c.Tracks[i].Type == matroska.AudioTrack {
                c.Tracks[i].Language = "jpn"
            }
        }
    },
)
```

A track whose `Language` the callback changes while leaving its `LanguageBCP47` loses that tag, in `EditMetadata` and
`EditInPlace` alike (and as the MP4 engine does): the tag takes precedence, and would keep the old language in effect.
Set `LanguageBCP47` in the callback to keep or give one.

The callback changes what describes the tracks, their order included, not which tracks there are: one that leaves a
track of the file out of `c.Tracks`, removed or given another ID, is refused before anything is written, by
`EditMetadata` and `EditInPlace` alike, since the blocks are copied as they are and would name a track the file no
longer declares. `RemoveTrack` writes the file without a track; `Mux` takes a selection of tracks in the order given.

The attachments the callback inherits are not loaded: `Attachment.Data` is nil, `DataPath`/`DataOffset`/`Size` say where
each payload lives, and the writer copies it through from there - so a font set never becomes resident on the way to the
output. The same holds for every op that merely carries attachments (`RemoveTrack`, `AddTrack`, `Split`, `Join`,
`Merge`, `MergeSubtitle`, `MergeASS`); an attachment the callback ADDS is written from its `Data`, and
`ExtractAttachment` reads a payload whole because that is its job. A callback that needs the bytes of an inherited
attachment asks for them: `matroska.LoadAttachmentData(ctx, &c.Attachments[i])` fills `Data` from disk (a no-op on an
attachment that already holds it).

### In-place (instant, headers only)

Files written by mkvgo reserve `writer.MetadataReserve` bytes of Void after
the metadata, so in-place edits that grow it usually fit. The head SeekHead is
rebuilt (keeping its Cues entry). Tags, Chapters or Attachments that sit after
the clusters (mux statistics, tags a later in-place editor appended, chapters some muxers write there) stay
there when the callback does not change them, so a title edit never needs room for them in the head; changed,
they are folded into the head without duplication, or rewritten in their old
element when the head cannot hold them and they are no larger.
A file with no SeekHead is stepped through, element by element past the
clusters, to find them. When the head still cannot hold the edit, the Tags,
then the Chapters, the Info and the Tracks are voided there and written again
at the end of the Segment, which grows by them (RFC 9559 6.1 and 6.8); that
takes a head SeekHead and nothing after the Segment. When the edit fits
nowhere, `EditInPlace` returns an error matching `matroska.ErrNoRoomInPlace`
(`errors.Is`) before writing a byte, and `EditMetadata` is the way through. The same error refuses a damaged file the
edit would harm: every write is first laid over the file in memory, which must still open with the edited metadata, and
none may cover a Cluster. A Segment of unknown size (a live
recording) is edited like any other.

Modifies the file directly without rewriting cluster data; the file grows only by the elements moved to the end of the
Segment.

```go
err := matroska.EditInPlace(ctx, "video.mkv",
    func(c *matroska.Container) {
        c.Info.Title = "Quick Fix"
    },
)
```

### Attachments and chapters

```go
// Attach a file (ID auto-assigned); what to-mp4 carries as MP4 cover art
// when it is a cover.* image.
err := matroska.AddAttachment(ctx, "in.mkv", "out.mkv", matroska.Attachment{
    Name: "cover.jpg", MIMEType: "image/jpeg", Data: jpg,
    Description: "front cover", // the FileDescription, optional; read back and carried by every rewrite
})

// Attach a file from disk: its base name, the MIME type its first bytes show
// (images, fonts, PDF, else by extension) and its size; the payload stays on
// disk and is copied through at write time, never held whole.
att, err := matroska.AttachmentFromFile(ctx, "fonts/Subtitle.ttf")
att.Description = "subtitle font" // Name and MIMEType can be changed too
err = matroska.AddAttachment(ctx, "in.mkv", "out.mkv", att)
// Or in a Mux: opts.Attachments = append(opts.Attachments, att)

// Remove by decimal ID or exact name; errors BEFORE writing when nothing matches.
err = matroska.RemoveAttachment(ctx, "in.mkv", "out.mkv", "cover.jpg")

// AttachmentFromFile refuses an empty file and a directory, reads through
// Options.FS, and the output may not be the attached file itself.

// Replace the chapter list; ParseOGMChapters/FormatOGMChapters convert to and
// from the OGM text format (CHAPTER01=... / CHAPTER01NAME=...) that chapter-aware tools exchange.
chaps, err := matroska.ParseOGMChapters(file)
err = matroska.SetChapters(ctx, "in.mkv", "out.mkv", chaps)
```

### Add / Remove tracks

```go
// Remove tracks 3 and 4
err := matroska.RemoveTrack(ctx, "in.mkv", "out.mkv", []uint64{3, 4})

// Add a track from another file
err = matroska.AddTrack(ctx, "in.mkv", "out.mkv", matroska.TrackInput{
    SourcePath: "commentary.mkv",
    TrackID:    1,
    Language:   "eng",
    Name:       "Commentary",
})
```

An op whose output holds different content than its source - a track removed or
added, a subtitle merged - writes its **own** `SegmentUID`, derived
deterministically from the source's and the op, instead of copying it: two
different files must not claim to be one segment. The hard links
(`PrevUID`/`NextUID`) are kept, since the timeline itself has not moved.
`RemuxToWebM` writes no segment identity at all - the WebM element table lists
`SegmentUID`, `PrevUID` and `NextUID` as Unsupported. Ops that rewrite a file
without touching its content (`EditMetadata`, `Reindex`, `Salvage`,
`RetimeTracks`) keep the identity untouched.

---

## CueHealth (head-only seek-index triage)

`ops.CueHealth` classifies a file's CuePoints by the track they reference, from the SeekHead, Tracks and Cues alone - no
cluster walk, milliseconds even on a remote file. It is the scan-time complement of `Validate` (which proves cue times
against real keyframes at the cost of a full read): it spots an index that is present and non-empty yet keyed on the
wrong tracks, so seeking lands mid-GOP while every "has an index?" check passes.

```go
r, err := ops.CueHealth(ctx, "movie.mkv")
if err != nil {
    return err
}
if !r.Healthy {
    fmt.Println(r.Reason) // e.g. "the index keys on non-video tracks only (4210 cue(s), no video cue) - ... run mkvgo reindex"
}
```

`CueHealthReport`: `TotalCues`, `VideoCues`, `NonVideoCues`, `UnknownTrackCues` (references to tracks absent from the
Tracks element - a stale index), `NonVideoPct`, `PerTrack`, `FirstCueMs`/`LastCueMs`, `MaxVideoGapMs`/`MaxVideoGapAtMs`
(the worst hole and where it opens), `VideoEndMs`/`VideoEndExact` (what the tail is measured to: the video track's own
end from its statistics `DURATION` tag when the tag is shown to describe this file - same writing application and date
as the file, not past the declared duration - else the declared duration), `TailGapMs` (last video cue to that end,
always reported), `VideoShortfallMs` (picture the track's statistics say is missing from the stream: `NUMBER_OF_FRAMES`
short of the duration at the frame rate), `Holes` (every hole wider than 30s in file order, tail included when it
counts, capped at 16 - each a `CueHole{AtMs, GapMs, Content, VideoBlocks, Keyframes, VideoAbsentMs}`), `HasVideoTrack`, `Healthy`,
`Reason`. The facade re-exports `matroska.CueHealth`; the CLI is `cue-health` (exit 1 when unhealthy).

`ProbeCueHoles(ctx, path, report)` then looks INSIDE each hole - and nowhere else: one bounded walk per hole over the
clusters between the two cues that bracket it (their positions are in the index), block headers alone with payloads
skipped by size, constant memory - and sets its `Content`: `uncued-keyframes` (a reindex closes it), `no-keyframes`
(video frames but not one keyframe - only a re-encode makes the stretch seekable), or `picture-missing` (a stretch wider
than 30s without any video block: the picture is missing from the stream, nothing can cue it - judged on that stretch,
not on a frame count, since the GOP the opening cue starts is inside the hole too). The probe refuses to guess: a cue
whose position is not a cluster (a stale index), a walk that never reached the far side of the hole, or one over budget
leaves `Content` empty. `Diagnose` runs it on its own for an `index-sparse` finding and restates the detail and remedy
from what it found; the CLI is `cue-health -probe`.

`TrackEnds(ctx, path)` reports where each track's content REALLY ends - the declared duration is only the longest
track's end, on real files an audio track's, and says nothing about the others. `TrackEndsReport`: `DeclaredDurationMs`,
`Ends` (per track: `Track`, `Type`, `EndMs`, `Source`), `StartMs` (where the timeline starts - the first cluster's
timestamp, 0 on an ordinary file; a live recording starts wherever it was picked up, and since every `EndMs` is a
position on that timeline the content's length is `EndMs - StartMs`, the duration a file that declares none has),
`VideoEndMs`, `AudioShortfallMs`/`ShortAudioTrack` (how far the earliest-ending audio track stops before the picture),
`SkippedBytes` (damage the walk passed over inside the file, an element it could not read with media behind it; the cut
tail of a truncated file is not counted). Two stages, cheapest first: `statistics` - the per-track `DURATION` tag,
trusted only when it describes this file (same writing application and date, not past the declared duration: the checks
a muxer applies before believing one, since a tag copied through a remux certifies frames the file no longer holds;
`CueHealth` measures its tail against the same trusted end) - then a `walk`: from a cue 120 s before the end (900 s when
a track is still unseen; the end being the declared duration, or the last cue of an indexed file that declares none) the
final clusters are walked header-only, payloads skipped, constant memory, keeping each track's last block (its timecode
plus its duration or the track's default frame duration; an audio track stating neither - laced audio, typically - is
given the stride measured between its own blocks, or its last block would "end" where it starts). A track silent through
the widest window is `walk-bound` (it ended at or before `EndMs`, the window's start - the shortfall is then a lower
bound); a file with no index, or whose cue does not land on a cluster, is walked from its first cluster; the walk stops
at the first undecodable byte past the clusters (trailing junk) keeping what it saw, and a track not reached before such
a stop stays unknown rather than bounded. `Diagnose` runs it whenever the file has an index and raises `audio-short`
past 5 s - and hands the walked picture end back to the index verdict: a file stating no statistics had its tail
measured against the declared duration, and that last guess is replaced by the picture's real end (`Diagnosis.CueHealth`
then reports it exact, where the head-only `CueHealth` could not). The facade re-exports `matroska.TrackEnds`; the CLI
is `track-ends`; WASM `trackEnds`.

**The verdict judges the video cues, because they are what seeking uses**: the keyframe index is built from the
video-keyed cues and drops the rest. A cue on an audio track is therefore inert - and plenty of real muxers cue *every*
track, leaving an index that is mostly "non-video" and seeks perfectly. `NonVideoPct` is reported for that reason alone
(a high share is index bloat, which a reindex slims), never held against a file. A video file is unhealthy when its
index cannot serve a seek:

- no cues at all (`no-index`),
- cues referencing tracks that do not exist (`index-stale-tracks`: a stale or foreign index),
- not one video cue (`index-misskeyed`: the index seeks the audio, every seek lands mid-GOP),
- video cues leaving a hole wider than 30s (`index-sparse`: `MaxVideoGapMs`, measured between consecutive video cues,
  from 0 to the first, and from the last to the end of the PICTURE - a seek into the hole lands that far from its
  target; a reindex writes one cue per cluster holding a video keyframe, seconds apart). `Reason` says where the hole
  is: a tail ("the video cues stop at 00:00:59, 541s before the picture ends") or a hole in the middle ("a 65s hole at
  00:40:34").

The tail is measured against the picture's end, not the container's. The declared duration is the longest track's end -
on real files an audio track's, 30 to 110 s past the last frame - so the stretch from the last video cue to it is,
nearly always, sound outlasting picture: nothing to seek to, nothing any index could cue. The video track's own end is
read from the statistics `DURATION` tag mainstream muxers write per track (`VideoEndExact`), once the tag is shown to
describe this file; without it the tail counts only past what an outlasting track accounts for (5% of the duration,
never under 30s) - an index that stops before the picture does leaves far more. And when the same statistics say the
picture is missing where the hole is (`VideoShortfallMs`: `NUMBER_OF_FRAMES` short of the duration at the frame rate,
measured 183s on an episode whose 771 cues matched its 771 keyframes one for one), `Reason` says so and Diagnose's
remedy is the source, not a reindex - no index can cue frames that are not there.

An audio-only file legitimately cues audio and is judged on having cues at all.

## Diagnose (one-call triage with remedies)

`ops.Diagnose` classifies a file in one call and names the remedy for every defect, so a library scan routes each file
straight to the right repair instead of stacking separate probes. It composes the seek-index triage (`CueHealth`), the
per-track audio start delays (`AudioStartDelays`), and a declared-size coherence check; the full tolerant walk
(`MapDamage`) runs ONLY when the declared Segment size and the real file size disagree - the head-visible signature of
truncation or trailing junk. On a healthy file the whole call costs the head plus the first cluster(s).

```go
d, err := ops.Diagnose(ctx, "movie.mkv")
if err != nil {
    return err
}
for _, f := range d.Findings {
    fmt.Printf("[%s] %s -> %s\n", f.Kind, f.Detail, f.Remedy)
}
```

`Diagnosis`: `Healthy`, `Findings` (`Kind`/`Detail`/`Remedy`, plus `Track`/`DelayNs` on per-track findings),
`FileSize`/`DeclaredSize`/`MissingTailBytes` (the file's real size, where the container says it ends, and how much of
the declared file is absent from its end - the magnitude that routes a truncated file: a 9 KB stub is invisible in
playback, 41 MB is a missing scene; both engines), the full `CueHealth` report, `TimecodeScale` (the source's declared
timebase in nanoseconds per unit, Matroska only - 1000000 is one millisecond and is what nearly every file uses;
reported so a scan can single out the files an unusual timebase touches without opening each one again), `TrackEnds`
(from a tail walk bounded by the index; a file with no Cues is walked from its first cluster - it cannot be judged from
its head, and the reindex it needs reads it whole anyway - so damage inside it is found and named here), `AudioDelaysNs`
(every audio track's start delay, threshold or not), and `Damage` (the `SalvageReport`, present only when the walk ran:
when the declared and real sizes disagree, or when `Options.DeepVerify` asks for the whole file to be walked - damage
inside a cluster far from the tail, in a file whose head is sound, is out of reach of everything else, and a caller
wanting it found pays the full read deliberately). Finding kinds: `no-index`, `index-misskeyed` (not one cue keys on
video), `index-sparse` (the video cues leave a hole wider than 30s - the `Detail` names every hole with what the probe
found inside it, and the `Remedy` is the one that changes something: `mkvgo reindex` when a hole holds uncued keyframes,
re-acquiring the source when the picture is missing from the stream, re-encoding when the stretch has frames but no
keyframe; the head-only verdict stands where the probe could not conclude), `index-stale-tracks`, `audio-delay` (with
the exact retime invocation), `picture-missing` (a stretch the hole probe found without any video block: the picture
freezes there whatever the index does - located, with the track's statistics as corroboration; the source is the only
remedy), `audio-short` (an audio track ends more than 5 s before the picture, from `TrackEnds` - content against
content, a lower bound when the track was silent through the whole tail walked; the remedy is the source, playback pads
the gap with silence), `truncated` (source incomplete, recovered X of Y declared bytes - re-download; no tool can
restore the tail), `damaged` (repairable: resync), `trailing-junk` (surplus bytes past the declared Segment end -
benign, a rewrite drops them; never conflated with `truncated`), `streamed-size` (a Segment that declares no size:
reported in `Diagnosis.Notes`, facts that are no defect and leave the file `Healthy`; `Reindex` seals the size),
`null-padding` (up to `ebml.MaxNullPad` null bytes between two elements, left by an element that declares fewer bytes
than it holds, ahead of the first Cluster: counted in `Container.PaddingBytes` and not in `ResyncedBytes`; no media is
lost and every mkvgo call reads the file, but a reader that resynchronizes there can misread its head; `ReindexInPlace`
grows the Void they follow over them, `Reindex` rewrites the file without them),
`wrong-container`, `undeclared-compression` (a subtitle track stores zlib blocks without declaring the compression;
mkvgo inflates them, other readers do not), `unsized-laced-audio` (laced audio with no frame duration or count, whose frames do not
state their length either; MP4 outputs spread each block's frames over its span), `sample-table` (MP4 only: a track's sample table the file cannot
hold, or a sample lying outside every `mdat` box - the edits and remuxes refuse or misread it; re-download the source.
Only `Diagnose` looks for a sample outside every `mdat`: the remux and HLS paths read a sample at the offset its table
gives, since checking it on every open would cost a remote source more requests). Each kind is a constant
(`mkv.FindingTruncated`, ... ; `mkv.FindingKinds()` lists them). `Finding.Scope` (`mkv.ScopeHead` / `ScopeBody` /
`ScopeTail`) says where a defect of the file's bytes lies - a `damaged` finding in the `body` is media lost in the
middle, `truncated` and `trailing-junk` sit at the `tail`, undecodable bytes ahead of the first Cluster at the `head` -
and is empty on index, timing and track findings; `Finding.Track` is set on every per-track finding. The facade
re-exports `matroska.Diagnose`; the CLI is `diagnose` (exit 1 on findings); WASM `diagnose` (Blob-ranged, head-mostly).

A `.mkv` whose content is really ISO base media (MP4/MOV) is a classification, not an error: `Diagnose` returns one
`wrong-container` finding (remedy: rename/remux - or address the file through the content-routed `mkvgo.Diagnose`), so a
scan settles the file once instead of re-erroring on it every pass. `CueHealth` on the same file fails with an error
wrapping `ErrNotMatroska` (`errors.Is`-able) for callers probing the index directly. Content that is neither container
stays an error - there is nothing to classify about garbage.

**MP4/MOV counterpart - `mp4.Diagnose`, same `mkv.Diagnosis` shape**: entirely head-only. The top-level box layout
separates `truncated` (a declared box overruns the real end of file) from `trailing-junk`; `no-moov` is the re-download
verdict (nothing any tool can rebuild); and each track's edit list carries its presentation delay, reported per audio
track relative to the video anchor - `AudioDelaysNs` values plug straight into `mp4.RetimeTracks`, and the `audio-delay`
finding names the exact retime invocation. No `CueHealth`/`Damage` sections (the sample table is the index by
construction; there is no tolerant walk to run). Fragmented sources skip delay derivation (fragment timelines do not
honour edit lists consistently). `mp4.DeclaredSize` is the box-layout part alone - the file's size and where its boxes
declare it ends, one header read per box over every top-level box, a fragmented file's included (the rule `Diagnose`
applies) - which is what `info` uses to name an incomplete file.

**Cut short, head-only, either container** - `ops.SourceCutShort(ctx, path, opts...)` (facade `matroska.SourceCutShort`)
returns a `CutShort{FileSize, DeclaredSize}` when the source stops before the end it declares (its Matroska Segment, its
top-level MP4 boxes), nil for a whole file, trailing junk, or a source that declares no end (a Segment of unknown size).
`ops.CutShortOf(ctx, r)` is the same over an open `io.ReadSeeker`. `Diagnose` says `truncated` on the same sizes,
whether the cut falls inside a block or exactly between two clusters; the CLI's `info`/`probe -json` `truncated` object
and the WASM probe's `truncated` are this result.

**Container-agnostic entry point** - `mkvgo.Diagnose` (root package) sniffs the first bytes and routes to either triage,
so one scan loop covers a mixed library:

```go
import "github.com/gravity-zero/mkvgo"

d, err := mkvgo.Diagnose(ctx, path) // MKV/WebM or MP4/MOV, same report
```

## AudioStartDelays (native per-track A/V delay probe)

`ops.AudioStartDelays` measures the repack defect "audio content starts late" natively: for each AUDIO track (by
Matroska track number), how late its first block is relative to the first video keyframe, in nanoseconds - positive
means the audio begins after the video, and the negated value is exactly what `RetimeTracks` takes to cancel the delay.
On a file with no video the anchor is the earliest block of any track. Head-mostly: the track list is read head-only,
then clusters are walked just long enough to see every track's first block (typically the first cluster or two, bounded
at 64 MiB). Track numbers and delays come from the SAME parse - no correlating an external prober's order-based stream
listing with track numbers.

```go
delays, err := ops.AudioStartDelays(ctx, "movie.mkv") // map[trackNum]ns
shift := make(map[uint64]int64, len(delays))
for track, ns := range delays {
    if ns > 100_000_000 { // your threshold
        shift[track] = -ns
    }
}
err = ops.RetimeTracks(ctx, "movie.mkv", shift) // persistent repair...
// ...or cancel it at packaging time only, nothing written:
plan, err := mp4.PlanHLS(ctx, "movie.mkv", mp4.Options{AudioPresentationShift: delays})
```

The facade re-exports `matroska.AudioStartDelays`; the CLI surface is `diagnose` (per-track values in `audio_delays_ns`,
threshold crossings as findings).

`mkvgo.AudioStartDelays` (root package) is the same call whatever the container, routed on the first bytes:
`matroska.AudioStartDelays` for Matroska/WebM, `mp4.AudioStartDelays` for MP4/MOV, which reads the moov alone and takes
each audio track's leading empty edit against the earliest video track's (the values `mp4.Diagnose` reports, without its
triage). A track absent from the map was not measured - no block within the bounded scan, or a fragmented MP4, whose
timelines live in its fragments - and one present at 0 has no delay. The anchor is not a prober's stream start time: on
a Matroska whose video opens on frames ahead of its first keyframe, the two differ by that lead.

## StartTimeMs and ReorderDepth (where the file starts, how deep its video reorders)

```go
startMs, known, err := mkvgo.StartTimeMs(ctx, "movie.mkv") // 0, true for a file that starts at the head
depth, declared := mp4.ReorderDepth(&track)               // 2, true for a B-pyramid
```

`mkvgo.StartTimeMs` (root package) is where the file's presentation starts, routed on the first bytes: on Matroska/WebM
the earliest first block among the video and audio tracks, from the head and the first clusters
(`matroska.StartTimeMs`); on MP4/MOV the smallest leading empty edit among them, from the moov alone
(`mp4.StartTimeMs`). A subtitle ahead of the picture does not move it. `known` is false when nothing measures it: no
video or audio block within the bounded scan, a fragmented MP4.

`mp4.ReorderDepth` takes a video track read from either container and returns how many frames its H.264 or HEVC
parameter sets allow to precede a frame in decode order and follow it in output order (`max_num_reorder_frames`,
`sps_max_num_reorder_pics`): divided by the frame rate, the time a first frame is held back. `declared` is false when
nothing states it - another codec, a configuration record that cannot be read, an H.264 stream without a bitstream
restriction - and the depth is then unknown, not zero: only decoding frames tells it.

`matroska.VideoReorderDepth` answers for a file, Matroska/WebM or MP4/MOV, where the track alone cannot:

```go
r, err := matroska.VideoReorderDepth(ctx, "movie.mkv") // {TrackID: 1, Depth: 1, Declared: false, MeasuredFrames: 64}
```

It returns the declared depth when the configuration record states one. Otherwise, on a Matroska, the first keyframe is
read for parameter sets the stream carries itself; and when nothing declares a depth, it is measured on the stored order
and the presentation times of the first 64 frames, no payload read: `Declared` is then false, `MeasuredFrames` says how
many frames were looked at, and the rest of the stream may reorder deeper. `ErrNoVideo` on a file without a video track.

## Reinterleave (a file stored one track after the other)

```go
err := matroska.Reinterleave(ctx, "stored-in-blocks.mkv", "ordered.mkv")
```

`ops.Reinterleave` rewrites a Matroska/WebM with its blocks in the order of their time across the tracks. It is the
repair of a file stored in blocks - minutes of video, then the same minutes of audio - which `Analyze` shows as
`ClusterTimecodeBackstepMs` and which `Mux`, `Merge` and `AddTrack` refuse once a block sits further behind than a
Cluster reaches (their error names this rewrite). Each track is followed through the file by its own reader: the file is
read once per track, and the memory held is one frame per track and the cluster being written, whatever the size of the
stored blocks. The frames, their bytes and their order within a track are the source's, with the tracks, title,
chapters, tags and attachments; clusters and Cues are written anew. As in every rewrite of blocks, the laced frames of a
track that states a frame duration go out one a block (`Frames` is kept, `Packets` grows), and block times go through
milliseconds: exact on the 1 ms timebase, within a millisecond on a finer one. To check a result, compare `Analyze` on
both files: `ClusterTimecodeBackstepMs` at 0, and the same `Frames`, `Keyframes` and `Bytes` on every track.

## Reindex

`ops.Reindex` copies every cluster from `srcPath` to `dstPath` verbatim and writes a new SeekHead and Cues index derived
from the cluster contents. All other elements (Info, Tracks, Tags, Chapters, Attachments) are also copied verbatim.

The result is always reopened afterwards and its Cues checked against the index built during the copy -- a light,
head-only verification costing a few milliseconds. `Options.DeepVerify` additionally runs a full-read `Validate` on the
output and a byte-level payload comparison (`CompareBlocks`) against the source, proving the copy verbatim rather than
merely well-formed -- at the cost of a full read of the output (and of both files, for the comparison). A failed
verification returns an error; `dstPath` is left as written.

DeepVerify diffs, it does not gatekeep: the result's error-severity issues are compared against the source's by stable
identity (`Issue.Code` + `Issue.Track`, immune to messages whose numbers legitimately move), and only an issue the
operation ADDED refuses it. Defects the file already carried are delivered through `Options.OnPreexisting` - they have
their own remedy (typically a reindex) - so a correct repair of a file with heritage defects is never refused for them.
`Options.StrictVerify` restores the absolute behavior. This applies uniformly to `Reindex` (strict and `Resync`),
`ReindexReplace`, `ReindexInPlace` and `RetimeTracks`.

Trailing junk is tolerated without any option: bytes past the DECLARED Segment end that neither parse as an element nor
carry any trace of a Cluster are dropped from the output and reported through `Options.OnSkip`. Junk must prove itself:
a bounded scan looks for the 4-byte Cluster ID itself - not a structurally valid Cluster - so real media behind an
undershooting declared size keeps being copied, and a cluster CUT mid-write (invisible to structural validation
precisely because it is incomplete) keeps the strict refusal. A few surplus zero bytes at EOF - a common batch-tool
artifact that every reader ignores, since readers stop at the declared end - must not make a 2 GB file unrepairable.
Corruption INSIDE the declared Segment still refuses (wrapping `ErrCorruptSource`) - a top-level element that does not
decode, and equally a Cluster whose body does not parse to its end (a child overrunning it, a child header that does not
decode): the strict copy carries cluster bytes verbatim, and never carries bytes it cannot read into an output it
declares verified. That is what `Options.Resync` is for. The rollback delta, when requested, carries the dropped bytes:
`ApplyRollback` keeps reconstructing the original byte for byte, junk included.

`Reindex`, `ReindexInPlace`, `RetimeTracks` and `EditInPlace` skip up to 64 null bytes between two top-level elements
inside the Segment (a Void whose declared size is too small leaves such a run). `Reindex` drops them (the rollback delta
keeps them), `EditInPlace` makes them part of its new Void, `ReindexInPlace` grows the Void they follow over them (its
size field, in the journal and the rollback delta; when the field is too narrow for the new size, or no Void precedes
them, they stay), `RetimeTracks` in place leaves them in the file. A longer run is refused
as damage; `Reindex` and `RetimeTracks` wrap `ErrCorruptSource`.

```go
import "github.com/gravity-zero/mkvgo/mkv/ops"

err := ops.Reindex(ctx, "input.mkv", "output.mkv")
```

With a progress callback and the deep verification pass:

```go
err := ops.Reindex(ctx, "input.mkv", "output.mkv", mkv.Options{
    DeepVerify: true,
    Progress: func(processed, total int64) {
        fmt.Printf("\r%.1f%%", float64(processed)/float64(total)*100)
    },
})
```

### Resync (repair corrupted regions)

A live or streamed recording (unknown-size Clusters) is not corruption and needs no option: the strict `Reindex`
measures each such Cluster by walking its children, and the output states the sizes the source left open. It states the
duration too: a source whose `Info` declares no `Duration` gets one, set to where its content ends (the latest track
end) - the one addition to an otherwise verbatim `Info`, with a CRC-32 opening it resealed. `Reindex` with `Resync` and
`Salvage` do the same; the rollback delta still rebuilds the source byte for byte. An `Info` that declares its
`Duration` is copied as it is.

By default `Reindex` refuses a file whose top-level walk hits a corrupted region (an element whose declared size does
not match its real extent, damaged bytes inside a cluster body, raw junk between clusters -- typical of old repacks and
interrupted writes): the walker lands mid-payload and the garbage does not decode as an element. Such files often still
play everywhere, because players resynchronize and carry on. `Options.Resync` opts the reindex into repairing them:

```go
err := ops.Reindex(ctx, "input.mkv", "output.mkv", mkv.Options{
    Resync: true,
    OnRepair: func(r mkv.RepairedRange) {
        fmt.Printf("reconstructed [%d,%d), %d bytes kept\n", r.StartOffset, r.EndOffset, r.BytesKept)
    },
    OnSkip: func(r mkv.DamagedRange) {
        fmt.Printf("dropped bytes [%d,%d), approx %dms-%dms\n",
            r.StartOffset, r.EndOffset, r.ApproxStartMs, r.ApproxEndMs)
    },
})
```

The repair is surgical. On a damaged cluster the walk re-derives the truth from the bytes: it parses cluster children
from the body start ignoring the declared size, and on a break scans forward for the next chain-validated block (known
child IDs, in-bounds sizes, track numbers from the file's real track set, timecode continuity across the gap), splitting
the cluster around the damage instead of dropping its whole declared extent. A lying size field over an intact payload
is corrected with zero media loss; damage inside a body loses only the unrecoverable bytes. Recovery never guesses
timing: continuation runs are emitted under the original cluster's own Timestamp, and a region whose Timestamp cannot be
read is not block-recovered at all. The SeekHead and Cues are rebuilt from what survives, and the usual verification
chain still runs on the result.

Reconstructed regions are reported through `Options.OnRepair` and dropped ranges through `Options.OnSkip` (byte offsets
plus the approximate presentation time lost), both called only after every check has passed. The repair is still refused
when no valid resume point is found within the scan window (bounded, 64 MiB), when no cluster survives, or when more
than half of the walked payload would be dropped: a mostly-damaged file must not silently "repair" into a stub.

`Options.CleanCut` additionally resumes video after each gap at the next video keyframe: the first recovered video
frames after a gap are often P/B frames that reference lost pictures and decode with artifacts until the keyframe. Audio
resumes immediately (its frames are independent). The dropped bytes are counted in the salvage report (`CleanCutBytes`)
and the damaged range's end time extends to the resume keyframe.

A clean source produces output byte-identical to a strict `Reindex` and zero callback calls, so the option is free when
no damage exists. `Options.Resync` applies to `Reindex` and `ReindexReplace`; `ReindexInPlace` refuses it (repairs
cannot be patched into the file itself). Under `Resync`, `Options.DeepVerify`'s byte-comparison against the source only
runs when nothing was skipped, repaired or clean-cut (a damaged source cannot be walked for a verbatim proof); the
full-read `Validate` of the output always runs. For best-effort recovery of a file too damaged for these caps, see
`Salvage` below; to see what a repair would do before running one, see `MapDamage`.

One honest limit: the recovery is structural, not decode-level. A block whose framing is intact but whose payload tail
was overwritten is kept as-is (detecting it would require decoding the codec bitstream, which mkvgo never does) --
expect at worst one glitched frame at a damage boundary.

### ReindexReplace

`ops.ReindexReplace` rebuilds `path`'s seek index through a temporary copy in the same directory, runs the same
verification chain as `Reindex` (light always, plus the deep pass when `Options.DeepVerify` is set), and only then
atomically renames the copy over the original. The original is never touched until every check has passed. Needs write
permission on the directory (temp file + rename), not just on the file itself.

```go
err := ops.ReindexReplace(ctx, "video.mkv")
```

`Options.KeepBackup` preserves the pre-op original as `path+".bak"` instead of discarding it:

```go
err := ops.ReindexReplace(ctx, "video.mkv", mkv.Options{KeepBackup: true, DeepVerify: true})
```

A leftover `path+".mkvgo.tmp"` of a killed run is replaced, as any output's is; one another run is still writing is
refused with `mkv.ErrOutputBusy` (see [Custom Filesystem](#custom-filesystem-fs-port) for the rule).

### ReindexInPlace

`ops.ReindexInPlace` rebuilds the seek index by patching the file itself: the new Cues element is appended inside the
Segment, the Segment size extended, the head SeekHead repointed and any stale Cues element voided. Cluster bytes are
never moved and no copy of the file is created, so the operation needs write access to the file only (not the directory)
and uses no transient disk space beyond the new index itself.

It is crash-safe: every byte about to be overwritten is captured into a small journal appended inside the file (fsynced
before any patch, and preceded by a 64-byte intent record in the free tail of the head Void that names the original
size, so an append cut before the journal's trailer - a power loss mid-write - is still cut back), the result is
verified while the journal still allows a rollback -- the light head-only check always, plus the full-read `Validate`
pass with `Options.DeepVerify` -- and the journal is truncated away only once the checks pass. Any failure (including a
failed verification) restores the original bytes; a crash mid-operation is repaired by the automatic recovery the next
run performs, or explicitly:

```go
err := ops.ReindexInPlace(ctx, "video.mkv", mkv.Options{DeepVerify: true})

// After a crash mid-operation: restore the original bytes without reindexing.
recovered, err := ops.RecoverInPlace(ctx, "video.mkv")
```

Once `ReindexInPlace` has returned successfully there is no undo -- the journal only exists during the operation.
Streamed files (unknown-size clusters), truncated files and files whose head has no SeekHead or Void large enough for
the rebuilt SeekHead are refused with an explicit error pointing at `Reindex`, which copies and can therefore rebuild
anything readable. So are, with `ErrIndexNotHeadDiscoverable`, a file whose end is damaged and one whose metadata would
no longer be read: a reader takes a SeekHead naming the Cues as the whole index, so the rebuilt one also names the
Info, Tracks, Chapters, Tags and Attachments the old one left out, as far as the head has room.

FS port contract: the in-place operations (`ReindexInPlace`, `RetimeTracks`, `RecoverInPlace`) require the `OpenFile`
handle to implement both `Truncate(int64) error` and `Sync() error`, and refuse to patch otherwise. Sync is not
best-effort: the crash-safety guarantee IS the write barrier (journal made durable before any patch lands), so a handle
that cannot sync would degrade it silently. A port whose medium has nothing to flush declares that with an explicit
no-op `Sync` (as `mkv.MemFS` does); `os.File` provides both natively.

Choosing a variant: `Reindex` never touches the source (safest, needs a second path), `ReindexReplace` swaps a verified
copy over the original (atomic, needs directory permission and transient double disk), `ReindexInPlace` patches the file
(file-only permission, no disk duplication, seconds instead of a full copy on large files).

### RetimeTracks (cancel a constant A/V desync in place)

`ops.RetimeTracks` fixes the repack defect where a track's content starts late (a constant audio delay) by shifting its
block timecodes in place. Block timecodes are relative to their cluster's Timestamp - signed int16, +-32.7 s at the
standard 1 ms scale - so cancelling a delay of hundreds of ms is a 2-byte patch per block: no payload byte moves, no
rewrite, no temp file.

```go
// Track 2's audio starts 900ms late: move it earlier. Negative = earlier.
err := ops.RetimeTracks(ctx, "movie.mkv", map[uint64]int64{2: -900_000_000})
```

`RetimeTracks` picks the cheaper of two engines automatically: the in-place patch when the patches are few relative to
the file, the sequential rewrite (`RetimeTracksReplace`: the reindex engine patching timecodes on the fly - verified
copy, atomic swap, `Options.KeepBackup`, a rebuilt video-keyed index, unknown-size Segments accepted) when they are
dense, since each 2-byte patch dirties a whole page and in-place I/O grows past a full rewrite on multi-track movies.
`RetimeTracksInPlace` / `RetimeTracksReplace` force an engine.

The patches run under the same crash-safety journal as `ReindexInPlace` (rollback on any failed check, auto-recovery
after a crash), and `Options.RollbackSink` captures them as a rollback delta of a few hundred bytes. Cluster CRC-32
elements covering patched blocks are recomputed; CuePoints keyed on shifted tracks move by the same shift (an audio-only
file cues audio blocks; a mixed file cues video keyframes, which stay put unless the video track itself is shifted).
Several tracks can be fixed with different shifts in one pass - the map is per track. The shift is given in nanoseconds
and lands on the nearest whole timecode unit of the file: on a timebase of ~1/48000 s only multiples of 651 ms are whole
milliseconds, so demanding an exact multiple made a delay of a few hundred ms impossible to cancel rather than more
precise.

Refusals are explicit AND typed - route on `errors.Is` instead of parsing message text, every one of them permanent for
the same (file, shift) call:

| Sentinel | Refusal |
| --- | --- |
| `ErrShiftNotRepresentable` | The shift is smaller than one timecode unit at the file's TimecodeScale, so it rounds to no shift at all; the message names the smallest shift the file CAN express, which a caller cannot derive without its scale. A shift that is merely not an exact multiple of a unit is NOT refused - it is applied to the nearest one (within half a unit of the request), since no file can express finer than its own resolution. |
| `ErrShiftOutOfRange` | A relative timecode would leave int16 range, or an absolute timestamp would become negative. |
| `ErrUnknownTrack` | The shift map names a track the file does not have. |
| `ErrTrackHasNoBlocks` | The track exists but has nothing to shift. |
| `ErrUnknownSizeSegment` | Streamed (unknown-size) Segment - in-place engines only; the automatic mode routes it to the rewrite by itself. |
| `ErrCorruptSource` | The source does not parse (also wrapped by `Reindex`'s strict refusals): repair first - `Reindex` with `Options.Resync`, or `Salvage` - then retry. |
| `ErrNotMatroska` | The content is not Matroska at all (e.g. an MP4 disguised as `.mkv`): reroute, never retry. |
| `ErrMPEGTS` | The content is an MPEG transport stream or a Blu-ray M2TS, whatever its name: mkvgo does not read MPEG-TS, remux it to MP4 or Matroska first. The same error from every reader, the dispatch (`mkvgo.Diagnose`) and the repairs (`matroska.ErrMPEGTS` is `mp4.ErrMPEGTS`); never `ErrNotMatroska`, which sends a caller to the MP4 reader. |

Cues that mix shifted and unshifted tracks refuse the in-place engine only (the rewrite regenerates the index and lifts
it, so the automatic mode never surfaces it). Trailing junk past the declared Segment end never blocks the rewrite
engine: it is dropped from the output and reported through `Options.OnSkip` (see Reindex below). `Options.DeepVerify`
re-walks the file afterwards and checks every shifted track's first block moved by exactly the requested shift, on top
of the always-on read-back verification of every patch.

The facade re-exports it all: `matroska.RetimeTracks` and the same sentinel names.

**MP4/MOV counterpart - `mp4.RetimeTracks`, same signature over `mp4.Options`**: the shift edits each track's presentation through its edit
list (`edts`/`elst`) in the moov, the container's native mechanism for exactly this - no block or sample is touched at
all, so the repair is a few bytes whatever the file size. An empty edit at the head of the track's list is grown, shrunk
or created, and an empty edit after the media (a pause) stays where it is; track and movie durations follow. File-only
write permission, crash-ordered on EVERY layout: the new moov is appended and synced to disk first, then the old one is
retired to a `free` box with a single 4-byte type flip - the file carries exactly one intact, authoritative moov at
every instant, and no in-place overwrite of the only moov (which a torn write could destroy) ever happens. The retired
moov stays behind as a `free` block; a faststart source is no longer faststart afterwards (re-run the faststart remux if
progressive HTTP serving needs it). The handle must implement `Sync` (same contract as the Matroska in-place family).
Explicit refusals: presenting a track before the presentation start (MP4 cannot without trimming media content: the
refusal says how far to delay the other tracks instead), a shift below half a tick of the movie timescale, a file cut
short whose sample tables point past its end (as `mp4.EditInPlace`), unknown tracks, fragmented MP4. There is deliberately no
`KeepBackup`: copying a whole file to guard a moov-only patch would contradict the constant-cost promise - the safety
model is the crash-ordered write (a readable file at every instant), which is atomicity, not a restorable backup; a
workflow that demands one copies the file itself first.

**Container-agnostic entry point**: the root package routes for you, exactly like the CLI - the container is sniffed
from the file's FIRST BYTES (never the name, so a mislabeled file routes correctly; `mp4.OpensLikeISOBMFF(head)` is that
test, true when the first 8 bytes are the header of a box an MP4/MOV opens with):

```go
import "github.com/gravity-zero/mkvgo"

err := mkvgo.RetimeTracks(ctx, path, map[uint64]int64{2: -900_000_000})
```

Matroska-engine-specific options (`DeepVerify`, `StrictVerify`, `KeepBackup`, `RollbackSink`) refuse loudly on an MP4
source instead of being dropped silently - call `matroska.RetimeTracks` directly when you need them and know the
container.

### Salvage (damaged files)

`Reindex`/`Validate`/`BlockReader` refuse mid-file corruption by design -- that stays. The refusal is explicit: an
element that cannot be read - it overruns the file, or its header does not decode (a zeroed region) - while a valid
Cluster follows is reported as a `*reader.DamageError` (`errors.Is(err, reader.ErrDamagedRegion)`, `Offset` and
`Resume`), which names the repair and deliberately does not match `io.ErrUnexpectedEOF` - the error of a truncated TAIL,
which the remux paths tolerate by stopping there and report through `Options.OnTruncated`. The source's own failure
(I/O, a cancelled context, a replaced file) is never taken for damage. `RemuxToMP4` and the full HLS packaging therefore
refuse a file damaged in its middle instead of delivering its head. The on-demand window walks pass over a damaged
region when it is short - under `mp4.Options.DamageBytes`, 64 MiB by default (`HLSPlanStats.DamageSkips`): the window
holding its start serves what it read before it - less the block the region cuts, closing on the track's frame duration
instead of a frame stretched over the hole -, a window whose cue points into it is timed where it starts, the video
resumes on the first keyframe past the region and the lost stretch serves that keyframe (or the cut window's own opening
one) once a second, a still image with no empty fragment or hole for a player to trip on, the windows behind it are
whole, and the plan remembers the region so no later window scans it again. A longer region is refused
(`DamageRefusals`): the error matches `reader.ErrDamagedRegion` with `Resume` -1, and the plan refuses the windows
seated inside it without looking again. A block naming a track the file does not declare is dropped (garbage that
happens to parse; `SetKnownTracks` for a reader that never passes over the Tracks element) and marks where the damage
starts. A measurement can opt into walking past it (`BlockReader.SetSkipDamage`, `SkippedBytes`, `SkippedRanges`) and
bound how far it looks (`SetDamageScan`, which also classifies a failure on the reader's seat): `TrackEnds` does,
reports `SkippedBytes`, and `Diagnose` raises `damaged` from it. A zeroed region (the pieces a download never received)
is walked to its end whatever its length; the 64 MiB scan cap bounds only a search through actual garbage. `ops.Salvage`
is the separate, explicitly lossy-tolerant operation: it walks `srcPath` exactly like `Reindex` (metadata elements and
cluster payloads copied verbatim, the Cues index rebuilt from real video keyframes), but a structural failure inside the
cluster stream -- a header that will not decode, a declared size that overflows, a cluster body whose children do not
parse to its end -- is not fatal. The damaged region is repaired surgically when the bytes allow it (the same mechanism
as `Reindex` with `Options.Resync` above: lying sizes corrected losslessly, chain-validated blocks around a gap kept,
`Options.CleanCut` honored) and only what cannot be recovered is skipped and recorded. A truncated source yields a
damaged range running to EOF (complete blocks before the cut are kept); a clean source yields zero damaged ranges and a
result equivalent to `Reindex`.

```go
import "github.com/gravity-zero/mkvgo/mkv/ops"

report, err := ops.Salvage(ctx, "damaged.mkv", "recovered.mkv")
if err != nil {
    // A hard failure: the bounded resync scan gave up without reaching a
    // valid Cluster or real EOF, or a genuine I/O error. No output on failure.
    return err
}
for _, dr := range report.DamagedRanges {
    fmt.Printf("lost bytes [%d,%d), approx %dms-%dms\n", dr.StartOffset, dr.EndOffset, dr.ApproxStartMs, dr.ApproxEndMs)
}
fmt.Printf("%d clusters copied, %d bytes recovered, %d bytes skipped\n",
    report.ClustersCopied, report.BytesCopied, report.BytesSkipped)
```

`SalvageReport`:

| Field | Meaning |
| --- | --- |
| `ClustersCopied` | Number of clusters carried over into the output (including clusters rebuilt around damage). |
| `BytesCopied` | Total source bytes (metadata elements + cluster payloads) successfully carried over. |
| `BytesSkipped` | Total source bytes lost to damage (sum of every `DamagedRange`'s span). |
| `DamagedRanges` | `[]DamagedRange{StartOffset, EndOffset, ApproxStartMs, ApproxEndMs}`, one entry per skipped span, in file order. |
| `RepairedRanges` | `[]RepairedRange{StartOffset, EndOffset, BytesKept}`, one entry per region reconstructed around damage (media kept that a plain skip would have dropped). |
| `CleanCutBytes` | Video bytes intentionally dropped after gaps up to the next keyframe (`Options.CleanCut`). |
| `TruncatedTail` | The damage reaches the end of the file AND began inside the declared Segment: an incomplete source (interrupted download), whose tail no tool can restore - display "re-download" rather than "repair". Mid-file damage alone leaves it false, and so do surplus bytes lying entirely PAST the declared Segment end (trailing junk, a crashed in-place journal): bytes in excess are not bytes missing - they still count in `DamagedRanges`/`BytesSkipped`, but dropping them loses nothing. |

Never in-place: `dstPath` is always a separate file. The result is reopened afterwards and its Cues checked against the
ones built during the walk -- the same light verification `Reindex` always runs -- so a bug in `Salvage` itself (not the
source's damage) still surfaces as an error.

Prefer `Reindex` whenever the source is expected to be intact -- it fails loudly on any corruption instead of silently
accepting data loss. `Reindex` with `Options.Resync` covers the middle ground: tolerant like `Salvage`, but capped
(refuses a mostly-damaged source) and running the full reindex verification chain. Reach for `Salvage` only when even
that refuses and the goal is the best possible recovery, not proof of fidelity.

### MapDamage (dry-run)

`ops.MapDamage` runs the exact walk `Salvage` runs - surgical recovery, damage ranges, repairs, optional clean-cut
accounting - but writes nothing. The returned report is the one the equivalent `Salvage` (or `Reindex` with
`Options.Resync`) would produce, so the decision to repair can be made with the numbers in hand:

```go
report, err := ops.MapDamage(ctx, "suspect.mkv")
if err != nil {
    return err
}
for _, dr := range report.DamagedRanges {
    fmt.Printf("a repair would lose [%d,%d), approx %dms-%dms\n",
        dr.StartOffset, dr.EndOffset, dr.ApproxStartMs, dr.ApproxEndMs)
}
```

The facade re-exports the types and functions: `matroska.Salvage`, `matroska.MapDamage`, `matroska.SalvageReport`,
`matroska.DamagedRange`, `matroska.RepairedRange`.

### Rollback delta (undo a repair without a backup copy)

Every repair that rewrites a file (`Reindex` strict or with `Resync`, `ReindexReplace`, `Salvage`, `ReindexInPlace`) can
emit the inverse delta - the recipe to reconstruct the pre-repair ORIGINAL from the repaired output - instead of forcing
the caller to keep a full backup copy. The repair copies cluster payloads verbatim and already knows where each run
lands, so the delta is mostly "copy this range of the repaired file" plus literals for what was dropped or re-encoded:
typically well under 0.1% of the source size. Emitting it costs one extra sequential read of the repaired file (its
sha256 gates the rollback); the in-place path persists its crash journal as the entry and emits it while the journal
still allows undoing a failure.

```go
delta, err := os.Create("movie.rbd")
if err != nil {
    return err
}
defer delta.Close()

err := ops.Reindex(ctx, "movie.mkv", "repaired.mkv", mkv.Options{
    Resync:           true,
    RollbackSink:     delta,
    RollbackRequired: true, // a failed delta fails the repair; default false = best-effort
    OnRollback: func(i mkv.RollbackInfo) {
        fmt.Printf("delta: %d bytes, original sha256 %x\n", i.Bytes, i.SrcSHA256)
    },
})

// Later, to undo the repair:
d, err := os.Open("movie.rbd")
if err != nil {
    return err
}
defer d.Close()
err = ops.ApplyRollback(ctx, "repaired.mkv", d, "restored.mkv")
```

`ApplyRollback` is hash-gated twice: it refuses to reconstruct when the repaired file no longer matches the entry (it
changed since the repair), and it never delivers an output whose sha256 does not match the original's. A torn or
corrupted entry (per-entry crc32c) is refused, and no output file survives a refusal. The entry format is framed and
append-friendly, so a caller can pack many entries into one ledger file and hand `ApplyRollback` a reader positioned at
the right one. `MapDamage` ignores the sink (a dry-run writes nothing, so there is nothing to roll back); a remux-class
operation (re-laced payloads, no byte mapping) never emits a delta - the absence of an entry tells the caller to fall
back to a full copy.

The facade re-exports `matroska.ApplyRollback` and `matroska.RollbackInfo`.

---

## Analyze (Stream Statistics)

`ops.Analyze` walks a Matroska/WebM file's block HEADERS - track, timecode, keyframe flag, byte size, duration - to
compute the frame-accurate stream statistics a `-count_frames`/`-show_packets`-style probe reports, without ever
decoding a sample: no pixel or audio decoding happens anywhere in the walk.

For an audio track the report also summarises the frame sizes, lacing expanded as `Frames` is: `MinFrameBytes`,
`MaxFrameBytes`, `DistinctFrameSizes` (counted up to 256; 257 means more), `FrameSizeChanges` (frames whose size differs
from the one before, in stored order) and `FirstFrameSizeChangeMs`. An average hides a splice: on a constant-bitrate
codec, a track whose frames change size at a join decodes without an error and plays silent. The same fields come from
an MP4's sample sizes.

`BlockReader.SetHeaderOnly` discards each unlaced block's payload instead of handing it out (`Block.Size` is still
reported), so the CPU and memory cost is proportional to the block-HEADER count, never the media volume. The I/O is not:
every block header is visited, and the payloads between them are mostly read through by the read-ahead rather than
seeked over - a 6.2 GB 1080p film reads 97 % of its bytes. Plan on a full read of the file, remote sources included. A
laced block's lacing header still has to be decoded to size its frames, but the payload is dropped right after, never
held. Memory stays bounded: only small per-track counters and a trailing-1-second bitrate window are kept, never the
blocks themselves - `Analyze` scales to files with millions of blocks.

```go
import "github.com/gravity-zero/mkvgo/mkv/ops"

report, err := ops.Analyze(ctx, "video.mkv")
if err != nil { return err }

fmt.Printf("duration %dms (declared %dms), %d clusters, %d blocks\n",
    report.DurationMs, report.DeclaredDurationMs, report.ClusterCount, report.BlockCount)

for _, ts := range report.Tracks {
    fmt.Printf("track %d (%s/%s): %d frames (%d packets), %d keyframes, avg %d bps, peak %d bps\n",
        ts.TrackID, ts.Type, ts.Codec, ts.Frames, ts.Packets, ts.Keyframes, ts.AvgBitrateBps, ts.PeakBitrateBps)
}
for _, w := range report.Warnings {
    fmt.Println("warning:", w)
}
```

`TrackStats` (one per track):

| Field | Meaning |
| --- | --- |
| `Frames` | Exact frame count, lacing expanded: a laced audio block stores several frames under one stored (Simple)Block, and each is counted individually. |
| `Packets` | Count of STORED (Simple)Block/BlockGroup elements - what a laced track's `Frames` divides among. `Packets == Frames` for an unlaced track (real-world video is never laced). |
| `Keyframes` | Count of frames carrying the keyframe flag. |
| `Bytes` | Sum of frame payload sizes seen (`Block.Size`, populated even in the header-only walk). |
| `DurationMs` | This track's last frame's end time (timecode + duration), the maximum seen over every frame. |
| `AvgBitrateBps` / `PeakBitrateBps` | Average over the whole track; peak over the densest trailing 1-second window of frame bytes. |
| `MinGopFrames` / `MaxGopFrames` / `AvgGopFrames` | Frame-count spans between consecutive VIDEO keyframes. Zero for non-video tracks - audio has no GOP structure, every frame is independently decodable. |
| `KeyframeEveryMsAvg` | Average milliseconds between consecutive video keyframes. |
| `MaxKeyframeGapMs` / `MaxKeyframeGapAtMs` | Widest TIME span between consecutive video keyframes, and the keyframe it opens at. The frame-count GOP cannot see a stretch the frames are missing from (61 s without a video packet read as "GOP max 253"); a seek-sized hole is only visible in time. |
| `Reordered` | Video-only, a decode-free HEURISTIC: a presentation timecode (`Block.Timecode`) that goes backwards in decode order (the order `Next` delivers blocks) is consistent with B-frame reordering, but is not a certainty from headers alone - treat it as a hint, not a decoded fact. |
| `FrameRateAvg` | `Frames*1000/DurationMs`. |
| `FrameRateMode` | Video-only: `"cfr"` (constant frame rate) or `"vfr"` (variable), derived decode-free from the deltas between consecutively PRESENTED frame timecodes: a bounded window (64 frames, well past the 16-frame H.264/HEVC reorder cap) restores presentation order first, since blocks are stored in decode order and B-frame reordering would otherwise read as duration variance. The verdict is outlier-robust: `"vfr"` only when more than 1% of the deltas (and at least 2) sit farther than +-1ms from the modal delta - the +-1ms slack absorbs ms quantisation (a constant 23.976fps track legitimately alternates 41ms/42ms deltas), and isolated dropped-frame holes or splices on an otherwise constant-rate track stay `"cfr"`. `""` when unknown (fewer than 2 frames) or for a non-video track. |
| `FrameDurationVarianceNs` | The spread (max delta - min delta) between consecutive presentation-ordered video frame timecodes, in nanoseconds - 0 for a perfect CFR track. A diagnostic magnitude only: a single anomalous frame widens it arbitrarily, so it does not decide `FrameRateMode`. |
| `FrameDurationOutlierFrac` | The fraction (0..1) of presentation-ordered video frame-timecode deltas farther than +-1ms from the modal delta - the fine-grained signal `FrameRateMode` thresholds on, exposed so a consumer can apply its own cutoff. |

A VFR video track (`FrameRateMode == "vfr"`) adds a Warning: some downstream pipelines (fixed-segment HLS, certain
hardware decoders) assume constant frame rate and can misbehave on true VFR content.

`AnalyzeReport`:

| Field | Meaning |
| --- | --- |
| `DurationMs` | The container's TRUE duration - the latest track end seen during the walk. |
| `DeclaredDurationMs` | The Segment `Info` `Duration` element, before the walk confirms it. |
| `StartMs` | Where the timeline starts (earliest frame timecode); 0 on an ordinary file. The durations are end positions on that timeline: the content spans `DurationMs - StartMs`, which is what the rates are measured over. |
| `OverallBitrateBps` | Total bytes across every track, over the span the content covers. |
| `ClusterCount` / `BlockCount` | Number of Cluster elements entered, and stored (Simple)Block/BlockGroup elements seen. |
| `ClusterTimecodeBackstepMs` | Largest drop of the Cluster Timestamp between two consecutive clusters in file order (ms); 0 for an interleaving muxer. A large value (seconds to minutes) means the tracks are stored in single-track blocks - a two-input remux with a large interleave delta - which a direct-play client stalls on and an on-demand packager reads several times over. Header-only, deterministic (every cluster is seen, no sampling); a Warning names it past 1 second. |
| `Tracks` | `[]TrackStats`, one per track, in `Container.Tracks` order. |
| `Warnings` | Timing sanity issues: a declared-vs-true duration mismatch over 1 second, a track's timecode jumping backwards by more than a second, clusters out of time order by more than a second (block-ordered tracks), a track with zero frames, or a track whose frame durations could not be determined (no `BlockDuration`, no usable `DefaultDuration`). |

Supports the FS port like every other operation (`mkv.Options{FS: ...}`), so a remote file can be analyzed the same way
`Validate` and `Reindex` do.

The facade re-exports it: `matroska.Analyze`, `matroska.AnalyzeReport`, `matroska.TrackStats`.

An MP4/MOV (told from its first bytes, not its name) is analyzed from its sample tables (`stsz` sizes, `stts` durations,
`ctts` composition offsets, `stss` sync samples; a fragmented file's from its `moof`s) through the same accumulators, so
it reads as its Matroska remux does: no media is read, only the movie header and fragment headers. Every sample is one
packet (`BlockCount`); `ClusterCount` and `ClusterTimecodeBackstepMs` are Matroska measures and stay 0, and
`DeclaredDurationMs` is the `mvhd` duration (0 for a fragmented file). The sample walk is exported as
`mp4.ForEachSample`.

---

## Fingerprint (Content Identity / Dedup)

`ops.Fingerprint` computes a container-independent content identity for a file: a per-track SHA-256 over each frame's content (a
compressed track inflated, a stripped header put back; the digest `CompareBlocks` and `CONTENT_SHA256` compute over the
stored bytes equals it only for a track stored as is), plus a single `Presentation` hash over all of them.
Two files carrying the same audio/video/subtitle streams fingerprint identically even when their container metadata
differs (title, muxing app), their tracks are stored in a different order, or one is Matroska/WebM and the other MP4/MOV -
the use case is cross-container dedup in a media library: detect that a re-encode-free remux, or a re-mux with reordered
tracks or a different container, is really the same content, without a byte-for-byte comparison of the containers
themselves.

MP4/MOV sources are hashed straight from their samples (`mp4.ForEachBlock`: the blocks `RemuxFromMP4` would write, every
audio/video sample's compressed bytes verbatim), read in bounded pieces with no temporary file and one sample held at a
time - so an MP4 and an MKV carrying the same encode fingerprint identically, in the same bounded memory. A source cut
short - a Matroska that stops before the end its Segment declares, an MP4 whose media runs past the end of the file - is
refused with an error matching `ops.ErrSourceTruncated` (`matroska.ErrSourceTruncated`, `mkv.ErrSourceTruncated`): a
digest over what arrived would pass for the complete file's. The one normalization: subtitle tracks are decoded to plain
UTF-8 text (tx3g/WebVTT) rather than digesting the raw MP4 sample framing, so a subtitle track's digest reflects its
decoded text, not its MP4 container bytes. A track in a codec `RemuxFromMP4` cannot carry is absent from the report.

Like `Analyze`, this reads the whole file, but here every track's frame payload is also hashed.

```go
import "github.com/gravity-zero/mkvgo/mkv/ops"

fp, err := ops.Fingerprint(ctx, "video.mkv")
if err != nil { return err }

fmt.Println("presentation:", fp.Presentation)
for _, tf := range fp.Tracks {
    fmt.Printf("track %d (%s/%s): %s\n", tf.TrackID, tf.Type, tf.Codec, tf.SHA256)
}
```

`FingerprintReport`:

| Field | Meaning |
| --- | --- |
| `Presentation` | Hex SHA-256 identity for the whole file's content - see the recipe below. |
| `Tracks` | `[]TrackFingerprint`, one per track, in `Container.Tracks` order. |

`TrackFingerprint`:

| Field | Meaning |
| --- | --- |
| `TrackID` | The track's ID (matches `Track.ID`, `TrackStats.TrackID`). |
| `Type` / `Codec` | The track's type and codec string. |
| `SHA256` | Hex SHA-256 over the track's frame content in decode order, decoded when the track is stored compressed or header-stripped - the digest `CompareBlocks` computes for a track stored as is. |

**Presentation recipe** (reproducible independently of this implementation):

1. For each track, take `hex(SHA-256 over its frame payloads in decode order)` - `TrackFingerprint.SHA256`.
2. Build a sort key `"type|codec|sha256hex"` for each track and sort the tracks by that key, ascending, byte-wise.
   Sorting by content (not by `TrackID` or file order) means a remux that reorders tracks produces the same sorted
   sequence.
3. Concatenate the sorted tracks' raw 32-byte SHA-256 sums (not their hex form) in that order, and take the SHA-256 of
   the concatenation.
4. `Presentation` is that final hash, hex-encoded.

Supports the FS port like every other operation (`mkv.Options{FS: ...}`).

The facade re-exports it: `matroska.Fingerprint`, `matroska.FingerprintReport`, `matroska.TrackFingerprint`.

---

## Stream I/O (non-seekable io.Reader / io.Writer)

### Reading from a stream

`reader.ReadStream` parses the EBML header and front-loaded segment metadata from a plain `io.Reader`, then returns a
`*BlockReader` ready to iterate blocks. No Seek is ever issued. SeekHead and Cues are skipped because they are not
usable in a forward-only stream.

```go
import "github.com/gravity-zero/mkvgo/mkv/reader"

c, br, err := reader.ReadStream(ctx, r) // r is any io.Reader
if err != nil { return err }

fmt.Println(c.Info.Title)
for _, t := range c.Tracks {
    fmt.Printf("#%d %s %s\n", t.ID, t.Type, t.Codec)
}

for {
    block, err := br.Next()
    if err == io.EOF { break }
    if err != nil { return err }
    // block.TrackNumber, block.Timecode, block.Keyframe, block.Data
}
```

`reader.NewStreamBlockReader` provides a lower-level entry point when the caller has already parsed metadata elsewhere
and only needs block iteration from a bare `io.Reader`:

```go
br, err := reader.NewStreamBlockReader(r, timecodeScale)
```

### Writing to a stream

`writer.NewStreamWriter` writes a valid MKV stream to any `io.Writer` without ever seeking back. The Segment and each
Cluster are written with unknown size. No SeekHead or Cues are emitted.

```go
import "github.com/gravity-zero/mkvgo/mkv/writer"

info := mkv.SegmentInfo{TimecodeScale: 1_000_000}
sw, err := writer.NewStreamWriter(w, info, tracks) // w is any io.Writer
if err != nil { return err }
defer sw.Close()

// A cluster opens on the first block and on every keyframe block.
if err := sw.WriteBlock(mkv.Block{
    TrackNumber: 1,
    Timecode:    0,
    Keyframe:    true,
    Data:        frameData,
}); err != nil {
    return err
}

// Force a cluster boundary at any point.
sw.FlushCluster()
```

---

## Splitting and Joining

**Split by time ranges:**
```go
files, err := matroska.Split(ctx, matroska.SplitOptions{
    SourcePath: "video.mkv",
    OutputDir:  "./parts/",
    Ranges: []matroska.TimeRange{
        {StartMs: 0, EndMs: 300000},
        {StartMs: 300000, EndMs: 0},  // 0 = end of file
    },
})
// files = ["parts/part_001.mkv", "parts/part_002.mkv"]
```

**Split into fixed-duration, keyframe-aligned segments:**
```go
files, err := matroska.Split(ctx, matroska.SplitOptions{
    SourcePath: "video.mkv",
    OutputDir:  "./segments/",
    EveryMs:    6 * 60 * 1000, // ~6-minute parts, cut at video keyframes
})
```

Boundaries come from the Cues index (the first keyframe at/after each
multiple); a file without Cues must be reindexed first. `Pattern` names the
parts (default `part_%03d.mkv`); when splitting by chapters the `{title}`
token is replaced by the sanitized chapter title: every ASCII character but
letters, digits, space and `-_.()` becomes `_`, every character past U+007F
stays as it is, leading and trailing spaces and dots are trimmed, a name Windows reserves for a device (`CON`, `NUL`,
`COM0`-`COM9`, `COM¹`-`COM³`, the same for `LPT`) takes a leading `_`, and every part is checked to stay under
`OutputDir`. Unlike the CLI's single-output commands, `Split` does not refuse
an existing file: a part whose name is taken is overwritten, but a part that
would be the source itself is refused before any part is written. The modes
are read in this order when several are set: `ByChapters`, then `EveryMs`,
then `Ranges` (the CLI refuses more than one). Under `ByChapters` the first part starts at 0, so what plays before the
first chapter is in it.

**Split by chapters:**
```go
files, err := matroska.Split(ctx, matroska.SplitOptions{
    SourcePath: "video.mkv",
    OutputDir:  "./chapters/",
    ByChapters: true,
})
```

Cut policy (keyframe alignment): a segment starts at the first **video
keyframe** at/after `StartMs` (leading audio and mid-GOP video are dropped so
the segment starts decodable) and ends right before the next video keyframe
at/after `EndMs` (the straddling GOP is kept, so chaining segments loses no
frame). Every part after the first opens on its keyframe at 0; sound stored
after that keyframe but timed before it goes to the part before. An open-GOP
keyframe also stores, after it, pictures shown just before it, which decode
only with the GOP before: they stay out of both parts, the part before holds its
last picture to the cut, and a Matroska `Join` of the parts therefore lacks
them, two or so pictures per seam, its timeline and sound intact. For an exact
round trip of an open-GOP source, split and join it as MP4, whose edit list
keeps them hidden. A range that contains media but no video keyframe is an
explicit error, met when its part is written (the parts before it stay); a source
that stops before the end its Segment declares (a download not finished) is
refused with `ErrSourceTruncated` before any part is written. Audio-only sources cut exactly at the requested times.

A segment's timeline starts at the first frame it actually keeps, not at the
time it was asked for: those differ by however far the source's next keyframe
was, and counting from the requested time would open the segment on a hole of
that length. Its chapters are clipped to its range and measured from the same
first frame, and the duration it declares is the stretch it holds - a little
more than the range, since it keeps the GOP straddling its end.

Its chapters are decided on that same first frame, not on the bound the part was
asked for: a marker between the two names a frame the PREVIOUS part holds, so
that is the part it goes to. A part still opens on the chapter that was playing
when it starts, at its own zero - both statements are true, and `Join` is the
one that knows the second is the first still running (see below).

Each part is a segment of its own: it gets its own `Info.SegmentUID` (derived
from the source, so splitting the same file twice writes the same bytes) rather
than the source's, and consecutive parts are chained through `Info.PrevUID` and
`Info.NextUID`. That chain is what `Join` reads to tell slices of one timeline
from files that merely follow each other. When the part's last picture had to be
given a duration to reach the cut (a cut between milliseconds, an open GOP's
leading pictures left to the next part), a `SPLIT_HOLD` tag on its track names
that picture; `Join` of the linked parts writes it without that duration, as
the source stores it. Split and Join never carry the tag over; an edit that
keeps a part's tags (EditMetadata, Merge, retime...) keeps it with them.

**Join sequential files:**
```go
err := matroska.Join(ctx, []string{"part1.mkv", "part2.mkv"}, "full.mkv")
```

Join requires the same track layout (count, types, codecs, codec
configuration, compression, picture size, sample rate, channels) in every file
and errors on mismatch. It pairs tracks by position, so a track stating another
language than the first file's (an English and a French audio swapped) is
refused too; a track stating none, or `und`, pairs with any. A later file's
encoder priming (`CodecDelay`) is not played at the seam: its whole priming
frames are dropped, and what is left inside the next frame (an Opus pre-skip, a
few ms) is marked as a negative `DiscardPadding`, which a decoder drops from that
frame's start; a part that continues the one before has no priming. Title and tags come from the first file
(first-wins). Attachments are pooled from every source, identified by content
rather than by name, with the conventional cover art kept single.

Where a seam falls depends on what the two files are to each other. Two files
that merely follow one another resume after everything the previous one holds -
the last frame's measured end across its tracks, its audio tail included, never
the declared duration, so a container that declares more than it holds opens no
gap at the seam. Parts of one timeline resume where the **picture** does
instead: `Split` chains its parts through their segment identity
(`Info.PrevUID`/`NextUID`), and `Join` reads that chain. The distinction is not
cosmetic - a cut runs down the file at a video keyframe, so it is exact on the
video track and on no other: interleaving leaves the part before the cut holding
sound from after it, and the part after the cut opening on sound from before it.
Rejoined on the measured end, each seam gains that overlap and the film drifts a
little further out at every one. Parts joined out of order, or with one missing,
do not form a chain and get the ordinary seam.

Chapters are different: they are timeline data, so **every** source
contributes its own, shifted onto the joined timeline by the offset its blocks
were really written at - the measured end of the files before it, not their
declared durations. Splitting a film on its chapters and joining the parts back
therefore returns every chapter, each one landing on its part's seam. Colliding
ChapterUIDs (the norm when the parts were cut from one original) are renumbered,
the first claimant keeping its UID. Two sources may each carry a chapter around
a seam: for files that merely follow each other both are kept - their timestamps
differ, and dropping either would be an editorial call - while for parts of one
timeline the second is the first still running and is dropped, so a rejoined
split names each chapter once, at the instant it was cut on. Chapters linked to
another segment (ChapterSegmentUID) are
dropped, since the join makes that reference meaningless, and only each source's
default edition is joined, under the first source's EditionUID.


**Prove a split lost nothing, without joining it back:**
```go
// One file against the concatenation of its parts, in order. Per-track,
// block for block, byte for byte - and no temporary copy of the film.
diffs, err := matroska.CompareBlocksConcat(ctx, "film.mkv",
    []string{"part1.mkv", "part2.mkv", "part3.mkv"})
// len(diffs) == 0  =>  the parts hold exactly what the source holds
```

`CompareBlocks` answers the same question for a single file on each side (a
remux, a reindex, a join). Both match tracks by position, Matroska/WebM only.

`CompareContainers(a, b)` diffs the metadata of two already-read containers -
info, tracks, chapters, tags, attachments - with no media read, and is
container-agnostic: compare an `mp4.OpenMeta` result against a Matroska one
to check what a remux carried over. The CLI's `compare` (without `-blocks`)
is this; with `-blocks` it adds `CompareBlocks`/`CompareBlocksConcat`.

Split and Join measure the content-derived tags of what they write rather than
copying the source's, so a part describes its own slice and a joined file its own
whole. The two families differ on purpose:

- the **statistics** (`BPS`, `DURATION`, `NUMBER_OF_FRAMES`, `NUMBER_OF_BYTES`)
  are always written, source tagged or not: the counters come free with a walk
  the op is doing anyway, and `WithBitrate` has no other way to report a
  Matroska track's bitrate on the metadata-only path;
- the **content hash** (`CONTENT_SHA256`) is only written when the source
  carried one, since it costs a SHA-256 over every payload byte and an op that
  was not asked to certify anything should not spend it.

---

## Self-verifying files (content hashes)

```go
// Store each track's content SHA-256 as a CONTENT_SHA256 tag (dstPath "" =
// in place, instant on mkvgo-written files thanks to the metadata reserve).
err := matroska.WriteContentHashes(ctx, "archive.mkv", "")

// Later - detect bit rot / transfer corruption, no external checksum file:
mismatches, err := matroska.VerifyContentHashes(ctx, "archive.mkv")
// nil mismatches = every hashed track is byte-intact.

// MP4: hashes are stored when mkvgo writes the file (freeform ilst atoms), at
// remux time or by an edit, split, join or mux of a hashed MP4; never in place.
err = mp4.RemuxToMP4(ctx, "in.mkv", "out.mp4", mp4.Options{ContentHashes: true})
mm, err := mp4.VerifyContentHashes(ctx, "out.mp4")
// A mismatch with CutShort set is an incomplete file (its tail is missing), not corruption.
```

---

## Custom Filesystem (FS Port)

The `mkv.FS` struct lets you swap out OS file operations. Pass it via `Options` to any operation. When `nil`, operations
use the real filesystem.

Two optional interfaces let an FS bind a reader to one version of a file, which an on-demand plan (`mp4.PlanHLS`) uses
to refuse a replaced source instead of mixing it in: the `FileInfo` your `Stat` returns may implement `mkv.FileIdentity`
(`Identity() string`, a token for the version: an ETag, a version id, a date; `Strong() bool`, true only for a token
that changes with every change of the bytes), and the reader your `Open` returns may implement `mkv.PinnedReader`
(`Pin(identity string)`, after which a read of any other version fails with `mkv.ErrSourceChanged`). `httpfs` and `s3fs`
implement both; without them the plan stats the file before each read and compares size, mtime and identity.

A reader may also implement `mkv.RangeHinter` (`HintRange(off, end int64)`): the on-demand plans announce the byte range
a walk or a copy is about to read, and a remote reader fetches it with one request. `mkv.ShareReads(ctx)` opens a scope
in which the readers an FS opens may serve each other what one of them fetched (an FS keeps its share under its own key
through `mkv.ReadShareFrom(ctx).LoadOrStore`); `mp4.PlanHLS` opens one for the planning of a remote source only, never
for serving, whose reads must notice a replaced source.

`mkv.FS.OpenContext`, when set, opens a reader whose reads end with a context; `DoOpenContext` falls back to `Open`. The
on-demand plans open their source through it with the walk's context, so a remote read in flight is abandoned when every
client waiting on the walk has gone. `httpfs` and `s3fs` set it.

```go
import "github.com/gravity-zero/mkvgo/mkv"

s3fs := &mkv.FS{
    Open: func(path string) (mkv.ReadSeekCloser, error) {
        // Implement S3 GetObject with seeking
        return myS3Reader(path)
    },
    Create: func(path string) (mkv.WriteSeekCloser, error) {
        // Implement S3 multipart upload
        return myS3Writer(path)
    },
    Stat: func(path string) (os.FileInfo, error) {
        return myS3Stat(path)
    },
    MkdirAll: func(path string, perm os.FileMode) error {
        return nil // S3 doesn't need directories
    },
}

// Use it with any operation
err := matroska.EditMetadata(ctx, "s3://bucket/in.mkv", "s3://bucket/out.mkv",
    func(c *matroska.Container) { c.Info.Title = "Updated" },
    matroska.Options{FS: s3fs},
)
```

FS methods and their OS fallbacks:

| Method | Fallback | Used for |
|---|---|---|
| `Open` | `os.Open` | Reading source files |
| `Create` | `os.Create` | Writing output files |
| `OpenFile` | `os.OpenFile` | In-place editing |
| `Stat` | `os.Stat` | File size for progress |
| `MkdirAll` | `os.MkdirAll` | Creating output directories |
| `WriteFile` | `os.WriteFile` | Writing small files (attachments) |
| `Remove` | `os.Remove` | Cleanup on error |
| `Rename` | `os.Rename` | Moving a finished `.mkvgo.tmp` output into place |

Without a `Create`, a Matroska operation (`mkv/ops`) writes its output to `<output>.mkvgo.tmp` and renames it into place
once complete (`Options.SyncOutput` flushes the file and its directory to disk first, so a completed output survives a
power loss, at the cost of waiting for the disk; without it, a power loss soon after the operation returns can leave an
empty file under the output's name, the file it replaced gone, since the rename can reach the disk before the data): a
failure leaves the file already under that name as it was, and no temporary file. The run holds a lock on its
`.mkvgo.tmp` until the rename, so a leftover of a killed run is replaced by the next one, while a second run aiming at
the same output as a live one is refused with `mkv.ErrOutputBusy` instead of mixing both into the file (`ReindexReplace`
and `RetimeTracksReplace` follow the same rule). On a file system without locks the leftover is replaced as before. One
this user cannot read (another user's run) cannot be checked, and is refused like a link or any non-regular file under
that name. A custom `Create` gets the output's own name, removed on failure. An operation one of whose inputs is that
temporary file (by its path, a link or a path written another way) is refused before anything is removed: an input
is never taken for a leftover.

The MP4 engine writes the one file of a remux, a mux, a metadata edit, a join or a split the same way, without the
flush (`mp4.Options` has no `SyncOutput`). The temporary files a mux needs beside its output (the tracks of a mix of
sources, the media of a fast start read once) are files of their own, `<output>.tracks-<random>.tmp` and
`<output>.mdat-<random>.tmp`, created exclusively and removed on every exit: a file already there is never written
over.

### In-memory FS (`mkv.MemFS`)

A ready-made implementation covering the whole port: every operation runs on
byte slices with no filesystem at all - the WebAssembly build's foundation
([docs/wasm.md](wasm.md)), and handy in tests or servers that assemble outputs
to ship elsewhere.

```go
m := mkv.NewMemFS()
m.Put("in.mkv", srcBytes)

err := mp4.RemuxToMP4(ctx, "in.mkv", "out.mp4", mp4.Options{FS: m.FS(), FastStart: true})
mp4Bytes := m.Get("out.mp4")

// Multi-file outputs land in the same map:
err = mp4.RemuxToHLS(ctx, "in.mkv", "hls", mp4.Options{FS: m.FS()})
for _, p := range m.Paths() {
    fmt.Println(p) // hls/master.m3u8, hls/init.mp4, hls/seg00001.m4s, ...
}
```

A file grows by doubling as it is written. When its size is known or can be
estimated - a remux writes about what it reads - `m.Reserve("out.mp4", n)`
makes the next `Create` of that path start with room for `n` bytes, so it is
written without being grown and copied.

### Remote files over HTTP Range (`httpfs`)

`github.com/gravity-zero/mkvgo/httpfs` implements the port over HTTP(S) Range
requests (a separate package, so builds that don't need it - the wasm binary  - 
don't link `net/http`). Combined with the head-only probe, indexing a media
library on S3/HTTP transfers a few ranged kilobytes per file:

```go
import "github.com/gravity-zero/mkvgo/httpfs"

f := httpfs.New()                       // Options: Client, WindowSize, Header (auth), AllowHost
c, err := matroska.OpenMetaWithFS(ctx, "https://nas/movie.mkv", f.Port())
fmt.Println(c.Tracks, f.BytesFetched()) // ~a window or two, whatever the file size
```

Reads stream the body of a ranged `GET`, never buffered: a request is one
window (512 KiB, `WindowSize`), twice the last one while the reads run on
where it ended (up to 32 windows), and a whole range at once when the caller
announced it (`mkv.RangeHinter`: an on-demand plan announces the bytes of the
window it walks, so a segment is one request, two when streamed). A read up
to 1 MiB ahead within the response reads through to it; a response that
breaks midway (a timeout, a dropped connection) is resumed from where it
stopped. Readers opened under one `mkv.ShareReads` context share the
responses of a window or less they fetched under one strong ETag (a plan
being built reads the head of the file through several readers); outside
such a scope every read asks the server. `mp4.PlanHLS` over such an FS stats
the source once and pins every read of the planning to that version. The
server must answer
`206 Partial Content`; one that ignores `Range` gets an explicit error rather
than a silent full download. A `206` is taken only when it is coherent: its
`Content-Range` starts at the offset asked, ends within the request and
before its total, the total has not moved since the reader's first response
(a moved total is `mkv.ErrSourceChanged`), and the body is exactly that many
bytes - an over-long body is refused, a chunked body ending short too.
A size the server declares bounds what a read allocates before the bytes
arrive: a source that lies about it can make one open allocate up to
`mp4.Options.MaxMoovBytes` (256 MiB by default) for an MP4 metadata read, or
64 MiB for a Matroska block, before it fails. Lower `MaxMoovBytes` when the
servers are not trusted.
`Stat` is one `HEAD` (one single-byte ranged `GET` where `HEAD` is not
served): no body is transferred, and the `FileInfo` carries the size,
`Last-Modified` as its mtime and the object's version (`mkv.FileIdentity`:
the strong ETag, else `Last-Modified`, else a weak ETag; `Strong()` is true
for a strong ETag only). Every response after a reader's first is asked for
the version the first one declared (`If-Match` on a strong ETag,
`If-Unmodified-Since` on `Last-Modified`), or the one `Pin`
(`mkv.PinnedReader`) set before the first read, and must carry that
validator: a different one, or a `412`, is `mkv.ErrSourceChanged`, a missing
one an error. Once a reader has seen a version (or `Pin` set one), a `416`
inside the size it knew means the object shrank and a `404` or `410` that it
is gone: both are `mkv.ErrSourceChanged` - an on-demand plan's cache drops
the plan, and rebuilding it reports the not-found plainly. A fresh reader's
`404` stays a plain not-found error. Only a strong ETag derived from the bytes rules out a mix of
versions (see `mp4.ErrSourceChanged` above for what nginx and Caddy send).

A service that opens URLs its users supply should set `Options.AllowHost`
to the hosts it means to read from: httpfs requests whatever URL it is handed
and follows redirects, so without it a user can point the service at an
internal host (server-side request forgery). A host `AllowHost` refuses is not
contacted, first request and redirect alike. Without `AllowHost`, the default
client still refuses a redirect to another host while `Options.Header` is
set, so credentials put there stay with their host. A `Client` you pass keeps
its own `CheckRedirect`.

Each request is bounded by `Options.RequestTimeout` (60 s by default,
negative for none), and a reader opened through `DoOpenContext` - which an
on-demand plan does for every read of its source - abandons its request in
flight when the context ends, so a client that leaves frees the walk it was
waiting on. The FS is read-only - for a remux whose source is remote and
destination local, `httpfs.Hybrid()` routes URLs to HTTP and everything else
(including writes) to the OS:

```go
err := mp4.RemuxToMP4(ctx, "https://nas/movie.mkv", "out.mp4",
    mp4.Options{FS: httpfs.Hybrid(), FastStart: true})   // a streamed download
```

A remote source (one whose reader takes range hints: `httpfs`, `s3fs`) is downloaded once even with `FastStart`: its
media goes through a temporary file next to the output, then behind the `moov`. A local source is read twice instead,
and the output written in one pass.

### Remote files over S3 (`s3fs`)

`github.com/gravity-zero/mkvgo/s3fs` is a read-only `mkv.FS` port for S3 (or an S3-compatible service): it reuses
`httpfs` for the actual Range/window mechanics, wiring an `*http.Client` whose `http.RoundTripper` signs every request
with AWS Signature Version 4 -- `crypto/hmac` + `crypto/sha256` only, no AWS SDK dependency.

```go
import "github.com/gravity-zero/mkvgo/s3fs"

fs := s3fs.New(s3fs.Options{Region: "us-east-1"}) // creds/region/endpoint fall back to the AWS env
c, err := matroska.OpenMetaWithFS(ctx, "s3://my-bucket/movies/one.mkv", fs.Port())
fmt.Println(c.Tracks, fs.BytesFetched()) // a window or two, whatever the file size
```

`s3fs.Options`:

| Field | Meaning |
| --- | --- |
| `Region` | AWS region. Falls back to `AWS_REGION`, then `AWS_DEFAULT_REGION`, then `"us-east-1"`. |
| `Endpoint` | Overrides the S3 host (S3-compatible services). Empty means `https://s3.<region>.amazonaws.com`. Falls back to `AWS_ENDPOINT_URL`. May include a scheme; a bare `host:port` is treated as `https`. |
| `AccessKey`, `SecretKey`, `SessionToken` | SigV4 credentials. Fall back to `AWS_ACCESS_KEY_ID`, `AWS_SECRET_ACCESS_KEY`, `AWS_SESSION_TOKEN`. |
| `PathStyle` | `https://<host>/<bucket>/<key>` instead of the default virtual-hosted `https://<bucket>.<host>/<key>`. Needed by some S3-compatible services and by bucket names containing dots. |
| `WindowSize` | Ranged-fetch granularity in bytes, passed through to `httpfs.Options.WindowSize`. |
| `RequestTimeout` | Bounds each request, passed through to `httpfs.Options.RequestTimeout`: 0 means 60 s, negative none. |
| `AllowHTTPSessionToken` | Sends a `SessionToken` to a plain `http://` endpoint, where it crosses the network in clear. Without it, a read through such an endpoint with a session token is refused; a read without a session token is not affected (SigV4 never sends the secret key). |

Signing covers GET/HEAD with an unsigned payload (`x-amz-content-sha256: UNSIGNED-PAYLOAD` -- this package never needs
to sign a request body, only Range reads), the host, date, session token (when present) and `Range` header, with the S3
URI-encoding rule for the key (each `/`-separated segment percent-encoded, slashes kept literal). The FS is read-only,
like `httpfs`. A bucket name must follow the S3 naming rules (3 to 63 characters of lowercase letters, digits, dots and
hyphens, a letter or digit at each end, no `..`, not an IPv4 address), and the URL built from it must name the
endpoint's host: a name like `evil.example?` cannot move the signed request to another host. A redirect is returned as
an error, never followed, since following it would sign the next hop.

---

## HTTP serving (`mkvhttp`)

`github.com/gravity-zero/mkvgo/mkvhttp` is a drop-in `http.Handler` for the on-demand plans (`mp4.PlanHLS`,
`mp4.PlanABR`): nothing is pre-generated on disk, every resource a player requests is built the first time it is asked
for, and static-VOD HTTP semantics come for free.

```go
import "github.com/gravity-zero/mkvgo/mkvhttp"

plan, err := mp4.PlanHLS(ctx, "movie.mkv", mp4.Options{})
http.Handle("/hls/", http.StripPrefix("/hls/", mkvhttp.Handler(plan)))
http.ListenAndServe(":8478", nil)
```

`mp4.HLSPlan` and `mp4.ABRPlan` already satisfy `mkvhttp.Resolver` as-is -- both declare
`func (p *T) Resource(ctx context.Context, name string) ([]byte, string, error)`, matching the interface exactly -- so
`Handler(plan)` works directly with either; no adapter is needed. A `Resolver` backed by anything else can be written by
hand, or wrapped with `mkvhttp.ResolverFunc` for a plain function.

Semantics:

| Aspect | Behaviour |
| --- | --- |
| Methods | `GET`/`HEAD` only; `405` (with `Allow`) otherwise. `OPTIONS` gets a `204` CORS preflight response when `Options.AllowCORS` is set. |
| Resource name | The request path with its leading slash trimmed. Mount under a prefix with `http.StripPrefix`. |
| ETag | Strong for bytes in hand: the SHA-256 of the resource's bytes, quoted. Deterministic -- two independent handlers over the same plan produce the identical ETag. A streamed segment's is weak (size, `plan.SourceID()`, name). |
| Conditional GET | A matching `If-None-Match` (weak comparison: `W/` prefixes do not count) gets a bare `304` that carries the `ETag` and `Cache-Control` of the `200`. |
| Content-Type | From the `Resolver`, set on the response before `http.ServeContent` runs, so its own name-extension sniffing never overrides it. |
| Range | Served by `http.ServeContent` over a `bytes.Reader` (no modtime -- the ETag already identifies the exact bytes). A streamed segment (`Open`) takes one range at a time under a weak ETag; a `Range` sent with `If-Range` is ignored there, since a weak ETag never satisfies `If-Range`'s strong comparison and there is no `Last-Modified`: the whole resource comes back as `200`. |
| Cache-Control | `no-cache` by default: a client keeps a resource and revalidates it on its ETag (a bare `304` when unchanged). A segment name maps to the same bytes for a given source, but not across a source replaced under the same path, and the name does not say which source it is. `Options{Immutable: true}` announces the init and media segments `public, max-age=31536000, immutable` -- set it only when the handler is mounted where the URL names the source's version (under `plan.SourceID()`); playlists and manifests stay `no-cache`. |
| Source reads | A `HEAD`, a `304` and a one-byte `Range` on a media segment cost the source what a full `GET` does: the segment's window is walked to know its size, and the weak ETag carries that size (measured: 64 KiB read for each of the four on a 30 KiB segment, with or without AES-128). Only the bytes sent differ. A `HEAD` and a matching `If-None-Match` are answered from `HLSPlan.Stat`: no segment is counted served, and a segment the walk kept stays for the `GET`, which takes it once. |
| Errors | A `Resolver` error that is (or wraps, via `%w`) `mkvhttp.ErrNotFound` or `mp4.ErrNoResource` (every plan's error for a name it does not serve) answers `404`; any other error answers `502` with a terse body. |
| Admission | `Options{MaxInFlight: n, MaxWaiting: m}` serves at most `n` resources at once (playlists and manifests aside) and queues `m` more; one past both is answered `503` with `Retry-After: 1` and `Cache-Control: no-store` (no cache in front keeps the refusal), and a queued request whose client leaves gives its place up. Each resource in flight holds a buffer or a whole segment until its client has read it, so without a cap the memory follows the requests past what the source can feed: measured over an HTTP source at twice the server's capacity, the heap grew past 15 GiB in eight seconds with whole segments, 2.4 GiB in seven seconds streamed; with `MaxInFlight: 64, MaxWaiting: 1024` (what `mkvgo serve` uses) it stays at 150 MiB and the server serves its capacity. The zero value is no cap. |
| CORS | `Options{AllowCORS: true}` adds `Access-Control-Allow-Origin: *` and exposes the headers a player needs (`Content-Length`, `Content-Range`, `ETag`, `Accept-Ranges`), plus the `OPTIONS` preflight response above. |

**Versioned URLs are the caller's to check.** `Handler` serves resource names; it neither builds nor routes URLs that
carry a version, so it cannot refuse an old one. A server that mounts plans under `plan.SourceID()` (what makes
`Options{Immutable: true}` safe) must answer an ID that is not the current plan's with `410` (or `404`) before serving
anything, and drop the plan when it reports `mp4.ErrSourceChanged`: the rebuilt plan has another SourceID, so every URL
of the old generation goes on answering `410` and none ever serves the new bytes. A request on the old plan while the
file is being replaced is refused by the plan's own read checks, never served from the new file.

```go
// /hls/<SourceID>/<name>; current() returns the cached plan, building one when there is none.
mux.HandleFunc("/hls/", func(w http.ResponseWriter, r *http.Request) {
    id, name, _ := strings.Cut(strings.TrimPrefix(r.URL.Path, "/hls/"), "/")
    plan, err := current(r.Context())
    if err != nil { http.Error(w, "unavailable", http.StatusServiceUnavailable); return }
    if id != plan.SourceID() { http.Error(w, "gone", http.StatusGone); return }
    h, err := plan.Open(r.Context(), name)
    if h != nil {
        h.Close() // a handle left open holds its window
    }
    if errors.Is(err, mp4.ErrSourceChanged) {
        drop(plan) // the next request plans the new file, under a new SourceID
        http.Error(w, "gone", http.StatusGone); return
    }
    r2 := r.Clone(r.Context()); r2.URL.Path = "/" + name
    mkvhttp.Handler(plan, mkvhttp.Options{Immutable: true}).ServeHTTP(w, r2)
})
```

This is what `mkvhttp/versioned_test.go` runs: an old URL answers `410` after the replacement (plain, ranged and
conditional requests alike) and the new SourceID serves the new bytes. Limit: a SourceID changes only when the source's
identity does - not after a rewrite in place that keeps the inode and the size and restores the mtime to the nanosecond;
there the old URLs would serve the new bytes, and so would the plan itself.

The CLI's `mkvgo serve` (see `docs/cli.md`) is this package wired to `mp4.PlanHLS` with a graceful-shutdown
`net/http.Server`.

### Direct-play (`mkvhttp.FileHandler`)

`mkvhttp.FileHandler` serves one local file as-is, for a client that can direct-play it (no packaging, no
decode/transcode) -- the counterpart to `Handler`'s on-demand plans:

```go
http.Handle("/play/movie.mkv", mkvhttp.FileHandler("movie.mkv"))
```

It streams straight from an `*os.File` via `http.ServeContent` -- the file is never read into memory.

| Aspect | Behaviour |
| --- | --- |
| Methods | `GET`/`HEAD` only; `405` (with `Allow`) otherwise. `OPTIONS` gets a `204` CORS preflight response when `Options.AllowCORS` is set. |
| Range | Full support (seeking/scrubbing), served by `http.ServeContent` directly over the open file. A `Range` with an `If-Range` on the current ETag gets its `206`; on another ETag, or on a date, the whole file (`200`). |
| ETag | Strong, O(1) in file size: the SHA-256 of the size, the mtime to the nanosecond and the OS file identity (device and inode), taken by `fstat` on the descriptor whose bytes the response sends - never a stat of the path, so a file renamed over the served one between two requests or during one never puts one file's ETag on the other's bytes - and never the file's content -- hashing a multi-gigabyte source on every request would defeat the point of a fast direct-play handler. Like nginx's, Apache's and Caddy's (size and mtime), plus the identity: a file renamed over the served one changes it even with the same size and mtime. Not caught: a rewrite in place - same inode, same size - that restores the mtime to the nanosecond, before or during a transfer; on Windows, where there is no identity, a replacement with the same size and mtime. |
| Last-Modified | Not sent, and `If-Modified-Since` is not honoured: a date to the second cannot tell apart two versions written within one second, and a client would take a `304` or a range of the other. The ETag validates instead. |
| Conditional GET | A matching `If-None-Match` gets a bare `304`. |
| Content-Type | From the file's first bytes when they say what it is (an ISO-BMFF box &rarr; `video/mp4`, an EBML header &rarr; `video/webm` for a `webm` DocType, else `video/x-matroska`), else from the extension (`.mkv`, `.webm`, `.mp4`/`.m4v`, else `application/octet-stream`); set before `http.ServeContent` runs so its own sniffing never overrides it. |
| Cache-Control | `no-cache` (revalidated on the ETag); `Options{Immutable: true}` for a URL that names the file's version. |
| Errors | A missing file, a directory, or a file whose `fstat` fails answers `404`; any other open error answers `500`. |
| CORS | Same as `Handler`: `Options{AllowCORS: true}`. |

The CLI's `mkvgo serve --direct`/`--auto` (see `docs/cli.md`) wires this to a graceful-shutdown `net/http.Server`.

---

## Deterministic outputs

mkvgo's writers never stamp wall-clock times or random IDs: `MuxingApp`/
`WritingApp` default to the fixed string `"mkvgo"`, `DateUTC` is only ever
copied from the source, MP4 `creation_time`/`modification_time` are written as
zero, and element order is fixed. **The same input and options produce
byte-identical output**, across runs and machines - verified by a regression
test over the in-memory FS (MKV rewrite, MP4 remux, HLS segments). This makes
outputs safe for content-addressed storage and dedup (the file hash is a
stable key) and for golden-file tests.

---

## Progress Callbacks

Long-running operations accept a `ProgressFunc` via `Options`:

```go
opts := matroska.Options{
    Progress: func(processed, total int64) {
        if total > 0 {
            fmt.Printf("\r%.1f%%", float64(processed)/float64(total)*100)
        }
    },
}

err := matroska.RemoveTrack(ctx, "in.mkv", "out.mkv", []uint64{3}, opts)
```

`total` is `-1` when the file size is unknown.

Progress is honoured by every cluster-walking operation: Mux, Merge, Split,
Join, Demux, AddTrack, RemoveTrack, EditMetadata, Reindex, RemuxToWebM and the
MP4 remuxes (`mp4.Options.Progress`). Multi-source operations (Mux/Merge/Join)
aggregate: `processed`/`total` cover the byte total of all inputs.

---

## Subtitle Parsing

### SRT

```go
import "github.com/gravity-zero/mkvgo/mkv/subtitle"

entries, err := subtitle.ParseSRT("subs.srt")
// []subtitle.SRTEntry{StartMs, EndMs, Text}
```

`subtitle.ParseSRTReader(r)` parses a reader the caller opened, a remote source through its own filesystem for
instance, entry for entry as `ParseSRT` parses a file.

### ASS/SSA

```go
assFile, err := subtitle.ParseASS("subs.ass")
// assFile.Header (raw [Script Info] + [V4+ Styles] block), assFile.Events
// Each subtitle.ASSEvent{StartMs, EndMs, Fields}
```

`subtitle.ParseASSReader(r)` parses a reader the caller opened, as `ParseSRTReader` does for SRT, event for event
as `ParseASS` parses a file.

### WebVTT

```go
vtt, err := subtitle.ParseWebVTT("subs.vtt") // or ParseWebVTTReader(r)
// vtt.Header: the WEBVTT line and the STYLE, REGION and NOTE blocks before the first cue
// vtt.Cues: []subtitle.WebVTTCue{ID, StartMs, EndMs, Settings, Comments, Text}, in file order
track := vtt.Track()     // Type SubtitleTrack, Codec "webvtt", the header as CodecPrivate
blocks := vtt.Blocks(id) // in time order; settings, id and comments in BlockAddition 1
```

Kept: the header, each cue's identifier, timings (`hh:mm:ss.ttt` or `mm:ss.ttt`, hours of any width), settings and
text verbatim (`<i>`, `<v Name>`, `<c.class>`, timestamp tags are not interpreted), the NOTE blocks before a cue as
its `Comments`. Line ends may be CRLF, LF or CR, a UTF-8 byte order mark is dropped. Skipped and counted in
`Skipped`: a block whose timing line does not parse or ends at or before its start, a block with no timing line, a
STYLE or REGION after the first cue; NOTE blocks after the last cue are dropped. Refused: content whose first line is
not `WEBVTT` (`ErrNotWebVTT`), UTF-16 (convert it to UTF-8), blocks of which none is a cue (`ErrNoCues`), a line over
64 KiB, a cue or the comments before it over 1 MiB, a header over 1 MiB. A header alone is a file with no cue.
`subtitle.WebVTTToCues` turns the cues into the `[]Cue` `WriteWebVTT` writes.

### Extract from MKV

```go
// As SRT
err := matroska.ExtractSubtitle(ctx, "video.mkv", trackID, "out.srt")

// As ASS
err := matroska.ExtractASS(ctx, "video.mkv", trackID, "out.ass")
```

### Merge into MKV

```go
// SRT
err := matroska.MergeSubtitle(ctx, "video.mkv", "subs.srt", "out.mkv", "eng", "English")

// ASS
err := matroska.MergeASS(ctx, "video.mkv", "subs.ass", "out.mkv", "jpn", "Japanese")
```

With an `Options.FS`, the subtitle file is read through it, as the source is and as `mp4.MergeSubtitle` reads its SRT.

---

## Playability and ABR Ladder

### Playability (`matroska.Playability`)

A decision over head-only metadata: whether a file direct-plays on a given
target, needs only a container remux, or needs a transcode - without probing
an external tool and without decoding. It reads the same head-only metadata
`probe` prints (codec, profile, level, pixel format, bit depth, resolution,
colour/HDR/Dolby Vision, audio channels/sample rate); no block walk.

```go
target, _ := matroska.TargetByName("safari")
report, err := matroska.Playability(ctx, "movie.mkv", target)
// report.OverallVerdict: "direct-play" | "remux" | "transcode"
// report.RemuxContainer: set when OverallVerdict is "remux" (e.g. "mp4")
// report.Tracks[i]: TrackID, Type, Verdict, Reasons (why remux/transcode)
```

Per track: the codec/profile/level/resolution/bit-depth/HDR are checked
against the target first - any unsupported one is a hard "transcode" (with
the specific reason, e.g. `level 5.1 exceeds target max 4.1`). Only when the
codec itself is fine does the source **container** matter: already accepted
by the target -> "direct-play"; carried by a different container the target
also accepts -> "remux" (`RemuxContainer` names the cheapest one - mkvgo can
do that remux without a transcode); carried by none -> "transcode". The
overall verdict is the worst of every track's verdict. A track whose codec
level is absent from the source metadata (e.g. `Track.Level == nil`) is
treated conservatively as unsupported rather than guessed, and the reason
says so.

`Target` is a plain, overridable capability table:

```go
type Target struct {
    Name        string
    Container   []string // cheapest first: "mp4", "webm", "hls", "dash", "mkv" (rare)
    VideoCodecs []string
    AudioCodecs []string
    MaxWidth, MaxHeight         int
    MaxLevelH264, MaxLevelHEVC  int // Track.Level encoding: H.264 10x, HEVC 30x; 0 = no limit
    HDR, DolbyVision            bool
    HEVCMain10, VP9Profile2     bool // 10-bit support
}
```

`TargetByName` returns a built-in, reviewable profile - a plain data table, no
logic - for `"safari"`, `"chrome"`, `"firefox"`, `"chromecast-gen3"`,
`"mse-generic"`, `"chromium-generic"`, `"brave"`, `"opera"`, `"vivaldi"`,
`"samsung-internet"` and `"edge"`. It is deliberately conservative wherever
real-world support is hardware/OS-dependent: HEVC is unsupported by default on
every Chromium-family target except Edge (which decodes it through the
Windows HEVC Video Extension); Safari's VP9/AV1 support is left out for the
same reason. Brave/Opera/Vivaldi/Samsung Internet share Chrome's table
unchanged (`chrome == chromium-generic` in every field but `Name`). A caller
who knows better - a newer OS release, a device with hardware HEVC decoding -
builds its own `Target` instead; see `mkv/ops/targets.go` for the full,
line-commented baseline table and its stated assumptions.

### ABR ladder (`matroska.RecommendLadder` / `RecommendLadderFor`)

A deterministic, capped rung recommendation - guidance for an external
encoder, not a guarantee (mkvgo never transcodes):

```go
rungs, err := matroska.RecommendLadderFor(ctx, "movie.mkv")
// []matroska.Rung{Width, Height, BitrateKbps, Label}, tallest first

rungs = matroska.RecommendLadder(matroska.LadderInput{
    SourceWidth: 1920, SourceHeight: 1080, SourceBitrateKbps: 6000,
    Codec: "h264", FrameRate: 24,
})
```

Rungs come from a standard H.264-baseline ladder (2160p/1080p/720p/480p/360p,
each with an editorial bitrate) filtered and scaled:

- **never upscale**: a rung taller or wider than the source is dropped;
- **never exceed the source bitrate**: every rung's bitrate is capped at
  `SourceBitrateKbps` when known (the cap is applied uniformly across rungs,
  so the ladder stays monotonically non-decreasing with resolution even when
  the cap clips several rungs to the same value);
- **codec efficiency**: the baseline bitrate is scaled by a documented,
  approximate multiplier for codecs more efficient than H.264 at the same
  quality (HEVC 0.6x, AV1 0.5x, VP9 0.65x; anything else, including an unknown
  codec, gets 1.0x - no assumed gain);
  - content above 30fps gets an additional 1.3x bump (more motion to encode
    per second for the same quality);
- when the source is shorter than every standard rung, a single rung at the
  source's own resolution is returned instead of an empty ladder.

`RecommendLadderFor` derives `LadderInput` from the file's video track
(head-only metadata, Matroska/WebM or MP4/MOV) - width/height, `Track.Bitrate`
when present, codec, and frame rate.

---

## Ingest (One-Call Serving Plan)

`matroska.Ingest` composes `Playability`, `RecommendLadderFor` and
`ReindexInPlace` into a single decision for a media server's per-file
onboarding, so the caller does not hand-roll "check playability, then check
the seek index, then maybe reindex, then maybe recommend a ladder" for every
file. Like everything else in this package: no decode, no transcode - a
"transcode" verdict only returns a recommended ladder for an external encoder
to act on.

```go
plan, err := matroska.Ingest(ctx, "movie.mkv", matroska.IngestOptions{
    Target:  "safari",       // default "mse-generic" when empty
    Reindex: true,           // patch in a seek index if a remux decision needs one and none exists
})
if err != nil { return err }

switch plan.Strategy {
case matroska.StrategyDirectPlay:
    // serve the source file as-is (byte-range)
case matroska.StrategyRemuxHLS:
    // package on-demand HLS/CMAF from the source; plan.RemuxContainer names the container
case matroska.StrategyTranscode:
    // plan.Ladder holds the recommended rungs for an external encoder
}
```

`ServingPlan` fields:

- `Strategy`: `"direct-play"` | `"remux-hls"` | `"transcode"` (the constants
  `StrategyDirectPlay`/`StrategyRemuxHLS`/`StrategyTranscode`).
- `Target`, `SourceContainer` (`"mkv"` or `"mp4"`, as mkvgo's own head-only
  sniffing resolves it - see `Playability`), `RemuxContainer` (set only for
  `remux-hls`).
- `HasSeekIndex`, `NeedsReindex`: whether the source already carries a Cues
  index with cue points on the video track (an index keyed on audio alone does not count; any cue counts for an
  audio-only file), reachable without a cluster walk (`reader.WithCues`: through the
  SeekHead, including a second SeekHead at the end of the file that the head
  one points at, or - since most muxers write none - a bounded read back from EOF,
  64 KiB first, doubled up to 512 KiB while it ends inside the tail metadata),
  checked only when the strategy is `remux-hls` (on-demand HLS needs to seek
  into the source).
- `Reindexed`: true when `Ingest` itself performed an in-place reindex during
  this call (`opts.Reindex` was set and it succeeded).
- `ReindexInPlacePossible`: meaningful only when `Reindex` triggered an attempt (it stays false otherwise); false then means the file's layout cannot hold a
  head-discoverable seek index in place (see `ErrIndexNotHeadDiscoverable`) -
  the caller falls back to a copy reindex (`Reindex`/`ReindexReplace`).
  `Ingest` does not fail in that case: the plan is still returned, with a
  `Reasons` entry pointing at the fallback.
- `Playability`: the full per-track report.
- `Analysis`: populated only when `IngestOptions.IncludeAnalysis` is set.
- `Ladder`: populated only when `Strategy` is `transcode` and the file has a video track (an audio-only file gets no ladder).
- `Reasons`: a short, human-readable decision trail - one line per decision
  `Ingest` made, in order (target/container resolved, why remux or transcode,
  seek-index status, reindex outcome).

`IngestOptions` embeds `Options` (the `FS`/`Progress` port), plus `Target`,
`IncludeAnalysis` and `Reindex`.

---

## Error Handling

All functions return `error` and never log. The only panics are those of the four constructors that return no error
(`httpfs.New`, `httpfs.Hybrid`, `mkvhttp.Handler`, `mkvhttp.FileHandler`) on a second `Options` value; their `Checked`
variants return `mkv.ErrTooManyOptions` instead.

The reader tolerates corrupted bodies: a zeroed or padded region between clusters (seen in some real-world rips), or
junk between the Segment header and the metadata, does not abort the read -- the parser resyncs to the next valid
segment-level element (Info, Tracks, a Cluster...) and carries on, so junk ahead of Info and Tracks does not cost the
tracks behind it. `ReadMeta`/`OpenMeta` do the same within 1 MiB of the junk (a head scan must not become a read of the
whole file), `ReadStream` does it without seeking, and a `BlockReader` walking from the start of the file does it up to
the first Cluster. Bytes that decode as an element header whose size leads to no element are junk too, as is the excess
of a Void or CRC-32 declaring a few bytes more than it holds (the element it swallowed the head of is read), a Cluster
header over at most 8 bytes that open with no element of a Cluster, and up to 64 such bytes between the last Cluster and
the Cues or Tags closing the Segment; a longer run there, and any between two Clusters or inside one, is damage a strict
walk refuses. Telling those needs a look past the element, which a forward-only source does not allow: `ReadStream` and
`NewStreamBlockReader` resync on an undecodable header only, and skip a header that decodes by the size it declares.
`Container.ResyncedBytes` counts what was skipped (0 on a sound file; `Diagnosis.ResyncedBytes` is the same count for
the head, `resynced_bytes` in JSON): the read succeeded, but a strict rewrite will refuse the file, and `Diagnose` (a
`damaged` finding), `Validate` and `Analyze` (a warning) then add advice naming `reindex --resync`; `CueHealth`'s `Reason` is
unchanged. A run of 1 to `ebml.MaxNullPad` (64) null bytes between two segment-level elements, ended by the next one,
is no junk: no element starts on 0x00, and an element declaring fewer bytes than it holds (a Void, on real files)
leaves such a run. Every walk steps over it, the strict ones included; `Container.PaddingBytes` counts it, not
`ResyncedBytes`. Ahead of the first Cluster, `Diagnose` reports it as a `null-padding` finding (no media is lost, but a
reader that resynchronizes there can misread the head), whose remedy `ReindexInPlace` grows the Void the run follows
over it. A longer run is a
zeroed region and stays damage. A read the source itself fails (an I/O error, a cancelled context) is never taken for damage: its error is
returned, and `errors.Is(err, ebml.ErrMalformed)` tells bytes that do not decode from a source that failed. A live or
streamed recording - unknown-size Segment, unknown-size Clusters, no SeekHead, no Cues - reads like any other file: a
Cluster of unknown size ends at the first element that is not one of its children. A file truncated mid-element after
the head metadata likewise returns what was parsed (Info + Tracks) rather than failing. A damaged EBML/Segment header
still returns an error. Malformed input never panics.

```go
c, err := matroska.Open(ctx, path)
if err != nil {
    // A misnamed .mkv that is actually an MP4-family file reports a typed error,
    // so a caller dispatching by extension can re-route to the mp4 reader.
    if errors.Is(err, matroska.ErrNotMatroska) {
        c, _, err = mp4.OpenMeta(ctx, path)
        return err
    }
    // Could be: file not found, invalid EBML, truncated file, etc.
    return fmt.Errorf("open %s: %w", path, err)
}
```

Validation returns structured issues instead of failing:

```go
issues, err := matroska.Validate(ctx, "video.mkv")
if err != nil { return err }

for _, iss := range issues {
    // iss.Severity: "error" or "warning"
    // iss.Message: human-readable description
    fmt.Println(iss)
}
```

Comparison returns structured diffs:

```go
diffs, err := matroska.Compare(ctx, "a.mkv", "b.mkv")
for _, d := range diffs {
    // d.Type: "added", "removed", "changed"
    // d.Section, d.Detail
    fmt.Println(d)
}
```
