#!/bin/bash
# build-librespot.sh — cross-compile librespot (Spotify Connect) for the devices: armv7, musl, static.
# Runs in WSL (or any x86_64 Linux) with rustup's armv7-unknown-linux-musleabihf target, and zig as
# the cross linker through cargo-zigbuild:
#
#   rustup target add armv7-unknown-linux-musleabihf
#   cargo install cargo-zigbuild        # and zig on PATH (ziglang.org)
#   tools/linux/build-librespot.sh [-o bin/techo5-librespot-arm]
#
# Built rather than emulated: Alpine's Rust under QEMU cannot start rustc (musl's posix_spawn uses a
# clone QEMU user emulation does not support), and a cross build is far faster anyway. The source is
# the crate as published on crates.io, built --locked to the lockfile published with it.
#
# Built with only what the device uses: the pipe backend (always there), which hands the daemon raw
# audio on stdout; avahi for being found, the same avahi AirPlay uses; and Rust's own TLS, so it needs
# no OpenSSL. The crate itself is checked against the SHA-256 crates.io's index lists for this version
# (SHA256, below); the build is --locked to the lockfile inside it, and Cargo checks each dependency
# against crates.io's checksums.
#
# Two changes are made to it, once they have checked out. librespot-volume-fifo.patch, beside this
# script, adds --volume-fifo, a pipe the daemon writes the device's volume to so the Spotify app's slider
# shows it, and with it audio passed on unscaled, since the daemon plays the volume itself. And
# librespot-track-uid.patch, librespot's own later fix (#1795), makes a track picked inside a playlist
# play that track rather than the playlist's first (#945). That one is in librespot-connect, a crate of
# its own: it is fetched and checked the same way (CONNECT_SHA256, the checksum librespot's Cargo.lock
# lists for it), patched, and put in place of the registry's with [patch.crates-io]. Its Cargo.lock
# entry loses the registry source and checksum a local crate has none of, so --locked still holds.
set -euo pipefail
ROOT=${TECHO5_ROOT:-$(cd "$(dirname "$0")/../.." && pwd)}
OUT=$ROOT/bin/techo5-librespot-arm
VERSION=0.8.0
# The "cksum" for this version in https://index.crates.io/li/br/librespot.
SHA256=030c5e98cc06f20283b5948ae23bdac1de0dec58dee2c5ec4c8dafc7aaa796ab
# librespot-connect, the same version: its "cksum" in https://index.crates.io/li/br/librespot-connect.
CONNECT_SHA256=4b2a21e9e19b906c6676b1a515fc5529d5414f69049f5a167dfb2ea3206e5a27
FEATURES=with-avahi,rustls-tls-webpki-roots
TARGET=armv7-unknown-linux-musleabihf
while [ $# -gt 0 ]; do
	case "$1" in
	-o) OUT=$2; shift 2;;
	*) echo "unknown argument: $1" >&2; exit 1;;
	esac
done

[ -f "$HOME/.cargo/env" ] && . "$HOME/.cargo/env"
for z in "$HOME"/zig/zig-*/; do [ -x "$z/zig" ] && PATH="$z:$PATH"; done
command -v zig >/dev/null || { echo "zig is not on PATH" >&2; exit 1; }

WORK=$HOME/librespot-build
rm -rf "$WORK"; mkdir -p "$WORK"
echo "== fetching librespot $VERSION from crates.io"
curl -sSfL -A "techo5 build-librespot.sh" -o "$WORK/librespot.crate" "https://crates.io/api/v1/crates/librespot/$VERSION/download"
echo "$SHA256  $WORK/librespot.crate" | sha256sum -c - || { echo "the crate is not the one crates.io lists for $VERSION" >&2; exit 1; }
tar -xzf "$WORK/librespot.crate" -C "$WORK"
echo "== fetching librespot-connect $VERSION from crates.io"
curl -sSfL -A "techo5 build-librespot.sh" -o "$WORK/librespot-connect.crate" "https://crates.io/api/v1/crates/librespot-connect/$VERSION/download"
echo "$CONNECT_SHA256  $WORK/librespot-connect.crate" | sha256sum -c - || { echo "the librespot-connect crate is not the one crates.io lists for $VERSION" >&2; exit 1; }
tar -xzf "$WORK/librespot-connect.crate" -C "$WORK"
echo "== patching: librespot-track-uid.patch (librespot-connect)"
(cd "$WORK/librespot-connect-$VERSION" && patch -p1 --forward --no-backup-if-mismatch < "$ROOT/tools/linux/librespot-track-uid.patch")
cd "$WORK/librespot-$VERSION"
echo "== patching: librespot-volume-fifo.patch"
patch -p1 --forward --no-backup-if-mismatch < "$ROOT/tools/linux/librespot-volume-fifo.patch"
[ -f Cargo.lock ] || { echo "the published crate has no Cargo.lock to build --locked from" >&2; exit 1; }
grep -q '^\[patch' Cargo.toml && { echo "Cargo.toml already has a [patch] section" >&2; exit 1; }
printf '\n[patch.crates-io.librespot-connect]\npath = "../librespot-connect-%s"\n' "$VERSION" >> Cargo.toml
awk '/^name = "librespot-connect"$/ { c = 1 } c && /^(source|checksum) = / { next } /^$/ { c = 0 } { print }' Cargo.lock > Cargo.lock.new
grep -q -F "$CONNECT_SHA256" Cargo.lock && ! grep -q -F "$CONNECT_SHA256" Cargo.lock.new || { echo "Cargo.lock's librespot-connect entry is not the one expected" >&2; exit 1; }
mv Cargo.lock.new Cargo.lock
echo "== building for $TARGET (features: $FEATURES)"
# Panic messages keep the source paths of every crate, and those are under the builder's home folder:
# the registry's and this build's. They are remapped to neutral ones, so the binary that ships says
# nothing about whoever built it (the check after the build makes sure).
#
# Built for size, through Cargo's environment rather than by editing the crate's [profile.release]
# (it has none of its own): the Echo Dot 5th gen's root filesystem must fit beside Fire OS's data to
# update in place (#1073, techo5-dot#113). opt-level "z", fat LTO, one codegen unit, and panic=abort:
# no unwinding tables and no unwinding code. Nothing in librespot or the two patches catches a panic
# itself (no catch_unwind, no JoinError::is_panic). What changes is a panic inside one of its tokio
# tasks or threads (an audio fetch, one discovery HTTP request, a track's load thread): unwinding
# ended only that task, often leaving the program half-working; aborting ends the program, which the
# daemon restarts, as it does whenever librespot stops, and the Spotify app sees the device again.
RUSTFLAGS="--remap-path-prefix=${CARGO_HOME:-$HOME/.cargo}=/cargo --remap-path-prefix=$WORK=/build --remap-path-prefix=$HOME=/home" \
CARGO_PROFILE_RELEASE_OPT_LEVEL=z CARGO_PROFILE_RELEASE_LTO=fat CARGO_PROFILE_RELEASE_CODEGEN_UNITS=1 \
CARGO_PROFILE_RELEASE_PANIC=abort CARGO_PROFILE_RELEASE_STRIP=true \
	cargo zigbuild --release --locked --no-default-features --features "$FEATURES" --target "$TARGET"
mkdir -p "$(dirname "$OUT")"
if grep -a -q -F "$HOME" "target/$TARGET/release/librespot"; then
	echo "the binary still names $HOME; not copying it" >&2
	exit 1
fi
cp "target/$TARGET/release/librespot" "$OUT"
file "$OUT" 2>/dev/null || true
ls -la "$OUT"
echo "built: $OUT"
sha256sum "$OUT"
