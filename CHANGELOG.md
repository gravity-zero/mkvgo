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

- `Diagnose` returns the context's error when it is cancelled, or runs out of time, while reading the whole file (a file
  whose size does not match, or `DeepVerify`). It reported the file as `damaged`, with the advice to download it again.

## [0.79.1] - 2026-12-27

### Fixed

- `reindex-inplace` (`ReindexInPlace`) refuses a file whose stray bytes behind the media were read over only because
  the old index stood right after them: voiding it made a file that read to its end stop on an error. No block was lost;
  `mkvgo reindex --resync` repairs such a file into a new one.
