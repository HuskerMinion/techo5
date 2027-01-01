#!/bin/sh
# test_stream.sh - host unit tests for the access-unit splitter, SPS reader, MM21 de-tiler and MD5 (stream.c).
# With ffprobe and the test streams present it also checks the AU count and picture size against ffprobe.
#   tools/vdec/test_stream.sh [stream...]    (default: the cronos-vdec test streams if they exist)
set -eu
D=$(CDPATH= cd -- "$(dirname "$0")" && pwd)
T=$(mktemp -d)
trap 'rm -rf "$T"' EXIT
cc -O1 -g -fsanitize=undefined -fno-sanitize-recover=undefined -Wall -Wextra -o "$T/ts" "$D/test_stream.c" "$D/stream.c"
# The NEON paths (the half-size de-tile) run here too, under qemu-arm, when an armhf compiler and qemu-arm are present.
if command -v arm-linux-gnueabihf-gcc >/dev/null 2>&1 && command -v qemu-arm >/dev/null 2>&1; then
	arm-linux-gnueabihf-gcc -static -O2 -mfpu=neon -mfloat-abi=hard -Wall -Wextra -o "$T/ts-arm" "$D/test_stream.c" "$D/stream.c"
	qemu-arm "$T/ts-arm" | tail -1 | grep -q '^PASS$' || { echo "FAIL: NEON build under qemu-arm" >&2; exit 1; }
	echo "PASS (NEON build under qemu-arm)"
fi
if [ $# -eq 0 ]; then
	if [ -z "${VDEC_STREAMS:-}" ]; then echo "SKIP streams: none given (give test streams or set VDEC_STREAMS to their folder)"; exit 0; fi
	set -- "$VDEC_STREAMS"/*.h26[45]
fi
FILES=
for f in "$@"; do [ -f "$f" ] && FILES="$FILES $f"; done
# shellcheck disable=SC2086
OUT=$("$T/ts" $FILES)
echo "$OUT"
echo "$OUT" | tail -1 | grep -q '^PASS$' || exit 1
command -v ffprobe >/dev/null 2>&1 || exit 0
for f in $FILES; do
	want=$(ffprobe -v error -count_packets -select_streams v -show_entries stream=nb_read_packets,width,height -of csv=p=0 "$f")
	n=${want##*,}; wh=${want%,*}
	got=$(echo "$OUT" | grep -F "$f:" | sed 's/.*aus=\([0-9]*\).* pic=\(.*\)$/\1 \2/')
	[ "$got" = "$n ${wh%%,*}x${wh##*,}" ] || { echo "FAIL: $f: ours '$got', ffprobe '$n ${wh%%,*}x${wh##*,}'" >&2; exit 1; }
done
echo "PASS (ffprobe agrees on AU count and picture size)"
