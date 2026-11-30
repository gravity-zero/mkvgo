package subtitle

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/iotest"
)

// TestReaderToWebVTTMatchesFileToWebVTT: FileToWebVTT opened the file itself, so a caller reading through its own
// filesystem (a remote source) could not use it; ReaderToWebVTT converts a reader the caller opened, byte for
// byte the same, the extension saying the format.
func TestReaderToWebVTTMatchesFileToWebVTT(t *testing.T) {
	const ass = "[Events]\nFormat: Layer, Start, End, Style, Name, MarginL, MarginR, MarginV, Effect, Text\nDialogue: 0,0:00:01.00,0:00:02.00,Default,,0,0,0,,{\\i1}Hi{\\i0}\n"
	for name, content := range map[string]string{
		"a.srt": "1\n00:00:01,000 --> 00:00:02,000\nHello\n\n",
		"b.SRT": "1\n00:00:01,000 --> 00:00:02,000\nHello\n\n",
		"c":     "1\n00:00:01,000 --> 00:00:02,000\nHello\n\n",
		"d.ass": ass,
		"e.ssa": ass,
		"f.vtt": "WEBVTT\n\n00:00:01.000 --> 00:00:02.000\nPassthrough\n",
	} {
		path := filepath.Join(t.TempDir(), name)
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		var fromFile, fromReader strings.Builder
		if err := FileToWebVTT(path, &fromFile); err != nil {
			t.Fatalf("%s: FileToWebVTT: %v", name, err)
		}
		if err := ReaderToWebVTT(strings.NewReader(content), filepath.Ext(name), &fromReader); err != nil {
			t.Fatalf("%s: ReaderToWebVTT: %v", name, err)
		}
		if fromFile.String() != fromReader.String() || !strings.HasPrefix(fromReader.String(), "WEBVTT") {
			t.Errorf("%s: FileToWebVTT %q, ReaderToWebVTT %q; want the same WebVTT", name, fromFile.String(), fromReader.String())
		}
	}
}

// TestReaderToWebVTTRefusesInputWithNoCue: a reader keeps the refusal a file has, content that yields no cue is
// ErrNoCues with its size, a blank one an empty WebVTT, whatever the reads cut the bytes into.
func TestReaderToWebVTTRefusesInputWithNoCue(t *testing.T) {
	var b strings.Builder
	for _, ext := range []string{".srt", ".ass"} {
		err := ReaderToWebVTT(iotest.OneByteReader(strings.NewReader("not a subtitle\x00\x01")), ext, &b)
		if !errors.Is(err, ErrNoCues) || !strings.Contains(err.Error(), "16 bytes of content") || b.Len() != 0 {
			t.Errorf("%s: want ErrNoCues over 16 bytes and no output, got %v, output %q", ext, err, b.String())
		}
	}
	// No-break spaces and a line separator are blank as a space is, even with a read ending inside one.
	for _, blank := range []string{"", "  \n\n", "   \n"} {
		b.Reset()
		if err := ReaderToWebVTT(iotest.OneByteReader(strings.NewReader(blank)), ".srt", &b); err != nil || !strings.HasPrefix(b.String(), "WEBVTT") {
			t.Errorf("blank %q: want an empty WebVTT, got %v %q", blank, err, b.String())
		}
	}
	// A rune the input stops inside is content, as an undecodable byte is.
	if err := ReaderToWebVTT(strings.NewReader(" \xc2"), ".srt", &b); !errors.Is(err, ErrNoCues) {
		t.Errorf("a cut rune: want ErrNoCues, got %v", err)
	}
	if err := ReaderToWebVTT(strings.NewReader("x"), ".txt", &b); err == nil || !strings.Contains(err.Error(), `unsupported subtitle file extension ".txt"`) {
		t.Errorf("an unknown extension: got %v", err)
	}
}

// TestFileToWebVTTErrorsKeepTheirText: the file path's errors read as they did before the reader variant.
func TestFileToWebVTTErrorsKeepTheirText(t *testing.T) {
	dir := t.TempDir()
	var b strings.Builder
	junk := filepath.Join(dir, "junk.srt")
	if err := os.WriteFile(junk, []byte("not a subtitle"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := FileToWebVTT(junk, &b); err == nil || !strings.HasSuffix(err.Error(), "junk.srt: no subtitle cue recognized (14 bytes of content, none of it SRT text - is the file UTF-8 SRT?)") {
		t.Errorf("no cue: %v", err)
	}
	for name, prefix := range map[string]string{"none.srt": "parse SRT: open ", "none.ass": "parse ASS: open ", "none.vtt": "open "} {
		if err := FileToWebVTT(filepath.Join(dir, name), &b); err == nil || !strings.HasPrefix(err.Error(), prefix) {
			t.Errorf("%s: want an error starting %q, got %v", name, prefix, err)
		}
	}
	if err := FileToWebVTT(filepath.Join(dir, "none.txt"), &b); err == nil || !strings.HasPrefix(err.Error(), "unsupported subtitle file extension") {
		t.Errorf("an unknown extension is refused before the file is opened: %v", err)
	}
}
