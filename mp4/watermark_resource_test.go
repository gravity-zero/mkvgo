package mp4

import (
	"context"
	"regexp"
	"strings"
	"testing"
)

// sharedResources is what serves a watermarked plan's shared resources, by the names its playlists give.
type sharedResources interface {
	MasterPlaylist() []byte
	SegmentName(n int) string
	Resource(ctx context.Context, name string) ([]byte, string, error)
}

// Every name a watermarked plan's master gives is one the plan serves, and so is every name those playlists give
// but the video segments, which Segment serves by their variant: the master named an audio rendition and an
// I-frame playlist nothing answered.
func TestWatermarkPlansServeWhatTheirMasterNames(t *testing.T) {
	ctx := context.Background()
	src := "../internal/testdata/gop2s_aac.mkv"
	wm, err := PlanWatermark(ctx, src, src, Options{SegmentMs: 2000})
	if err != nil {
		t.Fatal(err)
	}
	fo, err := PlanForensic(ctx, src, Options{SegmentMs: 2000})
	if err != nil {
		t.Fatal(err)
	}
	uri := regexp.MustCompile(`URI="([^"]+)"`)
	for name, plan := range map[string]sharedResources{"watermark": wm, "forensic": fo} {
		var names []string
		lines := func(playlist []byte) {
			for _, l := range strings.Split(string(playlist), "\n") {
				for _, m := range uri.FindAllStringSubmatch(l, -1) {
					names = append(names, m[1])
				}
				if l = strings.TrimSpace(l); l != "" && !strings.HasPrefix(l, "#") {
					names = append(names, l)
				}
			}
		}
		lines(plan.MasterPlaylist())
		if !strings.Contains(strings.Join(names, " "), "audio1.m3u8") {
			t.Fatalf("%s: the master names no audio rendition (%v): the fixture no longer covers the case", name, names)
		}
		for i := 0; i < len(names); i++ { // the list grows with what each playlist names
			if names[i] == plan.SegmentName(0) || strings.HasPrefix(names[i], "seg0") {
				if _, _, err := plan.Resource(ctx, names[i]); err == nil || !strings.Contains(err.Error(), "Segment") {
					t.Errorf("%s: Resource(%q) = %v, want a refusal naming Segment (a video segment has a variant)", name, names[i], err)
				}
				continue
			}
			data, mime, err := plan.Resource(ctx, names[i])
			if err != nil || len(data) == 0 || mime == "" {
				t.Errorf("%s: the plan names %q and does not serve it: %d bytes, %q, %v", name, names[i], len(data), mime, err)
				continue
			}
			if strings.HasSuffix(names[i], ".m3u8") && i < 64 {
				lines(data)
			}
		}
	}
}
