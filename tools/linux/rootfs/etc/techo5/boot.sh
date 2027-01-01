#!/bin/sh
# TECHO5 root filesystem: sysinit (see /etc/inittab).
#
# The initramfs hands over with /proc, /sys, /dev (tmpfs, populated by mdev),
# /run, /tmp, /data (userdata) and /store (the slot store, read-only) already
# mounted and the name of the booted slot in /run/techo5/slot. Everything here
# is best effort and logged: nothing is allowed to keep the daemon from
# starting.

PATH=/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin
export PATH
LOGDIR=/data/techo5-linux
log() { echo "<14>techo5-boot: $*" > /dev/kmsg; echo "$(cut -d' ' -f1 /proc/uptime) $*" >> /run/boot.log; }
# The boot log is root's alone: it names networks, addresses and the slots' history, and users other
# than root run on the device (feature/addons). Made so before the first line goes in. Only the logs:
# a umask for the whole script would reach the device nodes mdev makes and the sockets of what it starts.
[ -e /run/boot.log ] || (umask 077; : > /run/boot.log)
chmod 600 /run/boot.log 2>/dev/null

# What differs between devices; the Echo Show 5's values unless the image carries its own.
DATA_DEV=/dev/mmcblk0p16
STORE_DEV=/dev/mmcblk0p12
WIFI_MODULE=/vendor/lib/modules/mt76x8_wlan.ko
BT_MODULE=/vendor/lib/modules/mt76x8_bt.ko
# The SDIO host the MT7668 sits on, on the mainline kernel: t5_wifi_up powers the chip off and on
# through it when the driver makes no wlan0 (t5_wifi_reset). Only on a mainline kernel (6.x and later):
# a vendor driver taken out and the host rebound on Amazon's or LineageOS's 4.x could hang the unit.
WIFI_SDIO_HOST=
[ "$(uname -r | cut -d. -f1)" -ge 6 ] 2>/dev/null && WIFI_SDIO_HOST=/sys/bus/platform/drivers/mtk-msdc/11250000.mmc
[ -r /etc/techo5/device.conf ] && . /etc/techo5/device.conf
export T5_PRODUCT
. /lib/techo5-lib.sh

# --- Mounts the initramfs normally provides, for a boot that did not come through it.
mountpoint -q /proc || mount -t proc proc /proc
# The 2nd gen Show 5 on 6.18 boots from the pair 618/618b. Its init writes nothing to the eMMC, so the
# try of a slot on trial is taken here, as early as possible (a slot that dies before this line takes
# none, and the init falls back at once when it can), and a slot the init skipped is marked bad
# (slotctl next, NOTES-CRONOS-618-AB.md). The 4.9 initramfs does this for a and b.
case "$(cat /run/techo5/slot 2>/dev/null)" in
618|618b) slotctl next >> /run/boot.log 2>&1 || {
	log "ERROR: slotctl next failed; the slot's try was not taken and no slot state can change. /store mount: $(grep ' /store ' /proc/mounts | cut -d' ' -f3-4); block device read-only: $(blockdev --getro "$(grep ' /store ' /proc/mounts | cut -d' ' -f1)" 2>/dev/null)"
	echo "<3>techo5-boot: ERROR: /store cannot be remounted read-write (noload mount or read-only device?)" > /dev/kmsg; };;
esac
# On the Show 5s' mainline kernel (cronos, checkers), an RCU stall is a wedged core: panic, and the kernel's
# panic timeout reboots (as do its lockup detectors), rather than a unit that hangs for good. The Show 8
# 2nd gen's kernel does the same from its own command line (tools/linux/athena/kernel/pack.py). Amazon's
# and LineageOS's kernels (4.x) are left as they are.
if grep -qE 'amazon,(cronos|checkers)' /proc/device-tree/compatible 2>/dev/null &&
	[ "$(uname -r | cut -d. -f1)" -ge 6 ] 2>/dev/null; then
	echo 1 > /proc/sys/kernel/panic_on_rcu_stall 2>/dev/null
fi
# Each user sees only its own processes. The daemon hands the camera decoder a camera's login, and the
# Home Assistant stream link with its token, on the command line, which /proc/<pid>/cmdline shows to
# anyone otherwise: the receivers (streaming), the decoder (techo5-video), avahi and dbus-daemon
# (messagebus) are the users that are not root, and none of them needs another user's processes.
# dbus-daemon learns who a peer is from the socket (SO_PEERCRED) and its groups from the user database,
# not from /proc. Root sees everything, as before. hidepid=2 rather than "invisible", which these 4.9
# kernels do not know (5.8). Before anything that is not root starts.
mount -o remount,hidepid=2 /proc 2>/dev/null || log "proc: hidepid=2 refused; other users' processes stay visible"
# Users other than root run here (the receivers, the decoder, and add-ons, each as a user of its own:
# feature/addons), and root's scripts write files of fixed names. With these off, a link or a file
# another user left in a folder anyone can write to (/tmp, /run, /dev/shm) is followed or opened by root
# as if it were root's own. The kernel's protections, where it has them: links in such a folder are
# followed only when their owner is the follower or the folder's, and files and FIFOs there that root
# does not own are not opened to create. And the kernel log, where a driver can print an address or a
# name, is root's.
for k in protected_symlinks:1 protected_hardlinks:1 protected_fifos:2 protected_regular:2; do
	f=/proc/sys/fs/${k%%:*}
	[ -w "$f" ] && echo "${k##*:}" > "$f" 2>/dev/null
done
[ -w /proc/sys/kernel/dmesg_restrict ] && echo 1 > /proc/sys/kernel/dmesg_restrict
[ -w /proc/sys/kernel/kptr_restrict ] && echo 2 > /proc/sys/kernel/kptr_restrict
if [ -w /proc/sys/kernel/unprivileged_bpf_disabled ]; then
	echo 2 > /proc/sys/kernel/unprivileged_bpf_disabled 2>/dev/null ||
		echo 1 > /proc/sys/kernel/unprivileged_bpf_disabled 2>/dev/null || true
fi
[ -w /proc/sys/kernel/yama/ptrace_scope ] && echo 1 > /proc/sys/kernel/yama/ptrace_scope
# Paired Bluetooth keyboards must never trigger a VT Ctrl+Alt+Del reboot or Magic SysRq.
[ -w /proc/sys/kernel/ctrl-alt-del ] && echo 0 > /proc/sys/kernel/ctrl-alt-del
[ -w /proc/sys/kernel/sysrq ] && echo 0 > /proc/sys/kernel/sysrq
mountpoint -q /sys || mount -t sysfs sysfs /sys
if ! mountpoint -q /dev; then
	mount -t tmpfs -o mode=0755 tmpfs /dev
	mkdir -p /dev/pts
	mount -t devpts devpts /dev/pts
fi
# /run 0755, root's: a tmpfs made without a mode is 1777, which anyone can write to, and the daemon and
# these scripts use fixed names in it (a DHCP script, pid files, the receivers' folder) as root. Users
# other than root run here (feature/addons). An initramfs from before this mounted it 1777: put right
# here, before anything that is not root starts.
mountpoint -q /run || mount -t tmpfs -o mode=0755 tmpfs /run
chown 0:0 /run && chmod 755 /run
mountpoint -q /tmp || mount -t tmpfs tmpfs /tmp
# /tmp and /var/tmp are memory, and anyone can write to them: bounded, so a program of a user other
# than root (an add-on) that fills them cannot take the memory the daemon needs. TECHO5's own scripts
# keep nothing there (techo5-lib.sh, t5_tmp); 32 MB is plenty for what else might, on the smallest
# board (a Dot 2, about 445 MB free).
mount -o remount,size=32m,mode=1777 /tmp 2>/dev/null || log "tmp: could not bound /tmp"
# POSIX shared memory, where nqptp keeps the clock AirPlay 2's receiver reads (feature/streaming): mdev and
# devtmpfs make no /dev/shm, and without it the daemon keeps the classic receiver.
mkdir -p /dev/shm
mountpoint -q /dev/shm || mount -t tmpfs -o mode=1777,size=1m tmpfs /dev/shm
# Check userdata before mounting (or unmount and repair an already-mounted /data when ext4 recorded
# errors or a next-boot check was asked for: techo5-lib.sh, t5_data_fsck), and mount with commit=60 to
# spare the eMMC (t5_data_commit), falling back to the old options if commit=60 is refused.
t5_data_fsck "$LOGDIR"
t5_data_commit
# A board with no store (STORE_DEV=none: the Surface RT) skips it: mounting a name that is no block
# device leaves "Can't lookup blockdev" in the kernel log. Under a slot the init has moved the store
# here already, and mountpoint does not see it (t5_mounted): mounting it again was refused, "mount:
# mounting /dev/mmcblk0p12 on /store failed: Resource busy" in the kernel log at every slot boot.
t5_mounted /store || { [ -b "$STORE_DEV" ] && mount -t ext4 -o ro,noatime $STORE_DEV /store; }
# The root is read-only; what needs writing lives on tmpfs or userdata.
# 0755, and the logs in it root's alone (techo5-lib.sh, t5_private_logs): a tmpfs without a mode is 1777.
mount -t tmpfs -o mode=0755 tmpfs /var/log
mount -t tmpfs -o size=16m,mode=1777 tmpfs /var/tmp
mkdir -p /run/lock /run/techo5 $LOGDIR /data/misc/techo5/models
# The daemon's state (the Home Assistant key and token, the Wi-Fi's password, the SSH host keys) and the
# logs are root's alone, as on the Dot: users other than root run here (feature/addons), and a file
# made 0644 in a folder others can get through is theirs to read. The add-ons live apart, in
# /data/techo5-addons, so their users need nothing in these. /run/techo5 is root's scratch folder too
# (techo5-lib.sh, t5_tmp).
chmod 700 $LOGDIR /data/misc/techo5 /run/techo5 2>/dev/null
chmod 600 $LOGDIR/*.log $LOGDIR/*.log.1 $LOGDIR/techo5.log* 2>/dev/null
# The 1st gen Show 5 and Show 8 on 6.18, for the first start of a system on a unit: while $LOGDIR/hold-until-lifted
# exists, every start holds the daemon (techo5-run waits while /run/techo5/hold exists), so the speaker can
# be checked first. That includes the restarts this script makes itself and a start after a power cut. Only a
# person lifts it (rm /run/techo5/hold); techo5-run then removes the marker. A kernel on trial still counts
# each held start below, and the previous one is put back when its tries run out.
if { [ "${T5_BOARD:-}" = checkers618 ] || [ "${T5_BOARD:-}" = crown618 ]; } && [ -e "$LOGDIR/hold-until-lifted" ]; then
	touch /run/techo5/hold
	log "hold: the daemon is not started until rm /run/techo5/hold ($LOGDIR/hold-until-lifted)"
fi
# With the boot layer (techo5-lib.sh, t5_boot_layer) the kernel comes with the slot
# (slots/<x>/boot/boot.img) and the boot partition holds the boot layer: the kernel update is off.
if [ -n "${KERNEL_UPDATE:-}" ] && t5_boot_layer; then
	log "kernel: the boot layer starts this slot's own kernel; no kernel update"
	KERNEL_UPDATE=
fi
# /etc/hosts is a symlink to it: localhost here, and echod adds the .local names it looks up.
[ -e /run/hosts ] || printf '127.0.0.1\tlocalhost localhost.localdomain\n::1\t\tlocalhost localhost.localdomain\n' > /run/hosts
# The clock's zone lives on userdata (echod sets it from Home Assistant); a unit without one starts
# on the image's default.
if [ ! -e /data/misc/techo5/timezone ] || [ ! -e /data/misc/techo5/localtime ]; then
	zone=$(cat /etc/techo5/default-timezone 2>/dev/null || echo UTC)
	[ -e "/usr/share/zoneinfo/$zone" ] || zone=UTC
	ln -sfn "/usr/share/zoneinfo/$zone" /data/misc/techo5/localtime
	echo "$zone" > /data/misc/techo5/timezone
fi
mkdir -p -m 700 /data/misc/techo5/ssh
# Why this boot happened, for Last boot reason (feature/diag). A restart on purpose leaves its reason
# in restart-reason (shutdown.sh for any reboot through init, the daemon for its own, and the restarts
# below); a kernel that panicked leaves a dmesg record in pstore (a console record is there after every
# restart on some kernels, and says nothing); anything else is what the bootloader says. On MediaTek
# boards a restart on purpose goes through the watchdog and the bootloader calls it a watchdog reset
# (boot_reason=4, wdt_by_pass_pwk), which is why the mark is read first.
t5_boot_reason() {
	r=$(cat $LOGDIR/restart-reason 2>/dev/null)
	rm -f $LOGDIR/restart-reason
	case "$r" in update | restart | recovery)
		echo "$r"
		return
		;;
	esac
	if ls /sys/fs/pstore/dmesg-* >/dev/null 2>&1; then
		echo panic
		return
	fi
	case " $(cat /proc/cmdline) " in
	*" androidboot.bootreason=kernel_panic "* | *" boot_reason=8 "*) echo panic ;;
	*" androidboot.bootreason=wdt"* | *" boot_reason=3 "* | *" boot_reason=4 "* | *" boot_reason=9 "* | *" boot_reason=10 "*) echo watchdog ;;
	*" androidboot.bootreason=power_key "* | *" androidboot.bootreason=usb "* | *" boot_reason=0 "* | *" boot_reason=1 "*) echo power ;;
	*) echo unknown ;;
	esac
}
mount -t pstore pstore /sys/fs/pstore 2>/dev/null
reason=$(t5_boot_reason)
echo "$reason" > /run/techo5/boot-reason
log "boot reason: $reason"

# The kernel keeps its last words in RAM across a restart (pstore). Mounting it makes them readable,
# and a copy on userdata outlives the next boot; a power cut clears the RAM, so this only catches a
# device that restarted itself. The cronos kernel keeps its console there too, so every restart leaves
# the boot before's kernel log. The clock is not set yet (1970), so a copy is named by this boot's id
# as well, or each would replace the last; the newest 20 are kept.
if mount -t pstore pstore /sys/fs/pstore 2>/dev/null || [ -d /sys/fs/pstore ]; then
	# Named by a count of the boots that kept one, which orders them where the time cannot (the clock
	# is not set yet), the newest 20 kept.
	n=
	for f in /sys/fs/pstore/*; do
		[ -e "$f" ] || continue
		mkdir -p /data/techo5-linux/crash
		[ -n "$n" ] || { n=$(($(cat /data/techo5-linux/crash/.count 2>/dev/null || echo 0) + 1)); echo $n > /data/techo5-linux/crash/.count; }
		cp "$f" "/data/techo5-linux/crash/$(printf %05d $n)-$(cut -c1-8 /proc/sys/kernel/random/boot_id 2>/dev/null)-${f##*/}" 2>/dev/null &&
			log "kernel crash record kept: ${f##*/}" && rm -f "$f"
	done
	ls -1 /data/techo5-linux/crash/[0-9][0-9][0-9][0-9][0-9]-* 2>/dev/null | sort -r | tail -n +21 | while read -r f; do rm -f "$f"; done
fi
# The wake word models the image carries, any this unit does not have yet: a fresh unit gets them
# all, and one set up before a model joined the image gets it at its next update, so every unit
# offers the same words. Nothing on the unit is replaced or removed, and a word the owner removed
# or replaced on the setup page (<id>.removed) stays gone.
copy_image_models() {
	src=$1 dst=$2
	[ -d "$src" ] || return 0
	mkdir -p "$dst"
	n=0
	for f in "$src"/*; do
		[ -e "$f" ] || continue
		base=${f##*/}
		[ -e "$dst/$base" ] && continue
		[ -e "$dst/${base%.*}.removed" ] && continue
		cp "$f" "$dst/" && n=$((n + 1))
	done
	if [ $n -gt 0 ]; then
		log "wake word models: $n files added from the image"
	fi
}
copy_image_models /usr/share/techo5/models /data/misc/techo5/models
: > /run/boot.log

echo /sbin/mdev > /proc/sys/kernel/hotplug
mdev -s
# mdev, with no rules, makes every node root's alone (0660), these too, which every program may use
# (the video decoder's user among them).
chmod 666 /dev/null /dev/zero /dev/full /dev/random /dev/urandom /dev/tty /dev/ptmx 2>/dev/null
mkdir -p /dev/graphics
[ -e /dev/fb0 ] && ln -sf /dev/fb0 /dev/graphics/fb0
# The Show 5s on mainline (mtk-cpufreq, schedutil): let schedutil change the CPU frequency at
# most every 10 ms rather than every 1 ms. The driver gives no transition latency, so the default is
# 1 ms, and every change costs I2C to the sym827 (cpufreq's Vproc): the switch runs the cores on the
# 1092 MHz intermediate clock, whose OPP is 1.2 V, so even a change between two 1.15 V OPPs raises
# and lowers the voltage. At 1 ms the daemon's idle load made 4 000-4 400 I2C interrupts a second
# and kept sugov:0 at 13-15% of a core; at 10 ms, about 400-600 and 1.5-2.5%. The wake word's
# per-frame time got shorter, and the camera stream kept its rate at 4 and 20 ms. Amazon's kernel has
# neither the driver nor the governor. All measured on the 2nd gen; the 1st gen (checkers) has the same
# SoC, driver and regulator, and has not been measured. So has the 1st gen Show 8 (crown): at 1 ms, idle, about
# 1 750 I2C interrupts a second and 5% of a core for sugov:0.
if grep -qE 'amazon,(cronos|checkers|crown)' /proc/device-tree/compatible 2>/dev/null &&
	[ "$(cat /sys/devices/system/cpu/cpufreq/policy0/scaling_driver 2>/dev/null)" = mtk-cpufreq ] &&
	[ -w /sys/devices/system/cpu/cpufreq/policy0/schedutil/rate_limit_us ]; then
	echo 10000 > /sys/devices/system/cpu/cpufreq/policy0/schedutil/rate_limit_us ||
		log "cpufreq: schedutil rate limit not set"
fi
# The 2nd gen Show 8 on mainline (mtk-cpufreq): ondemand with up_threshold 80 on both clusters, in
# place of schedutil. Idle on the clock, 10 minutes each, back to back: the same temperature (36.9
# against 36.9-37.2 °C), but the wake word took 0.8 ms a frame with a worst of 4 ms, against 1.4 ms
# and 10-20 ms, and the cores were 6-8% busy against 9.5%: schedutil kept the work on the LITTLE
# cores at 793 MHz and ramped late, and its sugov threads alone took 9% of a core. A 10 ms rate limit
# made schedutil worse (the big cores at 1989 MHz 22% of the time, against 15%). The Show 5 stays on
# schedutil: ondemand halved its time at 1300 MHz, at the same temperature, with worse wake frames.
if grep -q 'amzn,athena' /proc/device-tree/compatible 2>/dev/null &&
	[ "$(cat /sys/devices/system/cpu/cpufreq/policy0/scaling_driver 2>/dev/null)" = mtk-cpufreq ]; then
	for p in /sys/devices/system/cpu/cpufreq/policy*; do
		{ grep -qw ondemand $p/scaling_available_governors 2>/dev/null &&
			echo ondemand > $p/scaling_governor && echo 80 > $p/ondemand/up_threshold; } ||
			log "cpufreq: ondemand not set on ${p##*/}"
	done
fi
# The Show 5s on mainline (mediatek-drm): on about one boot in twenty (2nd gen) the bootloader times out
# (its boot takes over 10 s rather than 4.2) and leaves the display engine unstarted, which the kernel
# cannot recover: the panel gets no frames and the screen is drawn on the cores. Such a boot says so
# on the command line (the bootloader's fps=6000, against 6206 or 6226 on a good one), so it is
# restarted at once, at most twice in a row (the count in /data is cleared by any good boot) so a
# unit that always boots this way still comes up. Amazon's and LineageOS's kernels are left alone.
# fps=6000 is what Amazon's display driver takes when the bootloader measured no rate (mtkfb.c, both
# Show 5s); how often a 1st gen's bootloader does that has not been seen.
if grep -qE 'amazon,(cronos|checkers)' /proc/device-tree/compatible 2>/dev/null &&
	[ -d /sys/bus/platform/drivers/mediatek-drm ]; then
	stalls=/data/techo5-linux/display-stall-reboots
	if grep -qw 'fps=6000' /proc/cmdline; then
		n=$(cat "$stalls" 2>/dev/null || echo 0)
		if [ "$n" -lt 2 ]; then
			echo $((n + 1)) > "$stalls"
			sync
			log "display: the bootloader left the display unstarted (fps=6000); restarting ($((n + 1)) of 2)"
			echo recovery > $LOGDIR/restart-reason
			reboot
			sleep 60
		fi
		log "display: the bootloader left the display unstarted again; carrying on"
	else
		rm -f "$stalls"
	fi
fi
hostname -F /etc/hostname
log "slot $(cat /run/techo5/slot 2>/dev/null || echo '?'): $(cat /etc/techo5-release 2>/dev/null)"

# --- The TECHO5 mark until the daemon draws (BOOT_SPLASH=1, device.conf: the MT8163 boards on 6.18). Their
# display driver takes the bootloader's logo away as it starts, seconds into the boot, and the daemon opens
# the screen some 20 s later: the screen was black in between (#1264). In the background and bounded, so
# nothing waits for it. It is stopped at the end of this script at the latest: the daemon and this must
# never draw at the same time.
SPLASH_PID=
if [ "${BOOT_SPLASH:-0}" = 1 ]; then
	(
		trap 'exit 0' TERM
		n=0; while [ $n -lt 5 ] && [ ! -e /dev/fb0 ]; do sleep 1; n=$((n+1)); done
		[ -e /dev/fb0 ] || { log "screen: no framebuffer for the boot mark"; exit 0; }
		# A stop between the start and p=$! is kept until p is known. The wait is for the screen to be let go of.
		stop=; trap 'stop=1' TERM
		# Under a name of its own, which t5_daemon_pid leaves out: stuck in the display driver of a bad kernel,
		# it must not pass for a daemon that settled.
		ln -sf /usr/local/bin/techo5 /run/techo5/boot-mark
		/run/techo5/boot-mark tools boot-splash >/run/boot-splash.out 2>&1 &
		p=$!
		trap 'kill -9 $p 2>/dev/null; wait $p 2>/dev/null; exit 0' TERM
		[ -z "$stop" ] || { kill -9 $p 2>/dev/null; wait $p 2>/dev/null; exit 0; }
		n=0; while [ $n -lt 10 ] && kill -0 $p 2>/dev/null; do sleep 1; n=$((n+1)); done
		kill -9 $p 2>/dev/null
		wait $p; rc=$?
		if [ $rc = 0 ]; then
			log "screen: the boot mark is up, seen at $(cut -d' ' -f1 /proc/uptime) s"
		elif [ $rc = 137 ]; then
			log "screen: the boot mark's program was stopped after $n s: $(tail -n 1 /run/boot-splash.out 2>/dev/null)"
		else
			log "screen: the boot mark could not be shown: $(tail -n 1 /run/boot-splash.out 2>/dev/null)"
		fi
	) &
	SPLASH_PID=$!
fi

# --- Vendor tree: the Wi-Fi and Bluetooth drivers, firmware and audio tuning from the unit's own
# LineageOS. Images don't carry it (it isn't ours to publish): it is kept once in the store, taken
# from wherever this unit already has it (the installer puts it there; a unit coming from an image
# that carried it adopts it from a slot), and appears at /vendor in every slot.
VMOD=${WIFI_MODULE#/vendor/}
# A unit whose own vendor partition holds them (VENDOR_DEV, device.conf: athena) mounts it read-only
# at /vendor as it is, and nothing is copied into the store.
if [ -n "${VENDOR_DEV:-}" ] && ! mountpoint -q /vendor; then
	mount -t ext4 -o ro,noatime "$VENDOR_DEV" /vendor && log "vendor tree: $VENDOR_DEV at /vendor" ||
		log "vendor tree: mounting $VENDOR_DEV failed"
fi
[ -n "${FIRMWARE_PATH:-}" ] && printf %s "$FIRMWARE_PATH" > /sys/module/firmware_class/parameters/path 2>/dev/null
# A unit whose Wi-Fi driver is built into its kernel and that has no vendor partition (the Skylight)
# has no vendor tree to keep at all.
if [ -z "${VENDOR_DEV:-}" ] && [ "$WIFI_MODULE" != builtin ] && [ ! -e "/store/vendor/$VMOD" ]; then
	src=
	for d in /vendor /store/slots/a/vendor /store/slots/b/vendor; do
		[ -e "$d/$VMOD" ] && { src=$d; break; }
	done
	if [ -z "$src" ]; then
		log "vendor tree: none on this unit; no Wi-Fi or Bluetooth drivers"
	elif mount -o remount,rw /store; then
		rm -rf /store/vendor.new
		if cp -a "$src" /store/vendor.new && [ -e "/store/vendor.new/$VMOD" ]; then
			rm -rf /store/vendor && mv /store/vendor.new /store/vendor && log "vendor tree: kept in the store, from $src"
		else
			rm -rf /store/vendor.new
			log "vendor tree: copying $src into the store failed"
		fi
		sync
		mount -o remount,ro /store || log "vendor tree: the store stayed writable"
	else
		log "vendor tree: the store could not be made writable"
	fi
fi
if [ ! -e "$WIFI_MODULE" ] && [ -e "/store/vendor/$VMOD" ]; then
	mkdir -p /vendor 2>/dev/null
	mount --bind /store/vendor /vendor && log "vendor tree: /vendor is the store's"
fi

# The hardware video decoder (VENDOR_VDEC_STORE=1, device.conf): its device module, and the unit's own
# three decoder libraries kept in the store for the sandboxed helper (techo5-vdec). Neither is fatal: without them
# the video player decodes in software.
if [ "${VENDOR_VDEC_STORE:-0}" = 1 ]; then
	t5_adopt_vdec_libs || true
	modprobe mtk-vcodec-legacy 2>/dev/null || log "vendor vdec: mtk-vcodec-legacy did not load; video decodes in software"
fi

# The hardware JPEG encoder where it is a module (JPEG_ENC_MODULE, device.conf). Not fatal: without it the cores
# encode the camera's pictures.
if [ -n "${JPEG_ENC_MODULE:-}" ]; then
	modprobe "$JPEG_ENC_MODULE" 2>/dev/null || log "jpeg encoder: $JPEG_ENC_MODULE did not load; the cores encode"
fi

# --- Screen: the daemon paints it (feature/display); the bootloader's logo, or the mark above, stays until then.
# `fbprobe -hold 1m` is still there for a bare-panel check from the console.

# --- Root shell on USB serial (techo5-console attaches to it), and RNDIS where USB_RNDIS is set.
t5_usb_acm
t5_usb_net
# Bring-up SSH (BENCH_SSH_KEYS, device.conf: athena): keys only, from that directory, over USB and Wi-Fi.
if [ -n "${BENCH_SSH_KEYS:-}" ] && [ -s "$BENCH_SSH_KEYS/authorized_keys" ]; then
	t5_dropbear $LOGDIR/dropbear -s -D "$BENCH_SSH_KEYS" -P /run/dropbear-bench.pid
fi

# --- Inbound on Wi-Fi closed except what the device serves, before there is any network
# (usr/local/sbin/techo5-firewall).
/usr/local/sbin/techo5-firewall > $LOGDIR/firewall.log 2>&1

# --- Busy: what a reboot would cut off. The daemon says so in /run/techo5/busy (echod feature/busy): an
# alarm or timer ringing, a voice request, a call, a sound, music, the wake light, or an alarm due
# within 30 minutes. The network keeper, the Wi-Fi guard and the kernel loop below wait for it.
# Not forever: after BUSY_LIMIT seconds of busy in a row only a ring, or an alarm or timer due within
# the minute, still holds a reboot, so a unit that is never idle still gets its network, its update or its verdict.
BUSY_LIMIT=${BUSY_LIMIT:-7200}
# t5_busy WHO: whether a reboot now would cut something off; WHO names the caller in the log. The
# marker names the daemon's pid and the uptime it was written at, and the daemon writes it again every
# few seconds: one more than a minute old, or whose pid is not the daemon's (gone, or reused), says
# nothing. busy_since is the caller's, kept across calls.
t5_busy() {
	bp=$(sed -n 's/^pid //p' /run/techo5/busy 2>/dev/null)
	ba=$(sed -n 's/^at //p' /run/techo5/busy 2>/dev/null)
	bt=$(cut -d. -f1 /proc/uptime)
	case "$bp" in ""|*[!0-9]*) ba=-999;; esac
	case "$ba" in ""|*[!0-9]*) ba=-999;; esac
	if [ $((bt-ba)) -gt 60 ] || [ "$(cat "/proc/$bp/comm" 2>/dev/null)" != techo5 ]; then
		busy_since=
		return 1
	fi
	if [ -z "$busy_since" ]; then
		busy_since=$bt
		log "$1: waiting to reboot, the unit is busy: $(grep -vE '^(pid|at) ' /run/techo5/busy | xargs)"
	fi
	[ $((bt-busy_since)) -lt $BUSY_LIMIT ] && return 0
	# past the limit, only what rings now or within the minute
	grep -qxE 'ring|soon' /run/techo5/busy
}

# --- Wi-Fi guard: the keeper's 15 minutes, kept apart from it (WIFI_GUARD, device.conf). A chip
# reset can stick in the kernel, where nothing ends the process that waits, and the keeper's own restart is
# in that process's loop. So the keeper (and the boot's own join and Bluetooth below) leaves the uptime in keeper-beat,
# and this restarts a unit whose beat is 15 minutes old, under the keeper's rules. It reads files in /run,
# /proc and /data only, never the network or the driver. The restart is forced, with no init, shutdown.sh
# or sync in the way; a kernel that then hangs shutting the devices down is reset by its watchdog
# (mt8163 kernel patch 0080).
(
	t5_wifi_guarded || exit 0
	busy_since=
	while true; do
		sleep 60
		read -r beat phase 2>/dev/null < /run/techo5/keeper-beat || continue
		case "$beat" in ""|*[!0-9]*) continue;; esac
		now=$(cut -d. -f1 /proc/uptime)
		[ $((now-beat)) -ge 900 ] || { busy_since=; continue; }
		if [ -e /run/techo5/wifi-setup ] || [ -e /run/techo5/wifi-quiet ] || t5_wifi_reloading; then
			busy_since=
			continue
		fi
		# Not for the boot's own join: the daemon and the kernel trial's own deadline start only after it.
		if [ "$phase" != boot ]; then
			grep -q '^network={' $LOGDIR/wpa_supplicant.conf 2>/dev/null || continue
			[ -n "${KERNEL_UPDATE:-}" ] && grep -q '^trial' /data/techo5-linux/kernel/state 2>/dev/null && continue
		fi
		t5_busy guard && continue
		log "wifi: the network keeper${phase:+, or the start of Wi-Fi or Bluetooth,} has been stuck for $(((now-beat)/60)) min; forcing a restart"
		# In the background: a write or a sync that hangs must not hold the restart.
		(
			echo recovery > $LOGDIR/restart-reason
			mkdir -p $LOGDIR/wifi-fail
			dmesg | tail -n 400 > $LOGDIR/wifi-fail/stuck.txt
			sync
		) &
		sleep 10
		reboot -n -f
	done
) &

# --- Network. Credentials: the file on userdata, first written from Android's saved network.
t5_wifi_conf $LOGDIR/wpa_supplicant.conf
export UDHCPC_SCRIPT=/etc/techo5/udhcpc.sh
# Modules the Wi-Fi driver needs loaded first (WIFI_PRE_MODULES, device.conf: athena's prealloc).
for m in ${WIFI_PRE_MODULES:-}; do
	n=$(basename "$m" .ko | tr - _)
	grep -q "^$n " /proc/modules || insmod "$m" 2>"$(t5_tmp)/insmod.err" || log "wifi: insmod $m failed: $(cat "$(t5_tmp)/insmod.err")"
done
# The Wi-Fi driver's own settings (WIFI_DRIVER_CONF, device.conf: the Echo Spot): its line in config.txt
# beside its NVRAM in the vendor tree, which Broadcom's bcmdhd reads as it loads. The Spot's is
# disable_proptx=1: without it the driver turns its packet flow control on whenever an access point is
# up, and the Spot's own packets on the sign-in hotspot (feature/portal) stall the Wi-Fi link. Written
# into the store's tree and the booted slot's before the driver loads, so it holds from this boot on.
if [ -n "${WIFI_DRIVER_CONF:-}" ]; then
	stale=
	for d in /store/vendor "/store/slots/$(cat /run/techo5/slot 2>/dev/null)/vendor"; do
		[ -d "$d/firmware" ] && ! grep -qxF "$WIFI_DRIVER_CONF" "$d/firmware/config.txt" 2>/dev/null && stale="$stale $d"
	done
	if [ -z "$stale" ]; then
		:
	elif mount -o remount,rw /store; then
		for d in $stale; do
			# Its own line only: any other line the file already had stays as it was.
			f="$d/firmware/config.txt"
			{ grep -v "^${WIFI_DRIVER_CONF%%=*}=" "$f" 2>/dev/null; printf '%s\n' "$WIFI_DRIVER_CONF"; } > "$f.new" && mv "$f.new" "$f" || log "wifi: driver settings not written in $d"
		done
		sync
		mount -o remount,ro /store || log "wifi: the store stayed writable"
		log "wifi: driver settings written in$stale"
	else
		log "wifi: the store could not be made writable for the driver settings"
	fi
fi
# On MT7668 boards (mt76x8_wlan.ko), keep P2P/AP interfaces disabled at probe so nearby Apple
# devices' AirDrop/AWDL frames do not flood p2p0 and panic the kernel (#917). /etc/techo5/wifi-ap.sh
# reloads the driver with RegP2pIfAtProbe 1 only when someone starts the sign-in hotspot.
t5_wifi_p2p_off "$WIFI_MODULE"
# The screen is the daemon's, which starts only once this script ends, so the boot gives Wi-Fi a short
# while here: 20 s to join, 10 for a lease. A network that takes longer is waited for by the supplicant
# and the DHCP client, which go on in the background, and the keeper below sets the clock once the
# address comes; the daemon takes an address that comes late as it takes one from a join on the screen.
# The full 60 and 30 kept the logo up for a minute and a half when the router gave no lease at all.
# On a network that gives no IPv4 address at all but where the device has its own IPv6 address and
# route, the lease wait ends after 5 s (T5_V6_EARLY, t5_lease_wait, #1063): only here, at boot.
# The Wi-Fi guard's deadline holds for this join as well.
echo "$(cut -d. -f1 /proc/uptime) boot" > /run/techo5/keeper-beat
WIFI_WAIT=20 WIFI_LEASE_WAIT=10 T5_V6_EARLY=1
t5_wifi_up $WIFI_MODULE $LOGDIR/wpa_supplicant.conf
unset WIFI_WAIT WIFI_LEASE_WAIT T5_V6_EARLY
# No beat but around Bluetooth's start until the keeper runs: the rest is not the chip's.
rm -f /run/techo5/keeper-beat
# The sign-in hotspot is offered on such a unit only once the driver has said it took the setting, its
# own "key = value" line as it loads, never on the file alone (feature/portal, here_spot.go).
if [ -n "${WIFI_DRIVER_CONF:-}" ] && dmesg | grep -qF "${WIFI_DRIVER_CONF%%=*} = ${WIFI_DRIVER_CONF#*=}"; then
	: > /run/techo5/wifi-ap-ready
	log "wifi: driver settings in effect ($WIFI_DRIVER_CONF)"
fi
# Networks written into the file by hand reach a supplicant that started without any
# (WIFI_CONF_WATCH, device.conf: athena).
[ "${WIFI_CONF_WATCH:-}" = 1 ] && t5_wifi_watch $LOGDIR/wpa_supplicant.conf

# SSH is echod's (feature/security): off unless switched on, and only with a key on userdata.
# The clock, on an IPv4 address or on a network with IPv6 alone (#1063, t5_clock_start).
if [ -n "$IP" ] || t5_ipv6_only wlan0; then
	t5_clock_start
fi

# --- Bluetooth (only on a kernel that has it; see t5_bt_up).
# Beside the daemon where device.conf says so (BT_EARLY: the ThinkSmart View), before it elsewhere. There its driver
# sits on the Wi-Fi chip's card and can stick in the kernel as well, before the keeper and the daemon are there: the
# Wi-Fi guard's deadline holds here too.
if [ "${BT_EARLY:-}" = 1 ]; then
	t5_bt_early "$BT_MODULE" /var/log
else
	echo "$(cut -d. -f1 /proc/uptime) boot" > /run/techo5/keeper-beat
	t5_bt_up "$BT_MODULE" /var/log
	rm -f /run/techo5/keeper-beat
fi

# --- Network keeper: bring Wi-Fi back if it is gone, and reboot after 15 minutes
# without an address — an unattended unit must never sit unreachable. While the unit is busy
# (t5_busy) that reboot waits, and Wi-Fi is tried again every minute as before.
(
	down=0; lost=0; v6only=; busy_since=; asked=
	while true; do
		# For the Wi-Fi guard. No more once a reboot was asked for: one that stalls is its to end.
		[ -n "$asked" ] || cut -d. -f1 /proc/uptime > /run/techo5/keeper-beat
		sleep 60
		# Someone is choosing a network on the screen: not a fault, no reboot.
		[ -e /run/techo5/wifi-setup ] && { down=0; lost=0; continue; }
		# Wi-Fi quiet hours (echod, feature/wifiquiet): off the network on purpose until they end.
		[ -e /run/techo5/wifi-quiet ] && { down=0; lost=0; continue; }
		# A Wi-Fi driver reload is in progress (e.g. switching mt76x8_wlan for the sign-in hotspot):
		# skip this round so the keeper does not race with rmmod or t5_wifi_up.
		t5_wifi_reloading && { down=0; lost=0; continue; }
		# A lease stays on wlan0 after the link is lost, until it runs out, hours later: an address
		# is not a network. Not associated for three minutes in a row counts as down (#111).
		if t5_wifi_joined; then lost=0; else lost=$((lost+1)); fi
		if [ -n "$(t5_ip)" ] && [ $lost -lt 3 ]; then
			down=0; v6only=
			# An address without a default route is the aftermath of the link bouncing:
			# udhcpc does not put the route back. Renewing the lease does, and techo5-net
			# puts a fixed address's route back the same way.
			if ! ip route show default 2>/dev/null | grep -q default; then
				log "network: address but no default route; renewing the lease"
				if [ -x /usr/local/sbin/techo5-net ]; then
					/usr/local/sbin/techo5-net renew
				else
					killall udhcpc 2>/dev/null
					udhcpc -i wlan0 $(t5_dhcp_bcast) -b -R -t 10 -p /run/udhcpc.pid -s "${UDHCPC_SCRIPT:-/usr/share/udhcpc/default.script}" $(t5_dhcp_args) > "$(t5_tmp)/udhcpc.log" 2>&1
				fi
			fi
			# The clock is set once there is an address (t5_clock_keep).
			t5_clock_keep
			# A fixed address whose gateway stays silent gives way to DHCP until it answers again
			# (techo5-net check): without it, a device whose router moved to another subnet, or
			# whose supplicant hung, would keep an address and a route and never be noticed.
			[ -x /usr/local/sbin/techo5-net ] && /usr/local/sbin/techo5-net check
			# Prefer 5 GHz off (echod, feature/wifiband): the link stays on the band it is on.
			if [ -e /run/techo5/wifi-keep-band ]; then
				t5_wifi_unpin
			else
				t5_wifi_prefer5
			fi
			continue
		fi
		# Joined, with no IPv4 address at all but on IPv6 (t5_ipv6_only, #1063): a network that gives no
		# IPv4 lease, where the device is reached over IPv6. That is a network, not one to tear down and
		# rejoin every minute and reboot over after 15. The lease client is kept running for a lease that
		# comes later, which the branch above then takes as it always has. Said once until it changes.
		if [ $lost -eq 0 ] && t5_ipv6_only wlan0; then
			down=0
			[ -n "$v6only" ] || log "network: no IPv4 address, but on IPv6; treating it as up"
			v6only=1
			# The clock as on IPv4: a time server named by its IPv6 address, or by a name where the
			# network gives the device a name server, sets it (t5_clock_keep).
			t5_clock_keep
			if ! pidof udhcpc >/dev/null; then
				if [ -x /usr/local/sbin/techo5-net ]; then
					/usr/local/sbin/techo5-net up
				else
					udhcpc -i wlan0 $(t5_dhcp_bcast) -b -R -t 10 -p /run/udhcpc.pid -s "${UDHCPC_SCRIPT:-/usr/share/udhcpc/default.script}" $(t5_dhcp_args) > "$(t5_tmp)/udhcpc.log" 2>&1
				fi
			fi
			continue
		fi
		v6only=
		# No network saved: nothing a restart or a reboot could join. The supplicant only has to
		# be there, for the screen's Wi-Fi page to add one. Killing it here each minute used to
		# leave none at all, and the page never opened.
		if ! grep -q '^network={' $LOGDIR/wpa_supplicant.conf 2>/dev/null; then
			down=0
			pidof wpa_supplicant >/dev/null || t5_wifi_up $WIFI_MODULE $LOGDIR/wpa_supplicant.conf
			continue
		fi
		down=$((down+1))
		if [ $lost -ge 3 ]; then
			log "network: not associated for $lost min, down for $down"
		else
			log "network: no address for $down min"
		fi
		if [ $down -ge 15 ]; then
			# A wait of an earlier outage does not count toward this one's limit.
			[ $down -eq 15 ] && busy_since=
			# A kernel on trial is rebooted by its own loop below, which tells a boot that only
			# lacked a network from one that failed: this reboot would count it as failed.
			if [ -n "${KERNEL_UPDATE:-}" ] && grep -q '^trial' /data/techo5-linux/kernel/state 2>/dev/null; then
				[ $down -eq 15 ] && log "network: down, but a kernel is on trial; its own loop reboots"
			elif ! t5_busy network; then
				log "network: rebooting"
				echo recovery > $LOGDIR/restart-reason
				asked=1
				sync
				reboot
			fi
		fi
		killall udhcpc wpa_supplicant 2>/dev/null
		# A new supplicant has no channel pin (t5_wifi_prefer5).
		rm -f /run/techo5/prefer5-pin /run/techo5/prefer5-pin.miss
		# Gone before it is started again: t5_wifi_up starts one only when none is running, and
		# one still on its way out counts.
		n=0; while [ $n -lt 10 ] && pidof wpa_supplicant >/dev/null; do sleep 1; n=$((n+1)); done
		t5_wifi_up $WIFI_MODULE $LOGDIR/wpa_supplicant.conf
	done
) &

# --- Hardware that comes up late (HW_WAIT, device.conf: athena on mainline, whose sound card and
# backlight probe ~11 s into the boot): the daemon opens them once, at its start, so it waits here.
for p in ${HW_WAIT:-}; do
	n=0; while [ $n -lt 30 ] && [ ! -e "$p" ]; do sleep 1; n=$((n+1)); done
	if [ -e "$p" ]; then log "hardware: $p after ${n}s"; else log "hardware: no $p after 30s"; fi
done

# --- Slot trial: this slot is committed once the daemon has been running for
# five minutes without a restart — the same evidence the daemon itself takes
# before it commits an update of its own. Until then every boot costs a try,
# and a boot where that never happens within TRIAL_TIMEOUT seconds reboots on
# its own: a slot whose daemon keeps dying must not sit there reachable but
# useless, it must use up its tries and let the initramfs fall back.
# TRIAL_NEEDS_NETWORK=1 (trial.conf; off by default) also wants a network, an
# address with a default route, before committing: a slot that cannot reach
# the network (its Wi-Fi driver does not fit the kernel, say) then uses up its
# tries rather than leaving the unit unreachable for good. It is off because
# a network without a gateway never has a default route, and an update there
# would never be committed.
#
# With the boot layer, a fallback it made (the active slot used up its tries) goes
# to the store too, so the next update goes into the slot that failed rather than
# being refused as the running root (slotctl follow).
t5_ab_slot >/dev/null && slotctl follow >> /run/boot.log 2>&1
#
# With the boot layer (techo5-lib.sh, t5_ab_slot) the slot it booted is also on
# trial while its A/B record has not marked it successful, and the boot layer,
# not the initramfs, counts the tries; slotctl commit marks the record too.
# Without the boot layer this is the slot trial it always was.
TRIAL_SETTLE=${TRIAL_SETTLE:-300}
TRIAL_TIMEOUT=${TRIAL_TIMEOUT:-900}
TRIAL_NEEDS_NETWORK=${TRIAL_NEEDS_NETWORK:-0}
[ -r /etc/techo5/trial.conf ] && . /etc/techo5/trial.conf
# t5_has_security_gate: whether this boot's trial settle is gated on security-check (docs/security.md).
# Active ONLY when a mainline (>= 6.x) kernel ships a board hardening baseline JSON under
# /usr/share/techo5/security/baseline*.json (or TRIAL_NEEDS_SECURITY_CHECK=1 is explicitly set);
# on today's 3.18/4.4/4.9 kernels and unbaselined athena/Skylight/ThinkSmart builds, security-check
# only reports in diagnostics and Home Assistant and never blocks trial settle.
t5_has_security_gate() {
	[ "${TRIAL_NEEDS_SECURITY_CHECK:-0}" = 1 ] && return 0
	_t5_krel=$(cat "${T5_OSRELEASE:-/proc/sys/kernel/osrelease}" 2>/dev/null)
	_t5_kmaj=${_t5_krel%%.*}
	case "$_t5_kmaj" in ""|*[!0-9]*) return 1 ;; esac
	[ "$_t5_kmaj" -ge 6 ] || return 1
	for _t5_bl in "${T5_SECURITY_DIR:-/usr/share/techo5/security}"/baseline*.json; do
		# Some baseline ships, so the gate holds, unless the daemon says plainly (exit 3) that none of
		# them is this board's (a rootfs shared by several boards may carry another board's). A daemon
		# that is missing, crashes or answers anything else holds the gate: a trial is never let
		# through unchecked, and the previous kernel or slot comes back instead.
		[ -f "$_t5_bl" ] || continue
		_t5_bin=${T5_DAEMON:-/usr/local/bin/techo5}
		[ -x "$_t5_bin" ] || return 0
		timeout -s KILL "${T5_SECURITY_TIMEOUT:-60}" "$_t5_bin" tools security-check --has-baseline >/dev/null 2>&1
		[ $? -eq 3 ] && return 1
		return 0
	done
	return 1
}
# t5_security_ok: run the daemon's read-only kernel hardening and eMMC self-check, overwriting a
# single status file in /run so retries never grow /run/boot.log.
t5_security_ok() {
	_t5_bin=${T5_DAEMON:-/usr/local/bin/techo5}
	[ -x "$_t5_bin" ] || return 1 # only asked when the gate holds: no daemon, no pass
	_t5_last=${T5_SECURITY_LAST:-/run/techo5/security-check.last}
	mkdir -p "${_t5_last%/*}" 2>/dev/null || true
	# Bounded: a hung daemon is a failed check, never a trial loop stuck past its timeout.
	timeout -s KILL "${T5_SECURITY_TIMEOUT:-60}" "$_t5_bin" tools security-check --settle-gate --require-mainline > "$_t5_last" 2>&1
}
t5_log_security_fail() {
	_t5_last=${T5_SECURITY_LAST:-/run/techo5/security-check.last}
	[ -s "$_t5_last" ] || return 0
	grep -E '^(overall:|FAIL )' "$_t5_last" 2>/dev/null | head -n 16 >> "${T5_BOOT_LOG:-/run/boot.log}"
}
# trial_network: whether the trial has the network it needs (always, unless TRIAL_NEEDS_NETWORK=1).
trial_network() {
	[ "$TRIAL_NEEDS_NETWORK" = 1 ] || return 0
	ip route show default 2>/dev/null | grep -q default
}
# trial_security: require the self-check before committing a slot only when t5_has_security_gate holds.
trial_security() {
	t5_has_security_gate || return 0
	t5_security_ok
}
# t5_daemon_pid: the running daemon's pid, or nothing. Never the boot mark's program (above), which is the same
# file: busybox's pidof finds a process by its file as well as by its name.
t5_daemon_pid() {
	for _t5_dp in $(pidof techo5); do
		[ "$(cat "/proc/$_t5_dp/comm" 2>/dev/null)" = boot-mark ] && continue
		echo "$_t5_dp"
		return 0
	done
	return 1
}
# on_trial <slot>: whether the slot still has to commit.
on_trial() {
	case "$(cat /store/slots/$1.state 2>/dev/null)" in trial*) return 0;; esac
	[ "$(t5_ab_slot)" = "$1" ] && bootctl -q status 2>/dev/null | grep -q "^slot $1: .*successful 0"
}
(
	s=$(cat /run/techo5/slot 2>/dev/null)
	[ -n "$s" ] || exit 0
	on_trial "$s" || exit 0
	t5_ab_slot >/dev/null && log "slot $s: on trial; the boot layer counts its tries"
	while true; do
		sleep 15
		now=$(cut -d. -f1 /proc/uptime)
		pid=$(t5_daemon_pid)
		if [ -n "$pid" ]; then
			started=$(awk '{print int($22/100)}' /proc/$pid/stat 2>/dev/null)
			if [ -n "$started" ] && [ $((now-started)) -ge $TRIAL_SETTLE ] && trial_network && trial_security; then
				log "slot $s: daemon up for $TRIAL_SETTLE s, committing"
				slotctl commit >> /run/boot.log 2>&1
				exit 0
			fi
		fi
		if [ $now -ge $TRIAL_TIMEOUT ]; then
			if ! trial_network; then
				log "slot $s: no network within $TRIAL_TIMEOUT s; rebooting to use up a try"
			elif ! trial_security; then
				t5_log_security_fail
				log "slot $s: security-check failed within $TRIAL_TIMEOUT s; rebooting to use up a try"
			else
				log "slot $s: daemon did not settle within $TRIAL_TIMEOUT s; rebooting to use up a try"
			fi
			cp /run/boot.log $LOGDIR/boot.log 2>/dev/null
			echo recovery > $LOGDIR/restart-reason
			sync
			reboot
		fi
	done
) &

# --- Kernel (KERNEL_UPDATE, device.conf: athena on mainline, the Skylight). The slot carries the
# kernel it was tested with, and once the slot is good that kernel goes to the kernel's partition:
# athena's boot, with the unit's own amp tuning; the Skylight's recovery, as it is (`techo5 tools
# kernel`, echod/internal/update/kernel). A new kernel is on trial as a new
# slot is: every boot takes a try, a daemon that settles commits it, and one that never settles
# reboots at TRIAL_TIMEOUT to use up a try; out of tries, the previous kernel is put back.
# Settled means more for a kernel than for a slot: Wi-Fi, the sound card and the backlight are the
# kernel's, and a kernel that keeps the daemon up without a network could never be updated again. So
# it also needs an address with a default route, and every HW_WAIT device. A boot that had all of it
# but a default route still uses its try (the kernel may have broken Wi-Fi), but says so
# (`techo5 tools kernel noroute`): a kernel whose every try ended that way is put back without being
# marked bad, since the router may only have been down, and is tried again a day later.
#
# Both reboots wait while the unit is busy (t5_busy, above), though not forever.
t5_hw_there() {
	for p in ${HW_WAIT:-}; do [ -e "$p" ] || return 1; done
	return 0
}
t5_kernel_works() {
	ip route show default 2>/dev/null | grep -q default && t5_hw_there
}
# t5_kernel_trial_ok: gates settling a kernel on trial when the image ships a mainline baseline.
# Steady-state boots (kernel/state != trial*) are never gated so `kernel apply` can always run.
t5_kernel_trial_ok() {
	if grep -q '^trial' "${T5_KERNEL_STATE:-/data/techo5-linux/kernel/state}" 2>/dev/null &&
		t5_has_security_gate; then
		t5_security_ok
		return $?
	fi
	return 0
}
# t5_kernel_part_dev NAME: the eMMC partition with this name (as echod's PartitionDevice finds it).
t5_kernel_part_dev() {
	for u in $(t5_kv T5_SYS_BLOCK "/sys/class/block")/mmcblk*p*/uevent; do
		grep -qx "PARTNAME=$1" "$u" 2>/dev/null || continue
		u=${u%/uevent}
		echo "$(t5_kv T5_DEV_DIR "/dev")/${u##*/}"
		return 0
	done
	return 1
}
# t5_kread DEV LEN OUT: the first LEN bytes of DEV into OUT, all of them or a failure (a missing node,
# an I/O error and a short read are failures, never a different image).
t5_kread() {
	[ -b "$1" ] || [ -f "$1" ] || return 1
	head -c "$2" "$1" > "$3" 2>/dev/null || return 1
	[ "$(wc -c < "$3" | tr -d ' ')" = "$2" ]
}
# t5_ksha FILE: the file's sha256, 64 hex digits, or a failure (never an empty or partial sum).
t5_ksha() {
	_ksum=$(sha256sum < "$1") || return 1
	_ksum=${_ksum%% *}
	[ ${#_ksum} -eq 64 ] || return 1
	case "$_ksum" in *[!0-9a-f]*) return 1 ;; esac
	echo "$_ksum"
}
# t5_klen FILE: the file's length in bytes, a positive number, or a failure.
t5_klen() {
	_klen=$(wc -c < "$1") || return 1
	_klen=$(echo $_klen)
	case "$_klen" in ""|*[!0-9]*|0) return 1 ;; esac
	echo "$_klen"
}
# t5_kstate_write LINE: the kernel trial's state, written as echod writes it: a temporary file,
# synced, renamed over the old one.
t5_kstate_write() {
	echo "$1" > "$_kd/state.tmp" && sync && mv -f "$_kd/state.tmp" "$_kd/state" && sync
}
# t5_kernel_boot: take a try for a kernel on trial (techo5 tools kernel boot). The daemon does it, and
# puts the previous kernel back when the tries are used up. A kernel the daemon cannot run under
# (or a daemon missing or broken) would otherwise leave the trial uncounted, and the unit rebooting
# into that kernel for good. So when the daemon fails and the trial's count did not move, the count
# is taken here, and with none left the kept previous image is written back as the daemon would:
# only over the very image on trial (its sha256 over its length), only an image that matches
# prev.sha256, the cronos "writing" mark around the write, read back past the cache. The kernel on
# trial is marked bad, a cronos goes back to the slot it came from, and the unit reboots.
# t5_kv NAME DEFAULT: a test's override of NAME (T5_TEST=1 only), else DEFAULT: nothing a device's
# environment or device.conf sets can move where the fallback reads or writes.
t5_kv() {
	if [ "${T5_TEST:-}" = 1 ]; then eval "echo \"\${$1:-$2}\""; else echo "$2"; fi
}
t5_kernel_boot() {
	_kd=$(t5_kv T5_KERNEL_DIR /data/techo5-linux/kernel)
	_kbin=$(t5_kv T5_DAEMON /usr/local/bin/techo5)
	_kbefore=$(cat "$_kd/state" 2>/dev/null) || _kbefore=
	if [ -x "$_kbin" ] && "$_kbin" tools kernel boot >> "$(t5_kv T5_BOOT_LOG "/run/boot.log")" 2>&1; then
		return 0
	fi
	case "$_kbefore" in "trial "*) ;; *) return 0 ;; esac
	# The daemon got as far as counting (or restoring, or marking the restore failed): its word stands.
	[ "$(cat "$_kd/state" 2>/dev/null)" = "$_kbefore" ] || return 0
	set -- $_kbefore
	if [ $# -ne 5 ]; then
		log "kernel: the daemon could not take this boot's try, and the trial state is unreadable ($_kbefore); leaving it"
		return 1
	fi
	_kn=$2 _kw=$3 _kl=$4 _ks=$5
	# As the daemon reads it: a small try count (no more than its Tries, 3), a length up to 64 MiB, and
	# two sums of 64 hex digits; anything else is left as it is. Leading zeros go (busybox reads 08 as
	# bad octal), and the digit counts are bounded before any arithmetic.
	_kok=1
	case "$_kn" in ""|*[!0-9]*) _kok= ;; esac
	case "$_kl" in ""|*[!0-9]*) _kok= ;; esac
	[ ${#_kn} -le 3 ] && [ ${#_kl} -le 9 ] || _kok=
	for _kx in "$_kw" "$_ks"; do
		[ ${#_kx} -eq 64 ] || _kok=
		case "$_kx" in *[!0-9a-f]*) _kok= ;; esac
	done
	if [ -n "$_kok" ]; then
		_kn=${_kn#"${_kn%%[!0]*}"}; _kn=${_kn:-0}
		_kl=${_kl#"${_kl%%[!0]*}"}; _kl=${_kl:-0}
		[ "$_kn" -le 3 ] && [ "$_kl" -ge 1 ] && [ "$_kl" -le 67108864 ] || _kok=
	fi
	if [ -z "$_kok" ]; then
		log "kernel: the daemon could not take this boot's try, and the trial state is unreadable ($_kbefore); leaving it"
		return 1
	fi
	case "${T5_BOARD:-}" in skylight) _kpart=recovery ;; *) _kpart=boot ;; esac
	_klog=$(t5_kv T5_BOOT_LOG /run/boot.log)
	_kdev=$(t5_kernel_part_dev "$_kpart") || { log "kernel: no $_kpart partition; the trial is left as it is"; return 1; }
	_ktmp=$(t5_kv T5_KTMP /run/techo5-kernel-read)
	if ! t5_kread "$_kdev" "$_kl" "$_ktmp"; then
		rm -f "$_ktmp"
		log "kernel: the $_kpart partition could not be read; the trial is left as it is"
		return 1
	fi
	if ! _khave=$(t5_ksha "$_ktmp"); then
		rm -f "$_ktmp"
		log "kernel: the $_kpart partition's image could not be summed; the trial is left as it is"
		return 1
	fi
	rm -f "$_ktmp"
	if [ "$_khave" != "$_kw" ]; then
		if [ ! -e "$_kd/writing" ]; then
			log "kernel: the $_kpart partition does not hold the kernel on trial; the trial is dropped"
			rm -f "$_kd/state" && sync
			return 0
		fi
		# A write of ours that did not finish (the mark is still there): the partition is half
		# written, so the previous kernel goes back now, checked, whatever tries are left.
		log "kernel: the $_kpart partition holds a write of ours that did not finish; putting the previous kernel back"
		_kn=0
	fi
	if [ "$_kn" -gt 0 ]; then
		t5_kstate_write "trial $((_kn-1)) $_kw $_kl $_ks" || { log "kernel: the try could not be counted"; return 1; }
		log "kernel: the daemon could not take this boot's try; counted here, $((_kn-1)) boots left after this one"
		return 0
	fi
	log "kernel: the daemon could not take this boot's try and the kernel on trial has none left; putting the previous one back here"
	# Unlike the daemon, which leaves a kernel whose every try ended with only the network missing
	# unmarked (noroute), the fallback always marks it bad: it is here because the daemon could not run.
	# Marked before the write, as the daemon does, so a power cut after it never leaves it to be tried
	# again.
	if ! grep -qx "$_ks" "$_kd/bad" 2>/dev/null; then
		if ! { echo "$_ks" >> "$_kd/bad" && sync && grep -qx "$_ks" "$_kd/bad"; }; then
			log "kernel: the kernel on trial could not be marked bad; not writing the partition"
			return 1
		fi
	fi
	_kprev=$_kd/prev.img
	_kpsum=$(t5_ksha "$_kprev" 2>/dev/null) || _kpsum=
	if [ -z "$_kpsum" ] || [ "$_kpsum" != "$(cut -d' ' -f1 < "$_kd/prev.sha256" 2>/dev/null)" ]; then
		log "kernel: THE KEPT PREVIOUS KERNEL IS MISSING OR DOES NOT MATCH ITS SUM; not writing it"
		t5_kstate_write "failed $_ks"
		return 1
	fi
	if ! _kplen=$(t5_klen "$_kprev"); then
		log "kernel: the kept previous kernel's length could not be read; not writing it"
		t5_kstate_write "failed $_ks"
		return 1
	fi
	# The daemon checked the image whole before keeping it; here only its boot-image magic and that it
	# fits the partition.
	if [ "$(head -c 8 "$_kprev")" != "ANDROID!" ]; then
		log "kernel: THE KEPT PREVIOUS KERNEL IS NOT A BOOT IMAGE; not writing it"
		t5_kstate_write "failed $_ks"
		return 1
	fi
	_kpsize=$(cat "$(t5_kv T5_SYS_BLOCK "/sys/class/block")/${_kdev##*/}/size" 2>/dev/null)
	case "$_kpsize" in ""|*[!0-9]*) _kpsize=0 ;; esac
	if [ "$_kplen" -gt $((_kpsize*512)) ]; then
		log "kernel: THE KEPT PREVIOUS KERNEL ($_kplen bytes) DOES NOT FIT THE $_kpart PARTITION ($((_kpsize*512)) bytes); not writing it"
		t5_kstate_write "failed $_ks"
		return 1
	fi
	# The cronos mark goes down, durably, before the partition changes.
	if [ -n "${KERNEL_SLOT_PAIR:-}" ]; then
		{ echo "$_kpsum" > "$_kd/writing.tmp" && sync && mv -f "$_kd/writing.tmp" "$_kd/writing" && sync &&
			[ -f "$_kd/writing" ] && [ "$(cat "$_kd/writing")" = "$_kpsum" ]; } ||
			{ rm -f "$_kd/writing.tmp"; log "kernel: the writing mark could not be made; not writing the partition"; return 1; }
	fi
	_kdd=$(t5_kv T5_DD dd)
	if ! { $_kdd if="$_kprev" of="$_kdev" bs=65536 conv=notrunc,fsync 2>/dev/null && sync; } &&
		! { log "kernel: the write failed; trying once more"; $_kdd if="$_kprev" of="$_kdev" bs=65536 conv=notrunc,fsync 2>/dev/null && sync; }; then
		log "kernel: THE WRITE OF THE PREVIOUS KERNEL FAILED"
		t5_kstate_write "failed $_ks"
		return 1
	fi
	# Read back past the cache: a write that only reached the cache must not pass.
	if ! echo 3 > "$(t5_kv T5_DROP_CACHES /proc/sys/vm/drop_caches)"; then
		log "kernel: the cache could not be dropped to read the write back"
		t5_kstate_write "failed $_ks"
		return 1
	fi
	if ! t5_kread "$_kdev" "$_kplen" "$_ktmp" || [ "$(t5_ksha "$_ktmp")" != "$_kpsum" ]; then
		rm -f "$_ktmp"
		log "kernel: THE $_kpart PARTITION DOES NOT READ BACK THE PREVIOUS KERNEL"
		t5_kstate_write "failed $_ks"
		return 1
	fi
	rm -f "$_ktmp" "$_kd/writing"
	if [ -n "${KERNEL_SLOT_PAIR:-}" ] && [ -f "$_kd/prev-slot" ]; then
		_kprevslot=$(tr -d ' \t\r\n' < "$_kd/prev-slot" 2>/dev/null)
		_kcur=$(tr -d ' \t\r\n' < "$(t5_kv T5_SLOT_FILE "/run/techo5/slot")" 2>/dev/null)
		rm -f "$_kd/prev-slot"
		# Only a slot named in the file, and only when booted from the other one of the pair.
		case "$_kprevslot" in 618|618b) ;; *) _kcur= ;; esac
		case "$_kcur" in 618|618b)
			[ "$_kcur" = "$_kprevslot" ] || $(t5_kv T5_SLOTCTL "/usr/local/sbin/slotctl") rollback >> "$(t5_kv T5_BOOT_LOG "/run/boot.log")" 2>&1 ||
				log "kernel: the slot could not be put back with the kernel; the init boots the one that fits it" ;;
		esac
	fi
	rm -f "$_kd/noroute" "$_kd/state"
	sync
	log "kernel: the previous kernel is back; rebooting into it"
	echo recovery > "$(t5_kv T5_LOGDIR "$LOGDIR")/restart-reason"
	sync
	$(t5_kv T5_REBOOT "reboot") && return 0
	log "kernel: reboot failed; forcing it"
	$(t5_kv T5_REBOOT_FORCE "reboot -f") && return 0
	log "kernel: THE UNIT COULD NOT BE REBOOTED; the previous kernel is back and boots at the next restart"
	return 1
}
if [ -n "${KERNEL_UPDATE:-}" ]; then
	t5_kernel_boot || :
	(
		s=$(cat /run/techo5/slot 2>/dev/null)
		[ -n "$s" ] || exit 0
		routed=; settled=; up=; busy_since=
		while true; do
			sleep 15
			now=$(cut -d. -f1 /proc/uptime)
			ip route show default 2>/dev/null | grep -q default && routed=1
			up=
			pid=$(t5_daemon_pid)
			if [ -n "$pid" ]; then
				started=$(awk '{print int($22/100)}' /proc/$pid/stat 2>/dev/null)
				# The slot trial above commits at this same moment: wait for the slot to be good.
				[ -n "$started" ] && [ $((now-started)) -ge $TRIAL_SETTLE ] &&
					[ "$(cat "/store/slots/$s.state" 2>/dev/null)" = good ] && up=1
			fi
			if [ -n "$up" ] && t5_kernel_works && t5_kernel_trial_ok; then
				if [ -z "$settled" ]; then
					/usr/local/bin/techo5 tools kernel settled >> /run/boot.log 2>&1
					cp /run/boot.log $LOGDIR/boot.log 2>/dev/null
					settled=1
				fi
				# apply reboots when it writes a kernel
				t5_busy kernel && continue
				/usr/local/bin/techo5 tools kernel apply >> /run/boot.log 2>&1
				cp /run/boot.log $LOGDIR/boot.log 2>/dev/null
				exit 0
			fi
			if [ $now -ge $TRIAL_TIMEOUT ] && grep -q '^trial' "${T5_KERNEL_STATE:-/data/techo5-linux/kernel/state}" 2>/dev/null; then
				# Busy: the trial runs on until it is not, and may still settle meanwhile.
				t5_busy kernel && continue
				if [ -n "$up" ] && [ -z "$routed" ] && t5_hw_there && t5_kernel_trial_ok; then
					log "kernel: no default route all this boot, nothing else wrong; rebooting to use up a try"
					/usr/local/bin/techo5 tools kernel noroute >> /run/boot.log 2>&1
				else
					t5_log_security_fail
					log "kernel: daemon or security-check did not settle within $TRIAL_TIMEOUT s; rebooting to use up a try"
				fi
				cp /run/boot.log $LOGDIR/boot.log 2>/dev/null
				sync
				# Read again at the last moment: a ring may have started meanwhile. noroute counts
				# a boot once, so going round again is safe.
				t5_busy kernel && continue
				echo recovery > $LOGDIR/restart-reason
				reboot
				exit 0
			fi
		done
	) &
fi

# Anything of the owner's, kept on userdata because the root filesystem is replaced by an update: a
# helper that has to be running all the time, a mount, a tunnel. Executable, or it is not started, and
# in the background with its output captured, so a script that fails cannot hold up the daemon or
# hide why. It has to come before the log is copied to userdata, or its line is lost on the next
# boot. One previous boot's output is kept, so a helper that chatters cannot grow the file forever.
if [ -x $LOGDIR/rc.local ]; then
	mv -f $LOGDIR/rc.local.log $LOGDIR/rc.local.log.1 2>/dev/null
	($LOGDIR/rc.local > $LOGDIR/rc.local.log 2>&1) &
	log "rc.local started"
fi

# The daemon starts next and opens the screen: the boot mark's program must be gone by then. Bounded, since
# a process stuck in the display driver must not hold up the start.
if [ -n "$SPLASH_PID" ]; then
	kill $SPLASH_PID 2>/dev/null
	n=0; while [ $n -lt 3 ] && kill -0 $SPLASH_PID 2>/dev/null; do sleep 1; n=$((n+1)); done
	if kill -0 $SPLASH_PID 2>/dev/null; then log "screen: the boot mark's program did not stop"; fi
fi

cp /run/boot.log $LOGDIR/boot.log 2>/dev/null
log "boot script done"
