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

## [0.77.0] - 2026-12-15

### Breaking

- A rewritten file keeps the level of each tag's target (`TargetTypeValue`:
  70 collection, 60 season, 50 episode or movie), so its Tags hold bytes they
  did not; it was dropped, and a show or season tag read back as an
  episode's. `Tag.TargetTypeValue` and `target_type_value` in JSON carry it,
  `mkvgo tags` prints it as `level=`.
- A rewritten file keeps every UID a tag targets: all its tracks, and its
  editions, chapters and attachments (`Tag.OtherTrackUIDs`, `EditionUIDs`,
  `ChapterUIDs`, `AttachmentUIDs`). Only the last track was kept, so a tag on
  a chapter came back as a tag on the whole file. `Tag.TargetID` is now the
  first track targeted, where it was the last.
- A rewritten file keeps the BCP-47 language of a simple tag and its default
  flag (`SimpleTag.LanguageBCP47`, `SimpleTag.Default`, nil when the file
  states none); both were dropped. `mkvgo tags` prints them after the language.
- A tag on a chapter, an edition or an attachment is no longer carried into
  an MP4 as a tag of the file; `Options.Strict` and an MP4 edit refuse it by
  what it targets. `remove-track` keeps a tag on several tracks for the ones
  left.
- An MP4 written from a file with series tags holds the TV atoms below.
  `Mux` to MP4 keeps a `PART_NUMBER` it left out and no longer takes a show's
  `TITLE` at level 70 for the title of a file that has none; `Options.Strict`
  or an MP4 edit refuses a season or episode number that is not a whole
  number.

### Added

- A series' tags survive a passage through MP4, as the iTunes TV atoms: the
  show's title (`TITLE` at level 70, `tvsh`), the season's number
  (`PART_NUMBER` at level 60, `tvsn`) and the episode's (`PART_NUMBER` at
  level 50 or with no level, `tves`). An MP4 holding them reads back with a
  `COLLECTION` and a `SEASON` tag at those levels.
