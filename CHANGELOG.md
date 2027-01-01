# Changelog

All notable changes to mkvgo are documented here. The format is based on
[Keep a Changelog](https://keepachangelog.com/), and the project follows
[Semantic Versioning](https://semver.org/). An entry says in a few lines what
changes for the user and what to do; the detail lives in the docs. This file
holds the latest release and, above it, the changes not released yet when
there are any; an older version moves to its series' file in
[changelog/](changelog/) when a newer one ships.

## [0.79.3] - 2027-01-01

### Fixed

- `RetimeTracks` (all three forms), `Reindex`, `ReindexReplace` and `ReindexInPlace` refuse, with `ErrCorruptSource`, a
  damaged file whose first Cluster lies inside an element of wrong size. Players read it, these passed over it: a track
  was shifted in part, and a rewritten file lost that Cluster, both reported as done. `mkvgo reindex --resync` keeps it.
- `ReindexInPlace` restores a damaged file when the new index would make players start elsewhere in the media, or stop
  on an error at its end.
