#!/bin/bash
# Skins: every preview, in every skin, as a list of hashes, so a change that should not move a skin's
# look (the skins rewritten as packs) can be shown to move none.
#
# It renders the whole preview catalog (Show and Spot) once per skin with PREVIEW_SKIN, hashes each
# image and writes one line per image, "<skin> <device>/<file> <sha256>", sorted, to the file named.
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
[ ${#skins[@]} -eq 0 ] && skins=(none lcars eink synthwave hal9000 c64 techo5basic prairie controlroom bigplain earthrise)
tmp="$(mktemp -d)"
trap 'rm -rf "$tmp"' EXIT
: >"$tmp/all"
for sk in "${skins[@]}"; do
	v=$sk
	[ "$v" = none ] && v=
	mkdir -p "$tmp/$sk/show" "$tmp/$sk/spot"
	echo "skins: rendering $sk..."
	if ! (cd echod && PREVIEW_SKIN=$v SHOW_PREVIEW="$tmp/$sk/show" go test ./internal/feature/display >/dev/null 2>&1); then
		echo "skins: the Show render in $sk failed"; exit 2
	fi
	if ! (cd echod && PREVIEW_SKIN=$v SPOT_PREVIEW="$tmp/$sk/spot" go test -tags spot ./internal/feature/display >/dev/null 2>&1); then
		echo "skins: the Spot render in $sk failed"; exit 2
	fi
	# The c64-techo5basic screen reads this machine's memory as it is drawn, so it is never the same twice.
	(cd "$tmp/$sk" && find show spot -name '*.png' ! -name '*techo5basic*' -exec sha256sum {} +) |
		awk -v sk="$sk" '{print sk, $2, $1}' >>"$tmp/all"
	rm -rf "${tmp:?}/$sk"
done
sort "$tmp/all" >"$out"
echo "skins: $(wc -l <"$out") screens hashed into $out"
