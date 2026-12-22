package mp4

import (
	"context"
	"crypto/aes"
)

// measureSegments is Options.MeasureBandwidth: every segment of every rendition weighed as it will be served, by one
// structure-only walk of the source (its payloads too when encryption or a conversion decides their size), so the
// manifests declare what a full pass measures on the files it wrote. It returns the I-frames met on the way.
func (p *HLSPlan) measureSegments(ctx context.Context) ([]segInfo, []iframeRef, error) {
	structure := p.opts.CENC == nil
	for _, pt := range p.tracks {
		structure = structure && pt.ft.outTrack.sourceBytes()
	}
	vi := p.videoIndex()
	segs := make([]segInfo, p.segCount)
	rates := make([]sampleSpan, len(p.tracks))
	var iframes []iframeRef
	for n := range segs {
		segEnd := int64(1<<63 - 1)
		if n+1 < p.segCount {
			segEnd = p.bounds[n+1]
		}
		windows, nextPts, _, err := p.walkWindow(ctx, n, p.bounds[n], segEnd, structure, false)
		if err != nil {
			return nil, nil, err
		}
		segs[n] = segInfo{durSec: p.durs[n], perTrack: make([]int64, len(p.tracks))}
		for ti, w := range windows {
			span, err := p.gridSpanFor(ctx, n, ti, w, nextPts[ti])
			if err != nil {
				return nil, nil, err
			}
			size, seg, err := p.weigh(ti, n, w, nextPts[ti], span, structure)
			if err != nil {
				return nil, nil, err
			}
			segs[n].bytes += size
			segs[n].perTrack[ti] = size
			if ti != vi {
				segs[n].audioBytes += size
			}
			for x := range w {
				rates[ti].add(w[x].fragSample)
			}
			if ti == vi && p.hasIframe && len(w) > 0 && w[0].sync {
				head := buildSegmentFile(uint32(n+1), iframeSegment(seg))
				iframes = append(iframes, iframeRef{seg: n, length: int64(len(head)) + int64(w[0].size), head: head, off: w[0].off, raw: uint32(w[0].end - w[0].off)})
			}
		}
	}
	for ti, pt := range p.tracks {
		pt.ft.sampleBps, pt.ft.sampleBpsKnown = rates[ti].bps()
	}
	return segs, iframes, nil
}

// weigh is the size of segment n of track ti as served, and its timing.
func (p *HLSPlan) weigh(ti, n int, w []segSample, nextPts int64, span gridSpan, structure bool) (int64, trackSegment, error) {
	seg := p.timeWindow(ti, n, w, nextPts, span)
	if !structure {
		data, err := p.buildTrackSegment(ti, n, w, nextPts, span, nil)
		return int64(len(data)), seg, err
	}
	size := segmentFileLen(seg) + seg.dataLen
	if p.opts.Encrypt != nil {
		size += aes.BlockSize - size%aes.BlockSize // encryptSegment's padding
	}
	return size, seg, nil
}
