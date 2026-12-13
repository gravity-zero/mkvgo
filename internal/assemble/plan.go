package assemble

import (
	"fmt"

	"github.com/gravity-zero/mkvgo/internal/shown"
	"github.com/gravity-zero/mkvgo/mkv"
)

// SourceAttachments are the attachments of the first source of inputs, in their order, that holds any: what a mux
// given no Attachments (nil, where an empty list says none) keeps.
func SourceAttachments(inputs []mkv.TrackInput, opened map[string]*Opened) []mkv.Attachment {
	for _, in := range inputs {
		if src := opened[in.SourcePath]; src != nil && len(src.Attachments) > 0 {
			return src.Attachments
		}
	}
	return nil
}

// Inputs are the files a mux of inputs reads: each source, and the files it is read from beside it.
func Inputs(inputs []mkv.TrackInput, opened map[string]*Opened) []string {
	var out []string
	for _, in := range inputs {
		out = append(out, in.SourcePath)
		if src := opened[in.SourcePath]; src != nil {
			out = append(out, src.Reads...)
		}
	}
	return out
}

// TakenTwice refuses track id of the source at path, named by a mux as output tracks first and second.
func TakenTwice(id uint64, path string, first, second uint64) error {
	return fmt.Errorf("track %d of %s is taken twice, as tracks %d and %d of the output: take it once", id, shown.Path(path), first, second)
}

// Undetermined states "und" for a track that states no language: with no Language element, Matroska reads the
// track as English.
func Undetermined(t *mkv.Track) {
	if t.Language == "" && t.LanguageBCP47 == "" {
		t.Language = "und"
	}
}

// TrackInputs are the inputs that mux every one of tracks again from the source at path, in their order, with its
// language, name and default flag.
func TrackInputs(path string, tracks []mkv.Track) []mkv.TrackInput {
	var out []mkv.TrackInput
	for _, t := range tracks {
		out = append(out, mkv.TrackInput{
			SourcePath: path, TrackID: t.ID, Language: t.Language, Name: t.Name, IsDefault: t.IsDefault,
		})
	}
	return out
}
