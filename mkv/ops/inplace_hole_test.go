package ops

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gravity-zero/mkvgo/mkv"
	"github.com/gravity-zero/mkvgo/mkv/reader"
)

// TestEditInPlaceAppendsNothingBehindAHole: a file whose last cluster ends in null bytes reads to its end; an edit
// that put an element behind them would make that read fail, so it is refused and the file left as it was.
func TestEditInPlaceAppendsNothingBehindAHole(t *testing.T) {
	whole, err := tightHeadBytes(nil)
	mustNil(t, err)
	at := bytes.LastIndex(whole, []byte{0xA3, 0x41, 0x30}) // the last SimpleBlock, its payload all zeros
	if at < 0 {
		t.Fatal("the fixture's last SimpleBlock is not where this test expects it")
	}
	holed := bytes.Clone(whole)
	holed[at+2] = 0x00 // 48 bytes shorter: they are now null bytes of the cluster
	stray := append(bytes.Clone(whole), 0x20)
	stray[bytes.Index(stray, []byte{0x18, 0x53, 0x80, 0x67})+11]++ // the Segment's size: the stray byte is in it
	for name, tc := range map[string]struct {
		data []byte
		want error
	}{"whole": {whole, nil}, "holed": {holed, ErrNoRoomInPlace}, "stray byte": {stray, ErrNoRoomInPlace}} {
		path := filepath.Join(t.TempDir(), "f.mkv")
		mustNil(t, os.WriteFile(path, tc.data, 0o644))
		before, ok := countBlocks(path)
		if !ok {
			t.Fatalf("%s: the source does not read to its end", name)
		}
		err := EditInPlace(context.Background(), path, func(c *mkv.Container) { c.Info.Title = strings.Repeat("t", 378) })
		if !errors.Is(err, tc.want) {
			t.Errorf("%s: err = %v, want %v", name, err, tc.want)
		}
		if after, ok := countBlocks(path); !ok || after != before {
			t.Errorf("%s: %d blocks after (read to the end: %v), had %d", name, after, ok, before)
		}
	}
}

// TestEditInPlaceDropsStaleSeekEntries: an entry leading to no element makes a reader distrust the SeekHead, so the
// title an edit moved to the end of the Segment was written and never read back.
func TestEditInPlaceDropsStaleSeekEntries(t *testing.T) {
	data, err := tightHeadBytes(nil)
	mustNil(t, err)
	entry := []byte{0x53, 0xAB, 0x84, 0x15, 0x49, 0xA9, 0x66, 0x53, 0xAC, 0x81}
	at := bytes.Index(data, entry)
	if at < 0 {
		t.Fatal("the fixture's Info entry is not where this test expects it")
	}
	data[at+5], data[at+len(entry)] = 0x00, 0x80 // no such element, inside the first cluster
	path, title := filepath.Join(t.TempDir(), "f.mkv"), strings.Repeat("t", 226)
	mustNil(t, os.WriteFile(path, data, 0o644))
	mustNil(t, EditInPlace(context.Background(), path, func(c *mkv.Container) { c.Info.Title = title }))
	c, err := reader.Open(context.Background(), path)
	mustNil(t, err)
	if c.Info.Title != title {
		t.Errorf("title read back = %q, want the one written", c.Info.Title)
	}
}

// TestEditInPlaceNeverWritesOverMedia: a Tags whose damaged size reaches over the clusters was voided to the end of
// the file, every frame with it.
func TestEditInPlaceNeverWritesOverMedia(t *testing.T) {
	data, err := tightHeadBytes(movieTags("seed"))
	mustNil(t, err)
	tags := bytes.LastIndex(data, []byte{0x12, 0x54, 0xC3, 0x67})
	info := bytes.LastIndex(data, []byte{0x15, 0x49, 0xA9, 0x66})
	tracks := bytes.LastIndex(data, []byte{0x16, 0x54, 0xAE, 0x6B})
	cluster := bytes.Index(data, []byte{0x1F, 0x43, 0xB6, 0x75})
	if info < 0 || tracks < info || tags < tracks || cluster-tracks-2 > 126 {
		t.Fatalf("the fixture is not laid out as this test expects: info %d, tracks %d, tags %d, cluster %d", info, tracks, tags, cluster)
	}
	data[tracks], data[tracks+1] = 0xF1, 0x80|byte(cluster-tracks-2) // an unknown element up to the first cluster
	data[tags+4] = 0x16                                              // the Tags the SeekHead names, now of any size
	path := filepath.Join(t.TempDir(), "f.mkv")
	mustNil(t, os.WriteFile(path, data, 0o644))
	before, _ := countBlocks(path)
	err = EditInPlace(context.Background(), path, func(c *mkv.Container) {
		c.Info.Title = strings.Repeat("t", 347)
		c.Tags = append(c.Tags, movieTags("added")...)
	})
	if !errors.Is(err, ErrNoRoomInPlace) {
		t.Errorf("err = %v, want a refusal", err)
	}
	if after, _ := countBlocks(path); before != 2 || after != before {
		t.Errorf("%d blocks after the edit, had %d (want 2)", after, before)
	}
}
