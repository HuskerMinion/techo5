#!/bin/sh
# Run by the long-running ntpd (boot.sh, -S) on its events. When it steps the clock or reaches a
# server, the RTC is written too, in UTC as the kernel reads it, and echod is told NTP has the clock,
# so Home Assistant's time leaves it alone (feature/timezone).
case "$1" in
step|stratum)
	# A board that can go back to an older kernel reading the RTC its own way (device.conf RTC_GUARD=1:
	# the Show 5 2nd gen on 6.18, which 4.9 reads after a rollback) writes it only once it has been proven
	# to agree (marker file /etc/techo5/rtc-proven). Every other board writes it, as echod does
	# (feature/timezone rtcWritable).
	if ! grep -qx 'RTC_GUARD=1' /etc/techo5/device.conf 2>/dev/null || [ -e /etc/techo5/rtc-proven ]; then
		hwclock -w -u 2>/dev/null
	fi
	: > /run/techo5/ntp-set 2>/dev/null
	;;
esac

# What the setup page's time server card shows (feature/timezone): the last sync and its offset, or why
# ntpd lost it. In RAM, so a sync every poll writes no flash. A sync clears the last failure.
case "$1" in
step|stratum|periodic)
	echo "$(date +%s) ${offset:-0}" > /run/techo5/ntp-ok 2>/dev/null
	rm -f /run/techo5/ntp-err
	;;
unsync)
	echo "$(date +%s) lost" > /run/techo5/ntp-err 2>/dev/null
	;;
esac
