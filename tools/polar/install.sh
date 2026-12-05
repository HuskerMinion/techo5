#!/bin/sh
# Puts Polar on an Echo Show that already runs TECHO5 and has SSH on.
#
#     sh install.sh <address> [folder with the release's files] [-- ssh options]
#
# The files go to /data/polar and are started at boot by /data/techo5-linux/rc.local. The read-only
# system and the bootloader are not touched: removing /data/polar and that file's contents, then
# restarting, gives back the system as it was.
set -eu

[ $# -ge 1 ] || { echo "usage: sh install.sh <address> [folder] [-- ssh options]" >&2; exit 2; }
address=$1
shift
folder=.
if [ $# -ge 1 ] && [ "$1" != "--" ]; then
	folder=$1
	shift
fi
[ $# -ge 1 ] && [ "$1" = "--" ] && shift
here=$(dirname "$0")
local_rc=$here/rc.local
[ -f "$local_rc" ] || local_rc=$folder/rc.local
for file in "$folder/echod-arm" "$folder/polar-screen" "$local_rc"; do
	[ -f "$file" ] || { echo "missing: $file" >&2; exit 1; }
done

run() { ssh "$@"; }
unit() { run $SSH_OPTIONS "root@$address" "$1"; }
SSH_OPTIONS="$*"

unit 'mkdir -p /data/polar /data/techo5-linux && chmod 700 /data/polar'

# send <file> <place>: whole or not at all, checked on the unit.
send() {
	sum=$(sha256sum "$1" | cut -d' ' -f1)
	gzip -1 -c "$1" | unit "gunzip -c > $2.new && [ \"\$(sha256sum $2.new | cut -d' ' -f1)\" = $sum ] && chmod 755 $2.new && sync && mv $2.new $2"
	echo "sent $2"
}
send "$folder/echod-arm" /data/polar/techo5
send "$folder/polar-screen" /data/polar/polar-screen

# A script somebody wrote there is kept beside the new one.
unit 'f=/data/techo5-linux/rc.local; if [ -f $f ] && grep -vqE "^#|^$" $f && ! grep -q /data/polar $f; then cp $f $f.before-polar; echo "your rc.local is kept as $f.before-polar"; fi'
send "$local_rc" /data/techo5-linux/rc.local

echo "restarting the unit"
unit 'sync; reboot'
