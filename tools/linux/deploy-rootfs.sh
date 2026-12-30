#!/usr/bin/env bash
# deploy-rootfs.sh — build the daemon and tools, then the root filesystem (tools/linux/mkrootfs.sh), and
# either keep the tarball (--out) or send it to a unit and optionally install it into the inactive slot.
#
#   tools/linux/deploy-rootfs.sh --out rootfs.tar.gz [--version vX.Y.Z]            build here, keep the file
#   HOST=<unit> tools/linux/deploy-rootfs.sh [--install] [--reboot] [--version vX.Y.Z] [--on-device]
#
# Where the root filesystem is built:
#   Linux (x86_64)   here, when qemu-user-static and binfmt-support are installed and Alpine's static apk
#                    is at ~/apk/apk.static (tools/fetch-inputs.py fetches it)
#   Windows          in WSL (Ubuntu) with the same packages, driven from Git Bash
#   otherwise        on the unit itself over SSH (macOS, or --on-device), which needs HOST
# mkrootfs.sh runs inside a user namespace so files can be owned by root without sudo.
#
# Environment: HOST (the unit; needed unless --out), KEY (the SSH key the unit accepts; default
# TECHO5_SSH_KEY, else ~/.ssh/id_ed25519), TECHO5_INPUTS (the Alpine minirootfs, apks312/ and models/;
# default inputs/ in this repository; tools/fetch-inputs.py), TZ_NAME (a new unit's zone until Home
# Assistant sets it; UTC), GO (go binary), WSL_DISTRO (Ubuntu), PREBUILT_DAEMON (the echod-arm or
# echod-arm-spot the "Build release binaries" GitHub Actions workflow built from this release's tag,
# vX.Y.Z or spot-vX.Y.Z with --version vX.Y.Z; skips building it here, so the rootfs carries exactly what
# CI attested instead of a local rebuild; needs gh), TECHO5_BUILD_DIR (on Linux, where the rootfs is built;
# ~/techo5-build; give each build its own to run them side by side).
set -euo pipefail

HOST=${HOST:-}
KEY=${KEY:-${TECHO5_SSH_KEY:-$HOME/.ssh/id_ed25519}}
INPUTS=${TECHO5_INPUTS:-$(cd "$(dirname "$0")/../.." && pwd)/inputs}
# The zone a unit starts on before Home Assistant tells it its own (feature/timezone); images meant
# for anyone keep UTC.
TZ_NAME=${TZ_NAME:-UTC}
GO=${GO:-go}
VERSION=${VERSION:-}
WSL_DISTRO=${WSL_DISTRO:-Ubuntu}
# Another device: BUILD_TAGS (the daemon's, e.g. spot) and DEVICE_OVERLAY (files laid over tools/linux/rootfs,
# with etc/techo5/device.conf). VENDOR_TGZ puts a LineageOS vendor/ tarball into the image, for
# development only: images are published without it, and a unit mounts its own (etc/techo5/boot.sh).
BUILD_TAGS=${BUILD_TAGS:-}
VENDOR_TGZ=${VENDOR_TGZ:-}
DEVICE_OVERLAY=${DEVICE_OVERLAY:-}
# KERNEL_IMAGE (athena, Skylight): the released boot image to carry in the rootfs; once the slot is good it
# goes to the kernel's partition (echod/internal/update/kernel). athena's is tools/linux/athena/kernel/build.sh's
# boot-athena.img, its amp tuning slot empty, and goes to the boot partition with the unit's own tuning; the
# Skylight's is tools/linux/skylight/kernel/build.sh's boot-skylight.img, and goes to recovery as it is.
# The ThinkSmart View's is tools/linux/thinksmart/kernel/build.sh's boot-thinksmart.img, and goes with
# the slot: the store's boot layer (tools/linux/thinksmart/lk2nd-ab) starts each slot with its own.
# The 2nd gen Show 5 on 6.18's (cronos618) is tools/linux/mt8163/kernel/build.sh's boot-cronos.img (the
# release kernel with the release init), carried as boot-cronos.img: the kernel and the module tree in
# this rootfs belong together, so the update writes it with the slot (kernel.Prepare). A cronos618 rootfs
# built without one only updates a unit whose kernel is the same. The 1st gen Show 5 on 6.18's (checkers618) is
# the same build.sh's BOARD=checkers, boot-checkers.img, with rootfs-modules-checkers.tar.gz; that image has
# no optional parts (below). The Echo Spot on 6.18's (rook618) is the
# same build.sh's boot-rook.img, carried as boot-rook.img, and belongs with the kernel id (KERNEL_ID_TGZ)
# in the same way.
# Without it the rootfs leaves the unit's kernel as it is.
KERNEL_IMAGE=${KERNEL_IMAGE:-}
INSTALL=; REBOOT=; ONDEVICE=; KEEP=
while [ $# -gt 0 ]; do
	case "$1" in
	--out) KEEP=$2; shift 2;;
	--install) INSTALL=1; shift;;
	--reboot) REBOOT=1; shift;;
	--version) VERSION=$2; shift 2;;
	--on-device) ONDEVICE=1; shift;;
	*) echo "unknown argument: $1" >&2; exit 1;;
	esac
done

# The Echo Spot on Linux 6.18 (DEVICE_OVERLAY=tools/linux/rook618/overlay, tools/linux/rook618/build-rootfs.sh):
# its kernel has no modules, so the root learns which kernel it is for from KERNEL_ID_TGZ
# (tools/linux/mt8163/kernel/build.sh's rootfs-kernelid-rook.tar.gz: etc/techo5/kernel-release and
# etc/techo5/kernel-build, nothing else). No --install: slotctl run from 4.9 installs into slots a and b only,
# and the 6.18 pair is written by the host's install tool or by slotctl running on 6.18. Checked before any
# build; KERNEL_IMAGE, when given, is checked against the kernel id further down.
if [ "$( (sed -n 's/^T5_BOARD=//p' "${DEVICE_OVERLAY:-/nonexistent}/etc/techo5/device.conf" 2>/dev/null || true) | tail -1)" = rook618 ]; then
	[ -z "$INSTALL" ] || { echo "--install is not for the rook618 image: it goes to /store/slots/618, never to slot a or b (use --out)" >&2; exit 1; }
	[ -n "${KERNEL_ID_TGZ:-}" ] && [ -f "$KERNEL_ID_TGZ" ] ||
		{ echo "the rook618 image needs KERNEL_ID_TGZ=<rootfs-kernelid-rook.tar.gz from the 6.18 kernel build>" >&2; exit 1; }
	kidl=$(tar -tzf "$KERNEL_ID_TGZ" 2>/dev/null | sed 's|^\./||' | grep -v '/$' | LC_ALL=C sort | tr '\n' ' ' || true)
	[ "$kidl" = "etc/techo5/kernel-build etc/techo5/kernel-release " ] ||
		{ echo "KERNEL_ID_TGZ must hold exactly etc/techo5/kernel-release and etc/techo5/kernel-build (has: ${kidl:-nothing})" >&2; exit 1; }
fi

# Every board on 6.18 is named. A 618 overlay this script does not know would build with none of the parts
# its board needs.
dboard=$( (sed -n 's/^T5_BOARD=//p' "${DEVICE_OVERLAY:-/nonexistent}/etc/techo5/device.conf" 2>/dev/null || true) | tail -1)
case "$dboard" in
cronos618|checkers618|crown618|rook618) ;;
*618) echo "unknown 6.18 board '$dboard' in $DEVICE_OVERLAY/etc/techo5/device.conf (known: cronos618, checkers618, crown618, rook618)" >&2; exit 1 ;;
esac

# The 1st gen Show 5 on 6.18 (DEVICE_OVERLAY=tools/linux/checkers618/overlay, tools/linux/checkers618/build-rootfs.sh)
# and the 1st gen Show 8 (crown618, the same way):
# nothing is optional. Released images for another board went out without the video decoder helper because this
# script only said so in passing, so for this one every part is looked for before anything is built, and the
# finished tarball is listed again (t5_checkers_parts). Only a tarball kept with --out can be checked that way.
# A part is there only with something in it, and techo5-ffmpeg64 must be a build with the filter hardware video
# needs: releases carried an older one.
CHECKERS_MODELS="okay_nabu hey_jarvis hey_mycroft alexa computer jarvis hey_friday glados hal marvin home_assistant"
if [ "$dboard" = checkers618 ] || [ "$dboard" = crown618 ]; then
	[ -n "$KEEP" ] && [ -z "$INSTALL" ] ||
		{ echo "the $dboard image is built with --out only (the finished tarball is checked); then install it with tools/install-$dboard.py, or slotctl on a unit on 6.18" >&2; exit 1; }
	[ -z "$BUILD_TAGS" ] || { echo "the $dboard image takes the Show's daemon: BUILD_TAGS must be empty, not '$BUILD_TAGS'" >&2; exit 1; }
	bin=$(cd "$(dirname "$0")/../.." && pwd)/bin
	missing=
	for f in techo5-aec-arm:tools/linux/build-aec.sh techo5-librespot-arm:tools/linux/build-librespot.sh \
		techo5-shairport-sync-arm:tools/linux/build-shairport-sync.sh techo5-nqptp-arm:tools/linux/build-shairport-sync.sh \
		techo5-ffmpeg-arm:tools/linux/build-ffmpeg.sh techo5-ffmpeg-arm64:tools/linux/build-ffmpeg-arm64.sh \
		tailscaled-arm64:tools/linux/build-tailscaled.sh tailscaled-arm64.LICENSE:tools/linux/build-tailscaled.sh \
		pryon_stream-arm:tools/vendorwake/build.sh techo5-gpu-arm:tools/gpu/build.sh \
		techo5-mesa-arm.tar.gz:tools/linux/build-mesa.sh techo5-vdec-arm:tools/vdec/build.sh; do
		[ -s "$bin/${f%%:*}" ] || missing="$missing
  bin/${f%%:*} (${f#*:})"
	done
	for m in $CHECKERS_MODELS; do
		for f in "$m.tflite" "$m.json"; do
			[ -s "$INPUTS/models/$f" ] || missing="$missing
  wake word model $f in $INPUTS/models (tools/fetch-inputs.py)"
		done
	done
	[ -z "${KERNEL_IMAGE:-}" ] || [ -s "$KERNEL_IMAGE" ] || missing="$missing
  KERNEL_IMAGE=$KERNEL_IMAGE (the 6.18 kernel build's boot-${dboard%618}.img)"
	if [ -z "${MODULES_TGZ:-}" ] || [ ! -f "$MODULES_TGZ" ]; then
		missing="$missing
  MODULES_TGZ (the 6.18 kernel build's rootfs-modules-${dboard%618}.tar.gz, BOARD=${dboard%618})"
	else
		mods=$(tar -tzf "$MODULES_TGZ" | sed 's|^\./||') || { echo "MODULES_TGZ is not a readable .tar.gz: $MODULES_TGZ" >&2; exit 1; }
		for m in extra/mt76x8_wlan.ko extra/btmtk.ko extra/btmtksdio.ko extra/mtk-vcodec-legacy.ko; do
			grep -Eqx "lib/modules/[^/]+/$m" <<<"$mods" || missing="$missing
  lib/modules/<release>/$m in MODULES_TGZ"
		done
		grep -qx etc/techo5/kernel-build <<<"$mods" || missing="$missing
  etc/techo5/kernel-build in MODULES_TGZ (the kernel's id)"
	fi
	[ -z "$missing" ] || { echo "the $dboard image has no optional parts; missing:$missing" >&2; exit 1; }
	grep -qa h264_mp4toannexb "$bin/techo5-ffmpeg-arm64" && grep -qa hevc_mp4toannexb "$bin/techo5-ffmpeg-arm64" ||
		{ echo "bin/techo5-ffmpeg-arm64 has no h264_mp4toannexb or hevc_mp4toannexb filter, so hardware video would not play: build it again with tools/linux/build-ffmpeg-arm64.sh" >&2; exit 1; }
fi

# t5_checkers_parts TARBALL: the finished checkers618 or crown618 image holds every part, else it is removed and the build
# fails (mkrootfs.sh copies most of these only when they were staged). Nothing for any other board.
t5_checkers_parts() {
	[ "$dboard" = checkers618 ] || [ "$dboard" = crown618 ] || return 0
	py=$(command -v python3 || command -v python) || { echo "checking the $dboard image needs python" >&2; rm -f "$1"; exit 1; }
	# The names that have something in them: a file of a size above zero, or a link that ends in one.
	list=$("$py" - "$1" <<'PY'
import posixpath, sys, tarfile
with tarfile.open(sys.argv[1]) as t:
    members = {(x.name[2:] if x.name.startswith("./") else x.name): x for x in t}
def full(name, hops=0):
    parts = name.split("/")
    for i in range(len(parts)):
        here = "/".join(parts[:i + 1])
        x = members.get(here)
        if x is not None and x.issym():
            base = "" if x.linkname.startswith("/") else posixpath.dirname(here)
            to = posixpath.normpath(posixpath.join(base, x.linkname.lstrip("/"), *parts[i + 1:]))
            return hops < 16 and full(to, hops + 1)
    x = members.get(name)
    if x is not None and x.islnk():
        return hops < 16 and full(x.linkname[2:] if x.linkname.startswith("./") else x.linkname, hops + 1)
    return x is not None and x.isfile() and x.size > 0
sys.stdout.write("".join(n + "\n" for n, x in members.items() if not x.isdir() and full(n)))
PY
	) || { echo "the built image could not be listed: $1" >&2; rm -f "$1"; exit 1; }
	missing=
	for f in usr/local/bin/{techo5,fbprobe,audioprobe,rebootto,btbridge,panelprobe,techo5-aec,techo5-librespot,techo5-shairport-sync,techo5-nqptp,techo5-ffmpeg,techo5-ffmpeg64,techo5-gpu,techo5-vdec,tailscaled} \
		usr/local/lib/techo5/{pryon_stream,vendorwake-exec,vendorwake.wasm.gz,wasm_exec.js} \
		usr/share/licenses/mesa/ etc/techo5/kernel-release etc/techo5/kernel-build lib/firmware/regulatory.db \
		${KERNEL_IMAGE:+usr/share/techo5/kernel/boot-${dboard%618}.img usr/share/techo5/kernel/boot-${dboard%618}.img.sha256}; do
		case "$f" in
		*/) grep -q "^$f." <<<"$list" || missing="$missing $f" ;;
		*) grep -qx "$f" <<<"$list" || missing="$missing $f" ;;
		esac
	done
	for f in extra/mt76x8_wlan.ko extra/btmtk.ko extra/btmtksdio.ko extra/mtk-vcodec-legacy.ko; do
		grep -Eqx "(usr/)?lib/modules/[^/]+/$f" <<<"$list" || missing="$missing $f"
	done
	for m in $CHECKERS_MODELS; do
		for f in "usr/share/techo5/models/$m.tflite" "usr/share/techo5/models/$m.json"; do
			grep -qx "$f" <<<"$list" || missing="$missing $f"
		done
	done
	# Every file of the Mesa the GPU helper loads.
	mesa=$(tar -tzf "$bin/techo5-mesa-arm.tar.gz" | sed 's|^\./||' | grep -v -e '/$' -e '^$') ||
		{ echo "bin/techo5-mesa-arm.tar.gz is not a readable .tar.gz with files in it" >&2; rm -f "$1"; exit 1; }
	while IFS= read -r f; do
		grep -qxF -- "$f" <<<"$list" || missing="$missing $f"
	done <<<"$mesa"
	[ -z "$missing" ] || { echo "the built $dboard image lacks:$missing" >&2; rm -f "$1"; exit 1; }
	for f in h264_mp4toannexb hevc_mp4toannexb; do
		{ tar -xzOf "$1" ./usr/local/bin/techo5-ffmpeg64 2>/dev/null || tar -xzOf "$1" usr/local/bin/techo5-ffmpeg64; } |
			grep -ac "$f" >/dev/null ||
			{ echo "the built $dboard image's techo5-ffmpeg64 has no $f filter: build bin/techo5-ffmpeg-arm64 again with tools/linux/build-ffmpeg-arm64.sh" >&2; rm -f "$1"; exit 1; }
	done
}

[ -n "$HOST" ] || [ -n "$KEEP" ] || { echo "HOST is not set: HOST=<the device's address> $0 ..., or $0 --out rootfs.tar.gz" >&2; exit 1; }
[ -z "$KEEP" ] || [ -z "$ONDEVICE" ] || { echo "--out builds on this computer; it does not go with --on-device" >&2; exit 1; }
# A tarball kept with --out is one to publish or install from: without the wake word models, a unit
# that starts from it answers to no word at all. Sending a build to a unit of one's own may skip them.
if [ -n "$KEEP" ] && ! ls "$INPUTS"/models/*.tflite >/dev/null 2>&1; then
	echo "no wake word models in $INPUTS/models: fetch them (tools/fetch-inputs.py) before building a rootfs with --out" >&2
	exit 1
fi
ROOT=$(cd "$(dirname "$0")/../.." && pwd)
# The version is stamped into the daemon and reported to Home Assistant, which offers an update
# whenever it differs from a release's, without asking which is newer. So the default has to rank:
# 0.0.0-dev.<commit>.<time> sits below every release, where "dev-<commit>-<time>" ranked nowhere at
# all and left the update card on for good (update.ValidVersion).
[ -n "$VERSION" ] || VERSION="0.0.0-dev.$(git -C "$ROOT" rev-parse --short HEAD).$(date +%Y%m%d%H%M)"
STAGE=$ROOT/bin/rootfs-stage
SSH=(ssh -i "$KEY" -o StrictHostKeyChecking=no "root@$HOST")

echo "== building for armv7 ($VERSION)"
export GOOS=linux GOARCH=arm GOARM=7 CGO_ENABLED=0
pkg=github.com/HuskerMinion/techo5/echod/internal/layout
commit=$(git -C "$ROOT" rev-parse --short HEAD)
# BUILD_DATE fixes the date stamped in the daemon, so two images built from one commit (the Show's and
# the Skylight's, made in one run) carry the same daemon, byte for byte.
date=${BUILD_DATE:-$(date -u +%Y-%m-%dT%H:%M:%SZ)}
mkdir -p "$ROOT/bin" # git-ignored, and missing in a clean checkout of a release tag
if [ -n "${PREBUILT_DAEMON:-}" ]; then
	# Only what CI built from this release's own tag (spot-vX.Y.Z for BUILD_TAGS=spot): anything else
	# carries another version, and Home Assistant would offer the update forever after it installed.
	tag=${BUILD_TAGS:+$BUILD_TAGS-}$VERSION
	gh attestation verify "$PREBUILT_DAEMON" --repo HuskerMinion/techo5 --source-ref "refs/tags/$tag" >/dev/null \
		|| { echo "$PREBUILT_DAEMON is not attested as built by CI from tag $tag" >&2; exit 1; }
	cp "$PREBUILT_DAEMON" "$ROOT/bin/echod-arm"
else
	(cd "$ROOT/echod" && "$GO" build -tags "$BUILD_TAGS" -trimpath -ldflags "-s -w -X $pkg.Version=$VERSION -X $pkg.GitCommit=$commit -X $pkg.BuildDate=$date" -o "$ROOT/bin/echod-arm" ./cmd/echod)
fi
# audioprobe lives in the daemon's module so it shares the daemon's ALSA code rather than a copy of it.
for c in fbprobe audioprobe rebootto btbridge; do
	m=$ROOT; [ -d "$ROOT/echod/cmd/$c" ] && m=$ROOT/echod
	(cd "$m" && "$GO" build -trimpath -ldflags "-s -w" -o "$ROOT/bin/$c-arm" "./cmd/$c")
done
# Amazon's wake engine's sandbox launcher (cmd/vendorwake-exec, #866), static armv7 as on the Dots (TECHO5
# tools/vendorwake/build.sh builds it with the same script); pryon_stream, the C helper it runs, comes prebuilt (below).
GO="$GO" bash "$ROOT/tools/vendorwake/build-exec.sh" "$ROOT/bin/vendorwake-exec-arm"
# The setup page's reader: the same extractor as WebAssembly, run in the owner's browser so a large Fire OS
# file is read on the owner's computer (cmd/vendorwake-wasm), with Go's loader for it.
(cd "$ROOT/echod" && GOOS=js GOARCH=wasm GOARM= CGO_ENABLED=0 "$GO" build -trimpath -ldflags "-s -w" -o "$ROOT/bin/vendorwake.wasm" ./cmd/vendorwake-wasm)
gzip -9 -n -f "$ROOT/bin/vendorwake.wasm"
cp "$("$GO" env GOROOT)/lib/wasm/wasm_exec.js" "$ROOT/bin/wasm_exec.js"
# panelprobe talks to the MT8163 vendor kernel's Panel Master, which answers only a 64-bit caller, so it
# is the one tool built for arm64 (64-bit on every board but an athena still on Amazon's 32-bit kernel, where it
# does not run; only the MT8163 boards have Panel Master at all). It is for #494.
(cd "$ROOT" && GOARCH=arm64 GOARM= "$GO" build -trimpath -ldflags "-s -w" -o "$ROOT/bin/panelprobe-arm64" ./cmd/panelprobe)
unset GOOS GOARCH GOARM CGO_ENABLED

echo "== staging"
rm -rf "$STAGE"
mkdir -p "$STAGE/bin" "$STAGE/tools" "$STAGE/overlay" "$STAGE/inputs/apks312"
cp "$ROOT/bin/echod-arm" "$STAGE/bin/techo5"
for c in fbprobe audioprobe rebootto btbridge; do cp "$ROOT/bin/$c-arm" "$STAGE/bin/$c"; done
cp "$ROOT/bin/panelprobe-arm64" "$STAGE/bin/panelprobe"
# The WebRTC echo canceller helper is C++ built separately (tools/linux/build-aec.sh in WSL); ship it when it is there.
[ -e "$ROOT/bin/techo5-aec-arm" ] && cp "$ROOT/bin/techo5-aec-arm" "$STAGE/bin/techo5-aec"
# The Spotify Connect receiver (librespot, Rust) is built separately too (tools/linux/build-librespot.sh in WSL).
[ -e "$ROOT/bin/techo5-librespot-arm" ] && cp "$ROOT/bin/techo5-librespot-arm" "$STAGE/bin/techo5-librespot"
# AirPlay 2's receiver and nqptp, the clock it needs (tools/linux/build-shairport-sync.sh, Linux or WSL): in
# every image, which the daemon runs where it can and keeps the classic receiver where it can't
# (feature/streaming). Not optional: an image without them would quietly be classic AirPlay only.
for b in techo5-shairport-sync techo5-nqptp; do
	[ -e "$ROOT/bin/$b-arm" ] || { echo "bin/$b-arm is missing: build it with tools/linux/build-shairport-sync.sh" >&2; exit 1; }
	cp "$ROOT/bin/$b-arm" "$STAGE/bin/$b"
	echo "== $b: sha256 $(sha256sum "$ROOT/bin/$b-arm" | cut -d' ' -f1)"
done
# The video player's decoder (ffmpeg, C, tools/linux/build-ffmpeg.sh in WSL), for the Show's and the Spot's video
# player (feature/video). Not optional: an image without it offers Video and plays nothing, so a build that
# lacks it stops here rather than ship that. Its SHA-256 is said, to check against the one build-ffmpeg.sh printed.
[ -e "$ROOT/bin/techo5-ffmpeg-arm" ] || { echo "bin/techo5-ffmpeg-arm is missing: build it with tools/linux/build-ffmpeg.sh (in WSL)" >&2; exit 1; }
cp "$ROOT/bin/techo5-ffmpeg-arm" "$STAGE/bin/techo5-ffmpeg"
echo "== ffmpeg: sha256 $(sha256sum "$ROOT/bin/techo5-ffmpeg-arm" | cut -d' ' -f1)"
# Tailscale's daemon (tools/linux/build-tailscaled.sh), for reaching the device from away (feature/tailscale,
# docs/tailscale.md): off until somebody gives it a key. Every image this script builds carries it, and its
# license (BSD-3-Clause) beside it. One static arm64 build serves them all, on their 64-bit kernels; on a
# 32-bit one (an athena on Amazon's kernel) the daemon doesn't offer it (feature/tailscale Available).
TS=$ROOT/bin/tailscaled-arm64
[ -e "$TS" ] && [ -e "$TS.LICENSE" ] || { echo "bin/tailscaled-arm64 (and its .LICENSE) is missing: build it with tools/linux/build-tailscaled.sh" >&2; exit 1; }
[ "$(od -An -tx1 -j4 -N1 "$TS" | tr -d ' ')" = 02 ] && [ "$(od -An -tu2 -j18 -N2 "$TS" | tr -d ' ')" = 183 ] && ! grep -q 'ld-musl-\|ld-linux-' "$TS" 	|| { echo "bin/tailscaled-arm64 is not a static aarch64 binary: build it with tools/linux/build-tailscaled.sh" >&2; exit 1; }
cp "$TS" "$STAGE/bin/tailscaled"
echo "== tailscaled: sha256 $(sha256sum "$TS" | cut -d' ' -f1)"
# athena and the Skylight carry the 64-bit build beside it (tools/linux/build-ffmpeg-arm64.sh in WSL: static,
# with H.265, VP8 and VP9), which the daemon runs on their 64-bit kernels; an athena on Amazon's 32-bit
# kernel keeps the one above. Not optional for them either, and checked for what it must be.
# No overlay (the Show's and the Spot's builds) is no board: sed's failure must not end the script (pipefail).
board=$( (sed -n 's/^T5_BOARD=//p' "${DEVICE_OVERLAY:-/nonexistent}/etc/techo5/device.conf" 2>/dev/null || true) | tail -1)
case "$board" in
athena|skylight|thinksmart|cronos618|checkers618|crown618)
	F64=$ROOT/bin/techo5-ffmpeg-arm64
	[ -e "$F64" ] || { echo "bin/techo5-ffmpeg-arm64 is missing: build it with tools/linux/build-ffmpeg-arm64.sh (in WSL); the $board image carries it" >&2; exit 1; }
	# An ELF64 for AArch64 (e_machine 183) with no interpreter: nothing of the 32-bit userspace can be linked.
	[ "$(od -An -tx1 -j4 -N1 "$F64" | tr -d ' ')" = 02 ] && [ "$(od -An -tu2 -j18 -N2 "$F64" | tr -d ' ')" = 183 ] 		&& ! grep -q 'ld-musl-\|ld-linux-' "$F64" 		|| { echo "bin/techo5-ffmpeg-arm64 is not a static aarch64 binary: build it with tools/linux/build-ffmpeg-arm64.sh" >&2; exit 1; }
	# cronos618's hardware video is unpacked by it: v1.6.85 and v1.6.86 carried a build from before these filters.
	if [ "$board" = cronos618 ] && ! { grep -aq h264_mp4toannexb "$F64" && grep -aq hevc_mp4toannexb "$F64"; }; then
		echo "bin/techo5-ffmpeg-arm64 is an old build with no h264_mp4toannexb or hevc_mp4toannexb: build it with tools/linux/build-ffmpeg-arm64.sh" >&2; exit 1
	fi
	cp "$F64" "$STAGE/bin/techo5-ffmpeg64"
	echo "== ffmpeg64: sha256 $(sha256sum "$F64" | cut -d' ' -f1)"
	;;
esac
# Amazon's wake engine (#866): the Shows and the Spot run it from the owner's own Fire OS backup or update
# file, as the Dots do from their Fire OS, so their images carry the two helpers in /usr/local/lib/techo5:
# pryon_stream (C, built with the Android NDK by tools/vendorwake/build.sh; prebuilt here as bin/pryon_stream-arm)
# and vendorwake-exec (Go, built above). Only the boards with an Amazon engine to run carry them: the MT8163
# Shows and the Spot (no T5_BOARD in their overlay), athena, cronos618, checkers618, crown618 and rook618; not the Skylight
# or the ThinkSmart.
case "$board" in ""|athena|cronos618|checkers618|crown618|rook618)
	P=$ROOT/bin/pryon_stream-arm
	[ -e "$P" ] || { echo "bin/pryon_stream-arm is missing: build it with tools/vendorwake/build.sh (needs the Android NDK) and copy out/pryon_stream there" >&2; exit 1; }
	# An ELF32 for ARM (class 1, e_machine 40): Amazon's engine on these boards is 32-bit.
	[ "$(od -An -tx1 -j4 -N1 "$P" | tr -d ' ')" = 01 ] && [ "$(od -An -tu2 -j18 -N2 "$P" | tr -d ' ')" = 40 ] \
		|| { echo "bin/pryon_stream-arm is not an armv7 binary: build it with tools/vendorwake/build.sh" >&2; exit 1; }
	mkdir -p "$STAGE/bin/vendorwake"
	cp "$P" "$STAGE/bin/vendorwake/pryon_stream"
	cp "$ROOT/bin/vendorwake-exec-arm" "$STAGE/bin/vendorwake/vendorwake-exec"
	cp "$ROOT/bin/vendorwake.wasm.gz" "$ROOT/bin/wasm_exec.js" "$STAGE/bin/vendorwake/"
	echo "== vendor wake: pryon_stream sha256 $(sha256sum "$P" | cut -d' ' -f1)"
	;;
esac
# athena's, the Skylight's, the 6.18 Shows' (cronos618, checkers618, crown618) and the 6.18 Echo Spot's (rook618, the same
# MT8163 Mali-T720 under panfrost) GPU helper and the lean Mesa it loads (tools/gpu/build.sh and
# tools/linux/build-mesa.sh, both armv7): with them echod draws the screen on the Mali-G72, G52 or T720 where the kernel has panfrost, and on the cores
# where it has not (hardware/screen). Shipped when both are there; one without the other is a mistake.
if [ "$board" = athena ] || [ "$board" = skylight ] || [ "$board" = cronos618 ] || [ "$board" = checkers618 ] || [ "$board" = crown618 ] || [ "$board" = rook618 ]; then
	G=$ROOT/bin/techo5-gpu-arm M=$ROOT/bin/techo5-mesa-arm.tar.gz
	if [ -e "$G" ] && [ -e "$M" ]; then
		# An ELF32 for ARM (class 1, e_machine 40), like the rest of the userspace
		[ "$(od -An -tx1 -j4 -N1 "$G" | tr -d ' ')" = 01 ] && [ "$(od -An -tu2 -j18 -N2 "$G" | tr -d ' ')" = 40 ] \
			|| { echo "bin/techo5-gpu-arm is not an armv7 binary: build it with tools/gpu/build.sh" >&2; exit 1; }
		cp "$G" "$STAGE/bin/techo5-gpu"
		cp "$M" "$STAGE/inputs/techo5-mesa.tar.gz"
		echo "== gpu: sha256 $(sha256sum "$G" | cut -d' ' -f1), mesa $(sha256sum "$M" | cut -d' ' -f1)"
	elif [ -e "$G" ] || [ -e "$M" ]; then
		echo "bin/techo5-gpu-arm and bin/techo5-mesa-arm.tar.gz go together: build both (tools/gpu/build.sh, tools/linux/build-mesa.sh)" >&2
		exit 1
	elif [ "$board" = cronos618 ]; then
		# Its hardware video is drawn by the GPU helper too (techo5-vdec below).
		echo "bin/techo5-gpu-arm and bin/techo5-mesa-arm.tar.gz are missing: build them with tools/gpu/build.sh and tools/linux/build-mesa.sh; the $board image carries them" >&2
		exit 1
	else
		echo "== no GPU helper (bin/techo5-gpu-arm, bin/techo5-mesa-arm.tar.gz): the screen is drawn on the cores"
	fi
fi
# The Shows and the Spot (no board: the MT8163 builds): the same helper over the Mesa with the kbase
# backend (build-mesa.sh --kbase), for the Mali-T720 behind Arm's own kernel driver, which their vendor
# kernel has instead of DRM. A unit without /dev/mali0 has the helper refuse, and draws on the cores.
if [ -z "$board" ]; then
	G=$ROOT/bin/techo5-gpu-arm M=$ROOT/bin/techo5-mesa-arm-kbase.tar.gz
	if [ -e "$G" ] && [ -e "$M" ]; then
		[ "$(od -An -tx1 -j4 -N1 "$G" | tr -d ' ')" = 01 ] && [ "$(od -An -tu2 -j18 -N2 "$G" | tr -d ' ')" = 40 ] \
			|| { echo "bin/techo5-gpu-arm is not an armv7 binary: build it with tools/gpu/build.sh" >&2; exit 1; }
		cp "$G" "$STAGE/bin/techo5-gpu"
		cp "$M" "$STAGE/inputs/techo5-mesa.tar.gz"
		echo "== gpu (kbase): sha256 $(sha256sum "$G" | cut -d' ' -f1), mesa $(sha256sum "$M" | cut -d' ' -f1)"
	elif [ -e "$G" ] || [ -e "$M" ]; then
		echo "bin/techo5-gpu-arm and bin/techo5-mesa-arm-kbase.tar.gz go together: build both (tools/gpu/build.sh, tools/linux/build-mesa.sh --kbase)" >&2
		exit 1
	else
		echo "== no GPU helper (bin/techo5-gpu-arm, bin/techo5-mesa-arm-kbase.tar.gz): the screen is drawn on the cores"
	fi
fi
# The 6.18 Show 5s' hardware video decoder helper (tools/vdec/build.sh, armv7, static): it runs the unit's
# own decoder libraries, which are not in the image (adopted into the store at boot, boot.sh). Without it the video
# player decodes on the cores. Not optional: v1.6.85 and v1.6.86 went out without it on the 2nd gen.
if [ "$board" = cronos618 ] || [ "$board" = checkers618 ] || [ "$board" = crown618 ]; then
	V=$ROOT/bin/techo5-vdec-arm
	[ -e "$V" ] || { echo "bin/techo5-vdec-arm is missing: build it with tools/vdec/build.sh (--cross on x86_64); the $board image carries it" >&2; exit 1; }
	[ "$(od -An -tx1 -j4 -N1 "$V" | tr -d ' ')" = 01 ] && [ "$(od -An -tu2 -j18 -N2 "$V" | tr -d ' ')" = 40 ] && ! grep -q 'ld-musl-\|ld-linux-' "$V" \
		|| { echo "bin/techo5-vdec-arm is not a static armv7 binary: build it with tools/vdec/build.sh" >&2; exit 1; }
	cp "$V" "$STAGE/bin/techo5-vdec"
	echo "== vdec: sha256 $(sha256sum "$V" | cut -d' ' -f1)"
fi
if [ "$board" = athena ]; then
	# The JPEG decoder (tools/jpeg/build.sh, armv7, static, libjpeg-turbo in it): photos and camera pictures
	# decode on it, and with image/jpeg in the daemon where it is not there (lib/fastjpeg).
	J=$ROOT/bin/techo5-jpeg-arm
	if [ -e "$J" ]; then
		[ "$(od -An -tx1 -j4 -N1 "$J" | tr -d ' ')" = 01 ] && [ "$(od -An -tu2 -j18 -N2 "$J" | tr -d ' ')" = 40 ] && ! grep -q 'ld-musl-\|ld-linux-' "$J" \
			|| { echo "bin/techo5-jpeg-arm is not a static armv7 binary: build it with tools/jpeg/build.sh" >&2; exit 1; }
		cp "$J" "$STAGE/bin/techo5-jpeg"
		echo "== jpeg: sha256 $(sha256sum "$J" | cut -d' ' -f1)"
	else
		echo "== no JPEG decoder (bin/techo5-jpeg-arm): pictures are decoded in the daemon"
	fi
fi
# The camera stream's H.264 encoder (tools/h264/build.sh, armv7, static, openh264 in it), on every board: the
# stream is H.264 with it, which UniFi Protect needs of an ONVIF camera, and RTP/JPEG without it
# (feature/camstream). A board without a camera never starts it.
H=$ROOT/bin/techo5-h264-arm
if [ -e "$H" ]; then
	[ "$(od -An -tx1 -j4 -N1 "$H" | tr -d ' ')" = 01 ] && [ "$(od -An -tu2 -j18 -N2 "$H" | tr -d ' ')" = 40 ] && ! grep -q 'ld-musl-\|ld-linux-' "$H" \
		|| { echo "bin/techo5-h264-arm is not a static armv7 binary: build it with tools/h264/build.sh" >&2; exit 1; }
	cp "$H" "$STAGE/bin/techo5-h264"
	echo "== h264: sha256 $(sha256sum "$H" | cut -d' ' -f1)"
else
	echo "== no H.264 encoder (bin/techo5-h264-arm): the camera streams RTP/JPEG"
fi
cp "$ROOT/tools/linux/slotctl" "$ROOT/tools/linux/bootctl" "$ROOT/tools/linux/techo5-lib.sh" "$ROOT/tools/linux/mkrootfs.sh" "$ROOT/tools/linux/packages-rootfs.txt" "$STAGE/tools/"
# EXTRA_PACKAGES: Alpine packages a device needs on top of the list (athena: busybox-extras, for udhcpd).
[ -n "${EXTRA_PACKAGES:-}" ] && printf '%s\n' $EXTRA_PACKAGES >> "$STAGE/tools/packages-rootfs.txt"
cp -r "$ROOT/tools/linux/rootfs/." "$STAGE/overlay/"
[ -n "$DEVICE_OVERLAY" ] && cp -r "$DEVICE_OVERLAY/." "$STAGE/overlay/"
mkdir -p "$STAGE/overlay/usr/share/licenses/tailscale" && cp "$TS.LICENSE" "$STAGE/overlay/usr/share/licenses/tailscale/LICENSE"
# The licenses of the other programs built from others' sources above (tools/linux/licenses: Shairport Sync,
# nqptp, librespot, FFmpeg, Mesa, libjpeg-turbo), beside Tailscale's; librespot's, Mesa's and libjpeg-turbo's
# only when the image carries them.
cp -r "$ROOT/tools/linux/licenses/." "$STAGE/overlay/usr/share/licenses/"
[ -e "$STAGE/bin/techo5-librespot" ] || rm -rf "$STAGE/overlay/usr/share/licenses/librespot"
[ -e "$STAGE/bin/techo5-gpu" ] || rm -rf "$STAGE/overlay/usr/share/licenses/mesa"
[ -e "$STAGE/bin/techo5-jpeg" ] || rm -rf "$STAGE/overlay/usr/share/licenses/libjpeg-turbo"
[ -e "$STAGE/bin/techo5-h264" ] || rm -rf "$STAGE/overlay/usr/share/licenses/openh264"
# TECHO5's own NOTICE: the open-source code, fonts, models and programs the image carries and their licenses.
mkdir -p "$STAGE/overlay/usr/share/licenses/techo5" && cp "$ROOT/NOTICE" "$STAGE/overlay/usr/share/licenses/techo5/NOTICE"
# The Show 5 2nd gen on Linux 6.18 (DEVICE_OVERLAY=tools/linux/cronos618/overlay): its own kernel's module tree
# (MODULES_TGZ, tools/linux/mt8163/kernel/build.sh's rootfs-modules-cronos.tar.gz) and the regulatory database
# (the wireless-regdb package, with its license). The 1st gen (checkers618) takes its own kernel's in the same
# way (rootfs-modules-checkers.tar.gz). No other board is changed by any of this.
if [ "$board" = cronos618 ] || [ "$board" = checkers618 ] || [ "$board" = crown618 ]; then
	[ -n "${MODULES_TGZ:-}" ] && [ -f "$MODULES_TGZ" ] || { echo "the $board image needs MODULES_TGZ=<rootfs-modules-${board%618}.tar.gz from the 6.18 kernel build>" >&2; exit 1; }
	cp "$MODULES_TGZ" "$STAGE/inputs/modules.tar.gz"
	printf '%s\n' wireless-regdb >> "$STAGE/tools/packages-rootfs.txt"
elif [ "$board" = rook618 ]; then
	# The Echo Spot on 6.18: the kernel's id instead of a module tree (checked at the start), and the
	# regulatory database for brcmfmac, as on cronos618.
	cp "$KERNEL_ID_TGZ" "$STAGE/inputs/kernel-id.tar.gz"
	printf '%s\n' wireless-regdb >> "$STAGE/tools/packages-rootfs.txt"
else
	rm -rf "$STAGE/overlay/usr/share/licenses/wireless-regdb"
fi
cp "$INPUTS"/alpine-minirootfs-*-armv7.tar.gz "$STAGE/inputs/"
[ -n "$VENDOR_TGZ" ] && cp "$VENDOR_TGZ" "$STAGE/inputs/vendor.tar.gz"
cp "$INPUTS"/apks312/wpa_supplicant-2.9-*.apk "$INPUTS"/apks312/libssl1.1-*.apk "$INPUTS"/apks312/libcrypto1.1-*.apk "$STAGE/inputs/apks312/"
# scripts must reach the device with LF endings whatever the checkout did
# (perl rather than sed -i, which macOS's sed spells differently)
for f in "$STAGE"/tools/*.sh "$STAGE"/tools/slotctl "$STAGE"/tools/bootctl "$STAGE"/tools/*.txt; do perl -pi -e 's/\r$//' "$f"; done
find "$STAGE/overlay" -type f -exec perl -pi -e 's/\r$//' {} +
# Wake word models ship in the image so a fresh unit answers to its default word; boot.sh copies
# them into the state directory when it is empty. They go in after the line endings are fixed:
# the models are binary, and stripping a CR before every LF byte corrupted three of four (v0.2.5).
if [ -d "$INPUTS/models" ]; then
	mkdir -p "$STAGE/overlay/usr/share/techo5/models"
	cp "$INPUTS"/models/*.tflite "$INPUTS"/models/*.json "$STAGE/overlay/usr/share/techo5/models/"
	rm -f "$STAGE/overlay/usr/share/techo5/models/terminator.tflite" "$STAGE/overlay/usr/share/techo5/models/terminator.json"
	for m in "$INPUTS"/models/*.tflite; do
		[ "$(basename "$m")" = terminator.tflite ] && continue
		cmp -s "$m" "$STAGE/overlay/usr/share/techo5/models/$(basename "$m")" || { echo "model copy differs: $m" >&2; exit 1; }
	done
fi

# The kernel goes in after the line endings are fixed too, and is checked as a whole released image.
if [ -n "$KERNEL_IMAGE" ]; then
	kboard=$( (sed -n 's/^T5_BOARD=//p' "$STAGE/overlay/etc/techo5/device.conf" 2>/dev/null || true) | tail -1)
	case "$kboard" in
	athena|skylight|thinksmart|cronos618|checkers618|crown618|rook618) ;;
	*) echo "KERNEL_IMAGE is for athena, the Skylight, the ThinkSmart View, a Show 5, the Show 8 1st gen or the Spot on 6.18: DEVICE_OVERLAY=tools/linux/<board>/overlay" >&2; exit 1;;
	esac
	PY=$(command -v python3 || command -v python) || { echo "KERNEL_IMAGE needs python to check the image" >&2; exit 1; }
	kname=$kboard
	check=$ROOT/tools/linux/$kboard/kernel/check-boot.py how=
	[ "$kboard" = thinksmart ] && check=$ROOT/tools/linux/thinksmart/kernel/pack.py how=check
	if [ "$kboard" = cronos618 ] || [ "$kboard" = checkers618 ] || [ "$kboard" = crown618 ] || [ "$kboard" = rook618 ]; then
		# The released image: the release init (--system) and the hardening baseline of its compiler.
		kname=${kboard%618}
		# A new kernel's modules (cronos, checkers, crown) or kernel id (rook, whose kernel has no modules) must say which build
		# they are for (the init refuses a slot whose etc/techo5/kernel-build is not the running kernel's "#N";
		# one without the file fits only "#1"), and it must be the id baked into this very boot image. The
		# listing is read into a variable first: `tar | grep -q` can die of SIGPIPE under pipefail.
		case "$kboard" in
		cronos618|checkers618|crown618) ktgz=$MODULES_TGZ kvar=MODULES_TGZ ;;
		rook618) ktgz=$KERNEL_ID_TGZ kvar=KERNEL_ID_TGZ ;;
		esac
		mlist=$(tar -tzf "$ktgz")
		mname=$(printf '%s\n' "$mlist" | grep -E '^(\./)?etc/techo5/kernel-build$' | head -n 1 || true)
		[ -n "$mname" ] ||
			{ echo "$kvar has no etc/techo5/kernel-build: rebuild it with the kernel (build.sh writes it); this slot could not boot the new kernel" >&2; exit 1; }
		mid=$(tar -xzOf "$ktgz" "$mname")
		mid=$(printf '%s\n' "$mid" | head -n 1 | tr -d ' \r\t')
		iid=$("$PY" "$ROOT/tools/linux/mt8163/kernel/kernel-build-id.py" "$KERNEL_IMAGE") ||
			{ echo "the build id of KERNEL_IMAGE could not be read" >&2; exit 1; }
		[ "$mid" = "$iid" ] ||
			{ echo "$kvar is for kernel build #$mid but KERNEL_IMAGE is build #$iid: they are not from the same build" >&2; exit 1; }
		kdir=$ROOT/tools/linux/mt8163/kernel
		"$PY" "$kdir/check-boot.py" --board "$kname" --system --baseline "$kdir/hardening-baseline-$kname-llvm.json" "$KERNEL_IMAGE" ||
			"$PY" "$kdir/check-boot.py" --board "$kname" --system --baseline "$kdir/hardening-baseline-$kname.json" "$KERNEL_IMAGE" ||
			{ echo "KERNEL_IMAGE is not a released $kname 6.18 boot image" >&2; exit 1; }
		# The Wi-Fi guard forces a restart, which on a kernel without patch 0080 can hang for good (techo5-lib.sh,
		# t5_wifi_guarded). The text is that patch's own message.
		if grep -qx 'WIFI_GUARD=1' "$STAGE/overlay/etc/techo5/device.conf"; then
			"$PY" "$ROOT/tools/linux/mt8163/kernel/kernel-build-id.py" --has 'watchdog armed for the restart' "$KERNEL_IMAGE" ||
				{ echo "device.conf has WIFI_GUARD=1 but KERNEL_IMAGE lacks patch 0080 (the watchdog armed across a restart)" >&2; exit 1; }
		fi
	else
		"$PY" "$check" $how "$KERNEL_IMAGE" || { echo "KERNEL_IMAGE is not a released $kboard boot image" >&2; exit 1; }
	fi
	mkdir -p "$STAGE/overlay/usr/share/techo5/kernel"
	cp "$KERNEL_IMAGE" "$STAGE/overlay/usr/share/techo5/kernel/boot-$kname.img"
	cmp -s "$KERNEL_IMAGE" "$STAGE/overlay/usr/share/techo5/kernel/boot-$kname.img" || { echo "kernel copy differs" >&2; exit 1; }
	sum=$(sha256sum "$KERNEL_IMAGE" | cut -d' ' -f1)
	echo "$sum  boot-$kname.img" > "$STAGE/overlay/usr/share/techo5/kernel/boot-$kname.img.sha256"
	echo "== kernel: sha256 $sum"
fi

OUT=/data/techo5-linux/techo5-rootfs-$VERSION.tar.gz
REMOTE=/data/techo5-linux/build
# Each run leaves its tarball on the unit (about 65 MB), and nothing took them away: on a unit with a
# small /data (the Smart Display 8's userdata is 1 GB) they filled it and the next upload stopped with
# "No space left on device". Before a new one goes up, the two newest are kept (the slots' own, as a
# rule) and the rest go.
prune_tarballs() {
	"${SSH[@]}" 'n=0; for f in $(ls -t /data/techo5-linux/techo5-rootfs-*.tar.gz 2>/dev/null); do
		n=$((n+1)); [ $n -le 2 ] || { rm -f "$f" && echo "== removed an old tarball from the unit: ${f##*/}"; }; done' || true
}
host_build=
case "$(uname -s)" in
Linux)
	[ -z "$ONDEVICE" ] && [ -e /proc/sys/fs/binfmt_misc/qemu-arm ] && [ -x "$HOME/apk/apk.static" ] && host_build=linux;;
MINGW*|MSYS*|CYGWIN*)
	# Git Bash on Windows: the build runs in WSL.
	[ -z "$ONDEVICE" ] && command -v wsl.exe >/dev/null 2>&1 \
		&& wsl.exe -d "$WSL_DISTRO" -- bash -c 'test -e /proc/sys/fs/binfmt_misc/qemu-arm -a -x "$HOME/apk/apk.static"' 2>/dev/null \
		&& host_build=wsl;;
esac
if [ -n "$KEEP" ] && [ -z "$host_build" ]; then
	echo "--out needs a local build: on Linux install qemu-user-static and binfmt-support and put apk.static at ~/apk/apk.static;" >&2
	echo "on Windows the same inside WSL. Elsewhere set HOST and build on the unit instead." >&2
	exit 1
fi

if [ "$host_build" = linux ]; then
	echo "== building the rootfs here"
	bash "$ROOT/tools/linux/wsl-build.sh" "$STAGE" "$VERSION" "$TZ_NAME" >/dev/null
	tarball=${TECHO5_BUILD_DIR:-$HOME/techo5-build}/rootfs.tar.gz
	[ -s "$tarball" ] || { echo "the build failed" >&2; exit 1; }
	if [ -n "$KEEP" ]; then
		mkdir -p "$(dirname "$KEEP")"; cp "$tarball" "$KEEP"; t5_checkers_parts "$KEEP"; echo "built: $KEEP"; exit 0
	fi
	echo "== shipping the rootfs to $HOST"
	"${SSH[@]}" "mkdir -p /data/techo5-linux"
	prune_tarballs
	scp -O -i "$KEY" -o StrictHostKeyChecking=no "$tarball" "root@$HOST:$OUT"
elif [ -n "$host_build" ]; then
	echo "== building the rootfs in WSL ($WSL_DISTRO)"
	# Git Bash's /e/... is WSL's /mnt/e/...; no Windows path crosses over (wsl.exe eats backslashes).
	stage_wsl=$(cygpath -u "$STAGE" | sed 's|^/\([a-zA-Z]\)/|/mnt/\L\1/|')
	# The build itself lives in tools/linux/wsl-build.sh: one script, no quoting across wsl.exe.
	helper=$(cygpath -u "$ROOT/tools/linux/wsl-build.sh" | sed 's|^/\([a-zA-Z]\)/|/mnt/\L\1/|')
	tarball=$(MSYS_NO_PATHCONV=1 wsl.exe -d "$WSL_DISTRO" -- bash "$helper" "$stage_wsl" "$VERSION" "$TZ_NAME" | tr -d '\r' | tail -1)
	[ -n "$tarball" ] || { echo "WSL build failed" >&2; exit 1; }
	if [ -n "$KEEP" ]; then
		mkdir -p "$(dirname "$KEEP")"; cp "$(printf '%s' "$tarball" | tr '\\' '/')" "$KEEP"; t5_checkers_parts "$KEEP"; echo "built: $KEEP"; exit 0
	fi
	echo "== shipping the rootfs to $HOST"
	"${SSH[@]}" "mkdir -p /data/techo5-linux"
	prune_tarballs
	scp -O -i "$KEY" -o StrictHostKeyChecking=no "$tarball" "root@$HOST:$OUT"
else
	echo "== shipping to $HOST"
	prune_tarballs
	"${SSH[@]}" "rm -rf $REMOTE/in && mkdir -p $REMOTE/in"
	tar -czf - -C "$STAGE" . | "${SSH[@]}" "tar -xzf - -C $REMOTE/in"

	echo "== building the rootfs on the device"
	"${SSH[@]}" "sh $REMOTE/in/tools/mkrootfs.sh -i $REMOTE/in -o $OUT -w $REMOTE -V $VERSION -z $TZ_NAME"
fi

if [ -n "$INSTALL" ]; then
	echo "== installing into the inactive slot"
	"${SSH[@]}" "PATH=/usr/local/sbin:\$PATH; slotctl install $OUT && slotctl status"
	if [ -n "$REBOOT" ]; then
		echo "== rebooting"
		"${SSH[@]}" "sync; reboot" || true
	fi
else
	echo "built: $OUT (on the device). Install with: slotctl install $OUT"
fi
