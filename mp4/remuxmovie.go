package mp4

import (
	"io"

	"github.com/gravity-zero/mkvgo/internal/dovi"
	"github.com/gravity-zero/mkvgo/mkv"
)

// remuxMovie is an MP4/MOV read as the tracks its remux to Matroska writes.
type remuxMovie struct {
	mv     *movie
	size   int64
	tracks []mkv.Track
	cut    Truncation
	isCut  bool
}

// openRemuxMovie reads the movie header of src, the file at path, for the tracks its remux to Matroska carries: the
// tracks it cannot carry dropped or refused under o, and a movie with no sample refused as "nothing to " + doing.
func openRemuxMovie(src io.ReadSeeker, path string, o *Options, doing string) (*remuxMovie, error) {
	fi, err := o.FS.DoStat(path)
	if err != nil {
		return nil, err
	}
	size := fi.Size()
	mv, err := parseMP4Limit(src, size, sampleFull, o.moovLimit())
	if err != nil {
		return nil, err
	}
	for _, d := range mv.dropped {
		if err := o.drop(d); err != nil { // cover art / non-media tracks the Matroska output does not carry
			return nil, err
		}
	}
	// Taken before carriableTracks drops a track the cut left empty.
	cut, isCut := mv.truncation(size)
	if err := carriableTracks(mv, o); err != nil {
		return nil, err
	}
	if sampleCount(mv) == 0 {
		return nil, errf("the source holds no samples (an initialisation segment?): nothing to %s", doing)
	}
	return &remuxMovie{mv: mv, size: size, tracks: buildMKVTracks(mv, o.MP3ContainerDelay), cut: cut, isCut: isCut}, nil
}

// doviLayers is what each of tracks does with its Dolby Vision layers under mode, by track ID.
func doviLayers(tracks []mkv.Track, mode mkv.DolbyVisionConversion) (map[uint64]*dovi.Track, error) {
	layers := map[uint64]*dovi.Track{}
	for i := range tracks {
		var err error
		if layers[tracks[i].ID], err = dovi.For(&tracks[i], mode); err != nil {
			return nil, err
		}
	}
	return layers, nil
}
