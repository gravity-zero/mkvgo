# Changelog

All notable changes to mkvgo are documented here. The format is based on
[Keep a Changelog](https://keepachangelog.com/), and the project follows
[Semantic Versioning](https://semver.org/). An entry says in a few lines what
changes for the user and what to do; the detail lives in the docs. This file
holds the latest release and, above it, the changes not released yet when
there are any; an older version moves to its series' file in
[changelog/](changelog/) when a newer one ships.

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
