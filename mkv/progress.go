package mkv

import "io"

// ProgressFunc is called during long operations with bytes processed and total.
// Total is -1 if unknown.
type ProgressFunc func(processed, total int64)

// DamagedRange records one span of a source file that a tolerant walk
// (ops.Salvage, or Reindex with Options.Resync) could not carry over verbatim
// - either because the byte range itself failed a structural check, or
// because a resync scan had to jump over it to reach the next good Cluster.
// Offsets are absolute byte offsets into the source path. ApproxStartMs and
// ApproxEndMs bracket the presentation time lost: the last known-good
// cluster's timestamp before the gap and the first known-good cluster's
// timestamp after it (or, for a truncated tail, the last known-good
// timestamp repeated, since there is no "after").
type DamagedRange struct {
	StartOffset   int64 `json:"start_offset"`
	EndOffset     int64 `json:"end_offset"`
	ApproxStartMs int64 `json:"approx_start_ms"`
	ApproxEndMs   int64 `json:"approx_end_ms"`
	// Err is set when the range is one block that was read but did not decode, where a damaged region is bytes a
	// read jumped over: the decoder's error. The block's time is ApproxStartMs; StartOffset and EndOffset are -1
	// for a unit of a subtitle file read beside the video, which has no byte range there.
	Err error `json:"-"`
}

// RepairedRange records one region that a tolerant walk (ops.Salvage, or
// Reindex with Options.Resync) reconstructed instead of copying verbatim: the
// cluster framing there was re-derived from the bytes (corrected sizes,
// synthesized continuation headers around a gap), while the media bytes
// inside the kept runs remain verbatim. BytesKept counts the media bytes
// preserved that a plain skip-to-next-cluster resync would have dropped.
type RepairedRange struct {
	StartOffset int64 `json:"start_offset"`
	EndOffset   int64 `json:"end_offset"`
	BytesKept   int64 `json:"bytes_kept"`
}

// RollbackInfo summarises the delta entry a repair wrote to
// Options.RollbackSink: its size and the sha256 of the original (pre-repair)
// and repaired files that gate its application.
type RollbackInfo struct {
	Bytes     int64    `json:"bytes"`
	SrcSHA256 [32]byte `json:"src_sha256"`
	DstSHA256 [32]byte `json:"dst_sha256"`
}

// Options holds optional parameters for long-running operations.
type Options struct {
	Progress ProgressFunc
	FS       *FS
	// DeepVerify makes the reindex operations run a full-read validation of
	// the result (every cue checked against real video keyframes) on top of
	// the always-on head-only check; Reindex additionally proves the cluster
	// payloads byte-identical to the source. Costs a full read of the output
	// (and of both files for Reindex). A failure aborts before any replace
	// (Reindex/ReindexReplace) or rolls the patch back (ReindexInPlace).
	DeepVerify bool
	// KeepBackup makes ReindexReplace and RetimeTracksReplace keep the original file as path+".bak"
	// instead of overwriting it in place.
	KeepBackup bool
	// Resync makes Reindex (and ReindexReplace, which delegates to it)
	// tolerate corrupted regions in the source's cluster stream: instead of
	// refusing the file on the first element that does not decode, the walk
	// scans forward (bounded) for the next structurally valid Cluster and
	// resumes there, dropping the skipped bytes from the output. Off by
	// default - the strict refusal stays the contract. The repair is still
	// refused when no valid Cluster is found within the scan window, when no
	// cluster survives at all, or when more than half of the walked payload
	// would be dropped: a mostly-damaged file must not silently "repair" into
	// a stub (use ops.Salvage for best-effort recovery without that cap).
	// Not supported by ReindexInPlace, which cannot drop bytes from the file
	// itself.
	Resync bool
	// OnSkip, when non-nil, is called once per source range that a rewrite
	// dropped, after the copy and all its verifications have passed. Under
	// Resync that is every corrupted region the tolerant walk skipped;
	// without Resync the strict rewrites (Reindex, ReindexReplace,
	// RetimeTracksReplace) still drop - and report here - proven trailing
	// junk past the declared Segment end, and nothing else. A subtitle read
	// (see DamageBytes) calls it as it passes over each damaged region, before
	// the read ends, which may still fail on a later region. Never called
	// when the source was clean.
	OnSkip func(DamagedRange)
	// DamageBytes bounds the damaged region a subtitle read (ExtractSubtitle*,
	// ForEachSubtitlePGS*, BuildSubtitleIndex, SubtitleIndex.Resolve) passes
	// over: the cues inside it are lost, each region is reported through
	// OnSkip, and the rest of the track is delivered. A region running further
	// than this past its first unreadable byte fails the read with
	// reader.ErrDamagedRegion. 0 is DefaultDamageBytes; negative refuses any damage.
	DamageBytes int64
	// OnRepair, when non-nil, is called once per region a Resync reindex
	// reconstructed with zero or partial loss (see RepairedRange), after all
	// verifications have passed. Never called when Resync is unset.
	OnRepair func(RepairedRange)
	// CleanCut makes the tolerant walks (Salvage, Reindex with Resync)
	// resume video only at the next video keyframe after a damage gap: the
	// first recovered video blocks after a gap are often P/B frames that
	// reference lost frames and decode with artifacts until the next
	// keyframe. Audio blocks resume immediately (each frame is independent).
	// The dropped video bytes are counted in the report (CleanCutBytes) and
	// the damaged range's approximate end time extends to the keyframe.
	CleanCut bool
	// RollbackSink, when non-nil, receives one framed delta entry during the
	// repair: the recipe to reconstruct the pre-repair ORIGINAL from the
	// repaired output (see ops.ApplyRollback), typically under a MB where a
	// full backup copy would be the whole file. Supported by Reindex and
	// ReindexReplace (strict and Resync paths), Salvage, ReindexInPlace and
	// RetimeTracks;
	// ignored by MapDamage (nothing is written to roll back). Emitting the
	// entry costs one extra sequential read of the repaired file (its
	// sha256, which gates the rollback). Nil = no delta.
	RollbackSink io.Writer
	// RollbackRequired makes a RollbackSink failure (write error, delta
	// bigger than its buffer cap) fail the whole repair. Default false: the
	// delta is best-effort and the repair proceeds without it (OnRollback is
	// then never called; the caller keeps its full-copy fallback).
	RollbackRequired bool
	// OnRollback, when non-nil, is called once with the written delta
	// entry's summary after the repair and all its verifications passed.
	OnRollback func(RollbackInfo)
	// StrictVerify makes DeepVerify refuse on ANY error-severity validation
	// issue in the result. The default compares against the source: only
	// issues the operation ADDED refuse it; defects the file already carried
	// are reported through OnPreexisting (they have their own remedy,
	// typically a reindex) without blocking a correct repair.
	StrictVerify bool
	// OnPreexisting, when non-nil, receives each error-severity validation
	// issue that predates the operation (present before and after), as seen
	// by a non-strict DeepVerify.
	OnPreexisting func(Issue)
	// SyncOutput makes an operation that writes a new Matroska file (mkv/ops)
	// flush it and its directory to disk before renaming it into place, so a
	// completed output survives a power loss, at the cost of waiting for the
	// disk to write the whole file. Off by default: the output is still
	// written aside and renamed, so a failure keeps the file already under its
	// name, but a power loss soon after the operation returns can leave an
	// empty file under that name, the one it replaced gone. The Replace
	// operations always flush.
	SyncOutput bool
	// FlattenStyledSubs lets a Mux to a .webm carry an ASS/SSA subtitle as plain WebVTT, the only subtitle WebM
	// holds: the dialogue text is kept, its styling, positioning and karaoke are lost. Without it such a track is
	// refused. An SRT track goes to WebVTT without it; a .mkv output carries every text subtitle as it is.
	FlattenStyledSubs bool
}

// ProgressFrom is the Progress of the first Options, nil when there is none.
func ProgressFrom(opts []Options) ProgressFunc {
	if len(opts) > 0 && opts[0].Progress != nil {
		return opts[0].Progress
	}
	return nil
}

// FSFrom is the FS of the first Options, nil (the OS) when there is none.
func FSFrom(opts []Options) *FS {
	if len(opts) > 0 && opts[0].FS != nil {
		return opts[0].FS
	}
	return nil
}

// DeepVerifyFrom is the DeepVerify of the first Options, false when there is none.
func DeepVerifyFrom(opts []Options) bool {
	return len(opts) > 0 && opts[0].DeepVerify
}

// KeepBackupFrom is the KeepBackup of the first Options, false when there is none.
func KeepBackupFrom(opts []Options) bool {
	return len(opts) > 0 && opts[0].KeepBackup
}

// ResyncFrom is the Resync of the first Options, false when there is none.
func ResyncFrom(opts []Options) bool {
	return len(opts) > 0 && opts[0].Resync
}

// OnSkipFrom is the OnSkip callback of the first Options, nil when there is none.
func OnSkipFrom(opts []Options) func(DamagedRange) {
	if len(opts) > 0 && opts[0].OnSkip != nil {
		return opts[0].OnSkip
	}
	return nil
}

// DefaultDamageBytes is Options.DamageBytes when it is 0: the bound of mp4.DefaultDamageBytes.
const DefaultDamageBytes = 64 << 20

// DamageBytesFrom is Options.DamageBytes resolved: DefaultDamageBytes for 0, -1 for a read that refuses any damage.
func DamageBytesFrom(opts []Options) int64 {
	switch {
	case len(opts) == 0 || opts[0].DamageBytes == 0:
		return DefaultDamageBytes
	case opts[0].DamageBytes < 0:
		return -1
	}
	return opts[0].DamageBytes
}

// OnRepairFrom is the OnRepair callback of the first Options, nil when there is none.
func OnRepairFrom(opts []Options) func(RepairedRange) {
	if len(opts) > 0 && opts[0].OnRepair != nil {
		return opts[0].OnRepair
	}
	return nil
}

// CleanCutFrom is the CleanCut of the first Options, false when there is none.
func CleanCutFrom(opts []Options) bool {
	return len(opts) > 0 && opts[0].CleanCut
}

// RollbackSinkFrom is the RollbackSink of the first Options, nil when there is none.
func RollbackSinkFrom(opts []Options) io.Writer {
	if len(opts) > 0 {
		return opts[0].RollbackSink
	}
	return nil
}

// RollbackRequiredFrom is the RollbackRequired of the first Options, false when there is none.
func RollbackRequiredFrom(opts []Options) bool {
	return len(opts) > 0 && opts[0].RollbackRequired
}

// OnRollbackFrom is the OnRollback callback of the first Options, nil when there is none.
func OnRollbackFrom(opts []Options) func(RollbackInfo) {
	if len(opts) > 0 && opts[0].OnRollback != nil {
		return opts[0].OnRollback
	}
	return nil
}

// StrictVerifyFrom is the StrictVerify of the first Options, false when there is none.
func StrictVerifyFrom(opts []Options) bool {
	return len(opts) > 0 && opts[0].StrictVerify
}

// FlattenStyledSubsFrom is the FlattenStyledSubs of the first Options, false when there is none.
func FlattenStyledSubsFrom(opts []Options) bool {
	return len(opts) > 0 && opts[0].FlattenStyledSubs
}

// SyncOutputFrom is the SyncOutput of the first Options, false when there is none.
func SyncOutputFrom(opts []Options) bool {
	return len(opts) > 0 && opts[0].SyncOutput
}

// OnPreexistingFrom is the OnPreexisting callback of the first Options, nil when there is none.
func OnPreexistingFrom(opts []Options) func(Issue) {
	if len(opts) > 0 && opts[0].OnPreexisting != nil {
		return opts[0].OnPreexisting
	}
	return nil
}
