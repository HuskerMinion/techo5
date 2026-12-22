#!/bin/bash
# build-shairport-sync.sh — cross-compile shairport-sync with AirPlay 2, and nqptp, the clock it needs, for the
# devices: musl, armv7 by default, or arm64 with -a arm64 (the images whose userland is 64-bit: the Echo Dot
# 4th gen and the Echo Pop on Linux 6.18). Runs in WSL (or any Linux) with zig as the cross compiler, against
# an Alpine root of that architecture that holds the libraries shairport-sync links to:
#
#   sudo apt install autoconf automake libtool pkg-config xxd libplist-utils   # or your distribution's
#   tools/linux/build-shairport-sync.sh [-a armv7|arm64] [-o DIR]
#
# It writes techo5-shairport-sync-arm and techo5-nqptp-arm, or with -a arm64 the two named -arm64.
#
# Alpine's shairport-sync is built without AirPlay 2, and Alpine has no nqptp, so the image's classic receiver
# (packages-rootfs.txt) can't be grouped with other speakers on an iPhone. These two can: the daemon runs them
# where the image carries them, and the classic one where it doesn't or they won't start (feature/streaming).
#
# Built rather than emulated, as build-librespot.sh is: a cross build is far faster than one under QEMU, and
# needs no binfmt. zig compiles for musl; the Alpine root (the minirootfs from TECHO5_INPUTS, with
# Alpine's -dev packages added by apk, which checks them against the index's signature) gives it the
# headers and libraries to link to, the same ones the image carries.
#
# AirPlay 2 decodes with FFmpeg. Alpine's FFmpeg would bring more than 100 MB of codecs and their libraries
# into the image, so a small one is built here instead and linked in statically: the ALAC and AAC decoders
# and swresample, which is all shairport-sync uses. What shairport-sync links to dynamically is then
# libplist, libsodium, libgcrypt (with libgpg-error), libuuid, and what the classic receiver already uses
# (avahi, OpenSSL's libcrypto, soxr, libconfig, popt), all from packages-rootfs.txt. nqptp is static.
#
# Each source is checked against the SHA-256 below before it is built: shairport-sync and nqptp as GitHub
# serves their release tags, ffmpeg as ffmpeg.org serves its release (the sum build-ffmpeg.sh checks too).
# nqptp and shairport-sync talk through shared memory whose layout each names by a version (smi11 here),
# so the two are only ever moved on together.
#
# Three changes are made to shairport-sync, all beside this script and applied in this order:
#
# shairport-sync-stdout-delay.patch gives its stdout backend a delay(), which it has none of. The daemon says in
# a file (SPS_STDOUT_DELAY_FILE) how much of what it read is still to be heard; with that and what waits unread
# in the pipe, shairport-sync keeps in step with the other speakers on its own, as with a sound card, rather
# than by a fixed offset.
#
# shairport-sync-ssrc0-fallback.patch (iVolt1's, from issue #468) plays Music Assistant's buffered AirPlay 2
# stream, whose sender sends SSRC 0 on every packet and 16-bit sequence numbers: while a session has sent no
# real SSRC, the format comes from SETUP's audioFormat and flushes are compared in 16 bits. The first real SSRC
# turns that off, so Apple senders are handled as before. It goes once Music Assistant releases older than
# its fixed sender (airplay-cli 0.5.11) have had time to go.
#
# shairport-sync-ma-format.patch is upstream's fix for that fixed sender, backported from the development
# branch (commit deb83848, upstream issue 2319; TECHO5 issue #664): it sends ALAC 44.1 kHz/16-bit, its
# default, as SSRC 0x12000000, which 5.6.3 drops as unknown, so it played as silence. It goes when 5.6.4
# is tagged and this script moves to it.
#
# One change is made to nqptp: nqptp-run-as-user.patch, beside this script, adds -u <user>. nqptp needs
# root only to bind PTP's ports (319 and 320); with -u it then becomes that user, with its groups, before it
# reads anything from the network, as nqptp already does on OpenBSD. The daemon runs it with -u streaming.
# (Capabilities would do it too, but the Dot's 3.18 kernel has no ambient ones, and a file capability does
# not survive the rootfs tarball.)
#
# Environment:
#   TECHO5_INPUTS  where the Alpine minirootfs of the architecture is (default: inputs/ in this repository;
#                  with -a arm64, inputs-churro/, the name of techo5-dot's aarch64 inputs)
#   APK            a static apk for this machine (default ~/apk/apk.static, as build-ffmpeg.sh uses)
#   WORK           scratch (default ~/shairport-sync-build, or ~/shairport-sync-build-arm64; each holds one
#                  architecture's Alpine root, so give each its own; ROOTS=fresh makes it again)
#   J              parallel jobs (default: the number of CPUs)
set -euo pipefail
ROOT=${TECHO5_ROOT:-$(cd "$(dirname "$0")/../.." && pwd)}
APK=${APK:-$HOME/apk/apk.static}
J=${J:-$(nproc)}
OUT=$ROOT/bin
SPS_VERSION=5.6.3
SPS_SHA256=670f9cefdb9c2d70f7df71890e63ab0a31d08a815dd0734245d935bfd01e766e
NQPTP_VERSION=1.2.9
NQPTP_SHA256=6aa1d73b8ee760bf19378c319db0d0537a867ff961764b150e19f87d96a02210
FF_VERSION=8.1.2
FF_SHA256=464beb5e7bf0c311e68b45ae2f04e9cc2af88851abb4082231742a74d97b524c
# What shairport-sync is linked against, from Alpine.
DEV_PACKAGES="musl-dev libplist-dev libsodium-dev libgcrypt-dev util-linux-dev libconfig-dev popt-dev openssl-dev avahi-dev soxr-dev"
ALPINE=armv7
while [ $# -gt 0 ]; do
	case "$1" in
	-o) OUT=$2; shift 2;;
	-a) ALPINE=${2:-}; shift 2;;
	*) echo "unknown argument: $1" >&2; exit 1;;
	esac
done
# What differs between the two: Alpine's name, zig's and configure's target, FFmpeg's name, the compilers'
# names, the outputs' suffix, and the folders used by default.
case "$ALPINE" in
armv7)
	TRIPLE=arm-linux-musleabihf FFARCH=arm SUFFIX=arm CCBIN=armcc CXXBIN=armcxx
	INPUTS=${TECHO5_INPUTS:-$ROOT/inputs}
	WORK=${WORK:-$HOME/shairport-sync-build}
	;;
arm64|aarch64)
	ALPINE=aarch64
	TRIPLE=aarch64-linux-musl FFARCH=aarch64 SUFFIX=arm64 CCBIN=a64cc CXXBIN=a64cxx
	INPUTS=${TECHO5_INPUTS:-$ROOT/inputs-churro}
	WORK=${WORK:-$HOME/shairport-sync-build-arm64}
	;;
*) echo "-a takes armv7 or arm64, not '$ALPINE'" >&2; exit 1;;
esac

for z in "$HOME"/zig/zig-*/; do [ -x "$z/zig" ] && PATH="$z:$PATH"; done
command -v zig >/dev/null || { echo "zig is not on PATH" >&2; exit 1; }
for t in autoreconf make patch pkg-config xxd plistutil; do
	command -v $t >/dev/null || { echo "$t is not installed (see the top of this script)" >&2; exit 1; }
done

SYS=$WORK/sysroot
mkdir -p "$WORK/dl" "$WORK/bin"
# A WORK folder made for the other architecture would hand this build that one's libraries.
if [ "${ROOTS:-}" != fresh ] && [ -e "$SYS/etc/apk/arch" ] && [ "$(cat "$SYS/etc/apk/arch")" != "$ALPINE" ]; then
	echo "$SYS is not an Alpine $ALPINE root: give another WORK, or ROOTS=fresh" >&2
	exit 1
fi
if [ "${ROOTS:-}" = fresh ] || [ ! -e "$SYS/usr/include/plist/plist.h" ]; then
	echo "== making the Alpine $ALPINE root at $SYS"
	[ -x "$APK" ] || { echo "no static apk at $APK" >&2; exit 1; }
	rm -rf "$SYS"; mkdir -p "$SYS"
	tar -xzf "$(ls "$INPUTS"/alpine-minirootfs-*-"$ALPINE".tar.gz | head -1)" -C "$SYS"
	# Unpacked as this user, so apk is told to leave ownership as it is.
	"$APK" --root "$SYS" --arch "$ALPINE" --usermode --no-scripts --no-cache add $DEV_PACKAGES
fi

fetch() { # name url sha256
	local f=$WORK/dl/$1
	[ -f "$f" ] || { curl -fsSL -A "techo5 build-shairport-sync.sh" -o "$f.part" "$2" && mv "$f.part" "$f"; }
	echo "$3  $f" | sha256sum -c - || { echo "$1 is not the one this script was written for" >&2; exit 1; }
}
fetch shairport-sync-$SPS_VERSION.tar.gz https://github.com/mikebrady/shairport-sync/archive/refs/tags/$SPS_VERSION.tar.gz $SPS_SHA256
fetch nqptp-$NQPTP_VERSION.tar.gz https://github.com/mikebrady/nqptp/archive/refs/tags/$NQPTP_VERSION.tar.gz $NQPTP_SHA256
fetch ffmpeg-$FF_VERSION.tar.xz https://ffmpeg.org/releases/ffmpeg-$FF_VERSION.tar.xz $FF_SHA256

# zig as the compilers configure is given: musl for the Echos' Cortex-A53s (build-ffmpeg.sh builds for them
# too), with the Alpine root's headers and libraries. LDFLAGS=-s strips the binaries as they link.
cat > "$WORK/bin/$CCBIN" <<EOF
#!/bin/sh
exec zig cc -target $TRIPLE -mcpu=cortex_a53 -isystem "$SYS/usr/include" -L"$SYS/usr/lib" "\$@"
EOF
sed 's/zig cc/zig c++/' "$WORK/bin/$CCBIN" > "$WORK/bin/$CXXBIN"
chmod +x "$WORK/bin/$CCBIN" "$WORK/bin/$CXXBIN"
export PATH="$WORK/bin:$PATH" CC=$CCBIN CXX=$CXXBIN AR="zig ar" RANLIB="zig ranlib" LDFLAGS=-s
export ZIG_GLOBAL_CACHE_DIR=$WORK/zig-cache ZIG_LOCAL_CACHE_DIR=$WORK/zig-cache
HOSTS="--host=$TRIPLE --build=$(uname -m)-linux-gnu"
# A cross configure can't run malloc(0) to see that it returns memory, so it would link nqptp to an
# rpl_malloc nothing provides. musl's does.
export ac_cv_func_malloc_0_nonnull=yes ac_cv_func_realloc_0_nonnull=yes

unpack() { # tarball dir
	rm -rf "$WORK/$2"; mkdir -p "$WORK/$2"
	tar -xf "$WORK/dl/$1" -C "$WORK/$2" --strip-components=1
}

echo "== ffmpeg $FF_VERSION: ALAC and AAC decoders and swresample, static"
unpack ffmpeg-$FF_VERSION.tar.xz ffmpeg
FF=$WORK/ffmpeg-out
rm -rf "$FF"
(cd "$WORK/ffmpeg" && ./configure --prefix="$FF" --enable-cross-compile --target-os=linux --arch="$FFARCH" --enable-neon \
	--cc="$CCBIN" --ar="zig ar" --ranlib="zig ranlib" --strip=true --pkg-config=pkg-config \
	--disable-autodetect --disable-everything --disable-doc --disable-debug --disable-programs \
	--disable-avdevice --disable-avfilter --disable-swscale --disable-network \
	--enable-static --disable-shared --enable-pthreads \
	--enable-avcodec --enable-avformat --enable-avutil --enable-swresample \
	--enable-decoder=alac,aac >/dev/null && make -j"$J" >/dev/null && make install >/dev/null)

echo "== nqptp $NQPTP_VERSION"
unpack nqptp-$NQPTP_VERSION.tar.gz nqptp
(cd "$WORK/nqptp" && patch -p1 --forward --no-backup-if-mismatch < "$ROOT/tools/linux/nqptp-run-as-user.patch")
(cd "$WORK/nqptp" && autoreconf -fi >/dev/null 2>&1 && ./configure $HOSTS --prefix=/usr >/dev/null && make -j"$J" >/dev/null)

echo "== shairport-sync $SPS_VERSION with AirPlay 2"
unpack shairport-sync-$SPS_VERSION.tar.gz shairport-sync
for p in shairport-sync-stdout-delay shairport-sync-ssrc0-fallback shairport-sync-ma-format; do
	(cd "$WORK/shairport-sync" && patch -p1 --forward --no-backup-if-mismatch < "$ROOT/tools/linux/$p.patch")
done
# The small FFmpeg is found before anything in the Alpine root, which has none.
export PKG_CONFIG_SYSROOT_DIR= PKG_CONFIG_LIBDIR="$FF/lib/pkgconfig:$SYS/usr/lib/pkgconfig:$SYS/usr/share/pkgconfig"
(cd "$WORK/shairport-sync" && autoreconf -fi >/dev/null 2>&1 && ./configure $HOSTS --prefix=/usr --sysconfdir=/etc \
	--with-airplay-2 --with-avahi --with-ssl=openssl --with-soxr --with-stdout --with-metadata >/dev/null &&
	make -j"$J" >/dev/null)

# Checked before anything is copied, so a build that fails a check never lands in bin/.
# The two must speak the same shared memory, and shairport-sync must be the AirPlay 2 build.
smi() { grep -o 'NQPTP_SHM_STRUCTURES_VERSION [0-9]*' "$1/nqptp-shm-structures.h" | cut -d' ' -f2; }
sv=$(smi "$WORK/shairport-sync") nv=$(smi "$WORK/nqptp")
grep -q '^#define CONFIG_AIRPLAY_2 1' "$WORK/shairport-sync/config.h" || { echo "shairport-sync was built without AirPlay 2" >&2; exit 1; }
[ -n "$sv" ] && [ "$sv" = "$nv" ] || { echo "shairport-sync wants nqptp's smi$sv, nqptp is smi$nv" >&2; exit 1; }
for b in shairport-sync nqptp; do
	# Debug paths would name whoever built it; the binaries ship as built, so they must not.
	if grep -a -q -F "$HOME" "$WORK/$b/$b"; then
		echo "$WORK/$b/$b names $HOME; not copying it" >&2
		exit 1
	fi
done
mkdir -p "$OUT"
for b in shairport-sync nqptp; do cp "$WORK/$b/$b" "$OUT/techo5-$b-$SUFFIX"; done
file "$OUT/techo5-shairport-sync-$SUFFIX" "$OUT/techo5-nqptp-$SUFFIX" 2>/dev/null || true
ls -la "$OUT/techo5-shairport-sync-$SUFFIX" "$OUT/techo5-nqptp-$SUFFIX"
echo "built: shairport-sync $SPS_VERSION with AirPlay 2, nqptp $NQPTP_VERSION (smi$nv)"
sha256sum "$OUT/techo5-shairport-sync-$SUFFIX" "$OUT/techo5-nqptp-$SUFFIX"
