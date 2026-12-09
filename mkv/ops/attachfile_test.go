package ops

import (
	"bytes"
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gravity-zero/mkvgo/mkv"
	"github.com/gravity-zero/mkvgo/mkv/reader"
)

// TestAttachmentFromFileDescribesTheFile: name, sniffed MIME type and size, the payload left on disk.
func TestAttachmentFromFileDescribesTheFile(t *testing.T) {
	dir := t.TempDir()
	cases := []struct {
		name, mime string
		data       []byte
	}{
		{"cover.png", "image/png", append([]byte("\x89PNG\r\n\x1a\n"), bytes.Repeat([]byte{7}, 100)...)},
		{"cover.jpg", "image/jpeg", []byte{0xFF, 0xD8, 0xFF, 0xE0, 0x00, 0x10, 'J', 'F', 'I', 'F'}},
		{"font.bin", "font/ttf", []byte{0x00, 0x01, 0x00, 0x00, 0x00, 0x0A}},
		{"notes.txt", "text/plain", []byte("plain notes")},
		{"blob.dat", "application/octet-stream", []byte("unknown bytes")},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(dir, tc.name)
			mustNil(t, os.WriteFile(path, tc.data, 0o644))
			a, err := AttachmentFromFile(context.Background(), path)
			mustNil(t, err)
			want := mkv.Attachment{Name: tc.name, MIMEType: tc.mime, Size: int64(len(tc.data)), DataPath: path}
			if a.ID != 0 || a.Name != want.Name || a.MIMEType != want.MIMEType || a.Size != want.Size || a.DataPath != want.DataPath || a.DataOffset != 0 || a.Data != nil {
				t.Fatalf("got %+v, want %+v", a, want)
			}
		})
	}
}

// TestAttachmentFromFileRefusals: an empty file, a missing one, a directory and a cancelled context give an error.
func TestAttachmentFromFileRefusals(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	empty := filepath.Join(dir, "empty.ttf")
	mustNil(t, os.WriteFile(empty, nil, 0o644))
	if _, err := AttachmentFromFile(ctx, empty); err == nil || !strings.Contains(err.Error(), "is empty") {
		t.Fatalf("empty file: err = %v", err)
	}
	if _, err := AttachmentFromFile(ctx, filepath.Join(dir, "missing.ttf")); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("missing file: err = %v, want fs.ErrNotExist", err)
	}
	if _, err := AttachmentFromFile(ctx, dir); err == nil || !strings.Contains(err.Error(), "directory") {
		t.Fatalf("directory: err = %v", err)
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	path := filepath.Join(dir, "a.txt")
	mustNil(t, os.WriteFile(path, []byte("x"), 0o644))
	if _, err := AttachmentFromFile(cancelled, path); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled: err = %v", err)
	}
}

// bigPayload is an attachment payload past any sniffing buffer.
func bigPayload() []byte {
	return append([]byte{0x00, 0x01, 0x00, 0x00}, bytes.Repeat([]byte("glyph-"), 50_000)...)
}

// TestAddAttachmentFromFileReadsBackTheBytes: an attachment whose payload is on disk is written whole.
func TestAddAttachmentFromFileReadsBackTheBytes(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	payload := bigPayload()
	font := filepath.Join(dir, "font.ttf")
	mustNil(t, os.WriteFile(font, payload, 0o644))
	a, err := AttachmentFromFile(ctx, font)
	mustNil(t, err)

	out := filepath.Join(dir, "out.mkv")
	mustNil(t, AddAttachment(ctx, buildTestMKV(t, dir), out, a))
	got := attachmentBytes(t, out)
	if len(got) != 1 || !bytes.Equal(got[0], payload) {
		t.Fatalf("read back %d attachment(s), payload equal: %v", len(got), len(got) == 1 && bytes.Equal(got[0], payload))
	}
	c, err := reader.Open(ctx, out)
	mustNil(t, err)
	if c.Attachments[0].Name != "font.ttf" || c.Attachments[0].MIMEType != "font/ttf" || c.Attachments[0].ID == 0 {
		t.Fatalf("attachment = %+v", c.Attachments[0])
	}
}

// TestAddAttachmentRefusesWritingOverTheAttachment: the output cannot be the file the payload is read from.
func TestAddAttachmentRefusesWritingOverTheAttachment(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	payload := bigPayload()
	font := filepath.Join(dir, "font.ttf")
	mustNil(t, os.WriteFile(font, payload, 0o644))
	a, err := AttachmentFromFile(ctx, font)
	mustNil(t, err)
	if err := AddAttachment(ctx, buildTestMKV(t, dir), font, a); err == nil {
		t.Fatal("the output was allowed to be the attachment file")
	}
	if b, _ := os.ReadFile(font); !bytes.Equal(b, payload) {
		t.Fatal("the attachment file changed")
	}
}

// TestAddAttachmentRefusesNoPayload: an attachment with neither bytes nor a file is refused.
func TestAddAttachmentRefusesNoPayload(t *testing.T) {
	dir := t.TempDir()
	err := AddAttachment(context.Background(), buildTestMKV(t, dir), filepath.Join(dir, "out.mkv"), mkv.Attachment{Name: "x"})
	if err == nil || !strings.Contains(err.Error(), "AttachmentFromFile") {
		t.Fatalf("err = %v, want a refusal pointing at AttachmentFromFile", err)
	}
}

// TestMuxWithAttachmentFromFile: Mux streams an attachment's payload from its file, bytes unchanged.
func TestMuxWithAttachmentFromFile(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	payload := bigPayload()
	font := filepath.Join(dir, "font.ttf")
	mustNil(t, os.WriteFile(font, payload, 0o644))
	a, err := AttachmentFromFile(ctx, font)
	mustNil(t, err)
	a.ID = 1
	src := buildTestMKV(t, dir)
	out := filepath.Join(dir, "out.mkv")
	mustNil(t, Mux(ctx, mkv.MuxOptions{
		OutputPath:  out,
		Tracks:      []mkv.TrackInput{{SourcePath: src, TrackID: 1}},
		Attachments: []mkv.Attachment{a},
	}))
	got := attachmentBytes(t, out)
	if len(got) != 1 || !bytes.Equal(got[0], payload) {
		t.Fatalf("read back %d attachment(s), payload equal: %v", len(got), len(got) == 1 && bytes.Equal(got[0], payload))
	}

	err = Mux(ctx, mkv.MuxOptions{OutputPath: font, Tracks: []mkv.TrackInput{{SourcePath: src, TrackID: 1}}, Attachments: []mkv.Attachment{a}})
	if err == nil {
		t.Fatal("Mux was allowed to write over the attachment file")
	}
	if b, _ := os.ReadFile(font); !bytes.Equal(b, payload) {
		t.Fatal("the attachment file changed")
	}
}

// TestAttachmentFromFileReadsThroughTheFS: the file is described and attached through Options.FS.
func TestAttachmentFromFileReadsThroughTheFS(t *testing.T) {
	ctx := context.Background()
	data, err := os.ReadFile(buildTestMKV(t, t.TempDir()))
	mustNil(t, err)
	payload := bigPayload()
	m := mkv.NewMemFS()
	m.Put("/in.mkv", data)
	m.Put("/fonts/font.ttf", payload)
	o := mkv.Options{FS: m.FS()}

	a, err := AttachmentFromFile(ctx, "/fonts/font.ttf", o)
	mustNil(t, err)
	if a.Name != "font.ttf" || a.MIMEType != "font/ttf" || a.Size != int64(len(payload)) {
		t.Fatalf("attachment = %+v", a)
	}
	mustNil(t, AddAttachment(ctx, "/in.mkv", "/out.mkv", a, o))
	c, err := reader.OpenWithFS(ctx, "/out.mkv", m.FS())
	mustNil(t, err)
	if len(c.Attachments) != 1 || !bytes.Equal(c.Attachments[0].Data, payload) {
		t.Fatalf("read back %d attachment(s)", len(c.Attachments))
	}
}
