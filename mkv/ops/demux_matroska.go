package ops

import (
	"bytes"
	"io"

	"github.com/gravity-zero/mkvgo/mkv"
	"github.com/gravity-zero/mkvgo/mkv/writer"
)

// A cluster of a demuxed one-track file closes past this span or this size, and on a video keyframe from half the span.
const (
	demuxClusterMs    = 1000
	demuxClusterBytes = 4 << 20
)

// plainIsAFile reports the codecs whose stored payloads, written end to end, are the file their tools read: each
// frame says where it ends, so a mux reads the file back.
func plainIsAFile(t mkv.Track) bool {
	switch t.Codec {
	case "A_MPEG/L1", "A_MPEG/L2", "A_MPEG/L3", "ac3", "eac3", "dts", "truehd", "A_MLP", "V_MPEG1", "V_MPEG2", "V_MJPEG":
		return true
	}
	return false
}

// forwardWriter counts what goes to a writer that cannot seek yet: the place of each element a Matroska writer
// asks for while the file is written forward.
type forwardWriter struct {
	w io.Writer
	n int64
}

func (f *forwardWriter) Write(p []byte) (int, error) {
	n, err := f.w.Write(p)
	f.n += int64(n)
	return n, err
}

func (f *forwardWriter) Seek(offset int64, whence int) (int64, error) {
	if offset == 0 && whence == io.SeekCurrent {
		return f.n, nil
	}
	return 0, io.ErrNoProgress // nothing seeks back before the file is whole
}

// matroskaTrackFormat writes a track whose codec has no file of its own as a Matroska file holding that one
// track, numbered 1: the track's description, its blocks with their times, an index and the duration, so a mux
// reads it back as it reads any Matroska source. The payloads are written decoded: the track states no compression.
func matroskaTrackFormat(t mkv.Track) *demuxFormat {
	track := t
	track.ID, track.Compression, track.HeaderStripping = 1, mkv.CompressionNone, nil
	fw := &forwardWriter{}
	mw := writer.NewMKVWriter(fw)
	var (
		cluster   []mkv.Block
		clusterTS int64
		size      int
		end       int64
	)
	flush := func() error {
		if len(cluster) == 0 {
			return nil
		}
		err := mw.WriteClusterWithCues(clusterTS, mkv.DefaultTimecodeScale, cluster)
		cluster, size = cluster[:0], 0
		return err
	}
	frameMs := (t.DefaultDurationNs + 500_000) / 1_000_000
	return &demuxFormat{ext: "mkv",
		head: func(w io.Writer) error {
			fw.w = w
			if err := mw.WriteStart(); err != nil {
				return err
			}
			// A duration is stated so finish has one to restate once the last block is known.
			return mw.WriteMetadata(&mkv.Container{Info: mkv.SegmentInfo{TimecodeScale: mkv.DefaultTimecodeScale}}, []mkv.Track{track}, 1)
		},
		frame: func(w io.Writer, blk mkv.Block, data []byte) error {
			span := blk.Timecode - clusterTS
			far := span >= demuxClusterMs || -span >= demuxClusterMs
			if len(cluster) > 0 && (far || size >= demuxClusterBytes || blk.Keyframe && t.Type == mkv.VideoTrack && span >= demuxClusterMs/2) {
				if err := flush(); err != nil {
					return err
				}
			}
			if len(cluster) == 0 {
				clusterTS = max(blk.Timecode, 0)
			}
			blk.TrackNumber, blk.Data, blk.Size = 1, bytes.Clone(data), int64(len(data))
			cluster = append(cluster, blk)
			size += len(data)
			if d := blk.Duration; d > 0 { // a block that states how long it lasts: the last one of an audio track
				end = max(end, blk.Timecode+d)
			} else {
				end = max(end, blk.Timecode+frameMs)
			}
			return nil
		},
		end: func(io.Writer) error { return flush() },
		finish: func(f io.WriteSeeker) error {
			if _, err := f.Seek(0, io.SeekEnd); err != nil {
				return nil // a file that cannot seek keeps its open Segment: a stream a reader follows to its end
			}
			mw.W = f
			if err := mw.RestateDuration(end); err != nil {
				return err
			}
			return mw.Finalize()
		},
	}
}
