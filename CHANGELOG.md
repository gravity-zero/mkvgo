# Changelog

All notable changes to mkvgo are documented here. The format is based on
[Keep a Changelog](https://keepachangelog.com/), and the project follows
[Semantic Versioning](https://semver.org/). An entry says in a few lines what
changes for the user and what to do; the detail lives in the docs. This file
holds the latest release and, above it, the changes not released yet when
there are any; an older version moves to its series' file in
[changelog/](changelog/) when a newer one ships.

## [Unreleased]

### Added

- `subtitle.ParseASSReader` (and `matroska.ParseASSReader`) parses ASS/SSA
  from a reader.
- `subtitle.ReaderToWebVTT` (and `matroska.SubtitleReaderToWebVTT`) converts
  an SRT, ASS/SSA or WebVTT sidecar from a reader, the file's extension
  saying the format; content that yields no cue is `ErrNoCues` as for a file.
- `matroska.MuxOptionsFrom` fills a `MuxOptions` from a file (tracks, title,
  chapters, attachments, tags): drop, reorder or add tracks and change the
  metadata there, then `Mux` writes the result once.
- `TrackInput.IsForced` (a `*bool`) sets or clears a track's forced flag in
  `Mux` and `AddTrack`, Matroska and MP4; nil keeps the source's.
- `matroska.Reinterleave` and `mkvgo reinterleave` rewrite a Matroska whose
  tracks are stored one after the other with its blocks in time order: one
  read of the file per track, one frame per track in memory.
- `matroska.FirstVideoFrameAtOrAfter` returns the earliest video frame
  presented at or after an instant, the frame an accurate seek keeps, from
  the Cues on Matroska and the sample tables on MP4.
- `Analyze` reports an audio track's frame sizes (`MinFrameBytes`,
  `MaxFrameBytes`, `DistinctFrameSizes`, `FrameSizeChanges`,
  `FirstFrameSizeChangeMs`), on Matroska and MP4.
- `mkvgo.AudioStartDelays` routes by content; `mp4.AudioStartDelays` reads
  the edit lists from the moov alone. A track absent from the map was not
  measured (a fragmented MP4).
- `mkvgo.StartTimeMs` (and `matroska.StartTimeMs`, `mp4.StartTimeMs`) returns
  where a file's presentation starts: the earliest first block of a video or
  audio track on Matroska, the smallest leading empty edit on MP4.
- `mp4.ReorderDepth` returns the frame reordering depth a video track's H.264
  or HEVC parameter sets declare, and whether they declare one.
- `matroska.VideoReorderDepth` returns a file's video reordering depth where
  the configuration record declares none: from the parameter sets in the
  first keyframe, else measured on the first 64 frames' order and times.

### Fixed

- `MergeSubtitle` and `MergeASS` on Matroska read the subtitle file through
  `Options.FS` when one is given, as the source is read: they opened it on
  the local disk, so a subtitle on a remote source was not found. With an FS,
  the subtitle file is now looked for there and no longer on the local disk.
- `EditMetadata` and `EditInPlace` on Matroska refuse an edit whose callback
  leaves a track out of `Tracks`, removed or renumbered: they wrote a file
  whose blocks named a track it no longer declared. Use `RemoveTrack`.
- `Validate` reports blocks naming a track the file does not declare
  (`blocks-undeclared-track`, a warning per track number, with the count).
- `Mux`, `Merge` and `AddTrack` refusing a source stored one track after
  the other now say to rewrite it with `reinterleave`.
- On a Matroska whose timebase is not the millisecond, an operation that
  rewrites the blocks (`RemoveTrack`, `Mux`, `Merge`, `Split`, ...) moved every
  timestamp, duration and cue time back by one millisecond, on each pass. A
  time now reads back as the millisecond it was written from.

## [0.74.0] - 2026-11-30

### Breaking

- The bytes of every HLS and DASH media segment change: the `mdat` header is
  8 bytes shorter and the `trun` data offsets follow, so a segment's size,
  hash and `Stat` ETag differ from 0.73.0's. Empty every cache of mkvgo
  segments (CDN, disk cache): an old segment still served keeps the 64-bit
  header, and AVPlayer still refuses it.
- An MP3 track at 24 kHz and under is written with object type 0x69 (MPEG-2
  audio) in its `esds`, where it was 0x6B. It is still announced `mp4a.40.34`.

### Fixed

- MP3 at 24 kHz and under is written with object type 0x69 (MPEG-2 audio);
  it was written 0x6B, which is MPEG-1 audio.
- HLS and DASH media segments write their `mdat` header in the 32-bit size
  form, the 64-bit form only past 4 GiB: AVPlayer played none of mkvgo's HLS.
  Every segment is 8 bytes shorter. MP3 in fMP4 still does not play there.
- The docs say what was measured on Apple players (docs/streaming.md, Apple
  players): AVPlayer on macOS; iOS, tvOS and Safari not tested separately.
