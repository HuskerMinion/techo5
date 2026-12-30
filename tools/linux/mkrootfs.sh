#!/bin/sh
# mkrootfs.sh — build the TECHO5 persistent root filesystem as a tarball.
#
# Runs on the device, or on an x86 Linux host (WSL) with Alpine's static apk,
# QEMU user emulation and binfmt so the packages' triggers can execute inside
# the armv7 root, and a user namespace for the file ownership (see
# deploy-rootfs.sh, which drives both ways). Either way apk installs the
# packages properly, with their triggers and a package database — which is
# what makes `apk add bluez` possible later.
#
#   mkrootfs.sh -i <indir> -o <out.tar.gz> [-w <workdir>] [-V <version>] [-z <timezone>]
#               [-a <arch>] [-A <apk binary>] [-W alpine]
#
# -W alpine: wpa_supplicant from the board's package list, not the pinned 2.9 set (a board on a
# mainline kernel whose Wi-Fi works with Alpine's own; the Echos' needs 2.9). Without it the build
# fails when inputs/apks312 is missing, as it always has.
#
# <indir> layout (what deploy-rootfs.sh stages):
#   bin/techo5 bin/fbprobe bin/audioprobe bin/rebootto bin/btbridge  Go binaries, armv7
#   bin/panelprobe                                                   Go, arm64 (Panel Master, #494)
#   bin/techo5-aec                                         WebRTC echo canceller helper (C++, build-aec.sh), optional
#   bin/techo5-librespot                                   Spotify Connect receiver (Rust, build-librespot.sh), optional
#   bin/techo5-ffmpeg                                      the Show's video decoder (C, build-ffmpeg.sh), optional
#   bin/techo5-shairport-sync, bin/techo5-nqptp            AirPlay 2's receiver and clock (build-shairport-sync.sh), optional
#   bin/tailscaled                                         Tailscale's daemon, static arm64 (build-tailscaled.sh), optional
#   bin/techo5-ffmpeg64                                    its static aarch64 build (build-ffmpeg-arm64.sh), athena's
#                                                          and the Skylight's, for their 64-bit kernels, optional
#   bin/techo5-gpu                                         the GPU helper (tools/gpu/build.sh), optional; with it
#   inputs/techo5-mesa.tar.gz                              the lean Mesa it loads (build-mesa.sh), laid over /usr
#   bin/techo5-vdec                                        the video decoder helper (tools/vdec/build.sh), cronos618's (optional)
#                                                          and checkers618's
#   bin/techo5-jpeg                                        the JPEG decoder (tools/jpeg/build.sh), athena's, optional
#   bin/techo5-h264                                        the camera stream's H.264 encoder (tools/h264/build.sh), optional
#   bin/vendorwake/{pryon_stream,vendorwake-exec}           Amazon's wake engine's helpers (#866), optional
#   bin/vendorwake/{vendorwake.wasm.gz,wasm_exec.js}        the setup page's reader for them, optional
#   tools/slotctl tools/bootctl tools/techo5-lib.sh tools/packages-rootfs.txt
#   overlay/                                               tools/linux/rootfs from the repo
#   inputs/alpine-minirootfs-*-<arch>.tar.gz               <arch>: -a's, else apk's own (armv7, or
#                                                          aarch64 for a 64-bit build)
#   inputs/vendor.tar.gz                                   optional, development only: LineageOS's vendor/.
#                                                          Published images never carry it: each unit keeps
#                                                          its own in the store (etc/techo5/boot.sh)
#   inputs/kernel.tar.gz                                   optional, development only: a mainline kernel's
#                                                          modules and firmware. Published images never
#                                                          carry it
#   inputs/modules.tar.gz                                  optional: a mainline kernel's lib/modules/<release>/extra
#                                                          (tools/linux/cronos618, checkers618); sets etc/techo5/kernel-release
#   inputs/kernel-id.tar.gz                                optional: a mainline kernel without modules says which it
#                                                          is (tools/linux/rook618): etc/techo5/kernel-release and
#                                                          etc/techo5/kernel-build; not with modules.tar.gz
#   inputs/apks312/*.apk                                   wpa_supplicant 2.9 + libssl1.1 + libcrypto1.1,
#                                                          unless -W alpine
set -e

IN=; OUT=; WORK=/data/techo5-linux/build; VERSION=dev; TZNAME=UTC; ARCH=; APK=apk; WPA=
while [ $# -gt 0 ]; do
	case "$1" in
	-i) IN=$2; shift 2;;
	-o) OUT=$2; shift 2;;
	-w) WORK=$2; shift 2;;
	-V) VERSION=$2; shift 2;;
	-z) TZNAME=$2; shift 2;;
	-a) ARCH=$2; shift 2;;
	-A) APK=$2; shift 2;;
	-W) WPA=$2; shift 2;;
	*) echo "mkrootfs: unknown argument $1" >&2; exit 1;;
	esac
done
[ -n "$IN" ] && [ -n "$OUT" ] || { echo "usage: mkrootfs.sh -i indir -o out.tar.gz [-w workdir] [-V version] [-z timezone] [-a arch] [-A apk] [-W alpine]" >&2; exit 1; }
case "$WPA" in '' | alpine) ;; *) echo "mkrootfs: -W takes alpine, not $WPA" >&2; exit 1;; esac
# Every Echo image needs the pinned wpa_supplicant 2.9: without -W alpine a build that did not stage
# it stops before it starts.
[ "$WPA" = alpine ] || ls "$IN"/inputs/apks312/*.apk >/dev/null 2>&1 ||
	{ echo "mkrootfs: no $IN/inputs/apks312/*.apk (wpa_supplicant 2.9); -W alpine takes Alpine's own instead" >&2; exit 1; }

say() { echo "mkrootfs: $*"; }
R=$WORK/root
rm -rf "$R"
mkdir -p "$R"

# The base for the architecture being built, the packages' (-a on a host, else apk's own on the device:
# not uname's, which says aarch64 for an armv7 userspace on a 64-bit kernel). armv7 for every board,
# aarch64 for a 64-bit build; a staging directory may hold both.
base=${ARCH:-$($APK --print-arch 2>/dev/null)}
base=${base:-armv7}
mini=$(ls "$IN"/inputs/alpine-minirootfs-*-"$base".tar.gz 2>/dev/null | head -1)
[ -n "$mini" ] || { echo "mkrootfs: no inputs/alpine-minirootfs-*-$base.tar.gz" >&2; exit 1; }
# One base only: with an old one beside a new one, the first would be taken, and apk add does not
# upgrade the packages a base already has.
[ "$(ls "$IN"/inputs/alpine-minirootfs-*-"$base".tar.gz | wc -l)" -eq 1 ] || { echo "mkrootfs: more than one inputs/alpine-minirootfs-*-$base.tar.gz: keep only the one techo5lib.py names" >&2; exit 1; }
say "base: $(basename "$mini")"
tar -xzf "$mini" -C "$R"

# Package installation needs a resolver inside the root.
cp /etc/resolv.conf "$R/etc/resolv.conf"

# On a host the package architecture has to be said; on the device it is the machine's own.
arch=
[ -n "$ARCH" ] && arch="--arch $ARCH"
pkgs=$(sed 's/#.*//' "$IN/tools/packages-rootfs.txt" | tr '\n' ' ')
say "apk add: $pkgs"
$APK --root "$R" $arch --no-cache add $pkgs
# A board whose Wi-Fi works with Alpine's own wpa_supplicant (the Surface RT, a mainline kernel) asks
# for it with -W alpine, stages no apks312 and has wpa_supplicant in its package list instead.
if [ "$WPA" != alpine ]; then
	say "apk add (local): $(ls "$IN"/inputs/apks312/*.apk | xargs -n1 basename | tr '\n' ' ')"
	# Alpine 3.12's packages are signed by the -524d27bb key, which Alpine still ships for armv7 and which
	# the minirootfs puts in /etc/apk/keys, so apk verifies these like any other package and no
	# --allow-untrusted is needed. It stays as a fallback for a root whose keyring does not have that key
	# (a different base image, or a host apk pointed at its own keys) rather than as the normal path: an
	# unsigned install of four packages that go into every image is not something to do without noticing.
	# What they are is checked before they get here — fetch-inputs.py matches each one against Alpine's
	# package index and against the package's own datahash.
	if ! $APK --root "$R" $arch --no-cache add "$IN"/inputs/apks312/*.apk; then
		say "warning: the v3.12 packages did not verify against $R/etc/apk/keys; installing them untrusted"
		$APK --root "$R" $arch --no-cache add --allow-untrusted "$IN"/inputs/apks312/*.apk
	fi
else
	say "-W alpine: wpa_supplicant comes from the package list"
fi
$APK --root "$R" $arch info -v | sort > "$R/etc/techo5-packages"

# avahi and the receivers (AirPlay, Spotify Connect; feature/streaming): these Android kernels give a
# network socket only to a member of the inet group (3003). avahi drops root for its own user; the
# receivers run as their own, streaming, which owns nothing else. avahi announces nothing of its own,
# where the package would have it announce SSH.
if [ -d "$R/etc/avahi" ]; then
	grep -q '^streaming:' "$R/etc/group" || echo 'streaming:x:88:' >> "$R/etc/group"
	grep -q '^streaming:' "$R/etc/passwd" || echo 'streaming:x:88:88:streaming:/var/empty:/sbin/nologin' >> "$R/etc/passwd"
	grep -q '^inet:' "$R/etc/group" || echo 'inet:x:3003:' >> "$R/etc/group"
	for u in avahi streaming; do
		grep -Eq "^inet:.*[:,]$u(,|\$)" "$R/etc/group" || sed -i -E "/^inet:/{s/:\$/:$u/;t;s/\$/,$u/}" "$R/etc/group"
	done
	rm -f "$R"/etc/avahi/services/*.service
fi

# bluetoothd says the device is a loudspeaker (major 4, audio/video; minor 5) from the start, and again
# on each hci0 a restarted bridge brings up: with no Class of its own it writes 0 as the adapter
# registers, and a phone that sees the device then shows it with no audio device type (#105).
# t5_bt_up and t5_bt_again (techo5-lib.sh) write the same class after it.
bc="$R/etc/bluetooth/main.conf"
if [ -f "$bc" ] && grep -Eq '^#?[[:space:]]*Class[[:space:]]*=' "$bc"; then
	sed -i -E 's/^#?[[:space:]]*Class[[:space:]]*=.*/Class = 0x000414/' "$bc"
elif [ -f "$bc" ] && grep -q '^\[General\]' "$bc"; then
	sed -i 's/^\[General\]$/[General]\nClass = 0x000414/' "$bc"
else
	mkdir -p "$R/etc/bluetooth"
	printf '[General]\nClass = 0x000414\n' >> "$bc"
fi
grep -q '^Class = 0x000414$' "$bc" || { echo "mkrootfs: could not set the class in $bc" >&2; exit 1; }
if grep -Eq '^#?[[:space:]]*PairableTimeout[[:space:]]*=' "$bc"; then
	:
fi
if grep -Eq '^#?[[:space:]]*AlwaysPairable[[:space:]]*=' "$bc"; then
	sed -i -E 's/^#?[[:space:]]*AlwaysPairable[[:space:]]*=.*/AlwaysPairable = false/' "$bc"
else
	sed -i 's/^Class = 0x000414$/Class = 0x000414\nAlwaysPairable = false/' "$bc"
fi

# Vendor tree: Wi-Fi/BT modules, firmware (firmware_class.path=/vendor/firmware on
# the kernel command line), the audio tuning the daemon reads. It is Amazon's and the chip makers',
# so an image leaves /vendor empty: the unit's own tree, kept in the store, is mounted there at boot.
install -d "$R/vendor"
if [ -e "$IN/inputs/vendor.tar.gz" ]; then
	say "vendor tree (development image: not for publishing)"
	tar -xzf "$IN/inputs/vendor.tar.gz" -C "$R" vendor
	# The Wi-Fi driver the device boots with (etc/techo5/device.conf in the overlay; the Show's by default).
	WIFI_MODULE=/vendor/lib/modules/mt76x8_wlan.ko
	[ -r "$IN/overlay/etc/techo5/device.conf" ] && WIFI_MODULE=$(sed -n 's/^WIFI_MODULE=//p' "$IN/overlay/etc/techo5/device.conf" | tr -d '\r"')
	[ -e "$R$WIFI_MODULE" ] || { echo "mkrootfs: vendor tree has no $WIFI_MODULE" >&2; exit 1; }
else
	say "no vendor tree: the unit's own is mounted at /vendor"
fi

# Our binaries and scripts.
install -d "$R/usr/local/bin" "$R/usr/local/sbin" "$R/lib" "$R/var/lib/bluetooth" "$R/var/lib/bluealsa" "$R/usr/var/lib/bluealsa"
for b in techo5 fbprobe audioprobe rebootto btbridge panelprobe techo5-aec techo5-librespot techo5-ffmpeg techo5-ffmpeg64 techo5-gpu techo5-vdec techo5-jpeg techo5-h264 tailscaled techo5-shairport-sync techo5-nqptp; do
	[ -e "$IN/bin/$b" ] && install -m 755 "$IN/bin/$b" "$R/usr/local/bin/$b"
done

# Amazon's wake engine's helpers (#866), where deploy-rootfs.sh staged them: in /usr/local/lib/techo5, where
# echod looks for them (vendorwake/sandbox), as on the Dots.
if [ -e "$IN/bin/vendorwake/pryon_stream" ] && [ -e "$IN/bin/vendorwake/vendorwake-exec" ]; then
	install -d "$R/usr/local/lib/techo5"
	install -m 755 "$IN/bin/vendorwake/pryon_stream" "$R/usr/local/lib/techo5/pryon_stream"
	install -m 755 "$IN/bin/vendorwake/vendorwake-exec" "$R/usr/local/lib/techo5/vendorwake-exec"
	# The setup page's reader, served from beside them (feature/setup): read on the owner's computer.
	for f in vendorwake.wasm.gz wasm_exec.js; do
		if [ -e "$IN/bin/vendorwake/$f" ]; then
			install -m 644 "$IN/bin/vendorwake/$f" "$R/usr/local/lib/techo5/$f"
		fi
	done
fi

# The video decoder (feature/video) parses whatever a stream holds, so it runs as a user of its own that owns
# nothing, in the inet group for its one network socket (see the receivers' user above).
if [ -e "$IN/bin/techo5-ffmpeg" ]; then
	grep -q '^techo5-video:' "$R/etc/group" || echo 'techo5-video:x:89:' >> "$R/etc/group"
	grep -q '^techo5-video:' "$R/etc/passwd" || echo 'techo5-video:x:89:89:techo5-video:/var/empty:/sbin/nologin' >> "$R/etc/passwd"
	grep -q '^inet:' "$R/etc/group" || echo 'inet:x:3003:' >> "$R/etc/group"
	grep -Eq "^inet:.*[:,]techo5-video(,|\$)" "$R/etc/group" || sed -i -E "/^inet:/{s/:\$/:techo5-video/;t;s/\$/,techo5-video/}" "$R/etc/group"
fi
# The hardware video decoder's helper (echod hardware/vdec) runs in a chroot as a user of its own that owns
# nothing and has no group but its own: no network, no inet. (uid 90 is techo5-dns's.)
if [ -e "$IN/bin/techo5-vdec" ]; then
	grep -q '^techo5-vdec:' "$R/etc/group" || echo 'techo5-vdec:x:91:' >> "$R/etc/group"
	grep -q '^techo5-vdec:' "$R/etc/passwd" || echo 'techo5-vdec:x:91:91:techo5-vdec:/var/empty:/sbin/nologin' >> "$R/etc/passwd"
fi
# The sign-in hotspot's DHCP and DNS (echod feature/portal): dnsmasq drops root for a user of its own once
# its sockets are open, owning nothing but the hotspot's leases, with inet (3003) as its group for the
# sockets it opens to the name servers after (see the receivers' user above).
if [ -x "$R/usr/sbin/dnsmasq" ]; then
	# Number 90 is its own: the build stops rather than give it to a user or group already there.
	if grep -v '^techo5-dns:' "$R/etc/passwd" | cut -d: -f3 | grep -qx 90 ||
		grep -v '^techo5-dns:' "$R/etc/group" | cut -d: -f3 | grep -qx 90; then
		echo "mkrootfs: uid or gid 90 is taken; techo5-dns needs a number of its own" >&2
		exit 1
	fi
	grep -q '^techo5-dns:' "$R/etc/group" || echo 'techo5-dns:x:90:' >> "$R/etc/group"
	grep -q '^techo5-dns:' "$R/etc/passwd" || echo 'techo5-dns:x:90:90:techo5-dns:/var/empty:/sbin/nologin' >> "$R/etc/passwd"
	grep -q '^inet:' "$R/etc/group" || echo 'inet:x:3003:' >> "$R/etc/group"
	grep -Eq "^inet:.*[:,]techo5-dns(,|\$)" "$R/etc/group" || sed -i -E "/^inet:/{s/:\$/:techo5-dns/;t;s/\$/,techo5-dns/}" "$R/etc/group"
fi
install -m 755 "$IN/tools/slotctl" "$R/usr/local/sbin/slotctl"
# The boot layer's A/B record tool: slotctl and boot.sh use it, and it changes nothing without one.
install -m 755 "$IN/tools/bootctl" "$R/usr/local/sbin/bootctl"
install -m 644 "$IN/tools/techo5-lib.sh" "$R/lib/techo5-lib.sh"

# Overlay from the repo (tools/linux/rootfs), CRLF-safe.
say "overlay"
(cd "$IN/overlay" && tar -cf - .) | tar -xf - -C "$R"
find "$R/etc/techo5" "$R/etc/dbus-1/system.d/techo5-addons.conf" "$R/usr/local/sbin" "$R/lib/techo5-lib.sh" "$R/etc/inittab" "$R/etc/mdev.conf" "$R/etc/profile.d/techo5.sh" "$R/etc/profile.d/techo5-banner.sh" "$R/etc/hostname" "$R/etc/motd" \
	-type f -exec sed -i 's/\r$//' {} +
chmod 755 "$R"/etc/techo5/*.sh "$R"/usr/local/sbin/*
# License texts are read, never run: a checkout on Windows hands every file over as executable.
[ -d "$R/usr/share/licenses" ] && find "$R/usr/share/licenses" -type f -exec chmod 644 {} +

# The GPU helper's Mesa (panfrost, EGL, GLES, GBM; tools/linux/build-mesa.sh) and what it links to.
if [ -f "$IN/inputs/techo5-mesa.tar.gz" ]; then
	say "Mesa for the GPU helper"
	$APK --root "$R" $arch --no-cache add libdrm expat zlib zstd-libs libstdc++ libgcc
	tar -xzf "$IN/inputs/techo5-mesa.tar.gz" -C "$R"
	$APK --root "$R" $arch info -v | sort > "$R/etc/techo5-packages"
fi

# Optional mainline modules and firmware, built from the same kernel as boot.
if [ -f "$IN/inputs/kernel.tar.gz" ]; then
	say "kernel modules and firmware (development image: not for publishing)"
	tar -xzf "$IN/inputs/kernel.tar.gz" -C "$R"
fi

# A mainline kernel's module tree (inputs/modules.tar.gz, tools/linux/cronos618 and checkers618: lib/modules/<release>/extra/
# with the Wi-Fi driver and the Bluetooth modules; GPL, built from published source, so unlike
# kernel.tar.gz it may be published). The root then says which kernel it is for, etc/techo5/kernel-release,
# which the 6.18 init checks against the running kernel, and modules.dep is made. Absent: nothing happens.
if [ -f "$IN/inputs/modules.tar.gz" ]; then
	say "kernel modules (inputs/modules.tar.gz)"
	tar -xzf "$IN/inputs/modules.tar.gz" -C "$R"
	[ "$(ls "$R/lib/modules" | wc -l)" -eq 1 ] || { echo "mkrootfs: inputs/modules.tar.gz must hold exactly one lib/modules/<release>" >&2; exit 1; }
	krel=$(ls "$R/lib/modules")
	[ -f "$R/lib/modules/$krel/extra/mt76x8_wlan.ko" ] || { echo "mkrootfs: no extra/mt76x8_wlan.ko in the module tree for $krel" >&2; exit 1; }
	command -v depmod >/dev/null 2>&1 || { echo "mkrootfs: depmod (kmod) is needed to index the modules" >&2; exit 1; }
	depmod -b "$R" "$krel" || { echo "mkrootfs: depmod failed" >&2; exit 1; }
	echo "$krel" > "$R/etc/techo5/kernel-release"
	# The kernel's build id (the "#N" of uname -v), made by the kernel build and carried in the module tree
	# tarball: which kernel build these modules belong to, since two builds share the release string.
	if [ -f "$R/etc/techo5/kernel-build" ]; then
		grep -Eqx '[0-9]+' "$R/etc/techo5/kernel-build" || { echo "mkrootfs: etc/techo5/kernel-build is not a build id" >&2; exit 1; }
	else
		echo "mkrootfs: WARNING: the module tree carries no etc/techo5/kernel-build; the slot fits only a kernel built before build ids (#1)" >&2
	fi
	# The Wi-Fi regulatory database (wireless-regdb, ISC; its license is in usr/share/licenses): the kernel
	# asks for it as firmware, and without it the world domain holds 5 GHz passive only.
	for f in regulatory.db regulatory.db.p7s; do
		[ -f "$R/lib/firmware/$f" ] || { echo "mkrootfs: $f is missing from lib/firmware (add the wireless-regdb package)" >&2; exit 1; }
	done
	[ -f "$R/usr/share/licenses/wireless-regdb/LICENSE" ] || { echo "mkrootfs: the wireless-regdb license is missing" >&2; exit 1; }
fi

# A mainline kernel without modules (inputs/kernel-id.tar.gz, tools/linux/rook618: the Echo Spot on 6.18, whose
# Wi-Fi and Bluetooth drivers are built in): the root says which kernel it is for, etc/techo5/kernel-release and
# etc/techo5/kernel-build (one line each), which the 6.18 init checks against the running kernel. Nothing else
# comes from the tarball, and there is no module tree to index. Absent: nothing happens.
if [ -f "$IN/inputs/kernel-id.tar.gz" ]; then
	say "kernel id (inputs/kernel-id.tar.gz)"
	[ ! -f "$IN/inputs/modules.tar.gz" ] || { echo "mkrootfs: inputs/kernel-id.tar.gz and inputs/modules.tar.gz do not go together" >&2; exit 1; }
	kid=$(tar -tzf "$IN/inputs/kernel-id.tar.gz" | sed 's|^\./||' | grep -v '/$' | LC_ALL=C sort | tr '\n' ' ')
	[ "$kid" = "etc/techo5/kernel-build etc/techo5/kernel-release " ] ||
		{ echo "mkrootfs: inputs/kernel-id.tar.gz must hold exactly etc/techo5/kernel-release and etc/techo5/kernel-build (has: $kid)" >&2; exit 1; }
	mkdir -p "$R/etc/techo5"
	for f in kernel-release kernel-build; do
		v=$(tar -xzOf "$IN/inputs/kernel-id.tar.gz" "etc/techo5/$f" 2>/dev/null || tar -xzOf "$IN/inputs/kernel-id.tar.gz" "./etc/techo5/$f")
		[ "$(printf '%s\n' "$v" | grep -c '')" = 1 ] || { echo "mkrootfs: etc/techo5/$f is not one line" >&2; exit 1; }
		case "$f" in
		kernel-release) printf '%s\n' "$v" | grep -Eqx '[0-9]+\.[0-9]+\.[0-9]+[-A-Za-z0-9._+]*' ;;
		kernel-build) printf '%s\n' "$v" | grep -Eqx '[0-9]+' ;;
		esac || { echo "mkrootfs: etc/techo5/$f is not a kernel $f: $v" >&2; exit 1; }
		printf '%s\n' "$v" > "$R/etc/techo5/$f"
		chmod 644 "$R/etc/techo5/$f"
	done
	for f in regulatory.db regulatory.db.p7s; do
		[ -f "$R/lib/firmware/$f" ] || { echo "mkrootfs: $f is missing from lib/firmware (add the wireless-regdb package)" >&2; exit 1; }
	done
	[ -f "$R/usr/share/licenses/wireless-regdb/LICENSE" ] || { echo "mkrootfs: the wireless-regdb license is missing" >&2; exit 1; }
fi

# State that must survive an image change lives on userdata.
rm -rf "$R/etc/dropbear"
ln -s /data/techo5-linux/dropbear "$R/etc/dropbear"
rm -f "$R/etc/resolv.conf"
ln -s /run/resolv.conf "$R/etc/resolv.conf"
# The hosts file too: boot.sh writes localhost there, and echod adds the .local names it was given
# (Home Assistant's, Music Assistant's), which nothing else here can look up (internal/lib/localname).
rm -f "$R/etc/hosts"
ln -s /run/hosts "$R/etc/hosts"

# Root: no password, and no SSH key in the image. Keys live on userdata and only arrive from Home
# Assistant (echod's ssh_keys action); echod starts dropbear when the SSH switch is on.
rm -rf "$R/root/.ssh"
ln -s /data/misc/techo5/ssh "$R/root/.ssh"
sed -i 's|^root:[^:]*:|root:*:|' "$R/etc/shadow"

# Clock. The zone is the unit's, not the image's: /etc/localtime and /etc/timezone link to userdata,
# where echod writes the zone Home Assistant reports (feature/timezone). boot.sh creates them from
# /etc/techo5/default-timezone (-z, UTC unless given) on a unit that has none yet.
[ -e "$R/usr/share/zoneinfo/$TZNAME" ] || { say "warning: no zoneinfo for $TZNAME; UTC"; TZNAME=UTC; }
echo "$TZNAME" > "$R/etc/techo5/default-timezone"
rm -f "$R/etc/localtime" "$R/etc/timezone"
ln -s /data/misc/techo5/localtime "$R/etc/localtime"
ln -s /data/misc/techo5/timezone "$R/etc/timezone"

# A package script or trigger that apk ran in $R without /dev mounted leaves a regular file at
# $R/dev/null; clear /dev so the archive carries an empty directory.
rm -rf "$R/dev"
mkdir -p "$R/store" "$R/data" "$R/run" "$R/proc" "$R/sys" "$R/dev" "$R/tmp" "$R/newroot"
chmod 1777 "$R/tmp"
# The daemon's own version line comes from running it, which on a host goes through QEMU.
echo "techo5 rootfs $VERSION built $(date -u '+%Y-%m-%dT%H:%MZ'), daemon $("$R/usr/local/bin/techo5" --version 2>/dev/null | head -1)" > "$R/etc/techo5-release"

# A board's own last changes to the root (users, permissions: the Surface RT's image makes one),
# staged as tools/rootfs-post.sh. Run here, by sh, with the root as its argument.
if [ -f "$IN/tools/rootfs-post.sh" ]; then
	say "rootfs-post.sh"
	sh "$IN/tools/rootfs-post.sh" "$R"
fi

say "packing"
rm -f "$OUT"
tar -czf "$OUT" -C "$R" .
say "$(cat "$R/etc/techo5-release")"
say "$OUT: $(du -h "$OUT" | cut -f1) ($(du -sh "$R" | cut -f1) unpacked)"
