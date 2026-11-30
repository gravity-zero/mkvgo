package subtitle

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// TestParseASSReaderMatchesParseASS: ParseASS opened the file itself, so a caller reading through its own filesystem
// (a remote source) could not use it; ParseASSReader parses a reader the caller opened, entry for entry the same.
func TestParseASSReaderMatchesParseASS(t *testing.T) {
	const ass = `[Script Info]
Title: Test Subtitle
ScriptType: v4.00+
WrapStyle: 0
ScaledBorderAndShadow: yes

[V4+ Styles]
Format: Name, Fontname, Fontsize, PrimaryColour, SecondaryColour, OutlineColour, BackColour, Bold, Italic, Underline, StrikeOut, ScaleX, ScaleY, Spacing, Angle, BorderStyle, Outline, Shadow, Alignment, MarginL, MarginR, MarginV, Encoding
Style: Default,Arial,20,&H00FFFFFF,&H000000FF,&H00000000,&H80000000,0,0,0,0,100,100,0,0,1,2,0,2,10,10,10,1

[Events]
Format: Layer, Start, End, Style, Name, MarginL, MarginR, MarginV, Effect, Text
Dialogue: 0,0:00:01.00,0:00:02.50,Default,,0,0,0,,Hello\Nworld
Dialogue: 0,0:00:03.00,0:00:04.00,Default,,0,0,0,,Bye
`

	path := filepath.Join(t.TempDir(), "a.ass")
	if err := os.WriteFile(path, []byte(ass), 0o644); err != nil {
		t.Fatal(err)
	}

	fromFile, err := ParseASS(path)
	if err != nil {
		t.Fatal(err)
	}

	fromReader, err := ParseASSReader(strings.NewReader(ass))
	if err != nil {
		t.Fatal(err)
	}

	if !reflect.DeepEqual(fromFile, fromReader) {
		t.Errorf("ParseASS %+v, ParseASSReader %+v; want identical results", fromFile, fromReader)
	}
}
