// Package assemble feeds a mux: sources of blocks, whatever file they come from, merged in the order of time.
package assemble

import (
	"fmt"
	"io"

	"github.com/gravity-zero/mkvgo/internal/shown"
	"github.com/gravity-zero/mkvgo/mkv"
)

// Source hands out one input's blocks in the order it stores them, io.EOF after the last.
type Source interface {
	Next() (mkv.Block, error)
	Close() error
}

// Input is a source and the output track number of each of its tracks the mux takes: the others are passed over.
type Input struct {
	Source Source
	Remap  map[uint64]uint64
}

// Merged hands out the blocks of several inputs as one stream, numbered for the output.
type Merged struct {
	inputs []Input
	heads  []mkv.Block
	live   []bool
}

// Merge reads the first block of each input and returns their stream: the block timed first comes first, the
// earlier input on a tie, and an input's own blocks keep the order it stores them in. Closing it closes the inputs.
func Merge(inputs []Input) (*Merged, error) {
	m := &Merged{inputs: inputs, heads: make([]mkv.Block, len(inputs)), live: make([]bool, len(inputs))}
	for i := range inputs {
		if err := m.advance(i); err != nil {
			return nil, err
		}
	}
	return m, nil
}

// advance reads input i up to its next block of a track the mux takes.
func (m *Merged) advance(i int) error {
	for {
		blk, err := m.inputs[i].Source.Next()
		if err == io.EOF {
			m.live[i] = false
			return nil
		}
		if err != nil {
			return err
		}
		id, ok := m.inputs[i].Remap[blk.TrackNumber]
		if !ok {
			continue
		}
		blk.TrackNumber = id
		m.heads[i], m.live[i] = blk, true
		return nil
	}
}

// Next returns the next block of the stream, io.EOF once every input is read.
func (m *Merged) Next() (mkv.Block, error) {
	first := -1
	for i, live := range m.live {
		if live && (first < 0 || m.heads[i].Timecode < m.heads[first].Timecode) {
			first = i
		}
	}
	if first < 0 {
		return mkv.Block{}, io.EOF
	}
	blk := m.heads[first]
	if err := m.advance(first); err != nil {
		return mkv.Block{}, err
	}
	return blk, nil
}

// ReuseBuffers makes the Matroska files among the inputs read the blocks of the output tracks reusable names into
// buffers they use again: a block's bytes then last until the next call of Next, the merge holding one block of
// each input ahead, and no longer.
func (m *Merged) ReuseBuffers(reusable func(track uint64) bool) {
	for _, in := range m.inputs {
		if f, ok := in.Source.(*File); ok {
			f.ReuseBuffers(func(track uint64) bool {
				out, taken := in.Remap[track]
				return taken && reusable(out)
			})
		}
	}
}

// CloseAll closes every source of inputs: what a caller does with the ones it opened when Merge is not reached.
func CloseAll(inputs []Input) {
	for _, in := range inputs {
		if in.Source != nil {
			in.Source.Close()
		}
	}
}

// Close closes the inputs.
func (m *Merged) Close() { CloseAll(m.inputs) }

// blocks is a source held in memory.
type blocks struct {
	rest []mkv.Block
}

// Blocks is a source over blocks already in memory, handed out in the order given.
func Blocks(list []mkv.Block) Source { return &blocks{rest: list} }

func (b *blocks) Next() (mkv.Block, error) {
	if len(b.rest) == 0 {
		return mkv.Block{}, io.EOF
	}
	blk := b.rest[0]
	b.rest = b.rest[1:]
	return blk, nil
}

func (b *blocks) Close() error { return nil }

// FrameRateFor is the frame rate the inputs give the source at path: the one a TrackInput naming it sets, refused
// when two of them set different ones.
func FrameRateFor(inputs []mkv.TrackInput, path string) (float64, error) {
	var rate float64
	for _, in := range inputs {
		if in.SourcePath != path || in.FrameRate == 0 {
			continue
		}
		if rate != 0 && rate != in.FrameRate {
			return 0, fmt.Errorf("two tracks give %s different frame rates (%v and %v): give it one", shown.Path(path), rate, in.FrameRate)
		}
		rate = in.FrameRate
	}
	return rate, nil
}
