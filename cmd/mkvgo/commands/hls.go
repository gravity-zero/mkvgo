package commands

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"os"
	"slices"
	"strconv"
	"strings"

	"github.com/gravity-zero/mkvgo/internal/keeplang"
	"github.com/gravity-zero/mkvgo/matroska"
	"github.com/gravity-zero/mkvgo/mkv"
	"github.com/gravity-zero/mkvgo/mp4"
)

// hlsFlags holds the flags to-hls and hls-segment share; they must match
// between the two for byte-identical output.
type hlsFlags struct {
	outDir          string
	segMs           int64
	encrypt         *mp4.HLSEncryption
	cenc            *mp4.CENCOptions
	prefix          string
	singleFile      bool
	keepTracks      []uint64
	keepLangs       []string
	subOffset       int64
	chapterMarkers  bool
	noIFrames       bool
	signedOffsets   bool
	dolbyVision     matroska.DolbyVisionConversion
	damageBytes     int64
	skipUnsupported bool
	sourceAccess    mp4.SourceAccess
	synthIndex      bool
	audioShift      map[uint64]int64
	rest            []string
}

func parseHLSFlags(args []string) hlsFlags {
	var f hlsFlags
	var keyHex, keyURI string
	var rotateSegs int
	var cencScheme, cencKeyHex, cencKIDHex, cencIVHex, cencKeyURI string
	var keyFile, cencKeyFile string
	var cencInline bool
	fl := newFlags("hls")
	fl.String(&f.outDir, "-o")
	fl.Func(func(v string) { // segment length in seconds, the HLS convention
		f.segMs = parseSegmentSeconds(v)
	}, "-segment", "--segment")
	fl.String(&keyHex, "--aes-key")
	fl.String(&keyFile, "--aes-key-file")
	fl.String(&cencKeyFile, "--cenc-key-file")
	fl.Bool(&cencInline, "--cenc-inline-key")
	fl.String(&keyURI, "--aes-key-uri")
	fl.Func(func(v string) {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 {
			FatalUsage(fmt.Sprintf("invalid --aes-rotate-segments %q (positive integer)", v))
		}
		rotateSegs = n
	}, "--aes-rotate-segments")
	fl.String(&cencScheme, "--cenc-scheme")
	fl.String(&cencKeyHex, "--cenc-key")
	fl.String(&cencKIDHex, "--cenc-kid")
	fl.String(&cencIVHex, "--cenc-iv")
	fl.String(&cencKeyURI, "--cenc-key-uri")
	fl.String(&f.prefix, "--url-prefix")
	fl.Bool(&f.singleFile, "--single-file")
	fl.Func(func(v string) {
		for _, p := range strings.Split(v, ",") {
			id, err := strconv.ParseUint(strings.TrimSpace(p), 10, 64)
			if err != nil {
				FatalUsage(fmt.Sprintf("invalid --keep-tracks id %q (comma-separated track IDs)", p))
			}
			f.keepTracks = append(f.keepTracks, id)
		}
	}, "--keep-tracks")
	fl.Func(func(v string) {
		for _, l := range strings.Split(v, ",") {
			if l = strings.TrimSpace(l); l != "" {
				f.keepLangs = append(f.keepLangs, strings.ToLower(l))
			}
		}
	}, "--keep-lang", "--audio-lang")
	fl.Func(func(v string) {
		ms, err := strconv.ParseInt(v, 10, 64)
		if err != nil {
			FatalUsage(fmt.Sprintf("invalid --sub-offset %q (integer milliseconds, negative allowed)", v))
		}
		f.subOffset = ms
	}, "--sub-offset")
	fl.Bool(&f.chapterMarkers, "--chapter-markers")
	fl.Bool(&f.skipUnsupported, "--skip-unsupported", "-skip-unsupported")
	fl.Bool(&f.noIFrames, "--no-iframes")
	fl.Bool(&f.signedOffsets, "--signed-offsets")
	dolbyVisionFlag(fl, &f.dolbyVision)
	fl.Func(damageBytesFlag(&f.damageBytes), "--damage-bytes")
	fl.Func(func(v string) {
		switch v {
		case "auto":
			f.sourceAccess = mp4.SourceAuto
		case "local":
			f.sourceAccess = mp4.SourceLocal
		case "network":
			f.sourceAccess = mp4.SourceNetwork
		default:
			FatalUsage("--source-access takes auto, local or network, not " + v)
		}
	}, "--source-access")
	fl.Missing("--source-access", "--source-access needs auto, local or network")
	fl.Bool(&f.synthIndex, "--synthesize-index")
	fl.Func(func(v string) {
		track, ms, err := parseShift(v)
		if err != nil {
			FatalUsage(strings.ReplaceAll(err.Error(), "--shift", "--audio-shift"))
		}
		if f.audioShift == nil {
			f.audioShift = map[uint64]int64{}
		}
		f.audioShift[track] = ms * 1_000_000 // ms -> ns
	}, "--audio-shift")
	fl.Missing("--audio-shift", "--audio-shift needs a <track>=<ms> value")
	f.rest = fl.Parse(args)
	keyHex = keyValue(keyHex, keyFile, "MKVGO_AES_KEY", "--aes-key", keyURI != "")
	cencKeyHex = keyValue(cencKeyHex, cencKeyFile, "MKVGO_CENC_KEY", "--cenc-key", cencScheme != "" || cencKIDHex != "" || cencIVHex != "" || cencKeyURI != "")
	if keyHex != "" || keyURI != "" {
		// --aes-key and --aes-key-uri take a single value, or a comma-separated
		// list when rotating (--aes-rotate-segments N): the keys cycle every N
		// segments, key i served at URI i, so a captured key expires mid-video.
		if rotateSegs > 0 {
			keys := splitCSV(keyHex)
			uris := splitCSV(keyURI)
			if len(keys) < 2 || len(keys) != len(uris) {
				FatalUsage("--aes-rotate-segments needs matching comma-separated --aes-key and --aes-key-uri lists of at least 2 entries")
			}
			var ks []mp4.HLSKey
			for j := range keys {
				k, err := hex.DecodeString(keys[j])
				if err != nil {
					FatalUsage(fmt.Sprintf("invalid --aes-key entry %d (expected 32 hex chars): %s", j+1, err.Error()))
				}
				ks = append(ks, mp4.HLSKey{Key: k, KeyURI: uris[j]})
			}
			f.encrypt = &mp4.HLSEncryption{RotateEverySegments: rotateSegs, Keys: ks}
		} else {
			key, err := hex.DecodeString(keyHex)
			if err != nil {
				FatalUsage("invalid --aes-key (expected 32 hex chars): " + err.Error())
			}
			f.encrypt = &mp4.HLSEncryption{Key: key, KeyURI: keyURI}
		}
	}
	if cencScheme != "" || cencKeyHex != "" || cencKIDHex != "" || cencIVHex != "" {
		key := mustHex(cencKeyHex, "--cenc-key (expected 32 hex chars)")
		kid := mustHex(cencKIDHex, "--cenc-kid (expected 32 hex chars)")
		iv := mustHex(cencIVHex, "--cenc-iv (expected 16 or 32 hex chars)")
		if cencKeyURI == "" && !cencInline {
			FatalUsage("--cenc-key-uri is required: without it the playlist would carry the content key in clear (a data: URI). Pass --cenc-key-uri with the URI of your key or license server, or --cenc-inline-key to embed the key on purpose (testing only)")
		}
		f.cenc = &mp4.CENCOptions{Scheme: cencScheme, Key: key, KeyID: kid, IV: iv, KeyURI: cencKeyURI, InlineKey: cencInline}
	}
	return f
}

// checkEncryption refuses, as bad usage, the encryption flags no source can make right: the library refuses them
// too, once it has the file, as a run that failed.
func (f hlsFlags) checkEncryption() {
	if e := f.encrypt; e != nil {
		keys := e.Keys
		if len(keys) == 0 {
			keys = []mp4.HLSKey{{Key: e.Key, KeyURI: e.KeyURI}}
		}
		for _, k := range keys {
			switch {
			case len(k.Key) == 0:
				FatalUsage("--aes-key-uri needs the key it serves: pass --aes-key, --aes-key-file or MKVGO_AES_KEY")
			case len(k.Key) != 16:
				FatalUsage(fmt.Sprintf("--aes-key is %d bytes, AES-128 takes 16 (32 hex chars)", len(k.Key)))
			case k.KeyURI == "":
				FatalUsage("--aes-key needs --aes-key-uri, the URI the playlist gives players for the key")
			}
		}
		if f.cenc != nil {
			FatalUsage("--aes-key and --cenc-* do not go together: AES-128 encrypts whole segments, CENC their samples")
		}
		if f.singleFile {
			FatalUsage("--single-file and --aes-key do not go together: AES-128 encrypts whole segments, which a byte range cannot address")
		}
	}
	c := f.cenc
	if c == nil {
		return
	}
	switch {
	case c.Scheme == "":
		FatalUsage("the --cenc-* flags need --cenc-scheme: cenc or cbcs")
	case c.Scheme != "cenc" && c.Scheme != "cbcs":
		FatalUsage(fmt.Sprintf("--cenc-scheme takes cenc or cbcs, not %s", c.Scheme))
	case len(c.Key) != 16:
		FatalUsage(fmt.Sprintf("--cenc-key is %d bytes, it takes 16 (32 hex chars)", len(c.Key)))
	case len(c.KeyID) != 16:
		FatalUsage(fmt.Sprintf("--cenc-kid is %d bytes, it takes 16 (32 hex chars)", len(c.KeyID)))
	case c.IV != nil && c.Scheme == "cbcs" && len(c.IV) != 16:
		FatalUsage(fmt.Sprintf("--cenc-iv is %d bytes, cbcs takes 16 (32 hex chars)", len(c.IV)))
	case c.IV != nil && len(c.IV) != 8 && len(c.IV) != 16:
		FatalUsage(fmt.Sprintf("--cenc-iv is %d bytes, cenc takes 8 or 16 (16 or 32 hex chars)", len(c.IV)))
	}
}

// refuseConcatEncryption refuses the encryption flags on a concatenation, which packages none.
func (f hlsFlags) refuseConcatEncryption(cmd string) {
	if f.encrypt != nil || f.cenc != nil {
		FatalUsage(cmd + " does not encrypt (a concatenation would restart its IVs at each part): leave out --aes-key and --cenc-*, or package each part on its own with to-hls")
	}
}

// keyValue is a key's hex from its argv flag, else its file (whitespace
// ignored), else env when the encryption it belongs to is asked for.
func keyValue(argv, file, env, flag string, asked bool) string {
	if argv != "" && file != "" {
		FatalUsage(flag + " and " + flag + "-file both given: pass the key once")
	}
	switch {
	case argv != "":
		return argv
	case file != "":
		b, err := os.ReadFile(file)
		if err != nil {
			Fatal("cannot read " + flag + "-file: " + err.Error())
		}
		return strings.Join(strings.Fields(string(b)), "")
	case asked:
		return os.Getenv(env)
	}
	return ""
}

// splitCSV splits a comma-separated flag value into trimmed, non-empty parts.
func splitCSV(s string) []string {
	var out []string
	for _, p := range strings.Split(s, ",") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

// mustHex decodes a hex-encoded flag value, exiting with a clear error on
// malformed input (odd length, non-hex characters) - validated up front
// rather than surfacing as a confusing key/IV-length error from mp4.CENCOptions.
// cencRandRead fills a generated CENC IV.
var cencRandRead = rand.Read

// randomCENCIV gives a CENC presentation packaged without --cenc-iv a random IV, printed so it can be packaged again alike.
func (f *hlsFlags) randomCENCIV() {
	f.checkEncryption() // before an IV is drawn and printed for flags that will be refused
	if f.cenc == nil || f.cenc.IV != nil {
		return
	}
	iv := make([]byte, 16)
	if f.cenc.Scheme == "cenc" {
		iv = iv[:8]
	}
	if _, err := cencRandRead(iv); err != nil {
		Fatal("cannot generate a CENC IV: " + err.Error() + "; pass --cenc-iv")
	}
	f.cenc.IV = iv
	fmt.Fprintf(os.Stderr, "--cenc-iv not given: generated %x. Pass --cenc-iv %x to package or serve this presentation again with the same bytes (hls-segment and abr-segment need it)\n", iv, iv)
}

// needCENCIV refuses an on-demand resource without --cenc-iv: a fresh IV per call would not match the rest of the presentation.
func (f hlsFlags) needCENCIV() {
	f.checkEncryption()
	if f.cenc != nil && f.cenc.IV == nil {
		FatalUsage("--cenc-iv is required here: each call packages one resource, which must use the IV of the rest of the presentation. Pass the --cenc-iv the presentation was packaged with (to-hls prints the one it generates)")
	}
}

func mustHex(s, what string) []byte {
	if s == "" {
		return nil
	}
	b, err := hex.DecodeString(s)
	if err != nil {
		FatalUsage("invalid " + what + ": " + err.Error())
	}
	return b
}

func (f hlsFlags) options(src string) mp4.Options {
	f.checkEncryption() // here, not in the parse: every command takes its options, once its own refusals are said
	keep := f.keepTracks
	if len(keep) == 0 && len(f.keepLangs) > 0 {
		keep = resolveKeepLangs(src, f.keepLangs)
	}
	o := mp4.Options{
		FS:                       sourceFS(src),
		SegmentMs:                f.segMs,
		Encrypt:                  f.encrypt,
		CENC:                     f.cenc,
		SingleFile:               f.singleFile,
		KeepTracks:               keep,
		SubtitleOffsetMs:         f.subOffset,
		ChapterMarkers:           f.chapterMarkers,
		NoIFrames:                f.noIFrames,
		SignedCompositionOffsets: f.signedOffsets,
		DolbyVision:              f.dolbyVision,
		DamageBytes:              f.damageBytes,
		SkipUnsupported:          f.skipUnsupported,
		Strict:                   Strict,
		SynthesizeIndex:          f.synthIndex,
		AudioPresentationShift:   f.audioShift,
		SourceAccess:             f.sourceAccess,
	}
	if f.prefix != "" {
		prefix := f.prefix
		o.RewriteURL = func(name string) string { return prefix + name }
	}
	return o
}

// resolveKeepLangs turns --keep-lang codes into a KeepTracks ID list: every
// video track (HLS needs video) plus every audio/subtitle track whose language
// matches. It is CLI sugar over KeepTracks - a library caller that already has
// the track metadata builds the ID list itself. When a language maps to several
// tracks (e.g. VFF + VFQ, both "fre") all are kept; use --keep-tracks for exact
// control.
func resolveKeepLangs(src string, langs []string) []uint64 {
	c, _ := loadContainer(src, false)
	ids := keepLangIDs(c, langs)
	audio := func(id uint64) bool {
		for i := range c.Tracks {
			if c.Tracks[i].ID == id && c.Tracks[i].Type == mkv.AudioTrack {
				return true
			}
		}
		return false
	}
	if slices.ContainsFunc(c.Tracks, func(t matroska.Track) bool { return t.Type == mkv.AudioTrack }) && !slices.ContainsFunc(ids, audio) {
		fmt.Fprintf(os.Stderr, "--keep-lang %s: no audio track in that language, the video alone is kept\n", strings.Join(langs, ","))
	}
	return ids
}

// keepLangIDs is keeplang.IDs: the language match the wasm's keepLangs shares.
func keepLangIDs(c *matroska.Container, langs []string) []uint64 { return keeplang.IDs(c, langs) }

// CmdToHLS remuxes an MKV/WebM file to a fragmented-MP4 HLS presentation
// (init.mp4 + segments + playlist.m3u8) in an output directory.
func CmdToHLS(args []string) {
	f := parseHLSFlags(args)
	outDir, rest := f.outDir, f.rest
	if len(rest) < 1 || outDir == "" {
		FatalUsage("usage: " + CmdUsage["to-hls"])
	}
	f.randomCENCIV()
	src := rest[0]

	opts := f.options(src)
	opts.Progress = NewProgressBar()
	opts.OnDrop = dropLineOf(src)
	opts.OnTruncated = func(t mp4.Truncation) {
		ClearProgress()
		fmt.Fprintln(os.Stderr, cutShortWarning(src, t, "the HLS holds what arrived"))
		noteDamage()
	}
	err := mp4.RemuxToHLS(cliCtx, src, outDir, opts)
	ClearProgress()
	if err != nil {
		FatalErr(FlagWords(err))
	}
	tellResynced(src)
	fmt.Printf("HLS written → %s (play master.m3u8; init.mp4 + segments + subtitle renditions)\n", outDir)
}

// CmdHLSSegment serves one resource of an on-demand HLS plan: the master or
// media playlist, the init segment, the n-th media segment (built by reading
// only that segment's window, seeked through the Cues), or any resource name
// a player requests (seg00042.m4s, sub1.m3u8, sub1.vtt) - so a server answers
// HLS requests with no pre-generated files. The source may be a local path or
// an http(s) URL.
func CmdHLSSegment(args []string) {
	f := parseHLSFlags(args)
	outPath, rest := f.outDir, f.rest
	if len(rest) < 2 {
		FatalUsage("usage: " + CmdUsage["hls-segment"])
	}
	f.needCENCIV()
	src, what := rest[0], rest[1]

	opts := f.options(src)
	opts.OnDrop = dropLineOf(src)
	plan, err := mp4.PlanHLS(cliCtx, src, opts)
	if err != nil {
		FatalErr(err)
	}

	var data []byte
	switch what {
	case "master":
		data = plan.MasterPlaylist()
	case "playlist":
		data = plan.MediaPlaylist()
	case "init":
		data = plan.InitSegment()
	default:
		if n, aerr := strconv.Atoi(what); aerr == nil {
			if n < 1 || n > plan.NumSegments() {
				Fatal(fmt.Sprintf("segment %d out of range (1..%d)", n, plan.NumSegments()))
			}
			var serr error
			data, serr = plan.Segment(cliCtx, n-1)
			if serr != nil {
				Fatal(serr.Error())
			}
			break
		}
		// Any resource name a player would request: seg00042.m4s, sub1.m3u8,
		// sub1.vtt, master.m3u8, … - the declarative entry point.
		var rerr error
		data, _, rerr = plan.Resource(cliCtx, what)
		if rerr != nil {
			Fatal(rerr.Error())
		}
	}

	if outPath == "" || outPath == "-" {
		if _, err := os.Stdout.Write(data); err != nil {
			FatalErr(err)
		}
		tellPlanDamage(src, what, plan)
		return
	}
	guardOutput(outPath, src)
	if err := os.WriteFile(outPath, data, 0o644); err != nil {
		FatalErr(err)
	}
	fmt.Fprintf(os.Stderr, "%s → %s (%d bytes, %d segments total)\n", what, outPath, len(data), plan.NumSegments())
	tellPlanDamage(src, what, plan)
}

// tellPlanDamage warns that the resource was built over damaged regions of its source, passed over with the media
// they held: it counts for --exit-damaged, as a to-hls of the same source does.
func tellPlanDamage(src, what string, plan *mp4.HLSPlan) {
	n := plan.Stats().DamageSkips
	if n == 0 {
		return
	}
	fmt.Fprintf(os.Stderr, "warning: %s of %s was built over %d damaged region(s) of the source, passed over with the media they held; `mkvgo salvage --dry-run` maps the damage, `mkvgo reindex --resync` rewrites the source without it\n", what, src, n)
	noteDamage()
}

// CmdToABR packages several pre-encoded quality variants of the same content
// into one multi-variant HLS presentation (no transcoding): the first source
// is the reference (audio + subtitles), the others contribute their video.
func CmdToABR(args []string) {
	f := parseHLSFlags(args)
	if len(f.rest) < 2 || f.outDir == "" {
		FatalUsage("usage: " + CmdUsage["to-abr"])
	}
	f.randomCENCIV()
	opts := f.options(f.rest[0])
	opts.Progress = NewProgressBar()
	opts.OnDrop = dropLineOf(f.rest...)
	err := mp4.RemuxToABR(cliCtx, f.rest, f.outDir, opts)
	ClearProgress()
	if err != nil {
		FatalErr(err)
	}
	fmt.Printf("ABR presentation written → %s (play master.m3u8; %d variants)\n", f.outDir, len(f.rest))
}

// CmdABRSegment serves one resource of a multi-variant ABR presentation on
// demand (the on-demand counterpart of to-abr): nothing is pre-generated, each
// resource is built when asked. The first positional is the resource name
// ("master.m3u8" or "v{k}/<name>"), the rest are the quality variants best
// first.
func CmdABRSegment(args []string) {
	f := parseHLSFlags(args)
	outPath, rest := f.outDir, f.rest
	if len(rest) < 3 { // resource + at least two variants
		FatalUsage("usage: " + CmdUsage["abr-segment"])
	}
	f.needCENCIV()
	what, sources := rest[0], rest[1:]

	opts := f.options(sources[0])
	opts.OnDrop = dropLineOf(sources...)
	plan, err := mp4.PlanABR(cliCtx, sources, opts)
	if err != nil {
		FatalErr(err)
	}
	data, _, rerr := plan.Resource(cliCtx, what)
	if rerr != nil {
		Fatal(rerr.Error())
	}

	if outPath == "" || outPath == "-" {
		if _, err := os.Stdout.Write(data); err != nil {
			FatalErr(err)
		}
		return
	}
	guardOutput(outPath, sources...)
	if err := os.WriteFile(outPath, data, 0o644); err != nil {
		FatalErr(err)
	}
	fmt.Fprintf(os.Stderr, "%s → %s (%d bytes, %d variants)\n", what, outPath, len(data), plan.NumVariants())
}
