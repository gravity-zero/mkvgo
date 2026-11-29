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

## [0.73.0] - 2026-11-27

### Added

- Dolby Vision profile 7 conversion without re-encoding, the base layer byte
  for byte: to profile 8.1 (enhancement layer dropped, each RPU rewritten) or
  to the base layer alone (HDR10). `mp4.Options.DolbyVision` on `RemuxToMP4`,
  `RemuxFromMP4`, `RemuxToHLS`, `RemuxToABR` and the on-demand plans of a
  Matroska source; `matroska.ConvertDolbyVision` and `mkvgo dolby-vision` for
  a file; `--dolby-vision 8.1|base` on `to-mp4`, `from-mp4`, `to-hls` and
  `hls-segment`. Sizes, `dvvC` and `SUPPLEMENTAL-CODECS` follow the
  conversion; a sample that cannot be converted fails with a
  `*mkv.DolbyVisionError`. The `mp4` functions that write or hand out
  samples without converting refuse the option
  (`mp4.ErrDolbyVisionUnsupported`) instead of ignoring it. A converted
  on-demand plan keeps the source's `BANDWIDTH`. See docs/library.md. The
  profile 8.1 output has not been validated on a Dolby Vision device.
- `WithDolbyVisionLayer` / `mp4.Options.DolbyVisionLayer` and `-in-band` say
  whether a profile 7 enhancement layer is minimal (MEL) or full (FEL), in
  `Track.DolbyVision.EnhancementLayer`, from the last 8 KiB of the first
  sample; other files read nothing more. Over HTTP a Matroska probe adds at
  most one request of 8 KiB when the first window holds the block headers.
- `HLSPlan.Codecs` lists each video and audio track of a plan with the
  RFC 6381 string its master writes, and says which have none: the video's
  stays available when an audio track makes the master leave `CODECS` out.
  `mp4.CodecString` gives the same string for one track under the sample
  entry name the caller writes (`hvc1` or `hev1`), for packaging done
  without a plan.
