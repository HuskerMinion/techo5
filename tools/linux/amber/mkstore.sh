#!/bin/bash
# mkstore.sh — the system_a image for the Lenovo Smart Display 8 (amber): a slot store whose root is
# also the boot environment. lk2nd in boot_a reads the kernel, its device tree and its command line
# from /extlinux here, and the kernel boots straight from it (no initramfs; root is system_a itself).
#
#   mkstore.sh -r <rootfs.tar.gz> -u <unit files>|none -k <authorized_keys>|none -o <system_a.img>
#              [-i <inputs>] [-w <workdir>] [-s <slot a state>] [-L <label>] [-F]
#
# <unit files> is unit-files.sh's output for this unit (the amplifier table, the GPU's firmware): it
# goes to /lenovo, so the image is this unit's own and is never published. With `-u none` the image has
# no /lenovo: tools/install-amber.py then puts the unit's files on userdata, and /init takes them from
# there. -F marks the store for a new install (/format-data): its first start formats a userdata that
# does not mount, after reading the installer's archive from it (/init); install-amber.py wants it. MAINLINE_KERNEL and MAINLINE_DTB are
# kernel/build.sh's Image.gz (vmlinuz) and device tree. Inputs beyond the Show's: fblogo (with logo.bin)
# and abmark, static armv7 (build-tools.sh, into inputs/amber/).
#
# <workdir> must not be on a tmpfs: apk 2.14 then refuses the local wpa_supplicant 2.9 packages.
# Linux with qemu-user-static + binfmt for arm, Alpine's static apk at ~/apk/apk.static, a user
# namespace (uidmap) and e2fsprogs; network for apk. What it makes:
#
#   /init                 tools/linux/amber/init (the kernel runs it)
#   /extlinux             the kernel and device tree, and extlinux.conf with the command line
#                         (MAINLINE_CMDLINE overrides it): lk2nd in boot_a starts them
#   /bin, /lib, /usr ...  Alpine armv7 + dropbear, wpa_supplicant 2.9, iw, e2fsprogs, udhcpd:
#                         the rescue environment, which never changes with an update
#   /bin/busybox.static   PID 1's interpreter
#   /lib/firmware         a link to /run/firmware, where /init links modem_a's images
#   /root/.ssh/authorized_keys   <authorized_keys>: the rescue's SSH keys, and the slot's bench keys
#                         (BENCH_SSH_KEYS in device.conf); `-k none` leaves it empty. A key here opens
#                         SSH on every interface from every boot: for a unit on the bench only
#   /.techo5-store        the store marker, naming the board (board=amber): slotctl then installs
#                         only an amber rootfs into the other slot
#   /active, /slots/a (<rootfs.tar.gz>), /slots/a.state   the store, as slotctl has it
#
# The filesystem has athena's feature set (no journal, no 64bit or metadata_csum: lk2nd's ext4 reader
# takes it as it is) and is only as large as its contents need, so it writes quickly. The first boot
# grows it to fill system_a (slotctl grow, from /init), which is what makes room for the second slot.
#
# <rootfs.tar.gz> comes from tools/linux/deploy-rootfs.sh --out, with
# DEVICE_OVERLAY=tools/linux/amber/overlay EXTRA_PACKAGES=busybox-extras.
set -euo pipefail
# Modes come from the repo, not from the host's umask (Ubuntu's default 002 gives group write).
umask 022

HERE=$(cd "$(dirname "$0")" && pwd)
LINUX=$(cd "$HERE/.." && pwd)
# The mainline kernel's command line: system_a by its GPT name as the root, read-only, the store's /init.
# The boot logo, not the kernel's log, from lk2nd's to the daemon's: fbcon=map:1 gives the text console
# a framebuffer that does not exist, so it never takes fb0 (with quiet alone the log still showed
# between the display driver's start and /init's logo, 2026-12-20).
MAINLINE_CMDLINE=${MAINLINE_CMDLINE:-"root=PARTLABEL=system_a rootfstype=ext4 ro rootwait init=/init consoleblank=0 vt.global_cursor_default=0 video=DSI-1:800x1280 fbcon=map:1 drm_kms_helper.drm_fbdev_overalloc=200 cma=128M panic=10 quiet"}
INPUTS=$(cd "$HERE/../../.." && pwd)/inputs
ROOTFS=; UNIT=; KEYS=; OUT=; WORK=$HOME/techo5-amber-store; STATE=good; LABEL=techo5-store; FORMAT=
APK=${APK:-$HOME/apk/apk.static}
INNER=
while [ $# -gt 0 ]; do
	case "$1" in
	-r) ROOTFS=$2; shift 2;;
	-u) UNIT=$2; shift 2;;
	-k) KEYS=$2; shift 2;;
	-o) OUT=$2; shift 2;;
	-i) INPUTS=$2; shift 2;;
	-w) WORK=$2; shift 2;;
	-s) STATE=$2; shift 2;;
	-L) LABEL=$2; shift 2;;
	-F) FORMAT=1; shift;;
	--inner) INNER=1; shift;;
	*) echo "mkstore: unknown argument $1" >&2; exit 1;;
	esac
done
[ -n "$ROOTFS" ] && [ -n "$UNIT" ] && [ -n "$KEYS" ] && [ -n "$OUT" ] || {
	echo "usage: mkstore.sh -r rootfs.tar.gz -u unit-files|none -k authorized_keys|none -o system_a.img [-i inputs] [-w workdir] [-s 'good'|'trial 3'] [-F]" >&2; exit 1; }
[ -s "${MAINLINE_KERNEL:-}" ] && [ -s "${MAINLINE_DTB:-}" ] || {
	echo "mkstore: MAINLINE_KERNEL and MAINLINE_DTB must name the kernel and its device tree (kernel/build.sh)" >&2; exit 1; }
# system_a on the unit: 512 MiB (mmcblk0p28). The store may not be larger.
PART_MIB=${PART_MIB:-512}
if [ "$UNIT" != none ]; then
	for f in amp-registers.bin gpu/a530_pm4.fw gpu/a530_pfp.fw gpu/a530v3_gpmu.fw2 gpu/a506_zap.mdt; do
		[ -s "$UNIT/$f" ] || { echo "mkstore: $UNIT/$f missing (unit-files.sh)" >&2; exit 1; }
	done
fi
for f in amber/fblogo amber/abmark; do
	[ -x "$INPUTS/$f" ] || { echo "mkstore: $INPUTS/$f missing (build-tools.sh)" >&2; exit 1; }
done
case "$STATE" in good|"trial "[0-9]) ;; *) echo "mkstore: slot state must be good or 'trial N'" >&2; exit 1;; esac
say() { echo "mkstore: $*"; }

if [ -z "$INNER" ]; then
	[ -e /proc/sys/fs/binfmt_misc/qemu-arm ] || { echo "mkstore: no qemu-arm binfmt" >&2; exit 1; }
	[ -x "$APK" ] || { echo "mkstore: no $APK" >&2; exit 1; }
	if [ "$KEYS" != none ]; then
		grep -q '^ssh-' "$KEYS" || { echo "mkstore: $KEYS holds no public key" >&2; exit 1; }
		if grep -q 'PRIVATE KEY' "$KEYS"; then echo "mkstore: $KEYS is a private key" >&2; exit 1; fi
		echo "mkstore: warning: this image carries SSH keys, and a unit running it accepts them on every" >&2
		echo "mkstore: interface, Wi-Fi too, whatever the SSH switch says. Bench units only; -k none for anyone else." >&2
	fi
	map=--map-auto; command -v newuidmap >/dev/null || map=
	# Files owned by root (and by the slot's service users) without sudo.
	exec unshare -Ur $map bash "$0" --inner -r "$ROOTFS" -u "$UNIT" -k "$KEYS" -o "$OUT" -i "$INPUTS" -w "$WORK" \
		-s "$STATE" -L "$LABEL" ${FORMAT:+-F}
fi

R=$WORK/root
rm -rf "$WORK"
mkdir -p "$R"
mini=$(ls "$INPUTS"/alpine-minirootfs-*-armv7.tar.gz | head -1)
# One base only, as mkrootfs.sh: an old one beside a new one would be taken first.
[ "$(ls "$INPUTS"/alpine-minirootfs-*-armv7.tar.gz | wc -l)" -eq 1 ] || { echo "mkstore: more than one alpine-minirootfs-*-armv7.tar.gz in $INPUTS: keep only the one techo5lib.py names" >&2; exit 1; }
say "base: $(basename "$mini")"
tar -xzf "$mini" -C "$R"
cp /etc/resolv.conf "$R/etc/resolv.conf"
say "apk add (rescue tools)"
"$APK" --root "$R" --arch armv7 --no-cache add dropbear iw wireless-tools e2fsprogs e2fsprogs-extra busybox-extras >/dev/null
# wpa_supplicant 2.9 and its 1.1 libraries, as in the slots (tools/linux/README.md).
# All of them, as mkrootfs.sh installs them (libnl3 3.5 too): with only some, apk 2.14 refuses the set.
"$APK" --root "$R" --arch armv7 --no-cache add "$INPUTS"/apks312/*.apk >/dev/null
"$APK" --root "$R" --arch armv7 info -v 2>/dev/null | sort > "$R/etc/techo5-packages"
rm -f "$R/etc/resolv.conf"
ln -s /run/resolv.conf "$R/etc/resolv.conf"

say "boot and rescue files"
install -m 755 "$INPUTS/busybox.static" "$R/bin/busybox.static"
lf() { sed 's/\r$//' "$1" > "$2"; chmod "$3" "$2"; }
lf "$HERE/init" "$R/init" 755
install -d "$R/usr/local/sbin" "$R/usr/local/bin" "$R/etc/profile.d"
lf "$LINUX/slotctl" "$R/usr/local/sbin/slotctl" 755
lf "$LINUX/bootctl" "$R/usr/local/sbin/bootctl" 755
lf "$LINUX/techo5-lib.sh" "$R/lib/techo5-lib.sh" 644
lf "$LINUX/rootfs/etc/mdev.conf" "$R/etc/mdev.conf" 644
lf "$HERE/rescue-profile.sh" "$R/etc/profile.d/techo5-rescue.sh" 644
# The firmware and driver helpers, the ThinkSmart View's (/init, unit_hw).
lf "$LINUX/thinksmart/thinksmart-firmware" "$R/usr/local/sbin/thinksmart-firmware" 755
lf "$LINUX/thinksmart/overlay/usr/local/sbin/thinksmart-drivers" "$R/usr/local/sbin/thinksmart-drivers" 755
install -m 755 "$INPUTS/amber/fblogo" "$INPUTS/amber/abmark" "$R/usr/local/bin/"
install -D -m 644 "$INPUTS/amber/logo.bin" "$R/usr/share/techo5/boot-logo.bin"
# The unit's own Lenovo files (unit-files.sh): never in a release, so an image with them is never
# published. Without them (-u none) the installer puts them on userdata.
if [ "$UNIT" != none ]; then
	install -d -m 755 "$R/lenovo" "$R/lenovo/gpu"
	install -m 644 "$UNIT/amp-registers.bin" "$R/lenovo/"
	install -m 644 "$UNIT"/gpu/* "$R/lenovo/gpu/"
fi
[ -n "$FORMAT" ] && : > "$R/format-data"
# Firmware: /init links modem_a's images into /run/firmware.
rm -rf "$R/lib/firmware"
ln -s /run/firmware "$R/lib/firmware"
# The kernel and its device tree: lk2nd in boot_a starts them from extlinux/extlinux.conf here.
install -D -m 644 "$MAINLINE_KERNEL" "$R/extlinux/mainline/Image.gz"
install -D -m 644 "$MAINLINE_DTB" "$R/extlinux/mainline/amber.dtb"
cat > "$R/extlinux/extlinux.conf" <<EOC
default techo5
label techo5
	kernel /extlinux/mainline/Image.gz
	fdt /extlinux/mainline/amber.dtb
	append $MAINLINE_CMDLINE
EOC
echo techo5-rescue > "$R/etc/hostname"
# Read-only root: what the rescue writes goes to /run.
rm -rf "$R/etc/dropbear"
ln -s /run/dropbear "$R/etc/dropbear"
sed -i 's|^root:[^:]*:|root:*:|' "$R/etc/shadow"
install -d -m 700 "$R/root" "$R/root/.ssh"
if [ "$KEYS" = none ]; then
	: > "$R/root/.ssh/authorized_keys"
else
	grep '^ssh-' "$KEYS" | sed 's/\r$//' > "$R/root/.ssh/authorized_keys"
fi
chmod 600 "$R/root/.ssh/authorized_keys"
install -d "$R/proc" "$R/sys" "$R/dev" "$R/run" "$R/data" "$R/userdata" "$R/vendor" "$R/newroot"
install -d -m 1777 "$R/tmp"

say "store: slot a from $(basename "$ROOTFS"), $STATE"
echo board=amber > "$R/.techo5-store"
install -d "$R/slots/a"
tar -xzf "$ROOTFS" -C "$R/slots/a"
for f in sbin/init usr/local/bin/techo5 etc/techo5/boot.sh etc/inittab store; do
	[ -e "$R/slots/a/$f" ] || [ -L "$R/slots/a/$f" ] || { echo "mkstore: not a techo5 rootfs: $f missing" >&2; exit 1; }
done
grep -qx 'T5_BOARD=amber' "$R/slots/a/etc/techo5/device.conf" 2>/dev/null ||
	{ echo "mkstore: the rootfs has no amber device.conf (DEVICE_OVERLAY=tools/linux/amber/overlay)" >&2; exit 1; }
printf '%s\n' "$STATE" > "$R/slots/a.state"
echo a > "$R/active"
echo "amber store built $(date -u '+%Y-%m-%dT%H:%MZ'); slot a: $(cat "$R/slots/a/etc/techo5-release")" > "$R/etc/techo5-store-release"

# A package trigger that apk ran in $R without /dev mounted leaves a regular file at $R/dev/null;
# clear /dev before mke2fs copies it and debugfs adds the device nodes.
rm -rf "$R/dev" && install -d "$R/dev"

# Size: the contents plus room for logs of slotctl's own writes and a margin; inodes likewise.
used=$(du -s --block-size=1M "$R" | cut -f1)
files=$(find "$R" | wc -l)
size=$(( (used * 115 / 100 + 64 + 3) / 4 * 4 ))
inodes=$(( files * 13 / 10 + 4096 ))
say "contents ${used} MiB, $files entries; filesystem ${size} MiB, $inodes inodes"
mkdir -p "$(dirname "$OUT")"
rm -f "$OUT"
[ "$size" -le "$PART_MIB" ] || { echo "mkstore: $size MiB does not fit system_a ($PART_MIB MiB)" >&2; exit 1; }
# lazy_itable_init=0: every inode table written and marked zeroed. Amazon's 4.4 kernel flags a store
# with one left to zero ("marked as needing zeroing") as having errors each time it mounts it, and then
# refuses to grow it (#192); Lenovo's 4.4 is treated the same way, and this store is kept on the same.
mke2fs -q -t ext4 -b 4096 -I 256 -N "$inodes" -L "$LABEL" -m 0 \
	-O none,ext_attr,resize_inode,dir_index,filetype,extent,sparse_super,large_file,huge_file,uninit_bg,dir_nlink,extra_isize \
	-E root_owner=0:0,lazy_itable_init=0 -d "$R" "$OUT" "${size}M"
# The nodes the kernel opens before /init has mounted /dev.
printf 'cd /dev
mknod console c 5 1
mknod null c 1 3
mknod kmsg c 1 11
sif console mode 020600
sif null mode 020666
sif kmsg mode 020600
' > "$WORK/devnodes"
debugfs -w -f "$WORK/devnodes" "$OUT" >/dev/null 2>&1
debugfs -R "ls -l /dev" "$OUT" 2>/dev/null | grep -q kmsg || { echo "mkstore: device nodes missing" >&2; exit 1; }
e2fsck -fn "$OUT" >/dev/null
say "fsck clean; $(dumpe2fs -h "$OUT" 2>/dev/null | grep -E '^Filesystem features' | tr -s ' ')"
say "free: $(dumpe2fs -h "$OUT" 2>/dev/null | awk -F: '/^Free blocks/ {printf "%d MiB", $2*4/1024}')"
say "$OUT: $(du -h --apparent-size "$OUT" | cut -f1)"
