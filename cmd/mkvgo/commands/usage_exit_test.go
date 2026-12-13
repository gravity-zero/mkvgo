package commands

import (
	"path/filepath"
	"strings"
	"testing"
)

// A command line that cannot be right whatever the file holds is bad usage, exit 2: these exited 1, as a file
// that failed does.
func TestBadCommandLinesExitTwo(t *testing.T) {
	data := filepath.Join("..", "..", "..", "internal", "testdata")
	src := filepath.Join(data, "gop2s_aac.mkv")
	const k = "00112233445566778899aabbccddeeff"
	cenc := []string{"--cenc-key", k, "--cenc-kid", k, "--cenc-key-uri", "u"}
	hls := func(extra ...string) func() {
		return func() { CmdToHLS(append([]string{src, "-o", filepath.Join(t.TempDir(), "o")}, extra...)) }
	}
	with := func(a []string, more ...string) []string { return append(append([]string{}, a...), more...) }
	cases := map[string]func(){
		"retime --shift 2=0.5":            func() { CmdRetime([]string{src, "--shift", "2=0.5"}) },
		"retime --shift 2":                func() { CmdRetime([]string{src, "--shift", "2"}) },
		"retime --shift x=5":              func() { CmdRetime([]string{src, "--shift", "x=5"}) },
		"retime an MP4 --in-place":        func() { CmdRetime([]string{filepath.Join(data, "aac_ulaw.mov"), "--shift", "1=100", "--in-place"}) },
		"--cenc-scheme foo":               hls(with(cenc, "--cenc-scheme", "foo")...),
		"--cenc-* without a scheme":       hls(cenc...),
		"cbcs with an 8-byte IV":          hls(with(cenc, "--cenc-scheme", "cbcs", "--cenc-iv", "0011223344556677")...),
		"cenc with a 2-byte IV":           hls(with(cenc, "--cenc-scheme", "cenc", "--cenc-iv", "0011")...),
		"cenc with a 3-byte key":          hls("--cenc-scheme", "cenc", "--cenc-key", "001122", "--cenc-kid", k, "--cenc-key-uri", "u"),
		"AES-128 with CENC":               hls(with(cenc, "--cenc-scheme", "cenc", "--aes-key", k, "--aes-key-uri", "u")...),
		"--single-file with AES-128":      hls("--single-file", "--aes-key", k, "--aes-key-uri", "u"),
		"--aes-key without --aes-key-uri": hls("--aes-key", k),
		"--aes-key-uri without a key":     hls("--aes-key-uri", "u"),
		"--aes-key of 3 bytes":            hls("--aes-key", "001122", "--aes-key-uri", "u"),
		"concat-hls with AES-128": func() {
			CmdConcatHLS([]string{src, src, "-o", filepath.Join(t.TempDir(), "o"), "--aes-key", k, "--aes-key-uri", "u"})
		},
		"concat-hls with CENC": func() {
			CmdConcatHLS(with(cenc, src, src, "-o", filepath.Join(t.TempDir(), "o"), "--cenc-scheme", "cenc"))
		},
		"concat-segment with CENC":       func() { CmdConcatSegment(with(cenc, "master.m3u8", src, src, "--cenc-scheme", "cenc")) },
		"watermark-segment --variant C":  func() { CmdWatermarkSegment([]string{src, src, "1", "--variant", "C"}) },
		"watermark-segment --pattern zz": func() { CmdWatermarkSegment([]string{src, src, "1", "--pattern", "zz"}) },
		"forensic-segment --variant C":   func() { CmdForensicSegment([]string{src, "1", "--variant", "C"}) },
	}
	t.Setenv("MKVGO_AES_KEY", "")
	t.Setenv("MKVGO_CENC_KEY", "")
	for name, run := range cases {
		if got := exitStatus(t, run); got != 2 {
			t.Errorf("%s: exit %d, want 2", name, got)
		}
	}
}

// concat-segment refuses CENC at once: it asked for --cenc-iv first, then refused the presentation it was given.
func TestConcatSegmentRefusesCENCBeforeAskingForItsIV(t *testing.T) {
	src := filepath.Join("..", "..", "..", "internal", "testdata", "gop2s_aac.mkv")
	const k = "00112233445566778899aabbccddeeff"
	fc := captureFatals(t)
	msg := fc.run(func() {
		CmdConcatSegment([]string{"master.m3u8", src, src, "--cenc-scheme", "cenc", "--cenc-key", k, "--cenc-kid", k, "--cenc-key-uri", "u"})
	})
	if strings.Contains(msg, "--cenc-iv is required") || !strings.Contains(msg, "concat") {
		t.Fatalf("concat-segment with CENC: %q, want the refusal of CENC on a concatenation", msg)
	}
}
