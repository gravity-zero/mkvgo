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

- `mkvgo hash` refuses a file whose content no longer matches the hashes it
  carries, naming the tracks; it replaced them, and `verify` then passed on
  the changed content. `-f` hashes the file as it is.
- `MergeSubtitle` and `MergeASS` refuse a subtitle file past 64 MiB, as the
  MP4 side already does; split the file.
- `Demux` of an MP4 takes and names tracks by `Track.ID`, the ID `tracks`
  lists and `Mux`, `edit` and `edit-track` take; it used the file's own
  track IDs, which differ in a file that numbers its tracks otherwise.
- `mkvgo mux` keeps the default flag each source gives its track; it set
  every track default.
- `matroska.Mux` to a `.webm` path writes a WebM and refuses codecs WebM
  does not carry, and attachments; it wrote a Matroska.
- `mp4.Mux` leaves out the tags an MP4 cannot store (track-targeted, no MP4
  counterpart), as `RemuxToMP4` does; it refused them. `Options.Strict`
  still refuses.
- `Demux` writes a track whose codec has no file of its own (TTA, FFV1,
  ProRes, ...), or that lacks what its format needs, as a Matroska file of
  that one track (`<trackID>.mkv`), which `Mux` reads back; it wrote the
  payloads end to end in `<trackID>.<codec>`, which nothing read.
  `DemuxOptions.Raw` (`--raw`) keeps that.
- `Demux` writes an AV1 track in IVF (`<trackID>.ivf`), each frame with its
  time, as VP8 and VP9; it wrote a bare `.obu`, whose frames had to be timed
  again by a frame rate. `Mux` reads both.

### Added

- `WatermarkPlan.Resource` and `ForensicPlan.Resource` serve, by name, what
  every session shares: the audio and subtitle renditions and the I-frame
  stream their master names, which nothing served.
- `matroska.Mux` to a `.webm` converts an SRT track to WebVTT, and an ASS/SSA
  track to plain WebVTT under the new `Options.FlattenStyledSubs`
  (`mkvgo mux`/`edit --flatten-subs`); both were refused.
- `matroska.Mux` and `AddTrack` take a text subtitle file (SRT, ASS/SSA,
  WebVTT) as a `TrackInput` source, told by its content; the track is the
  one `MergeSubtitle`/`MergeASS` add.
- `Mux` and `AddTrack` read back the files `Demux` writes: ADTS (`.aac`),
  FLAC, Ogg Opus and Vorbis, WAV, ALAC in CAF, IVF (VP8, VP9, AV1), raw H.264
  and HEVC (Annex-B), a bare AV1 stream (`.obu`), MPEG-4 Part 2 (`.m4v`), PGS (`.sup`); and a VobSub
  `.idx` with its `.sub`. A file cut short is refused. H.264 coded as
  fields is read a block a field, half a frame apart.
- `Demux` writes a Theora track as an Ogg file (`.ogv`) a decoder reads,
  and `Mux` and `AddTrack` read it back; it wrote the frames end to end
  in a `.theora` file nothing could read.
- `Mux` and `AddTrack` read MPEG audio (`.mp3`, `.mp2`), DTS (`.dts`, the
  DTS-HD extensions with their core frame) and TrueHD/MLP elementary
  streams, and MPEG-1 and MPEG-2 video (a block a frame, the two
  pictures of a frame coded as fields together, a repeated field
  counted in the times): the files `Demux` writes for those tracks.
  The end padding an MP3 encoder's Xing/LAME frame counts is the
  `DiscardPadding` of the last blocks, and the samples that frame says come
  ahead of the audio are the track's `CodecDelay` in Matroska, skipped by
  the track's edit list in an MP4. `Demux` writes an MP3 track behind an
  Info frame that states both, so the `.mp3` decodes to the length of the
  one that was muxed, and muxed again gives the same track.
- `Demux` writes a WavPack track as a `.wv` file and `Mux` reads it back; a
  hybrid stream goes through as the lossy stream it is; `Demux` refuses a
  block that carries correction data, `Mux` a `.wv` whose `.wvc` is beside
  it. `Mux` reads a Motion JPEG stream (`.mjpeg`), its images followed
  segment by segment, timed by `TrackInput.FrameRate` (`--frame-rate`),
  which it requires.
- A raw H.264 or HEVC source that does not open on a keyframe is muxed from
  its first one, the bytes left out reported through `Options.OnSkip`
  (`matroska` and, new, `mp4`); the CLI prints a note.
- `TrackInput.FrameRate` times a raw video file that states no frame rate,
  refused without it; `mkvgo mux --frame-rate`, `frame_rate` in `edit`'s
  `add_tracks`.
- `mkvgo mux` and `mkvgo edit` take `--skip-unsupported` and `--flatten-subs`
  for an MP4 output, and `--faststart`: `mp4.Mux` with no MP4/MOV among its
  sources follows `Options.FastStart` as `RemuxToMP4` does, `moov` last by
  default, and its fast start reads local sources twice instead of writing
  a temporary file.
- `matroska.Mux` and `AddTrack` take the tracks of an MP4/MOV as `TrackInput`
  sources, numbered as `mp4.OpenMeta` lists them, as for `mp4.Mux`.
- `mkvgo.Mux` and `mkvgo.MuxOptionsFrom` (root package, with
  `mkvgo.Options`) pick the engine from the output's name and the source's
  content; `mp4.MuxOptionsFrom` is the MP4 counterpart of the Matroska one.
  `mkvgo.Options.FlattenStyledSubs` and `SkipUnsupported` set those options
  once for both engines, and `mkvgo.ErrSourceGap` is the error both return.
- `mkvgo tracks` and `info` show the file's own track ID beside a track
  whose ID differs from it (`[file track N]`).
- A `dropped track` line of an MP4 names the track by the ID `tracks`
  lists, with `(file track M)` when the file's own track ID differs.
- `mkvgo.WritesMP4` tells whether `mkvgo.Mux` writes a name as an MP4.
- `mkvgo mux` mixes sources (Matroska, MP4, subtitle and elementary files)
  into a Matroska or WebM output and takes a bare `file` for its only track.
- `mkvgo edit`'s JSON patch gains `remove`, `order`, `add_tracks` and
  `attachments`: several changes to the tracks and attachments in one write.
- `mp4.Mux` (and `mkvgo.Mux`, `mkvgo mux` to an MP4) takes Matroska/WebM
  sources and elementary streams, alone or beside MP4/MOV sources, whose
  tracks stay byte for byte; a cover image when no source is an MP4.
- `mp4.OpenBlocks` streams the blocks `RemuxFromMP4` would write, one at a
  time (`Container`, `Next`, `Close`).
- `TrackInput.TrackID` 0 takes the only track of a source that holds one; a
  source with several asks for the ID.
- `MergeSubtitle` reads an ASS/SSA or a WebVTT file too, told by its
  content; an ASS/SSA file gives what `MergeASS` writes.
- `mp4.Mux` and `mp4.AddTrack` take a subtitle file as a `TrackInput`
  source, and `mp4.MergeSubtitle` reads WebVTT and ASS/SSA besides SRT: plain
  timed text (`tx3g`), an ASS/SSA file only under `FlattenStyledSubs`.
- `MuxOptions.Edit` runs over a `Mux`'s output metadata before it is
  written, after the `TrackInput` overrides: set the flags `TrackInput` does
  not reach (hearing impaired, commentary...). Matroska and MP4.
- `matroska.AttachmentFromFile` describes a file as an attachment (name,
  sniffed MIME type, size) with its payload left on disk; `AddAttachment`
  and `Mux` copy it through at write time.
- `subtitle.ParseWebVTT` / `ParseWebVTTReader` (and in `matroska`) read a
  `.vtt` file: header, cue ids, settings, comments and text kept;
  `Track` and `Blocks` give the S_TEXT/WEBVTT track and its blocks.
- `RemuxToMP4` and `mp4.Mux` write MPEG-4 Part 2 (`mp4v`), ALAC (`alac`),
  TrueHD (`mlpa`) and PCM (`sowt`/`twos` for 16-bit mono or stereo, else
  the version 2 `lpcm` entry: 8 to 64 bits, any rate, one sample a frame),
  the codecs `RemuxFromMP4` reads; HLS and DASH still refuse them as before.

### Fixed

- A PCM track of a QuickTime file whose `stsz` counts one sample a frame at
  a size of 1, as cameras write it, is read, muxed, edited and joined with
  every byte: 16-bit stereo lost three bytes in four.
- An MP4 output (remux, mux, metadata edit, join, split) is written to
  `<output>.mkvgo.tmp` and moved into place once complete, as a Matroska
  one: a write that fails leaves the file already there as it was. A fast
  start of a raw stream cut short emptied then removed it.
- An operation one of whose inputs is `<output>.mkvgo.tmp`, by path or by
  link, is refused: readying that name for the output removed the input
  (Matroska and MP4, `mux -o a.mp4 a.mp4.mkvgo.tmp`). The spool of a
  rollback delta is a file of its own, `<output>.rbspool-<random>.tmp`:
  a source named `<output>.rbspool.tmp` was emptied while read.
- The `.sub` a VobSub `.idx` is read with is an input of a mux like the
  `.idx`: an output, or its temporary file, that is this `.sub` is refused
  (`mux -f -o a.sub a.idx:1` wrote over it), to Matroska and to MP4. A mux
  that gives up on a damaged first packet closes the readers of the `.sub`.
  `add-track` of a `.idx` protects its `.sub` the same way.
- `edit` with a patch that replaces every track of the file still refuses an
  output whose temporary file is that file: it was removed.
- `edit --skip-unsupported` to MP4 applies a track's patch to the track it
  names when a track ahead of it is left out and a track of an MP4 is among
  the sources: the patch went to the next track of the output.
- `merge` and a merge with subtitles refuse a temporary file that would
  stand where a file they read is (an input that gives no track, the
  subtitle file, a source in either step): it was removed. `reindex
  --rollback-delta` refuses a delta named as the output's temporary file.
- HLS, ABR and concat packaging refuse a file of the output directory that
  is the source under another name (a hard link, a symbolic link), as
  `extract-subtitle -format png`, `cmaf-hls` and `cmaf-mpd` do for the
  files they read: it was written through.
- The Matroska writer fails a write whose output cannot tell its position:
  it was taken for 0 and the file announced as written.
- A temporary file of an HLS packaging or a fast-start MP4 whose close
  fails is closed once, not again by the cleanup.
- Opening a Matroska file returns the error of a read its source fails in
  the Segment walk: it was passed over as damage, the metadata behind it
  missing without an error. `ebml.ErrMalformed` tells the two apart.
- The temporary files of a mux to MP4 are created exclusively as
  `<output>.tracks-<random>.tmp` and `<output>.mdat-<random>.tmp`: a file
  named `<output>.tracks.tmp` or `.mdat.tmp` was written over, then removed.
- A mux to MP4 closes the reader its head sniff kept open for a remote
  MP4/MOV source, on success and on every refusal.
- The `Edit` of a mux of Matroska sources to MP4 can no longer change a
  field it may not through a pointer or a slice (`*t.SampleRate = ...`).
- A WavPack file ending in an APE or ID3v1 tag is muxed: the tag was taken
  for a loss of sync. Anything else after the last block still is one.
- `mp4.Mux` takes the only track of an MP4 source by a `TrackID` of 0, as
  `matroska.Mux` does and as the CLI's bare file name asks.
- `mkvgo.MuxOptionsFrom` reads its source through `Options.MP4.FS` when
  `Matroska.FS` is not set, the sniff included.
- `tracks` and `probe` list a track by the language their JSON resolves:
  `eng` for a Matroska track that stores none, `und` for an MP4 one. The
  timed text of an MP4 is listed as `mov_text` (it read `srt`).
- `mux` to a fast-start MP4 reads a raw stream twice, not three times:
  the pass that sizes the samples measures its length; a mux of Matroska
  sources to MP4 no longer allocates a buffer per block.
- The cover of an MP4 source is kept by a mux, to MP4 and to Matroska: with
  no `Attachments` given (nil) both engines write it, `mp4.MuxOptionsFrom`
  lists it (`cover.jpg`/`cover.png`, as `OpenMeta`), and an empty list
  writes none. A mux to Matroska lost it, and `mp4.Mux` kept the first
  source's whatever the options said and refused naming one.
- An MP4 TrueHD track whose rate is stated as an integer, as the mainstream
  muxer writes it, reads at its rate (it read 0), as does an ALAC track
  above 65535 Hz; TrueHD at 44.1 kHz and its multiples is timed at 40
  samples per access unit.
- A source that cannot be opened is refused with the file named once; the
  message read `open X: open X: ...`, three times over from a mux.
- `mkvgo tracks` and `probe` list an MP3 or MP2 track as `mp3` or `mp2`,
  not under its Matroska CodecID (`A_MPEG/L3`). The JSON is unchanged.
- `Demux` writes a text subtitle track as an SRT, ASS/SSA or WebVTT file with
  its cues' times; it wrote the texts one after the other, their times lost.
- An MP4 track that states no language is written to Matroska as `und`, by
  `RemuxFromMP4` and `Mux`; with no Language element a player read the
  track as English. The output of `from-mp4` gains 7 bytes per such track.
- A raw H.264 or HEVC file that lost a keyframe, muxed alone, comes out
  without the pictures up to its next one, the span reported through
  `OnSkip`; the pictures after it are advanced by the missing duration.
  Muxed with another track it is refused with `ErrSourceGap` (an
  `ErrSourceTruncated` to `errors.Is`), the file named once and the byte.
  The mux was refused midway in both cases.
- The SRT reader keeps a carriage return written inside a cue of a file
  whose lines end in LF, so a cue stored with CRLF line breaks comes back
  from `Demux` then `Mux` byte for byte; a CRLF file reads as before.
- `Merge` stated the per-track statistics (`BPS`, `DURATION`...) twice when its
  first input already carried them; they are measured once, on the output.
- `Mux` and `Merge` gave two tracks the same `TrackUID` when their sources
  carried the same one; the later track takes a free UID, as `AddTrack` does.
- `Mux` refuses the same track of the same source named twice; the first of
  the two came out declared with no frame.
- `Mux` of a source cut short fails with `ErrSourceTruncated`, the file named
  and what to do; a Matroska source gave a bare "unexpected EOF".
- `mkvgo edit` wrote a language to an MP4 as its bibliographic code (`fre`)
  where `edit-track` writes the terminology one (`fra`); both write `fra`.
- `add-attachment`, `remove-attachment`, `reinterleave` and `to-webm` given
  an MP4 say what to run instead.
- `Mux` reports its progress on every source; it counted the Matroska ones
  alone.
- A subtitle file saved as UTF-16 is refused by its encoding, with what to
  do; `MergeSubtitle` called it empty.
- `Demux` keeps an AAC track's frames bare when its channel configuration is
  above 7, which ADTS cannot state; it wrote a header naming other channels.
- `Demux` of big-endian PCM completes a sample split across blocks before
  turning it; it wrote zeros in its place and shifted the bytes after.
- `Demux` of PGS refuses a block past 13 h 15 min 21 s (or before 0), which a
  `.sup` header cannot time; it wrote it at a wrapped time. Use `--raw`.
- `EditMetadata` and `EditInPlace` refuse an edit that adds a track; it was
  written with no block. Use `AddTrack` or `Mux`.
- `--strict` of `validate` (`-strict` too), `reindex`, `reindex-inplace` and
  `retime` applies: the flag was read as the global one alone and did nothing
  there, so warnings did not fail `validate -strict`.
- `edit-inplace` refuses a patch with `remove`, `order`, `add_tracks` or
  `attachments`, naming `edit`; it answered "edited in-place" and changed
  nothing.
- `Ingest` (`mkvgo ingest`) of an audio-only file the target cannot play
  gives its plan, `transcode` with no ladder; it failed with `no video track`.
- `mux --skip-unsupported` counts the tracks it wrote in its `muxed N tracks`
  line, where it counted the inputs, the dropped ones included.
- A `reindex`, `reindex-inplace`, `salvage` or `retime` that fails leaves no
  `--rollback-delta` file: the empty one it left refused the next run.
- `mkvgo reindex <in> <out>` removes an output its verification refused; it
  stayed at the path given, where it read as a result.
- `mkvgo hls-segment` warns when the resource it built passed over a damaged
  region of its source, and exits `3` under `--exit-damaged`; it said nothing.
- `watermark-segment` and `forensic-segment` take any name their playlists
  give (`audio1.m3u8`, `iframe.m3u8`, `seg00001.m4s`); they refused all but
  `master`, `playlist`, `init` and a segment number.
- A command line no file can make right exits `2`, as bad usage: a
  malformed `retime --shift`, the mode flags of `retime` on an MP4, an
  unknown `--cenc-scheme`, a key or IV of the wrong length, `--aes-key`
  without `--aes-key-uri` or with `--cenc-*` or `--single-file`,
  `--variant` and `--pattern` of the watermark commands. They exited `1`.
- `concat-hls` and `concat-segment` refuse `--aes-key` and `--cenc-*` at
  once, exit `2`; `concat-segment` asked for `--cenc-iv` first, then refused.
- `Reindex` and `RetimeTracks` name a file cut inside a cluster as cut
  short, with what rewrites it (`Options.Resync`, `reindex --resync`); they
  said `read cluster body: unexpected EOF`.
- Two refusals of a mux say what to give: a track its source leaves out
  names the tracks it takes by their IDs, and an MP4 of subtitles alone asks
  for an audio or video track from any source, not from an MP4 only.
- WASM: `openWatermark` and `openForensic` refuse the `encrypt` and `cenc`
  options, which a watermarked plan does not take; they were dropped and the
  segments served clear. The TypeScript wrapper no longer offers them there.
- `mkvgo` with no command lists `abr-segment`, `cmaf-mpd`, `cmaf-hls`,
  `watermark-segment` and `forensic-segment`, and says which commands take
  an MP4. The README, the guides and the GoDoc are brought in line with the
  commands; the README shows `MuxOptionsFrom` then `Mux` as a whole program.

## [0.75.0] - 2026-12-06

### Breaking

- `EditMetadata` and `EditInPlace` on Matroska now refuse an edit whose
  callback leaves a track out of `Tracks`; they wrote the file. Remove a
  track with `RemoveTrack`.
- `MergeSubtitle` and `MergeASS` given an `Options.FS` look for the subtitle
  file there and no longer on the local disk.
- On a Matroska whose timebase is not the millisecond, the bytes written by
  an operation that rewrites the blocks change: a time is rounded up to the
  timebase where it was truncated. A millisecond timebase is untouched.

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
