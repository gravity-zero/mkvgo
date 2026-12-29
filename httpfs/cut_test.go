package httpfs

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
)

// A connection that ends early is a failure, never the end of the object: a caller testing for io.EOF would take what
// arrived for the whole file.
func TestCutConnectionIsNotTheEnd(t *testing.T) {
	for name, cut := range map[string]func(w http.ResponseWriter){
		"before the answer": func(http.ResponseWriter) {},
		"in the body": func(w http.ResponseWriter) {
			w.Header().Set("Content-Range", "bytes 0-999/5000")
			w.Header().Set("Content-Length", "1000")
			w.WriteHeader(http.StatusPartialContent)
			w.Write(make([]byte, 100))
			w.(http.Flusher).Flush()
		},
	} {
		t.Run(name, func(t *testing.T) {
			var asked atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				asked.Add(1)
				cut(w)
				panic(http.ErrAbortHandler)
			}))
			defer srv.Close()
			fs := New(Options{WindowSize: 1000}).Port()
			check := func(what string, err error) {
				t.Helper()
				if err == nil || errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
					t.Errorf("%s: %v", what, err)
				}
			}
			f, err := fs.DoOpen(srv.URL + "/o.bin")
			if err != nil {
				t.Fatal(err)
			}
			defer f.Close()
			_, err = io.ReadAll(f)
			check("Read", err)
			_, err = f.(io.ReaderAt).ReadAt(make([]byte, 500), 0)
			check("ReadAt", err)
			if name == "before the answer" {
				_, err = f.Seek(0, io.SeekEnd)
				check("Seek", err)
				_, err = fs.DoStat(srv.URL + "/o.bin")
				check("Stat", err)
			}
			if asked.Load() == 0 {
				t.Error("nothing was asked")
			}
		})
	}
}
