package mp4

import "io"

// parseTrak is parseTrakRoom for a track of up to maxSamples samples.
func parseTrak(payload []byte, fileSize int64, movieTS uint32, mode sampleMode) (inTrack, *DroppedTrack, error) {
	return parseTrakRoom(payload, fileSize, movieTS, mode, maxSamples)
}

// parseStss is parseStssN for a track of up to maxSamples samples.
func parseStss(stblBoxes []memBox) map[int]bool { return parseStssN(stblBoxes, maxSamples) }

// readMoovLazy is readMoovLazyAt on the moov found in r.
func readMoovLazy(r io.ReadSeeker, size int64) ([]byte, error) {
	dataOff, payloadLen, err := findMoov(r, size)
	if err != nil {
		return nil, err
	}
	return readMoovLazyAt(r, dataOff, payloadLen)
}

// fillFragTiming is fillFragTimingTS on millisecond times alone.
func fillFragTiming(samples []fragSample, lastDurMs int64, mts uint32, gridTS int64) (offsetMs int64, hasCTS bool, totalTS int64, ctsShiftTS int64) {
	return fillFragTimingTS(samples, nil, lastDurMs, mts, gridTS, nil, 0, false, false)
}

// rewriteMoovEditShifts is rewriteMoovEditShiftsNamed without names.
func rewriteMoovEditShifts(payload []byte, shift map[uint64]int64) ([]byte, error) {
	return rewriteMoovEditShiftsNamed(payload, shift, nil)
}

// splitAV1Subsamples splits one standalone AV1 sample, with no state from an earlier one.
func splitAV1Subsamples(sample []byte) ([]cencSubsample, error) {
	return (&av1Splitter{}).split(sample)
}

// scanSidxBoxes collects the payloads walkSidxBoxes visits.
func scanSidxBoxes(r io.ReadSeeker, size int64) [][]byte {
	var out [][]byte
	walkSidxBoxes(r, size, func(p []byte) bool { out = append(out, p); return false })
	return out
}

// dropAll gives every kept window back to the budget.
func (s *mp4Share) dropAll() {
	s.mu.Lock()
	defer s.mu.Unlock()
	for win, w := range s.wins {
		if w.runs != nil {
			s.drop(win, w)
		}
	}
}

// heldBytes is the media the plan's windows hold right now.
func (p *HLSPlan) heldBytes() int64 {
	p.winMu.Lock()
	defer p.winMu.Unlock()
	return p.winBytes
}
