#!/bin/sh
# Starts the Polar web interface: dashcast and its Chromium, in the 64-bit root under /data.
# Runs on the Echo. Safe to run again: it replaces a dashcast that is already running.
set -e
APP=/data/apps/webui
R=$APP/root

mountpoint -q "$R/proc" || mount -t proc proc "$R/proc"
mountpoint -q "$R/dev" || mount --bind /dev "$R/dev"
mountpoint -q "$R/tmp" || mount -t tmpfs -o size=256m tmpfs "$R/tmp"

# The key the screen and the server share. Made here once, and never leaves the Echo.
[ -s "$APP/key" ] || (umask 077; head -c 24 /dev/urandom | base64 > "$APP/key")

killall dashcast 2>/dev/null && sleep 1
DASHCAST_KEY=$(cat "$APP/key") \
DASHCAST_PAGES="Polar=http://127.0.0.1:9556/" \
DASHCAST_FILES=/srv/www \
LISTEN=127.0.0.1:9555 \
CHROME=/usr/bin/chromium-browser \
TZ=CET-1CEST,M3.5.0,M10.5.0/3 \
HOME=/tmp \
	nohup chroot "$R" /usr/local/bin/dashcast > "$APP/dashcast.log" 2>&1 &
