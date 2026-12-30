# Changelog

All notable changes to mkvgo are documented here. The format is based on
[Keep a Changelog](https://keepachangelog.com/), and the project follows
[Semantic Versioning](https://semver.org/). An entry says in a few lines what
changes for the user and what to do; the detail lives in the docs. This file
holds the latest release and, above it, the changes not released yet when
there are any; an older version moves to its series' file in
[changelog/](changelog/) when a newer one ships.

## [Unreleased]

### Fixed

- `RetimeTracks` (all three forms), `Reindex`, `ReindexReplace` and `ReindexInPlace` refuse, with `ErrCorruptSource`, a
  damaged file whose first Cluster lies inside an element of wrong size. Players read it, these passed over it: a track
  was shifted in part, and a rewritten file lost that Cluster, both reported as done. `mkvgo reindex --resync` keeps it.
- `ReindexInPlace` restores a damaged file when the new index would make players start elsewhere in the media, or stop
  on an error at its end.

## [0.79.2] - 2026-12-29

### Fixed

- `Diagnose` returns the context's error when it is cancelled, or runs out of time, while reading the whole file (a file
  whose size does not match, or `DeepVerify`). It reported the file as `damaged`, with the advice to download it again.
- A server that closes the connection while an HTTP or S3 source is read is an error. It passed for the end of the file:
  an `HLSPlan` served segments without media, and went on doing so once the server was back; a remux could write a short
  presentation and report success.
- `RemuxToABR` with `SingleFile` writes a combined DASH manifest that plays: it names each quality's one file with its
  byte ranges. It named init and segment files that were not written.
