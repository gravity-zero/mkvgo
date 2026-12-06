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
