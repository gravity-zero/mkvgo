# Changelog

All notable changes to mkvgo are documented here. The format is based on
[Keep a Changelog](https://keepachangelog.com/), and the project follows
[Semantic Versioning](https://semver.org/). An entry says in a few lines what
changes for the user and what to do; the detail lives in the docs. This file
holds the latest release and, above it, the changes not released yet when
there are any; an older version moves to its series' file in
[changelog/](changelog/) when a newer one ships.

## [Unreleased]

### Breaking

- Opus and FLAC tracks without a `DefaultDuration` get other sample durations in every MP4 and HLS output: each frame
  lasts what it states, where the frames of a laced block shared its span evenly. Rebuild cached segments and plans together: old and new ones do not mix.
- An Opus track is written at 48 kHz, as Opus in ISOBMFF requires, whatever rate the source declares; the DASH
  `audioSamplingRate` follows.
- `PlanHLS` and `PlanGrowingHLS` refuse a Matroska source without video with `mkv.ErrNoVideo` and name the file,
  where the message was `HLS output requires a video track`.
- WebM outputs declare `DocTypeVersion` 4, the version of elements they hold (`DocTypeReadVersion` stays 2);
  `WebMDocTypeVersion` returns 4 for any track.
- A Matroska rewrite writes more of what its source states (chapters, block flags, see Fixed), so its bytes change.
  `split` and `join` drop the tags of an edition, chapter or attachment they leave out.
- `EditInPlace` refuses, with `ErrNoRoomInPlace`, a damaged file it could not edit safely (see Fixed): use the full
  rewrite. `ReindexInPlace` does with `ErrIndexNotHeadDiscoverable`: use `Reindex`.
- `mp4.EditInPlace` and `mp4.RetimeTracks` refuse a file cut short whose tables point past its end, and
  `mp4.RetimeTracks` a shift the movie timescale rounds to nothing, which it reported as done.
- `writer.StreamWriter` values can no longer be compared with `==`; pointers to them can.
- A track whose blocks are compressed twice over reads as `CompressionUnknown` and is refused; it was decoded wrong.
- WASM: `probe` and `openHLS` refuse an `ArrayBuffer`: pass a `Uint8Array` or a `Blob`.

### Added

- `mp4.Options.MeasureBandwidth` (`--measure-bandwidth` on `hls-segment`, `serve`, `abr-segment` and
  `concat-segment`; WASM `measureBandwidth`): an on-demand plan of a Matroska source declares the exact bit rates, its
  manifests byte-identical to the ones the full pass writes. Off by default: it reads the whole file as the plan is
  built. See [docs/library.md](docs/library.md).
- `validate` reports a `TrackTimestampScale`, which mkvgo does not apply (`track-timestamp-scale`), and a file asking
  for a reader past Matroska version 4 (`doctype-read-version`).
- `Block.Unmodeled`, `Block.Invisible` and `Block.Discardable`, `Container.ChaptersEdition`, `Chapter.Unmodeled`, `Edition.Unmodeled` and
  `writer.WriteContainerChapters`: what a rewrite carries over.
- `BlockReader.SetFrameHeads` and `Block.Head`: a header-only walk hands out the first bytes of each frame.

### Fixed

- `edit-inplace` could erase the media of a damaged file: a `Tags` declaring a size reaching over the clusters was
  voided with every frame under it. The edit is now checked before a byte is written, and refused when it covers a
  cluster or would not be read back.
- `edit-inplace` puts no element behind a file's damaged end, which made reading fail there, and drops the SeekHead
  entries leading nowhere, which hid the new title.
- `reindex-inplace` on a file without a SeekHead no longer hides the tags, chapters and attachments stored behind the
  media: they stayed in the file, but no reader found them once the new head index named the Cues alone. Running it
  again on a file already affected brings them back.
- An in-place edit or `retime` of an MP4 cut short no longer writes where its tables look for the missing samples, which
  were then read from it, and a `retime` by days at a fine timescale moves by what was asked.
- An MP4 edit adds no chapter track when no audio or video track can refer to it (it showed up as a subtitle track),
  and removes chapters without a title.
- A damaged MP4 numbers its tracks the same in every command; one with a broken sample table could be left out by some.
- A damaged `Tracks` no longer costs the first cluster its blocks, nor fails the block walk.
- A track stating one compression for its CodecPrivate and another for its blocks is read with both, in
  `ContentEncodingOrder`; the last one stated was applied alone.
- A Matroska rewrite keeps a block's `CodecState` and `ReferencePriority`, and `merge` the first file's other editions.
- A `BlockGroup` of a track with a `DefaultDuration` always states its `BlockDuration`, and `StreamWriter` writes a
  block's duration and discard padding, which it dropped.
- A Matroska rewrite keeps each chapter's languages (a French title read back as English), its titles in other
  languages, its hidden and enabled flags and its nanoseconds, and each edition's UID and ordered flag.
- A Matroska rewrite keeps a frame marked invisible or discardable: an invisible one was displayed.
- Matroska outputs follow RFC 9559 where they did not: a Dolby Vision track states no `BlockAddIDValue` (1 is out of
  range), `DateUTC` takes 8 bytes and keeps its fraction of a second, an attachment has its name, type, UID and data
  even when empty, a chapter without UID gets one, a WebVTT track whose cues have settings states `MaxBlockAdditionID`,
  and a track's CRC-32 is not copied onto its rewritten entry.
- `join` keeps the UIDs of the first file's attachments, which its tags may target.
- The last frame of a FLAC stream, shorter than the others, lasts what it holds, not a whole block.
- `PlanGrowingHLS` publishes a segment once the audio that closes it is there, and serves audio ending before the video
  as `PlanHLS` does; a laced track it cannot time is spread as `PlanHLS` spreads it.
- `PlanHLS` times the last sample of an audio track alone in its segment as the full pass does.
- `Diagnose` no longer raises `unsized-laced-audio` for a track whose frames state their length.
- CLI: a read of an `s3://` source stops with the command.
- WASM: a refused input names the function that was called.

## [0.78.0] - 2026-12-18

### Breaking

- Up to 64 null bytes between two elements are padding, not damage: no
  element starts on 0x00, and an element that declares fewer bytes than it
  holds leaves such a run. Ahead of the first Cluster, `Diagnose` reports
  them as a `null-padding` finding with the remedy `reindex-inplace` where
  it reported them `damaged` and named `reindex --resync`; the file stays
  unhealthy, since a reader that resynchronizes there can misread its head.
  `Validate` warns `null-padding` where it warned `undecodable-bytes`;
  `Analyze` and the commands that read a source no longer warn. The reader counts the run in the new
  `Container.PaddingBytes` (`padding_bytes`), not in `ResyncedBytes`. A
  longer run is still damage.

### Fixed

- A block walk steps over up to 64 null bytes between two Clusters, where it
  stopped on a damaged region; `extract-subtitle` and `subtitle-index` no
  longer report lost subtitles for a run ahead of the first Cluster.

- `edit-inplace`, `hash`, `reindex`, `reindex-inplace` and `retime` skip up
  to 64 null bytes between two top-level elements (a Void whose declared
  size is too small leaves such a run). They refused the file with
  `invalid VINT: leading zero byte`. `edit-inplace` and `hash` make the run
  part of their new Void, `reindex` drops it, `reindex-inplace` grows the
  Void the run follows over it, so the file holds elements only, and
  `retime` in place leaves it. A longer run is still refused as damage.
