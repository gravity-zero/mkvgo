package mp4

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gravity-zero/mkvgo/httpfs"
)

// A server that hangs up while a segment is read fails that segment, which is whole once the server is back. It was
// served without media, as if the file ended there, and stayed so.
func TestPlanSegmentOverACutConnection(t *testing.T) {
	src, err := os.ReadFile(realFixture("gop2s_aac.mkv"))
	if err != nil {
		t.Fatal(err)
	}
	var down atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if down.Load() {
			panic(http.ErrAbortHandler)
		}
		http.ServeContent(w, r, "", time.Unix(1, 0), bytes.NewReader(src))
	}))
	defer srv.Close()
	const seg = "seg00002.m4s"
	plan := func() *HLSPlan {
		p, err := PlanHLS(context.Background(), srv.URL+"/a.mkv", Options{FS: httpfs.New().Port(), SegmentMs: 2000})
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	want, _, err := plan().Resource(context.Background(), seg)
	if err != nil {
		t.Fatal(err)
	}
	p := plan()
	down.Store(true)
	if got, _, err := p.Resource(context.Background(), seg); err == nil {
		t.Errorf("a segment of %d bytes without a server, %d with it", len(got), len(want))
	}
	down.Store(false)
	if got, _, err := p.Resource(context.Background(), seg); err != nil || !bytes.Equal(got, want) {
		t.Errorf("once the server is back: %d bytes of %d, %v", len(got), len(want), err)
	}
}

// A remux whose source is cut on the way fails, or misses nothing. It wrote what had arrived and reported success.
func TestRemuxOverACutConnection(t *testing.T) {
	src, err := os.ReadFile(pkgcovABRVariantWithSub(t))
	if err != nil {
		t.Fatal(err)
	}
	var left atomic.Int64
	left.Store(1 << 40)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if left.Add(-1) < 0 {
			panic(http.ErrAbortHandler)
		}
		http.ServeContent(w, r, "", time.Unix(1, 0), bytes.NewReader(src))
	}))
	defer srv.Close()
	fs := httpfs.Hybrid(httpfs.Options{WindowSize: 1024})
	remux := func() (string, error) {
		dir := t.TempDir()
		if err := RemuxToHLS(context.Background(), srv.URL+"/a.mkv", dir, Options{FS: fs, SegmentMs: 1000}); err != nil {
			return "", err
		}
		files, err := os.ReadDir(dir)
		if err != nil {
			t.Fatal(err)
		}
		var all strings.Builder
		for _, f := range files {
			all.WriteString(f.Name() + readTextFile(t, filepath.Join(dir, f.Name())))
		}
		return all.String(), nil
	}
	want, err := remux()
	if err != nil {
		t.Fatal(err)
	}
	asked := 1<<40 - left.Load()
	for n := range asked {
		left.Store(n)
		if got, err := remux(); err == nil && got != want { // a last request may serve nothing the output needs
			t.Errorf("cut after %d requests of %d: another output, no error", n, asked)
		}
	}
}

// With SingleFile there are no init and segment files: the combined manifest names each variant's one file, with the
// ranges its own manifest gives.
func TestABRSingleFileDASH(t *testing.T) {
	src := pkgcovABRVariantWithSub(t)
	dir := t.TempDir()
	if err := RemuxToABR(context.Background(), []string{src, src}, dir, Options{SegmentMs: 1000, SingleFile: true}); err != nil {
		t.Fatal(err)
	}
	mpd := readTextFile(t, filepath.Join(dir, "manifest.mpd"))
	mustContain(t, mpd, "urn:mpeg:dash:profile:isoff-on-demand:2011")
	if strings.Contains(mpd, "SegmentTemplate") {
		t.Errorf("the manifest names segments that were not written:\n%s", mpd)
	}
	own := readTextFile(t, filepath.Join(dir, "v1", "manifest.mpd"))
	for _, name := range []string{"stream.mp4", "stream_a1.mp4"} {
		_, after, ok := strings.Cut(own, "<BaseURL>"+name+"</BaseURL>\n")
		if !ok {
			t.Fatalf("%s is not in the variant's own manifest", name)
		}
		base, _, _ := strings.Cut(after, "\n")
		mustContain(t, mpd, "<BaseURL>v1/"+name+"</BaseURL>\n"+base)
	}
	mustContain(t, mpd, "<BaseURL>v2/stream.mp4</BaseURL>")
	for _, part := range strings.Split(mpd, "<BaseURL>")[1:] {
		name, _, _ := strings.Cut(part, "</BaseURL>")
		if _, err := os.Stat(filepath.Join(dir, name)); err != nil {
			t.Error(err)
		}
	}
}
