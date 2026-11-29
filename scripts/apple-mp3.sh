#!/usr/bin/env sh
# apple-mp3.sh - what AVPlayer makes of the audio renditions of mkvgo's HLS output (macOS only).
#
# ffmpeg encodes H.264 sources with AAC at 48 kHz and MP3 at 48 kHz (MPEG-1 audio, esds 0x6B, "mp4a.6B") and 22.05 kHz
# (MPEG-2 audio, esds 0x69, "mp4a.69"), mkvgo packages them as HLS, a local HTTP server serves them and AVPlayer plays
# each muted (scripts/apple-play.swift). Pinned, so the job turns red when either changes:
#   AAC   mkvgo's master and its audio playlist alone play;
#   MP3   mkvgo's master and its audio playlist alone fail at both rates: AVPlayer does not play MP3 in fMP4 (see
#         docs/streaming.md); a pass means Apple's player changed and the note is out of date.
# Printed only: the MP3 bytes under a master rewritten to "mp4a.40.34", and the reference muxer's fMP4 HLS. The
# reference muxer's MPEG-TS HLS with MP3 is the control: when AVPlayer does not play it, the runner cannot play and
# nothing else is judged. Printed beside it, as fMP4 controls: Apple's own fMP4 example stream (fetched from Apple)
# and the reference muxer's fMP4 HLS with AAC.
#
# Usage: sh scripts/apple-mp3.sh   (ffmpeg with libmp3lame and its AAC encoder, go, swiftc, python3 and curl on PATH)
set -eu

TMP=$(mktemp -d)
PORT=18791
APPLE_FMP4=https://devstreaming-cdn.apple.com/videos/streaming/examples/img_bipbop_adv_example_fmp4/master.m3u8
SRV=
cleanup() {
  [ -n "$SRV" ] && kill "$SRV" 2>/dev/null || true
  rm -rf "$TMP"
}
trap cleanup EXIT

echo "== build"
CGO_ENABLED=0 go build -o "$TMP/mkvgo" ./cmd/mkvgo
swiftc -O -o "$TMP/apple-play" scripts/apple-play.swift 2>"$TMP/swiftc.log" || { cat "$TMP/swiftc.log" >&2; exit 1; }

echo "== fixtures"
WWW="$TMP/www"
mkdir -p "$WWW"
for rate in 48000 22050; do
  ffmpeg -nostdin -v error -y -f lavfi -i "testsrc2=size=320x180:rate=25" -f lavfi -i "sine=frequency=440:sample_rate=$rate" \
    -t 20 -map 0:v -map 1:a -c:v libx264 -preset veryfast -g 50 -pix_fmt yuv420p -c:a libmp3lame -b:a 96k -ac 2 \
    "$TMP/mp3_$rate.mkv"
  "$TMP/mkvgo" to-hls "$TMP/mp3_$rate.mkv" -o "$WWW/mkvgo_$rate" -segment 4 >/dev/null 2>"$TMP/to-hls.log" || { cat "$TMP/to-hls.log" >&2; exit 1; }
  mkdir -p "$WWW/old_$rate"
  cp -R "$WWW/mkvgo_$rate/." "$WWW/old_$rate/"
  sed 's/mp4a\.6[9B]/mp4a.40.34/' "$WWW/mkvgo_$rate/master.m3u8" > "$WWW/old_$rate/master.m3u8"
done
ffmpeg -nostdin -v error -y -f lavfi -i "testsrc2=size=320x180:rate=25" -f lavfi -i "sine=frequency=440:sample_rate=48000" \
  -t 20 -map 0:v -map 1:a -c:v libx264 -preset veryfast -g 50 -pix_fmt yuv420p -c:a aac -b:a 96k -ac 2 "$TMP/aac_48000.mkv"
"$TMP/mkvgo" to-hls "$TMP/aac_48000.mkv" -o "$WWW/mkvgo_aac" -segment 4 >/dev/null 2>"$TMP/to-hls.log" || { cat "$TMP/to-hls.log" >&2; exit 1; }
# The same AAC and 48 kHz MP3 sources with their tracks flagged default, as a real film's are: the fixtures above
# leave the flag off, and mkvgo writes track_enabled in tkhd from it.
for codec in aac libmp3lame; do
  ffmpeg -nostdin -v error -y -f lavfi -i "testsrc2=size=320x180:rate=25" -f lavfi -i "sine=frequency=440:sample_rate=48000" \
    -t 20 -map 0:v -map 1:a -c:v libx264 -preset veryfast -g 50 -pix_fmt yuv420p -c:a "$codec" -b:a 96k -ac 2 \
    -disposition:v:0 default -disposition:a:0 default "$TMP/default_$codec.mkv"
  "$TMP/mkvgo" to-hls "$TMP/default_$codec.mkv" -o "$WWW/default_$codec" -segment 4 >/dev/null 2>"$TMP/to-hls.log" || { cat "$TMP/to-hls.log" >&2; exit 1; }
done
# mkvgo's AAC presentation rewritten where its boxes differ from the reference muxer's (scripts/apple-fmp4-variants.py):
# all the differences at once, each alone, and all but one, to tell which one AVPlayer refuses.
SIX=flags,elst,mehd,tfhd,trun0
SEVEN=$SIX,mdat32
variant() { python3 scripts/apple-fmp4-variants.py "$WWW/$1" "$WWW/$2" "$3"; }
variant default_aac var_six "$SIX"
variant default_aac var_seven "$SEVEN"
variant default_libmp3lame var_mp3_seven "$SEVEN"
for c in flags elst mehd tfhd trun0 mdat32; do
  variant default_aac "var_only_$c" "$c"
  variant default_aac "var_but_$c" "$(echo "$SEVEN" | tr ',' '\n' | grep -vx "$c" | paste -sd, -)"
done
mkdir -p "$WWW/ref_fmp4_aac"
ffmpeg -nostdin -v error -y -i "$TMP/aac_48000.mkv" -c copy -f hls -hls_segment_type fmp4 -hls_time 4 \
  -hls_playlist_type vod -master_pl_name master.m3u8 "$WWW/ref_fmp4_aac/index.m3u8"
for kind in mpegts fmp4; do
  mkdir -p "$WWW/ref_$kind"
  ffmpeg -nostdin -v error -y -i "$TMP/mp3_48000.mkv" -c copy -f hls -hls_segment_type "$kind" -hls_time 4 \
    -hls_playlist_type vod -master_pl_name master.m3u8 "$WWW/ref_$kind/index.m3u8"
done

failed=0
announced() { # announced <case> <string> : the master must name what the case says it tests
  if ! grep -q "CODECS=\"[^\"]*$2[,\"]" "$WWW/$1/master.m3u8"; then
    echo "  FAIL $1: the master does not announce $2:"; grep 'STREAM-INF' "$WWW/$1/master.m3u8" | sed 's/^/    /'; failed=1
  fi
}
announced mkvgo_aac mp4a.40.2
announced mkvgo_48000 mp4a.6B
announced mkvgo_22050 mp4a.69
announced old_48000 mp4a.40.34
announced old_22050 mp4a.40.34

python3 -m http.server "$PORT" --bind 127.0.0.1 --directory "$WWW" >"$TMP/http.log" 2>&1 &
SRV=$!
i=0
until curl -sf -o /dev/null "http://127.0.0.1:$PORT/ref_mpegts/master.m3u8"; do
  i=$((i + 1)); [ "$i" -lt 50 ] || { echo "the local server did not answer" >&2; cat "$TMP/http.log" >&2; exit 1; }
  sleep 0.2
done

echo "== Content-Type the test server sends"
for f in mkvgo_aac/master.m3u8 mkvgo_aac/audio1.m3u8 mkvgo_aac/init.mp4 mkvgo_aac/seg00001.m4s ref_fmp4_aac/init.mp4 ref_fmp4_aac/index0.m4s; do
  echo "  $f: $(curl -s -o /dev/null -w '%{http_code} %{content_type}' "http://127.0.0.1:$PORT/$f")"
done

play() { # play <plays|fails|info> <label> <path or URL> : plays it (a path under the test server) for 8 s, sets $verdict
  case "$3" in http*) url=$3 ;; *) url="http://127.0.0.1:$PORT/$3" ;; esac
  line=$("$TMP/apple-play" "$url" 8 2>&1 | tail -1)
  verdict=${line%%|*}
  codecs=
  case "$3" in http*) ;; */master.m3u8) codecs=$(grep -o 'CODECS="[^"]*"' "$WWW/$3" | head -1 || true) ;; esac
  case "$1:$verdict" in
    plays:ok | info:ok) mark="OK plays" ;;
    fails:ok) mark="FAIL plays, expected to fail: AVPlayer changed, update the note in docs/streaming.md"; failed=1 ;;
    fails:*) mark="OK fails as expected" ;;
    plays:*) mark="FAIL does not play"; failed=1 ;;
    *) mark="no" ;;
  esac
  echo "  $mark - $2 ($3${codecs:+, $codecs}): $verdict (${line#*|})"
}
echo "== AVPlayer, controls"
play info "reference muxer, MPEG-TS with MP3" ref_mpegts/master.m3u8
ts=$verdict
play info "Apple's fMP4 example stream" "$APPLE_FMP4"
play info "reference muxer, fMP4 with AAC" ref_fmp4_aac/master.m3u8
if [ "$ts" != ok ]; then
  echo "apple-mp3: FAILED, AVPlayer does not play the control on this runner: nothing else is judged" >&2
  exit 1
fi
echo "== AVPlayer, mkvgo's HLS with AAC: plays"
play plays "mkvgo AAC 48 kHz, master" mkvgo_aac/master.m3u8
play plays "mkvgo AAC 48 kHz, audio playlist alone" mkvgo_aac/audio1.m3u8
echo "== AVPlayer, mkvgo's HLS with MP3: fails"
play fails "mkvgo MP3 48 kHz, master" mkvgo_48000/master.m3u8
play fails "mkvgo MP3 48 kHz, audio playlist alone" mkvgo_48000/audio1.m3u8
play fails "mkvgo MP3 22.05 kHz, master" mkvgo_22050/master.m3u8
play fails "mkvgo MP3 22.05 kHz, audio playlist alone" mkvgo_22050/audio1.m3u8
echo "== AVPlayer, printed only"
play info "mkvgo MP3 48 kHz bytes, master rewritten" old_48000/master.m3u8
play info "mkvgo MP3 22.05 kHz bytes, master rewritten" old_22050/master.m3u8
play info "reference muxer, fMP4" ref_fmp4/master.m3u8
echo "== AVPlayer, printed only: sources with their tracks flagged default"
play info "mkvgo AAC 48 kHz, default tracks, master" default_aac/master.m3u8
play info "mkvgo AAC 48 kHz, default tracks, audio playlist alone" default_aac/audio1.m3u8
play info "mkvgo MP3 48 kHz, default tracks, master" default_libmp3lame/master.m3u8
play info "mkvgo MP3 48 kHz, default tracks, audio playlist alone" default_libmp3lame/audio1.m3u8
echo "== AVPlayer, printed only: mkvgo's AAC (default tracks) with its boxes aligned on the reference muxer"
play info "the six differences (flags elst mehd tfhd trun0), master" var_six/master.m3u8
play info "the six differences, audio playlist alone" var_six/audio1.m3u8
play info "the seven (six + mdat32), master" var_seven/master.m3u8
play info "the seven, audio playlist alone" var_seven/audio1.m3u8
for c in flags elst mehd tfhd trun0 mdat32; do
  play info "$c alone, audio playlist alone" "var_only_$c/audio1.m3u8"
done
for c in flags elst mehd tfhd trun0 mdat32; do
  play info "the seven but $c, audio playlist alone" "var_but_$c/audio1.m3u8"
done
play info "MP3 48 kHz (default tracks), the seven, master" var_mp3_seven/master.m3u8
play info "MP3 48 kHz (default tracks), the seven, audio playlist alone" var_mp3_seven/audio1.m3u8
[ "$failed" = 0 ] || { echo "apple-mp3: FAILED" >&2; exit 1; }
echo "apple-mp3: ALL PASS"
