#!/bin/sh
# Switch mt76x8_wlan back to RegP2pIfAtProbe 1 and reload it so ap0 exists for the sign-in hotspot
# (echod feature/portal). Safe to call when ap0 already exists.

PATH=/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin
export PATH
export UDHCPC_SCRIPT=/etc/techo5/udhcpc.sh
LOGDIR=/data/techo5-linux
log() { echo "<14>techo5-wifi-ap: $*" > /dev/kmsg; echo "$(cut -d' ' -f1 /proc/uptime) $*" >> /run/boot.log; }

[ -e /sys/class/net/ap0 ] && exit 0

WIFI_MODULE=/vendor/lib/modules/mt76x8_wlan.ko
[ -r /etc/techo5/device.conf ] && . /etc/techo5/device.conf
# Clear WIFI_SDIO_HOST after sourcing device.conf so a failed reload never runs t5_wifi_reset,
# which power-cycles the combo chip (Bluetooth half included) without running t5_bt_up afterwards.
WIFI_SDIO_HOST=
. /lib/techo5-lib.sh

trap 'if [ -r /run/techo5/wifi-reload.lock/owner ]; then read -r _p _ < /run/techo5/wifi-reload.lock/owner 2>/dev/null; [ "$_p" = "$$" ] && rm -rf /run/techo5/wifi-reload.lock; fi; exit 1' INT TERM

t5_wifi_p2p_on "$WIFI_MODULE" "$LOGDIR/wpa_supplicant.conf"
