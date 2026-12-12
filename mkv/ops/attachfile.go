package ops

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/gravity-zero/mkvgo/internal/oneopt"
	"github.com/gravity-zero/mkvgo/internal/shown"
	"github.com/gravity-zero/mkvgo/mkv"
)

// sniffLen is how many leading bytes sniffMIME needs.
const sniffLen = 12

// AttachmentFromFile describes the file at path as an attachment: its base name, the MIME type its bytes show, and
// its size, the payload left on disk (DataPath) for the writer to copy through. ID is left 0 for the op to assign.
func AttachmentFromFile(ctx context.Context, path string, opts ...mkv.Options) (mkv.Attachment, error) {
	if err := oneopt.Check(opts); err != nil {
		return mkv.Attachment{}, err
	}
	if err := ctx.Err(); err != nil {
		return mkv.Attachment{}, err
	}
	f, err := mkv.FSFrom(opts).DoOpenContext(ctx, path)
	if err != nil {
		return mkv.Attachment{}, err
	}
	defer f.Close()
	if st, ok := f.(interface{ Stat() (os.FileInfo, error) }); ok {
		if fi, err := st.Stat(); err == nil && fi.IsDir() {
			return mkv.Attachment{}, fmt.Errorf("%s is a directory: attach a file", shown.Path(path))
		}
	}
	size, err := f.Seek(0, io.SeekEnd)
	if err != nil {
		return mkv.Attachment{}, err
	}
	if size == 0 {
		return mkv.Attachment{}, fmt.Errorf("%s is empty: attach a file that holds data", shown.Path(path))
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return mkv.Attachment{}, err
	}
	head := make([]byte, min(size, sniffLen))
	if _, err := io.ReadFull(f, head); err != nil {
		return mkv.Attachment{}, fmt.Errorf("%s: %w", shown.Path(path), err)
	}
	name := baseName(path)
	return mkv.Attachment{Name: name, MIMEType: sniffMIME(name, head), Size: size, DataPath: path}, nil
}

// baseName is path's last element, a URL's or a local path's alike.
func baseName(p string) string {
	if strings.Contains(p, "://") {
		if i := strings.IndexAny(p, "?#"); i >= 0 {
			p = p[:i]
		}
		return path.Base(p)
	}
	return filepath.Base(p)
}

// sniffMIME detects an attachment's MIME type from its magic bytes (the types commonly attached to Matroska:
// images, fonts), with an extension fallback; local, since net/http's detection would pull the network stack in.
func sniffMIME(name string, data []byte) string {
	switch {
	case bytes.HasPrefix(data, []byte{0xFF, 0xD8, 0xFF}):
		return "image/jpeg"
	case bytes.HasPrefix(data, []byte("\x89PNG\r\n\x1a\n")):
		return "image/png"
	case bytes.HasPrefix(data, []byte("GIF8")):
		return "image/gif"
	case len(data) >= 12 && bytes.Equal(data[0:4], []byte("RIFF")) && bytes.Equal(data[8:12], []byte("WEBP")):
		return "image/webp"
	case bytes.HasPrefix(data, []byte{0x00, 0x01, 0x00, 0x00}):
		return "font/ttf"
	case bytes.HasPrefix(data, []byte("OTTO")):
		return "font/otf"
	case bytes.HasPrefix(data, []byte("wOFF")):
		return "font/woff"
	case bytes.HasPrefix(data, []byte("wOF2")):
		return "font/woff2"
	case bytes.HasPrefix(data, []byte("%PDF")):
		return "application/pdf"
	}
	switch strings.ToLower(filepath.Ext(name)) {
	case ".ttf":
		return "font/ttf"
	case ".otf":
		return "font/otf"
	case ".srt", ".txt", ".nfo":
		return "text/plain"
	case ".xml":
		return "text/xml"
	}
	return "application/octet-stream"
}
