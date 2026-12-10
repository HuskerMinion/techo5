#!/bin/bash
# Skins: every preview, in every skin, as a list of hashes, so a change that should not move a skin's
# look (the skins rewritten as packs) can be shown to move none.
#
# It renders the whole preview catalog (Show and Spot) once per skin with PREVIEW_SKIN, hashes each
# image and writes one line per image, "<skin>\t<device>/<file>\t<sha256>" (tabs, as some file names have spaces), sorted, to the file named.
# Run it at the commit before and the one after, then diff the two lists: any line that differs names
# a screen that changed. Too slow for the release gate (a full render per skin and device); it is a
# check to run by hand while skins are reworked.
#
# Usage, from the repo root, with the Go toolchain on PATH:
#   bash tools/golden/skins.sh out.txt [skin ...]    # default: every skin and None
set -u
out=${1:?usage: skins.sh out.txt [skin ...]}
shift
skins=("$@")
[ ${#skins[@]} -eq 0 ] && skins=(none lcars eink synthwave hal9000 c64 techo5basic prairie controlroom bigplain earthrise fieldnotes jarvis)
tmp="$(mktemp -d)"
trap 'rm -rf "$tmp"' EXIT
: >"$tmp/all"
for sk in "${skins[@]}"; do
	v=$sk
	[ "$v" = none ] && v=
	mkdir -p "$tmp/$sk/show" "$tmp/$sk/spot"
	echo "skins: rendering $sk..."
	# Some of the package's tests check the plain look and fail in a skin; the previews are drawn
	# either way, so only a build that fails stops the run.
	(cd echod && PREVIEW_SKIN=$v SHOW_PREVIEW="$tmp/$sk/show" go test ./internal/feature/display >"$tmp/log" 2>&1)
	if grep -q 'build failed\|setup failed' "$tmp/log"; then echo "skins: the Show build in $sk failed"; exit 2; fi
	(cd echod && PREVIEW_SKIN=$v SPOT_PREVIEW="$tmp/$sk/spot" go test -tags spot ./internal/feature/display >"$tmp/log" 2>&1)
	if grep -q 'build failed\|setup failed' "$tmp/log"; then echo "skins: the Spot build in $sk failed"; exit 2; fi
	echo "skins: $sk: $(find "$tmp/$sk" -name '*.png' | wc -l) screens, $(grep -c '^--- FAIL' "$tmp/log") Spot tests failing in it"
	# TECHO5 BASIC's free memory is held still in the previews when PREVIEW_SKIN is set
	# (skin_preview_test.go); the c64-techo5basic preview reads it as drawn, so it is left out.
	(cd "$tmp/$sk" && find show spot -name '*.png' ! -name '*techo5basic*' -exec sha256sum {} +) |
		awk -v sk="$sk" '{h = $1; sub(/^[0-9a-f]+  /, ""); print sk "\t" $0 "\t" h}' >>"$tmp/all"
	rm -rf "${tmp:?}/$sk"
done
sort "$tmp/all" >"$out"
echo "skins: $(wc -l <"$out") screens hashed into $out"
