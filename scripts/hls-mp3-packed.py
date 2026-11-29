#!/usr/bin/env python3
"""hls-mp3-packed.py <hls dir> <out dir> [codecs] - PROTOTYPE, not a mkvgo feature: rewrites the MP3 audio renditions of an
mkvgo HLS presentation from fMP4 to packed audio (RFC 8216 3.4), the form Apple's HLS authoring spec lists for MP3, and
leaves the video in fMP4, in the same master.

Each audio segment becomes one .mp3 file: an ID3v2.4 tag holding a PRIV frame com.apple.streaming.transportStreamTimestamp
(the 33-bit 90 kHz time of its first frame, from the fMP4 segment's tfdt and the init's media timescale), then the MP3
frames of the segment's mdat, unchanged. The audio playlists lose their EXT-X-MAP; the master's MP3 codec string becomes
`codecs` (default mp4a.40.34, the string Apple's spec gives for MP3). Measures what players do with it
(scripts/apple-mp3.sh); nothing here is written by mkvgo itself."""
import os, re, shutil, struct, sys


def boxes(d, start=0, end=None):
    end = len(d) if end is None else end
    p = start
    while p + 8 <= end:
        size, typ = struct.unpack(">I4s", d[p:p + 8]); hdr = 8
        if size == 1:
            size, hdr = struct.unpack(">Q", d[p + 8:p + 16])[0], 16
        yield typ, p, p + hdr, p + size
        p += size


def child(d, typ, start, end):
    return next(((b, e) for t, _, b, e in boxes(d, start, end) if t == typ), None)


def timescale(init):
    d = open(init, "rb").read()
    moov = child(d, b"moov", 0, len(d)); trak = child(d, b"trak", *moov); mdia = child(d, b"mdia", *trak)
    b, _ = child(d, b"mdhd", *mdia)
    return struct.unpack(">I", d[b + 12:b + 16] if d[b] == 0 else d[b + 20:b + 24])[0]


def handler(init):
    d = open(init, "rb").read()
    moov = child(d, b"moov", 0, len(d)); trak = child(d, b"trak", *moov); mdia = child(d, b"mdia", *trak)
    b, _ = child(d, b"hdlr", *mdia)
    return d[b + 8:b + 12]


def sample_entry(init):
    d = open(init, "rb").read()
    i = d.find(b"esds")
    return d[i + 4 + 4:i + 4 + 64] if i > 0 else b""


def is_mp3(init):
    e = sample_entry(init)
    j = e.find(b"\x04")  # DecoderConfigDescriptor tag; OTI follows its length
    k = j + 1
    while k < len(e) and e[k] & 0x80:
        k += 1
    return k + 1 < len(e) and e[k + 1] in (0x69, 0x6B)


def syncsafe(n):
    return bytes([(n >> 21) & 0x7F, (n >> 14) & 0x7F, (n >> 7) & 0x7F, n & 0x7F])


def id3_timestamp(pts90k):
    data = b"com.apple.streaming.transportStreamTimestamp\x00" + struct.pack(">Q", pts90k & ((1 << 33) - 1))
    frame = b"PRIV" + syncsafe(len(data)) + b"\x00\x00" + data
    return b"ID3\x04\x00\x00" + syncsafe(len(frame)) + frame


def packed_segment(seg, ts):
    d = open(seg, "rb").read()
    moof = child(d, b"moof", 0, len(d)); traf = child(d, b"traf", *moof); tb, _ = child(d, b"tfdt", *traf)
    base = struct.unpack(">Q", d[tb + 4:tb + 12])[0] if d[tb] == 1 else struct.unpack(">I", d[tb + 4:tb + 8])[0]
    mb, me = child(d, b"mdat", 0, len(d))
    return id3_timestamp(base * 90000 // ts) + d[mb:me]


def main():
    src, out = sys.argv[1], sys.argv[2]
    codecs = sys.argv[3] if len(sys.argv) > 3 else "mp4a.40.34"
    if os.path.exists(out):
        shutil.rmtree(out)
    shutil.copytree(src, out)
    master = open(f"{out}/master.m3u8").read()
    for pl in re.findall(r'TYPE=AUDIO[^\n]*URI="([^"]+)"', master):
        text = open(f"{out}/{pl}").read()
        init = re.search(r'#EXT-X-MAP:URI="([^"]+)"', text).group(1)
        if handler(f"{out}/{init}") != b"soun" or not is_mp3(f"{out}/{init}"):
            continue
        ts = timescale(f"{out}/{init}")
        lines = []
        for line in text.splitlines():
            if line.startswith("#EXT-X-MAP:"):
                continue
            if line and not line.startswith("#"):
                mp3 = line[:-4] + ".mp3"
                open(f"{out}/{mp3}", "wb").write(packed_segment(f"{out}/{line}", ts))
                os.remove(f"{out}/{line}")
                line = mp3
            lines.append(line)
        open(f"{out}/{pl}", "w").write("\n".join(lines) + "\n")
        os.remove(f"{out}/{init}")
    master = re.sub(r"mp4a\.6[9B]", codecs, master)
    open(f"{out}/master.m3u8", "w").write(master)


if __name__ == "__main__":
    main()
