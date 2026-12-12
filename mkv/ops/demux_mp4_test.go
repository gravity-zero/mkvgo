package ops

import (
	"bytes"
	"context"
	"encoding/binary"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gravity-zero/mkvgo/mkv"
	"github.com/gravity-zero/mkvgo/mkv/reader"
	"github.com/gravity-zero/mkvgo/mp4"
)

const demuxMP4Fixture = "../../internal/testdata/interleaved.mp4"

// TestDemuxMP4MatchesTheRemuxedMatroska: an MP4 demuxes to the same streams as the Matroska its remux writes, file
// for file: the same blocks go through the same formats (ADTS, Annex-B), so an MP4 needs no other tool.
func TestDemuxMP4MatchesTheRemuxedMatroska(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	mkvPath := filepath.Join(dir, "src.mkv")
	mustNil(t, mp4.RemuxFromMP4(ctx, demuxMP4Fixture, mkvPath))
	for _, raw := range []bool{false, true} {
		fromMP4, fromMKV := filepath.Join(dir, "mp4"), filepath.Join(dir, "mkv")
		if raw {
			fromMP4, fromMKV = fromMP4+"-raw", fromMKV+"-raw"
		}
		mustNil(t, Demux(ctx, mkv.DemuxOptions{SourcePath: demuxMP4Fixture, OutputDir: fromMP4, Raw: raw}))
		mustNil(t, Demux(ctx, mkv.DemuxOptions{SourcePath: mkvPath, OutputDir: fromMKV, Raw: raw}))
		a, err := os.ReadDir(fromMP4)
		mustNil(t, err)
		b, err := os.ReadDir(fromMKV)
		mustNil(t, err)
		if len(a) != 2 || len(a) != len(b) {
			t.Fatalf("raw=%v: %d files from the MP4, %d from the Matroska, want 2 and 2", raw, len(a), len(b))
		}
		for i := range a {
			if a[i].Name() != b[i].Name() {
				t.Errorf("raw=%v: %s from the MP4, %s from the Matroska", raw, a[i].Name(), b[i].Name())
				continue
			}
			x, _ := os.ReadFile(filepath.Join(fromMP4, a[i].Name()))
			y, _ := os.ReadFile(filepath.Join(fromMKV, b[i].Name()))
			if len(x) == 0 || !bytes.Equal(x, y) {
				t.Errorf("raw=%v: %s differs (%d vs %d bytes)", raw, a[i].Name(), len(x), len(y))
			}
		}
	}
}

// TestDemuxMP4SelectsTracks: -t keeps the tracks named, by the IDs tracks lists, and refuses an unknown one.
func TestDemuxMP4SelectsTracks(t *testing.T) {
	ctx := context.Background()
	out := filepath.Join(t.TempDir(), "out")
	mustNil(t, Demux(ctx, mkv.DemuxOptions{SourcePath: demuxMP4Fixture, OutputDir: out, TrackIDs: []uint64{2}}))
	files, err := os.ReadDir(out)
	mustNil(t, err)
	if len(files) != 1 || files[0].Name() != "2.aac" {
		t.Errorf("files %v, want 2.aac alone", files)
	}
	if err := Demux(ctx, mkv.DemuxOptions{SourcePath: demuxMP4Fixture, OutputDir: out + "2", TrackIDs: []uint64{9}}); err == nil {
		t.Error("an unknown track ID was accepted")
	}
}

const demuxMP4DroppedFixture = "../../internal/testdata/aac_ulaw.mov" // track 1 mu-law (no Matroska form), track 2 AAC

// TestDemuxMP4NamesTracksAsTheMetadataLists: the IDs an MP4 demux takes in TrackIDs and puts in the file names are
// the ones the metadata lists (Track.ID), not the carried tracks' positions, which a track the remux drops shifts:
// here the AAC is track 2 of the list and track 1 of the remux.
func TestDemuxMP4NamesTracksAsTheMetadataLists(t *testing.T) {
	ctx := context.Background()
	out := filepath.Join(t.TempDir(), "out")
	mustNil(t, Demux(ctx, mkv.DemuxOptions{SourcePath: demuxMP4DroppedFixture, OutputDir: out, TrackIDs: []uint64{2}}))
	if names := dirNames(t, out); len(names) != 1 || names[0] != "2.aac" {
		t.Errorf("files %v, want 2.aac alone", names)
	}
	err := Demux(ctx, mkv.DemuxOptions{SourcePath: demuxMP4DroppedFixture, OutputDir: out + "2", TrackIDs: []uint64{1}})
	if err == nil || !strings.Contains(err.Error(), "track 1 (ulaw)") {
		t.Errorf("track 1 asked for: err = %v, want it refused by name", err)
	}
}

// TestDemuxMP4RefusesAnUncarriableTrackUnlessSkipped: a track the remux cannot carry refuses the demux by name,
// as from-mp4 does, so a caller reading the error alone sees it; SkipUnsupported drops it instead, reported
// through OnDrop, and TrackIDs naming the other tracks leaves it out of the question. Named by TrackIDs, it fails
// whatever SkipUnsupported says.
func TestDemuxMP4RefusesAnUncarriableTrackUnlessSkipped(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	out := func(n string) string { return filepath.Join(dir, n) }
	var drops []mkv.DroppedTrack
	onDrop := func(d mkv.DroppedTrack) { drops = append(drops, d) }
	err := Demux(ctx, mkv.DemuxOptions{SourcePath: demuxMP4DroppedFixture, OutputDir: out("a"), OnDrop: onDrop})
	if err == nil || !strings.Contains(err.Error(), "track 1 (ulaw)") || !strings.Contains(err.Error(), "set DemuxOptions.SkipUnsupported to drop it") {
		t.Fatalf("demux with an uncarriable track: err = %v, want it named with the option that drops it", err)
	}
	if _, err := os.Stat(out("a")); !os.IsNotExist(err) {
		t.Error("the refused demux left its output directory")
	}
	drops = nil
	mustNil(t, Demux(ctx, mkv.DemuxOptions{SourcePath: demuxMP4DroppedFixture, OutputDir: out("b"), SkipUnsupported: true, OnDrop: onDrop}))
	if names := dirNames(t, out("b")); len(drops) != 1 || drops[0].ID != 1 || drops[0].Type != mkv.AudioTrack || drops[0].Codec != "ulaw" || len(names) != 1 || names[0] != "2.aac" {
		t.Errorf("skipping unsupported: dropped %+v, files %v, want the audio track 1 (ulaw) dropped and 2.aac alone", drops, names)
	}
	err = Demux(ctx, mkv.DemuxOptions{SourcePath: demuxMP4DroppedFixture, OutputDir: out("e"), SkipUnsupported: true, Strict: true})
	if err == nil || !strings.Contains(err.Error(), "track 1 (ulaw)") || !strings.Contains(err.Error(), "DemuxOptions.Strict") {
		t.Errorf("strict: err = %v, want track 1 (ulaw) refused by DemuxOptions.Strict whatever SkipUnsupported says", err)
	}
	drops = nil
	mustNil(t, Demux(ctx, mkv.DemuxOptions{SourcePath: demuxMP4DroppedFixture, OutputDir: out("c"), TrackIDs: []uint64{2}, OnDrop: onDrop}))
	if names := dirNames(t, out("c")); len(drops) != 0 || len(names) != 1 || names[0] != "2.aac" {
		t.Errorf("track 2 asked for: dropped %v, files %v, want nothing dropped and 2.aac alone", drops, names)
	}
	err = Demux(ctx, mkv.DemuxOptions{SourcePath: demuxMP4DroppedFixture, OutputDir: out("d"), TrackIDs: []uint64{1}, SkipUnsupported: true})
	if err == nil || !strings.Contains(err.Error(), "track 1 (ulaw)") || strings.Contains(err.Error(), "SkipUnsupported") {
		t.Errorf("track 1 asked for: err = %v, want it refused by name, no option to suggest", err)
	}
}

// mp4WithAudioTrackID is bframes_aac.mp4 with the track_ID of its second track (the audio) set to id.
func mp4WithAudioTrackID(t *testing.T, id uint32) string {
	t.Helper()
	data := readAll(t, "../../internal/testdata/bframes_aac.mp4")
	first := bytes.Index(data, []byte("tkhd"))
	second := first + 4 + bytes.Index(data[first+4:], []byte("tkhd"))
	if first < 0 || second <= first {
		t.Fatal("the fixture has no second tkhd")
	}
	off := second + 4 + 12 // version 0: version and flags, creation, modification, then track_ID
	if data[second+4] == 1 {
		off = second + 4 + 20
	}
	binary.BigEndian.PutUint32(data[off:], id)
	src := filepath.Join(t.TempDir(), "ids.mp4")
	mustNil(t, os.WriteFile(src, data, 0o644))
	return src
}

// TestDemuxMP4TakesTheIDsTracksLists: a demux names an MP4's tracks as mp4.OpenMeta, `mkvgo tracks` and Mux do,
// by Track.ID, whatever track_ID the file gives them.
func TestDemuxMP4TakesTheIDsTracksLists(t *testing.T) {
	ctx := context.Background()
	src := mp4WithAudioTrackID(t, 7)
	meta, _, err := mp4.OpenMeta(ctx, src)
	mustNil(t, err)
	if a := meta.Tracks[1]; a.ID != 2 || a.FileTrackID != 7 {
		t.Fatalf("audio track: ID %d, FileTrackID %d; want 2 and 7", a.ID, a.FileTrackID)
	}
	out := filepath.Join(t.TempDir(), "out")
	mustNil(t, Demux(ctx, mkv.DemuxOptions{SourcePath: src, OutputDir: out, TrackIDs: []uint64{2}}))
	if names := dirNames(t, out); len(names) != 1 || names[0] != "2.aac" {
		t.Errorf("files %v, want 2.aac alone", names)
	}
	if err := Demux(ctx, mkv.DemuxOptions{SourcePath: src, OutputDir: out + "7", TrackIDs: []uint64{7}}); err == nil {
		t.Error("the file's own track_ID 7 was taken for a track ID")
	}
	all := filepath.Join(t.TempDir(), "all")
	mustNil(t, Demux(ctx, mkv.DemuxOptions{SourcePath: src, OutputDir: all}))
	if names := dirNames(t, all); len(names) != 2 || names[0] != "1.h264" || names[1] != "2.aac" {
		t.Errorf("files %v, want 1.h264 and 2.aac", names)
	}
	// The same ID takes the same track in a mux.
	muxed := filepath.Join(t.TempDir(), "m.mkv")
	mustNil(t, Mux(ctx, mkv.MuxOptions{OutputPath: muxed, Tracks: []mkv.TrackInput{{SourcePath: src, TrackID: 2}}}))
	c, err := reader.Open(ctx, muxed)
	mustNil(t, err)
	if len(c.Tracks) != 1 || c.Tracks[0].Codec != "aac" {
		t.Errorf("mux of track 2: %+v, want the AAC track", c.Tracks)
	}
}
