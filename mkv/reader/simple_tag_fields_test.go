package reader

import (
	"bytes"
	"testing"

	"github.com/gravity-zero/mkvgo/mkv"
	"github.com/gravity-zero/mkvgo/mkv/writer"
)

// TestSimpleTagLanguageAndDefaultSurviveRewrite: the BCP-47 language of a simple tag and its default flag, given as
// zero or as one, are written back by a rewrite, on a nested simple tag too.
func TestSimpleTagLanguageAndDefaultSurviveRewrite(t *testing.T) {
	nested := masterElem(mkv.IDSimpleTag, strElem(mkv.IDTagName, "SORT_WITH"), strElem(mkv.IDTagString, "n"),
		strElem(mkv.IDTagLanguageBCP47, "pt-BR"), uintElem(mkv.IDTagDefault, 1, 1))
	simple := masterElem(mkv.IDSimpleTag, strElem(mkv.IDTagName, "TITLE"), strElem(mkv.IDTagString, "v"),
		strElem(mkv.IDTagLanguage, "fre"), strElem(mkv.IDTagLanguageBCP47, "fr-CA"), uintElem(mkv.IDTagDefault, 0, 1), nested)
	var seg bytes.Buffer
	seg.Write(masterElem(mkv.IDInfo, uintElem(mkv.IDTimecodeScale, 1_000_000, 3)))
	seg.Write(masterElem(mkv.IDTags, masterElem(mkv.IDTag, masterElem(mkv.IDTargets), simple)))
	c, err := readMKV(wrapSegment(seg.Bytes()))
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := writer.WriteTags(&out, c.Tags); err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string][]byte{
		"TagLanguageBCP47 fr-CA":        append([]byte{0x44, 0x7B, 0x85}, "fr-CA"...),
		"TagDefault 0":                  {0x44, 0x84, 0x81, 0x00},
		"nested TagLanguageBCP47 pt-BR": append([]byte{0x44, 0x7B, 0x85}, "pt-BR"...),
		"nested TagDefault 1":           {0x44, 0x84, 0x81, 0x01},
	} {
		if !bytes.Contains(out.Bytes(), want) {
			t.Errorf("rewritten Tags lack %s (% x):\n% x", name, want, out.Bytes())
		}
	}
}

// TestSimpleTagDefaultRead: the default flag reads as the file states it, an empty element as the schema's true, and
// nil when the file states none.
func TestSimpleTagDefaultRead(t *testing.T) {
	simple := func(extra ...[]byte) []byte {
		return masterElem(mkv.IDSimpleTag, append([][]byte{strElem(mkv.IDTagName, "TITLE"), strElem(mkv.IDTagString, "v")}, extra...)...)
	}
	var seg bytes.Buffer
	seg.Write(masterElem(mkv.IDInfo, uintElem(mkv.IDTimecodeScale, 1_000_000, 3)))
	seg.Write(masterElem(mkv.IDTags, masterElem(mkv.IDTag, masterElem(mkv.IDTargets),
		simple(), simple(uintElem(mkv.IDTagDefault, 0, 1)), simple(uintElem(mkv.IDTagDefault, 1, 1)), simple(masterElem(mkv.IDTagDefault)),
		simple(strElem(mkv.IDTagLanguageBCP47, "pt-BR")))))
	c, err := readMKV(wrapSegment(seg.Bytes()))
	if err != nil {
		t.Fatal(err)
	}
	got := c.Tags[0].SimpleTags
	if got[0].Default != nil {
		t.Errorf("no TagDefault read as %v, want nil", *got[0].Default)
	}
	for i, want := range map[int]bool{1: false, 2: true, 3: true} {
		if got[i].Default == nil || *got[i].Default != want {
			t.Errorf("simple tag %d: Default = %v, want %v", i, got[i].Default, want)
		}
	}
	if got[4].LanguageBCP47 != "pt-BR" {
		t.Errorf("LanguageBCP47 = %q, want pt-BR", got[4].LanguageBCP47)
	}
}
