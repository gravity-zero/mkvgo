#!/usr/bin/env python3
"""apple-fmp4-variants.py <hls dir> <out dir> <change,...> - copies an mkvgo HLS presentation and rewrites the boxes of
its inits and segments where they differ from the reference muxer's fMP4, one change at a time or several, so
scripts/apple-mp3.sh can tell which difference AVPlayer refuses. Measurement only: mkvgo itself is not touched.

Changes (the reference muxer's value in brackets):
  flags   trex default_sample_flags to 0, and an audio trun without per-sample flags [trex 0, audio flags in tfhd]
  elst    the audio edit list's one entry to duration 0, media_time 0 [(0, 0)]
  mehd    mvex/mehd removed and the mvhd duration set to 0 [no mehd, duration 0]
  tfhd    tfhd default sample duration, size and flags from the fragment's first sample [flags 0x20038]
  trun0   trun version 0 [version 0]; refused when a composition offset is negative
  mdat32  the mdat header in its 32-bit size form instead of the 64-bit largesize one [32-bit]
"""
import os
import shutil
import struct
import sys

CONTAINERS = {b'moov', b'trak', b'mdia', b'minf', b'stbl', b'mvex', b'edts', b'moof', b'traf', b'dinf', b'udta'}
ALL = ['flags', 'elst', 'mehd', 'tfhd', 'trun0', 'mdat32']


def parse(d):
    out, p = [], 0
    while p + 8 <= len(d):
        size, t = struct.unpack('>I4s', d[p:p + 8])
        hdr = 8
        if size == 1:
            size, hdr = struct.unpack('>Q', d[p + 8:p + 16])[0], 16
        if size < hdr or p + size > len(d):
            raise ValueError('box %r at %d: size %d' % (t, p, size))
        body = d[p + hdr:p + size]
        out.append([t, parse(body) if t in CONTAINERS else body, hdr == 16])  # third: read in the 64-bit form
        p += size
    return out


def build(boxes):
    out = b''
    for t, body, large in boxes:
        payload = build(body) if isinstance(body, list) else body
        if large:
            out += struct.pack('>I4sQ', 1, t, 16 + len(payload)) + payload
        else:
            out += struct.pack('>I4s', 8 + len(payload), t) + payload
    return out


def find(boxes, t):
    return [b for b in boxes if b[0] == t]


def handler(trak):
    mdia = find(trak[1], b'mdia')[0][1]
    return find(mdia, b'hdlr')[0][1][8:12]


def patch_init(boxes, changes, kinds):
    moov = find(boxes, b'moov')[0][1]
    for trak in find(moov, b'trak'):
        tkhd = find(trak[1], b'tkhd')[0][1]
        tid = struct.unpack('>I', tkhd[12:16] if tkhd[0] == 0 else tkhd[20:24])[0]
        kinds[tid] = handler(trak)
        if 'elst' in changes and kinds[tid] == b'soun':
            for edts in find(trak[1], b'edts'):
                for elst in find(edts[1], b'elst'):
                    if elst[1][0] == 1:
                        elst[1] = elst[1][:4] + struct.pack('>IQqHH', 1, 0, 0, 1, 0)
                    else:
                        elst[1] = elst[1][:4] + struct.pack('>IIiHH', 1, 0, 0, 1, 0)
    if 'mehd' in changes:
        for mvex in find(moov, b'mvex'):
            mvex[1] = [b for b in mvex[1] if b[0] != b'mehd']
        mvhd = find(moov, b'mvhd')[0]
        b = bytearray(mvhd[1])
        if b[0] == 0:
            b[16:20] = b'\0' * 4
        else:
            b[24:32] = b'\0' * 8
        mvhd[1] = bytes(b)
    if 'flags' in changes:
        for mvex in find(moov, b'mvex'):
            for trex in find(mvex[1], b'trex'):
                trex[1] = trex[1][:20] + b'\0' * 4


def read_trun(b):
    version, flags = b[0], int.from_bytes(b[1:4], 'big')
    n = struct.unpack('>I', b[4:8])[0]
    q = 8
    offset = first = None
    if flags & 1:
        offset = struct.unpack('>i', b[q:q + 4])[0]; q += 4
    if flags & 4:
        first = b[q:q + 4]; q += 4
    samples = []
    for _ in range(n):
        s = {}
        for bit, name in ((0x100, 'dur'), (0x200, 'size'), (0x400, 'flags'), (0x800, 'cto')):
            if flags & bit:
                s[name] = b[q:q + 4]; q += 4
        samples.append(s)
    return version, flags, offset, first, samples


def write_trun(version, flags, offset, first, samples):
    out = bytes([version]) + flags.to_bytes(3, 'big') + struct.pack('>I', len(samples))
    if flags & 1:
        out += struct.pack('>i', offset)
    if flags & 4:
        out += first
    for s in samples:
        for bit, name in ((0x100, 'dur'), (0x200, 'size'), (0x400, 'flags'), (0x800, 'cto')):
            if flags & bit:
                out += s[name]
    return out


def patch_moof(moof, changes, kinds):
    for traf in find(moof[1], b'traf'):
        tfhd = find(traf[1], b'tfhd')[0]
        tid = struct.unpack('>I', tfhd[1][4:8])[0]
        audio = kinds.get(tid) == b'soun'
        for trun in find(traf[1], b'trun'):
            version, flags, offset, first, samples = read_trun(trun[1])
            if 'trun0' in changes:
                if flags & 0x800 and any(struct.unpack('>i', s['cto'])[0] < 0 for s in samples):
                    raise SystemExit('trun0: a negative composition offset, version 0 would change its meaning')
                version = 0
            if 'tfhd' in changes and samples:
                tf = int.from_bytes(tfhd[1][1:4], 'big')
                if tf & 0x38 == 0:
                    s0 = samples[0]
                    dur = s0.get('dur', b'\0\0\0\0')
                    size = s0.get('size', b'\0\0\0\0')
                    sflags = s0.get('flags') or (first if first is not None else b'\0\0\0\0')
                    if not audio and len(samples) > 1 and 'flags' in samples[1]:
                        sflags = samples[1]['flags']  # the first is the keyframe's; the default is the others'
                    body = tfhd[1][8:]
                    tail = body
                    tfhd[1] = bytes([tfhd[1][0]]) + (tf | 0x38).to_bytes(3, 'big') + tfhd[1][4:8] + tail + dur + size + sflags
            if 'flags' in changes and audio and flags & 0x400:
                default = samples[0]['flags'] if samples else b'\0\0\0\0'
                if all(s['flags'] == default for s in samples):
                    flags &= ~0x400
                    for s in samples:
                        del s['flags']
                    tf = int.from_bytes(tfhd[1][1:4], 'big')
                    if tf & 0x20:  # tfhd already holds a default (the tfhd change ran): it must be the samples' flags
                        tfhd[1] = tfhd[1][:-4] + default
                    else:
                        tfhd[1] = bytes([tfhd[1][0]]) + (tf | 0x20).to_bytes(3, 'big') + tfhd[1][4:] + default
            trun[1] = write_trun(version, flags, offset, first, samples)


def fix_offsets(moof, delta):
    for traf in find(moof[1], b'traf'):
        for trun in find(traf[1], b'trun'):
            version, flags, offset, first, samples = read_trun(trun[1])
            if flags & 1:
                trun[1] = write_trun(version, flags, offset + delta, first, samples)


def main():
    src, dst, changes = sys.argv[1], sys.argv[2], [c for c in sys.argv[3].split(',') if c]
    bad = [c for c in changes if c not in ALL]
    if bad:
        raise SystemExit('unknown change %s; known: %s' % (bad, ALL))
    if os.path.exists(dst):
        shutil.rmtree(dst)
    shutil.copytree(src, dst)
    names = sorted(os.listdir(dst))
    kinds = {}
    for name in names:
        if name.startswith('init') and name.endswith('.mp4'):
            path = os.path.join(dst, name)
            boxes = parse(open(path, 'rb').read())
            patch_init(boxes, changes, kinds)
            open(path, 'wb').write(build(boxes))
    for name in names:
        if name.endswith('.m4s'):
            path = os.path.join(dst, name)
            boxes = parse(open(path, 'rb').read())
            for i, moof in enumerate(boxes):
                if moof[0] != b'moof':
                    continue
                before = len(build([moof]))
                patch_moof(moof, changes, kinds)
                delta = len(build([moof])) - before
                mdat = boxes[i + 1] if i + 1 < len(boxes) and boxes[i + 1][0] == b'mdat' else None
                if 'mdat32' in changes and mdat is not None and mdat[2]:
                    mdat[2] = False
                    delta -= 8
                fix_offsets(moof, delta)
            open(path, 'wb').write(build(boxes))


if __name__ == '__main__':
    main()
