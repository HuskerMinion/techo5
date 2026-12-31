#!/bin/sh
# TECHO5 root filesystem: shutdown (see /etc/inittab). A clean stop for the
# daemon first — it gates the amplifier before letting go of the speaker, and
# a stop on purpose is not a failed trial — then everything else.
PATH=/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin

# left: whether a process killall5 signals still runs: not init, not a kernel thread, not a zombie,
# and not in this script's own session (init starts it in one of its own, and killall5 spares it).
# A process that ends between the listing and the read is skipped without a word: the shell reports a
# file it cannot open before it gets to a redirect of the read's own errors, so those are sent away
# around it ("can't open /proc/513/stat: no such file" on the console at most shutdowns). T5_PROC
# names another /proc for a test.
left() {
	self=$(cut -d')' -f2- "${T5_PROC:-/proc}/self/stat" | cut -d' ' -f5)
	for f in "${T5_PROC:-/proc}"/[0-9]*/stat; do
		{ read -r l < "$f"; } 2>/dev/null || continue
		p=${l%% *}; set -- ${l##*) }
		case "$p:$1:$2:$4" in 1:* | 2:* | *:Z:* | *:*:2:* | *:*:*:"$self") continue;; esac
		return 0
	done
	return 1
}

# A reboot through init is one on purpose, for the next boot's reason (boot.sh), unless whoever asked
# for it left a more exact one.
[ -s /data/techo5-linux/restart-reason ] || echo restart > /data/techo5-linux/restart-reason
# Not the boot mark's program (boot.sh), the same file: stuck in the display driver, it would be waited for in vain.
daemon_pids() {
	for p in $(pidof techo5); do
		[ "$(cat "/proc/$p/comm" 2>/dev/null)" = boot-mark ] || echo "$p"
	done
}
pid=$(daemon_pids)
if [ -n "$pid" ]; then
	kill -TERM $pid
	n=0; while [ $n -lt 10 ] && [ -n "$(daemon_pids)" ]; do sleep 1; n=$((n+1)); done
fi
# Bluetooth's marker (t5_bt_guard, techo5-lib.sh) is for a start that went down on its own. One that got as
# far as a running daemon and is stopped on purpose takes its own along, so the next one has Bluetooth; an
# earlier start's stays.
m=/data/techo5-linux/bluetooth-loading
if [ -n "$pid" ] && [ -s "$m" ] && [ "$(cat "$m")" = "$(cat /proc/sys/kernel/random/boot_id)" ]; then rm -f "$m"; fi
killall dropbear ntpd udhcpc wpa_supplicant fbprobe 2>/dev/null
cp /run/boot.log /data/techo5-linux/boot.log 2>/dev/null
sync
# Whatever still runs (a board's helpers, a shell) holds files open, and umount -a then only
# remounts those filesystems read-only: a FAT one keeps its dirty bit and is "not properly
# unmounted" at the next boot.
# A second at most for them to go, ended as soon as none is left, so a normal shutdown waits for
# nothing.
killall5 -TERM
n=0; while [ $n -lt 10 ] && left; do sleep 0.1; n=$((n+1)); done
killall5 -KILL
umount -a -r 2>/dev/null
sync
