package ebml

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"testing"
)

// failsAfter reads its bytes, then fails with err.
type failsAfter struct {
	b   []byte
	err error
}

func (f *failsAfter) Read(p []byte) (int, error) {
	if len(f.b) == 0 {
		return 0, f.err
	}
	n := copy(p, f.b[:1])
	f.b = f.b[n:]
	return n, nil
}

// byteReader is a source read byte by byte (io.ByteReader), the other path of ReadVINT.
type byteReader struct{ failsAfter }

func (b *byteReader) ReadByte() (byte, error) {
	var p [1]byte
	if _, err := b.Read(p[:]); err != nil {
		return 0, err
	}
	return p[0], nil
}

// TestErrMalformedTellsBytesFromSource: bytes that form no number or no element ID give an error errors.Is finds
// as ErrMalformed, through a wrap too, under the text it always had; an error of the source comes back as the
// source gave it, found by errors.Is and errors.As, and is no ErrMalformed. Both ways ReadVINT reads.
func TestErrMalformedTellsBytesFromSource(t *testing.T) {
	disk := &diskError{op: "read"}
	sources := map[string]func(b []byte, err error) io.Reader{
		"io.Reader":     func(b []byte, err error) io.Reader { return &failsAfter{b, err} },
		"io.ByteReader": func(b []byte, err error) io.Reader { return &byteReader{failsAfter{b, err}} },
	}
	for name, source := range sources {
		t.Run(name, func(t *testing.T) {
			malformed := map[string]struct {
				bytes []byte
				read  func(r io.Reader) error
			}{
				"invalid VINT: leading zero byte": {[]byte{0x00}, func(r io.Reader) error { _, _, err := ReadVINT(r); return err }},
				"invalid element ID: 5-octet VINT exceeds 4-octet limit": {[]byte{0x08, 1, 2, 3, 4}, func(r io.Reader) error {
					_, _, err := ReadElementHeader(r)
					return err
				}},
			}
			for text, c := range malformed {
				err := c.read(source(c.bytes, io.EOF))
				if err == nil || err.Error() != text {
					t.Errorf("err = %v, want %q", err, text)
				}
				if !errors.Is(err, ErrMalformed) || !errors.Is(fmt.Errorf("track 1: %w", err), ErrMalformed) {
					t.Errorf("%q is not found as ErrMalformed", text)
				}
				if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
					t.Errorf("%q is found as an end of the source", text)
				}
			}
			// The source fails on the first byte, in the middle of an ID, and in the size after a whole ID.
			for _, before := range [][]byte{nil, {0x1A, 0x45}, {0x1A, 0x45, 0xDF, 0xA3}, {0x1A, 0x45, 0xDF, 0xA3, 0x01, 0x00}} {
				_, _, err := ReadElementHeader(source(before, disk))
				var as *diskError
				if err != error(disk) || !errors.Is(err, disk) || !errors.As(err, &as) || as != disk {
					t.Errorf("after %d bytes: err = %v, want the source's own error", len(before), err)
				}
				if errors.Is(err, ErrMalformed) {
					t.Errorf("after %d bytes: the source's error is found as ErrMalformed", len(before))
				}
			}
			// A source that ends inside a header is no malformed byte either.
			if _, _, err := ReadElementHeader(source([]byte{0x1A, 0x45}, io.EOF)); errors.Is(err, ErrMalformed) || !errors.Is(err, io.ErrUnexpectedEOF) {
				t.Errorf("a header cut short: err = %v, want io.ErrUnexpectedEOF", err)
			}
			if _, _, err := ReadElementHeader(bytes.NewReader(nil)); err != io.EOF {
				t.Errorf("an empty source: err = %v, want io.EOF", err)
			}
		})
	}
}

type diskError struct{ op string }

func (d *diskError) Error() string { return d.op + ": input/output error" }
