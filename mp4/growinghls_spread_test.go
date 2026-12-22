package mp4

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"testing"

	"github.com/gravity-zero/mkvgo/mkv"
)

// A laced track whose frame size nothing confirms is spread over its blocks while the file grows, as PlanHLS does.
func TestGrowingHLSSpreadsAnUnconfirmedLacedStride(t *testing.T) {
	ctx := context.Background()
	src, _ := buildOpusLacedFixture(t, false)
	data, err := os.ReadFile(src)
	if err != nil {
		t.Fatal(err)
	}
	ref, err := PlanHLS(ctx, src, Options{SegmentMs: 2000})
	if err != nil {
		t.Fatal(err)
	}
	clusters := scanAllClusters(t, data)
	m := mkv.NewMemFS()
	m.Put("in.mkv", data[:clusters[0].start])
	plan, err := PlanGrowingHLS(ctx, "in.mkv", Options{FS: m.FS(), SegmentMs: 2000})
	if err != nil {
		t.Fatal(err)
	}
	same := func(when, name string) {
		t.Helper()
		got, _, err := plan.Resource(ctx, name)
		if err != nil {
			t.Fatalf("%s: %s: %v", when, name, err)
		}
		want, _, err := ref.Resource(ctx, name)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(got, want) {
			t.Errorf("%s: %s differs from PlanHLS", when, name)
		}
	}
	for _, cr := range clusters {
		m.Put("in.mkv", data[:cr.end])
		if _, err := plan.Refresh(ctx); err != nil {
			t.Fatal(err)
		}
		if n := plan.NumSegments(); n > 0 {
			same("growing", fmt.Sprintf("seg_a1_%05d.m4s", n))
		}
	}
	m.Put("in.mkv", data)
	if err := plan.Complete(); err != nil {
		t.Fatal(err)
	}
	if plan.NumSegments() != ref.NumSegments() {
		t.Fatalf("%d segments, PlanHLS has %d", plan.NumSegments(), ref.NumSegments())
	}
	same("complete", "init_a1.mp4")
	for n := 1; n <= ref.NumSegments(); n++ {
		same("complete", fmt.Sprintf("seg_a1_%05d.m4s", n))
	}
}
