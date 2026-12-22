package commands

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/gravity-zero/mkvgo"
	"github.com/gravity-zero/mkvgo/internal/lang"
	"github.com/gravity-zero/mkvgo/internal/outfile"
	"github.com/gravity-zero/mkvgo/internal/outguard"
	"github.com/gravity-zero/mkvgo/matroska"
	"github.com/gravity-zero/mkvgo/mp4"
)

type EditPatch struct {
	Title    *string            `json:"title"`
	Tracks   []TrackPatch       `json:"tracks"`
	Chapters []matroska.Chapter `json:"chapters"`
	Tags     []matroska.Tag     `json:"tags"`
	// Remove lists the tracks to leave out, Order the tracks to put first, in that order (the others follow as the
	// file has them): both by the file's track IDs.
	Remove []uint64 `json:"remove"`
	Order  []uint64 `json:"order"`
	// AddTracks are tracks of other files, appended after the file's own.
	AddTracks   []AddTrackPatch  `json:"add_tracks"`
	Attachments *AttachmentPatch `json:"attachments"`
}

// AddTrackPatch names a track to add: a file and, when it holds several tracks, the track's ID.
type AddTrackPatch struct {
	File      string `json:"file"`
	Track     uint64 `json:"track"`
	Language  string `json:"language"`
	Name      string `json:"name"`
	IsDefault *bool  `json:"is_default"`
	IsForced  *bool  `json:"is_forced"`
	// FrameRate times a raw video file that states no frame rate.
	FrameRate float64 `json:"frame_rate"`
}

// AttachmentPatch adds files as attachments and removes attachments by ID.
type AttachmentPatch struct {
	Add    []string `json:"add"`
	Remove []uint64 `json:"remove"`
}

// structural reports whether the patch changes which tracks or attachments the file holds: that takes a mux, where
// a patch of the metadata alone is an edit.
func (p EditPatch) structural() bool {
	return len(p.Remove) > 0 || len(p.Order) > 0 || len(p.AddTracks) > 0 || p.Attachments != nil
}

// structuralKeys names the keys of the patch that change what the file holds, as the JSON spells them.
func (p EditPatch) structuralKeys() []string {
	var keys []string
	for key, set := range map[string]bool{"remove": len(p.Remove) > 0, "order": len(p.Order) > 0, "add_tracks": len(p.AddTracks) > 0, "attachments": p.Attachments != nil} {
		if set {
			keys = append(keys, strconv.Quote(key))
		}
	}
	slices.Sort(keys)
	return keys
}

type TrackPatch struct {
	ID       uint64  `json:"id"`
	Language *string `json:"language"`
	// LanguageBCP47 is the full BCP-47 tag (e.g. "pt-BR") next to the 3-letter Language.
	LanguageBCP47 *string `json:"language_bcp47"`
	Name          *string `json:"name"`
	IsDefault     *bool   `json:"is_default"`
	IsForced      *bool   `json:"is_forced"`
}

// applyPatch sets on c what the patch gives; toMP4 says the file written is an MP4, which spells a language its way.
func applyPatch(c *matroska.Container, patch EditPatch, toMP4 bool) {
	if patch.Title != nil {
		c.Info.Title = *patch.Title
	}
	for _, tp := range patch.Tracks {
		found := false
		for i := range c.Tracks {
			if c.Tracks[i].ID == tp.ID {
				found = true
				tp.apply(&c.Tracks[i], toMP4)
			}
		}
		if !found {
			Fatal(fmt.Sprintf("track %d not found (the file has %d tracks)", tp.ID, len(c.Tracks)))
		}
	}
	if patch.Chapters != nil {
		c.Chapters = patch.Chapters
		c.ChaptersEdition.Ordered = false // the new list says where chapters start, not what to play
	}
	if patch.Tags != nil {
		c.Tags = patch.Tags
	}
}

// apply sets on t what the patch gives; a language going into an MP4 takes the code an MP4 holds (edit-track's).
func (tp TrackPatch) apply(t *matroska.Track, toMP4 bool) {
	if tp.Language != nil && toMP4 {
		t.Language, t.LanguageBCP47 = mp4.LanguageFields(*tp.Language)
	} else if tp.Language != nil {
		t.Language, t.LanguageBCP47 = lang.Set(t.Language, t.LanguageBCP47, *tp.Language)
	}
	if tp.LanguageBCP47 != nil {
		t.LanguageBCP47 = *tp.LanguageBCP47
	}
	if tp.Name != nil {
		t.Name = *tp.Name
	}
	if tp.IsDefault != nil {
		t.IsDefault = *tp.IsDefault
	}
	if tp.IsForced != nil {
		t.IsForced = *tp.IsForced
	}
}

// muxPatch writes source to outPath with the patch applied in one write: the tracks chosen, ordered and added, the
// attachments changed, then the metadata edited. It is a mux of the file, where a patch of the metadata is an edit.
func muxPatch(source, outPath string, patch EditPatch, mf muxFlags) error {
	toMP4 := mkvgo.WritesMP4(outPath)
	opts, err := mkvgo.MuxOptionsFrom(cliCtx, source)
	if err != nil {
		return err
	}
	opts.OutputPath = outPath
	opts.Tracks = patchedTracks(opts.Tracks, patch)
	patched := make(map[int]TrackPatch, len(patch.Tracks)) // place in the output -> the patch of that track
	for _, tp := range patch.Tracks {
		at := slices.IndexFunc(opts.Tracks, func(in matroska.TrackInput) bool { return in.SourcePath == source && in.TrackID == tp.ID })
		if at < 0 {
			Fatal(fmt.Sprintf("track %d is not among the tracks the output keeps", tp.ID))
		}
		patched[at] = tp
	}
	inputs := []string{source}
	for _, add := range patch.AddTracks {
		if add.File == "" {
			FatalUsage("an added track needs its \"file\"")
		}
		in := matroska.TrackInput{SourcePath: add.File, TrackID: add.Track, Language: add.Language, Name: add.Name, IsForced: add.IsForced, FrameRate: add.FrameRate}
		in.IsDefault = add.IsDefault != nil && *add.IsDefault
		opts.Tracks = append(opts.Tracks, in)
		inputs = append(inputs, add.File)
	}
	if ap := patch.Attachments; ap != nil {
		for _, id := range ap.Remove {
			at := slices.IndexFunc(opts.Attachments, func(a matroska.Attachment) bool { return a.ID == id })
			if at < 0 {
				Fatal(fmt.Sprintf("attachment %d not found (the file has %d attachments)", id, len(opts.Attachments)))
			}
			opts.Attachments = slices.Delete(slices.Clone(opts.Attachments), at, at+1)
		}
		for _, path := range ap.Add {
			att, err := matroska.AttachmentFromFile(cliCtx, path)
			if err != nil {
				return err
			}
			opts.Attachments = append(opts.Attachments, att)
			inputs = append(inputs, path)
		}
	}
	if patch.Title != nil {
		opts.Title = *patch.Title
	}
	if patch.Chapters != nil {
		opts.Chapters = patch.Chapters
	}
	if patch.Tags != nil {
		opts.Tags = patch.Tags
	}
	if len(patched) > 0 {
		opts.Edit = func(c *matroska.Container) {
			for at, tp := range patched {
				if at < len(c.Tracks) {
					tp.apply(&c.Tracks[at], toMP4)
				}
			}
		}
	}
	guardDistinct(outPath, inputs...)
	return mkvgo.Mux(cliCtx, opts, mf.options(inputPaths(opts.Tracks)...))
}

// patchedTracks is the file's tracks less the removed ones, the ordered ones first.
func patchedTracks(tracks []matroska.TrackInput, patch EditPatch) []matroska.TrackInput {
	has := func(id uint64) bool {
		return slices.ContainsFunc(tracks, func(in matroska.TrackInput) bool { return in.TrackID == id })
	}
	for _, id := range slices.Concat(patch.Remove, patch.Order) {
		if !has(id) {
			Fatal(fmt.Sprintf("track %d not found (the file has %d tracks)", id, len(tracks)))
		}
	}
	for _, id := range patch.Order {
		if slices.Contains(patch.Remove, id) {
			FatalUsage(fmt.Sprintf("track %d is both removed and ordered", id))
		}
	}
	var out []matroska.TrackInput
	for _, id := range patch.Order {
		at := slices.IndexFunc(tracks, func(in matroska.TrackInput) bool { return in.TrackID == id })
		if slices.ContainsFunc(out, func(in matroska.TrackInput) bool { return in.TrackID == id }) {
			FatalUsage(fmt.Sprintf("track %d is ordered twice", id))
		}
		out = append(out, tracks[at])
	}
	for _, in := range tracks {
		if !slices.Contains(patch.Remove, in.TrackID) && !slices.Contains(patch.Order, in.TrackID) {
			out = append(out, in)
		}
	}
	if len(out) == 0 && len(patch.AddTracks) == 0 {
		FatalUsage("the patch removes every track and adds none")
	}
	return out
}

// decodePatch parses an edit patch, refusing a field it does not know rather than ignoring it.
func decodePatch(raw []byte) EditPatch {
	var patch EditPatch
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&patch); err != nil {
		FatalUsage(fmt.Sprintf("invalid JSON: %v", err))
	}
	if _, err := dec.Token(); err != io.EOF {
		FatalUsage("invalid JSON: text follows the patch object")
	}
	return patch
}

// mp4Options is the CLI's mp4.Options: a progress bar, every track left out reported on stderr, --strict.
func mp4Options(srcs ...string) mp4.Options {
	return mp4.Options{Progress: NewProgressBar(), OnDrop: dropLineOf(srcs...), Strict: Strict}
}

// guardOutput refuses an output that exists (unless -f) or that is one of the inputs, which -f never allows.
func guardOutput(outPath string, inputs ...string) {
	guardDistinct(outPath, inputs...)
	GuardOverwrite(outPath)
}

// guardDistinct refuses an output that is one of the inputs, or whose temporary file is: writing it would destroy
// what is being read. Every file the command reads counts, one the write itself no longer names among them (the
// file an edit replaces every track of).
func guardDistinct(outPath string, inputs ...string) {
	if err := outguard.Distinct(os.Stat, outPath, inputs...); err != nil {
		Fatal(err.Error())
	}
	if err := outfile.TempIsInput(nil, outPath, inputs); err != nil {
		Fatal(err.Error())
	}
}

// editMetadata rewrites source to outPath with edit applied, through the engine of the source's container.
func editMetadata(source, outPath string, edit func(*matroska.Container)) error {
	guardDistinct(outPath, source)
	if isMP4Content(source) {
		guardMP4Output(outPath)
		return mp4.EditMetadata(cliCtx, source, outPath, edit, mp4Options(source))
	}
	return matroska.EditMetadata(cliCtx, source, outPath, edit, writeOptions())
}

// guardMP4Output refuses a Matroska name for the MP4 an MP4 source's edit writes.
func guardMP4Output(outPath string) {
	switch strings.ToLower(filepath.Ext(outPath)) {
	case ".mkv", ".mka", ".mks", ".webm":
		Fatal(fmt.Sprintf("%s: the source is an MP4, so the output is an MP4 too - name it .mp4 (or convert with from-mp4 first)", outPath))
	}
}

func CmdEdit(args []string) {
	if len(args) < 4 {
		FatalUsage(`usage: mkvgo edit <file.mkv|.mp4> -o <out> '<json>'
       mkvgo edit <file.mkv|.mp4> -o <out> -    (read from stdin)

JSON schema:
{
  "title": "New Title",
  "tracks": [{"id": 2, "language": "fre", "language_bcp47": "fr-CA", "name": "French", "is_default": true, "is_forced": false}],
  "chapters": [{"id": 1, "title": "Intro", "start_ms": 0, "end_ms": 5000}],
  "tags": [{"target_type": "MOVIE", "simple_tags": [{"name": "TITLE", "value": "X"}]}],
  "remove": [3],
  "order": [2, 1],
  "add_tracks": [{"file": "dub.mp4", "track": 2, "language": "ara", "name": "Arabic", "is_default": false}, {"file": "subs.ass"}],
  "attachments": {"add": ["cover.jpg"], "remove": [1]}
}
The track IDs are the file's own ("tracks"); a patch that removes, orders or adds is written as a mux of the file.`)
	}
	var outPath, jsonStr string

	var mf muxFlags
	fl := newFlags("edit")
	fl.String(&outPath, "-o")
	mf.bind(fl)
	source, ops := fl.ParseSource(args, CmdUsage["edit"])
	if len(ops) > 0 {
		jsonStr = ops[len(ops)-1]
	}
	if outPath == "" {
		FatalUsage("missing -o <out.mkv>")
	}

	var raw []byte
	if jsonStr == "-" {
		var err error
		raw, err = io.ReadAll(os.Stdin)
		if err != nil {
			FatalErr(err)
		}
	} else {
		raw = []byte(jsonStr)
	}

	patch := decodePatch(raw)
	GuardOverwrite(outPath)

	var err error
	if patch.structural() {
		err = muxPatch(source, outPath, patch, mf)
	} else {
		err = editMetadata(source, outPath, func(c *matroska.Container) {
			applyPatch(c, patch, isMP4Content(source))
		})
	}
	ClearProgress()
	if err != nil {
		FatalErr(err)
	}
	fmt.Printf("edited → %s\n", outPath)
}

func CmdEditTitle(args []string) {
	if len(args) < 4 {
		FatalUsage("usage: " + CmdUsage["edit-title"])
	}
	var outPath, title string

	fl := newFlags("edit-title")
	fl.String(&outPath, "-o")
	source, ops := fl.ParseSource(args, CmdUsage["edit-title"])
	if len(ops) > 0 {
		title = ops[len(ops)-1]
	}
	if outPath == "" || title == "" {
		FatalUsage("usage: " + CmdUsage["edit-title"])
	}
	GuardOverwrite(outPath)

	err := editMetadata(source, outPath, func(c *matroska.Container) {
		c.Info.Title = title
	})
	ClearProgress()
	if err != nil {
		FatalErr(err)
	}
	fmt.Printf("title set to %q → %s\n", title, outPath)
}

func CmdEditTrack(args []string) {
	if len(args) < 5 {
		FatalUsage("usage: " + CmdUsage["edit-track"])
	}
	var outPath string
	var trackID uint64
	var language, name *string
	var setDefault, setForced *bool

	fl := newFlags("edit-track")
	fl.String(&outPath, "-o")
	fl.Func(func(v string) {
		id, err := strconv.ParseUint(v, 10, 64)
		if err != nil {
			FatalUsage(fmt.Sprintf("invalid track ID %q", v))
		}
		trackID = id
	}, "-t")
	fl.Func(func(v string) { language = &v }, "-lang")
	fl.Func(func(v string) { name = &v }, "-name")
	var isDefault, noDefault, isForced, noForced bool
	fl.Do(func() { isDefault = true; setDefault = &isDefault }, "-default")
	fl.Do(func() { noDefault = false; setDefault = &noDefault }, "-no-default")
	fl.Do(func() { isForced = true; setForced = &isForced }, "-forced")
	fl.Do(func() { noForced = false; setForced = &noForced }, "-no-forced")
	source, _ := fl.ParseSource(args, CmdUsage["edit-track"])
	if outPath == "" || trackID == 0 {
		FatalUsage("usage: " + CmdUsage["edit-track"])
	}
	GuardOverwrite(outPath)

	err := editMetadata(source, outPath, func(c *matroska.Container) {
		for i := range c.Tracks {
			if c.Tracks[i].ID != trackID {
				continue
			}
			if language != nil && isMP4Content(source) {
				c.Tracks[i].Language, c.Tracks[i].LanguageBCP47 = mp4.LanguageFields(*language)
			} else if language != nil {
				c.Tracks[i].Language, c.Tracks[i].LanguageBCP47 = lang.Set(c.Tracks[i].Language, c.Tracks[i].LanguageBCP47, *language)
			}
			if name != nil {
				c.Tracks[i].Name = *name
			}
			if setDefault != nil {
				c.Tracks[i].IsDefault = *setDefault
			}
			if setForced != nil {
				c.Tracks[i].IsForced = *setForced
			}
			return
		}
		Fatal(fmt.Sprintf("track %d not found", trackID))
	})
	ClearProgress()
	if err != nil {
		FatalErr(err)
	}
	fmt.Printf("edited track %d → %s\n", trackID, outPath)
}

func CmdEditInPlace(args []string) {
	if len(args) < 2 {
		FatalUsage(`usage: mkvgo edit-inplace <file.mkv|.mp4> '<json>'
       mkvgo edit-inplace <file.mkv|.mp4> -    (read from stdin)

Edits metadata in-place without rewriting the file. Instant on large files.
MKV: metadata the head cannot hold moves to the end of the Segment (Tags first).
MP4: appends a new moov and retires the old one (crash-ordered).`)
	}
	source := args[0]
	jsonStr := args[1]

	var raw []byte
	if jsonStr == "-" {
		var err error
		raw, err = io.ReadAll(os.Stdin)
		if err != nil {
			FatalErr(err)
		}
	} else {
		raw = []byte(jsonStr)
	}

	patch := decodePatch(raw)
	if keys := patch.structuralKeys(); len(keys) > 0 {
		FatalUsage(fmt.Sprintf("edit-inplace edits the metadata alone: %s changes what the file holds, which a rewrite does (mkvgo edit %s -o <out> '<json>')", strings.Join(keys, ", "), source))
	}

	edit := func(c *matroska.Container) { applyPatch(c, patch, isMP4Content(source)) }
	var err error
	if isMP4Content(source) {
		err = mp4.EditInPlace(cliCtx, source, edit)
	} else {
		err = matroska.EditInPlace(cliCtx, source, edit)
	}
	if errors.Is(err, matroska.ErrNoRoomInPlace) {
		Fatal(fmt.Sprintf("%v: mkvgo edit %s -o <out> '<json>' writes the edited file in full", err, source))
	}
	if err != nil {
		FatalErr(err)
	}
	fmt.Printf("edited in-place → %s\n", source)
}
