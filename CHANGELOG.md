# Changelog

All notable changes to mkvgo are documented here. The format is based on
[Keep a Changelog](https://keepachangelog.com/), and the project follows
[Semantic Versioning](https://semver.org/). An entry says in a few lines what
changes for the user and what to do; the detail lives in the docs. This file
holds the latest release and, above it, the changes not released yet when
there are any; an older version moves to its series' file in
[changelog/](changelog/) when a newer one ships.

## [0.74.0] - 2026-11-29

### Breaking

- The bytes of every HLS and DASH media segment change: the `mdat` header is
  8 bytes shorter and the `trun` data offsets follow, so a segment's size,
  hash and `Stat` ETag differ from 0.73.0's. Empty every cache of mkvgo
  segments (CDN, disk cache): an old segment still served keeps the 64-bit
  header, and AVPlayer still refuses it.
- An MP3 track at 24 kHz and under is written with object type 0x69 and
  announced `mp4a.69`; every MP3 is announced by its object type, no longer
  `mp4a.40.34`.

### Fixed

- An MP3 track's codec string names the object type its `esds` states
  (`mp4a.6B`), in the master's `CODECS`, `HLSPlan.Codecs` and
  `mp4.CodecString`. It was `mp4a.40.34`, another entry than the one served.
- MP3 at 24 kHz and under is written with object type 0x69 (MPEG-2 audio)
  and named `mp4a.69`; it was written 0x6B, which is MPEG-1 audio.
- HLS and DASH media segments write their `mdat` header in the 32-bit size
  form, the 64-bit form only past 4 GiB: AVPlayer played none of mkvgo's HLS.
  Every segment is 8 bytes shorter. MP3 in fMP4 still does not play there.
- The docs say what was measured on Apple players (docs/streaming.md, Apple
  players): AVPlayer on macOS; iOS, tvOS and Safari not tested separately.
