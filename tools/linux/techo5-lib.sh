# techo5-lib.sh — shell functions shared by the initramfs init (tools/linux/init)
# and the root filesystem's boot script (tools/linux/rootfs/etc/techo5/boot.sh).
# Busybox sh. The caller may define log() before sourcing; the default goes to
# the kernel log.

type log >/dev/null 2>&1 || log() { echo "<14>techo5: $*" > /dev/kmsg; }

# t5_tmp: the folder root's scripts keep their scratch files in, made if it is not there, and printed:
# /run/techo5, root's alone (0700). Not /tmp, which anyone can write to: a fixed name there could be a
# link another user (an add-on, feature/addons) left to a file of root's, which a redirect as root then
# writes over. boot.sh turns the kernel's protection against that on as well (protected_symlinks); this
# does not lean on it, since the initramfs and older kernels run these functions too.
t5_tmp() {
	_t5_r=${T5_RUN:-/run/techo5}
	[ -d "$_t5_r" ] || mkdir -p -m 0700 "$_t5_r" 2>/dev/null
	echo "$_t5_r"
}

# t5_mounted <dir>: whether a filesystem is mounted at dir, by the kernel's own list. busybox's
# mountpoint compares the directory's device with its parent's, so it says no for a filesystem
# mounted inside itself: the store at /store under a slot's root, which is a directory of the store
# bound as / (tools/linux/init, boot_slot). T5_MOUNTS names another list for a test.
t5_mounted() {
	awk -v d="$1" '$2 == d { f = 1 } END { exit !f }' "${T5_MOUNTS:-/proc/mounts}" 2>/dev/null
}

# t5_dhcp_name: the device's configured name as a DNS label for DHCP option 12: the name file's first
# line in lower case, every run of anything but a-z and 0-9 one "-", cut to 63 characters and only then
# no "-" at either end. Byte by byte (LC_ALL=C), so a letter outside ASCII is a "-" whatever the locale.
# Falls back to "techo5" while the unit has no name yet. lib/wifi's dhcpLabel is the same rule, for the
# client the daemon starts itself. T5_NAME_FILE is for the tests.
t5_dhcp_name() {
	_t5_f=${T5_NAME_FILE:-/data/misc/techo5/name}
	[ -r "$_t5_f" ] || _t5_f=/data/misc/echolocal/name
	_t5_n=$(head -n 1 "$_t5_f" 2>/dev/null | LC_ALL=C tr 'A-Z' 'a-z' | LC_ALL=C sed 's/[^a-z0-9]/-/g; s/--*/-/g' |
		cut -c1-63 | LC_ALL=C sed 's/^-//; s/-$//')
	[ -n "$_t5_n" ] || _t5_n=techo5
	echo "$_t5_n"
}

# t5_dhcp_args: udhcpc options that send the hostname (option 12) and ask the DHCP server to
# update the DNS name: "-x hostname:<name> -F <name>", and to send the network's time servers
# (option 42, "-O ntpsrv", which the udhcpc script keeps for the clock). Unquoted at the call site so
# the options arrive as six words.
t5_dhcp_args() {
	_t5_n=$(t5_dhcp_name)
	echo "-x hostname:$_t5_n -F $_t5_n -O ntpsrv"
}

# t5_dhcp_bcast: "-B", which asks the DHCP server to send its answers to everyone, unless this network's
# router was found to answer only without it (techo5-dhcp-retry, #1193). Unquoted at the call site.
t5_dhcp_bcast() {
	[ -e "${T5_DHCP_UNICAST:-/data/techo5-linux/dhcp-unicast}" ] || echo -B
}

# t5_private_logs dir name...: the named logs in dir, made root's alone (0600) before anything is
# written to them. Bluetooth's and the bus's logs name devices and addresses, and /var/log is readable
# by the users other than root that run here (feature/addons).
t5_private_logs() {
	d=$1; shift
	for n in "$@"; do
		[ -e "$d/$n" ] || (umask 077; : > "$d/$n")
		chmod 600 "$d/$n" 2>/dev/null
	done
}

# t5_board: which Echo this is, from the panel the bootloader names in the kernel command
# line. The daemon reads the same thing (internal/layout); this side needs it because one
# root filesystem serves all three boards, so the defaults below cannot be baked in per
# board. Prints nothing and returns non-zero when no panel is named.
t5_board() {
	for w in $(cat /proc/cmdline 2>/dev/null); do
		case $w in
		lcm=*checkers*) echo checkers; return 0 ;;
		lcm=*crown*) echo crown; return 0 ;;
		lcm=*cronos*) echo cronos; return 0 ;;
		esac
	done
	return 1
}

# t5_usb_acm: one CDC ACM serial function on the USB gadget (a COM port on the
# host). Idempotent. The 4.9.77 (TWRP) kernel has the legacy android_usb
# gadget, the 4.9.337 (LineageOS) kernel has configfs; both are handled.
# T5_PRODUCT names the USB serial gadget. A device may set it, and a root filesystem
# carrying /etc/techo5/device.conf does (boot.sh sources that file first); otherwise it
# follows the board, so a Show 8 does not put the Show 5's name on the gadget.
case $(t5_board) in
crown) T5_PRODUCT=${T5_PRODUCT:-Echo Show 8 Linux} ;;
*) T5_PRODUCT=${T5_PRODUCT:-Echo Show 5 Linux} ;;
esac

t5_usb_acm() {
	A=/sys/class/android_usb/android0
	G=/sys/kernel/config/usb_gadget/g1
	if [ -d $A ]; then
		[ "$(cat $A/functions 2>/dev/null)" = acm ] && [ "$(cat $A/enable 2>/dev/null)" = 1 ] && return 0
		echo 0 > $A/enable
		echo 1d6b > $A/idVendor
		echo 0104 > $A/idProduct
		echo TECHO5 > $A/iManufacturer
		echo "$T5_PRODUCT" > $A/iProduct
		echo techo5 > $A/iSerial
		echo acm > $A/functions
		[ -e $A/f_acm/instances ] && echo 1 > $A/f_acm/instances
		echo 1 > $A/enable && log "usb: legacy gadget enabled (acm)" || log "usb: legacy gadget enable failed"
		return 0
	fi
	mountpoint -q /sys/kernel/config || mount -t configfs none /sys/kernel/config 2>/dev/null || { log "usb: configfs mount failed"; return 1; }
	if [ -d $G ] && [ -n "$(cat $G/UDC 2>/dev/null)" ]; then
		return 0
	fi
	mkdir -p $G || return 1
	echo 0x1d6b > $G/idVendor
	echo 0x0104 > $G/idProduct
	echo 0x0200 > $G/bcdUSB
	mkdir -p $G/strings/0x409
	echo "TECHO5" > $G/strings/0x409/manufacturer
	echo "$T5_PRODUCT" > $G/strings/0x409/product
	echo "techo5" > $G/strings/0x409/serialnumber
	mkdir -p $G/configs/c.1/strings/0x409
	echo "acm" > $G/configs/c.1/strings/0x409/configuration
	mkdir -p $G/functions/acm.usb0
	[ -e $G/configs/c.1/acm.usb0 ] || ln -s $G/functions/acm.usb0 $G/configs/c.1/acm.usb0
	# USB_RNDIS (device.conf): a network link on the same cable, set up by t5_usb_net.
	if [ -n "${USB_RNDIS:-}" ]; then
		mkdir -p $G/functions/rndis.usb0
		[ -e $G/configs/c.1/rndis.usb0 ] || ln -s $G/functions/rndis.usb0 $G/configs/c.1/rndis.usb0
	fi
	UDC=$(ls /sys/class/udc 2>/dev/null | head -1)
	if [ -n "$UDC" ]; then
		echo "$UDC" > $G/UDC && log "usb: gadget bound to $UDC (acm)" || log "usb: bind to $UDC failed"
	else
		log "usb: no UDC; gadget not started"
	fi
	[ -e /dev/ttyGS0 ] || {
		mdev -s
		chmod 666 /dev/null /dev/zero /dev/full /dev/random /dev/urandom /dev/tty /dev/ptmx 2>/dev/null
	}
}

# t5_usb_net: when USB_RNDIS is set (device.conf; the address, e.g. 172.16.42.1), give the RNDIS
# link that address and hand the host one of .2-.9 by DHCP, with no router, so the host's own
# default route stays where it is. Idempotent. Nothing on devices that do not set USB_RNDIS.
t5_usb_net() {
	[ -n "${USB_RNDIS:-}" ] || return 0
	# The interface appears when the gadget binds; give it a few seconds.
	n=0; while [ $n -lt 5 ] && ! ip link show usb0 >/dev/null 2>&1 && ! ip link show rndis0 >/dev/null 2>&1; do
		sleep 1; n=$((n+1))
	done
	ifc=$(cat /sys/kernel/config/usb_gadget/g1/functions/rndis.usb0/ifname 2>/dev/null)
	ip link show "$ifc" >/dev/null 2>&1 || ifc=usb0
	ip link show "$ifc" >/dev/null 2>&1 || ifc=rndis0
	ip link show "$ifc" >/dev/null 2>&1 || { log "usb: no RNDIS interface"; return 1; }
	ip addr add "$USB_RNDIS/24" dev "$ifc" 2>/dev/null
	ip link set "$ifc" up
	pfx=${USB_RNDIS%.*}
	mkdir -p /run
	printf 'start %s.2\nend %s.9\ninterface %s\nlease_file /run/udhcpd-usb.leases\npidfile /run/udhcpd-usb.pid\noption subnet 255.255.255.0\n' \
		"$pfx" "$pfx" "$ifc" > /run/udhcpd-usb.conf
	[ -e /run/udhcpd-usb.pid ] && kill -0 "$(cat /run/udhcpd-usb.pid)" 2>/dev/null && return 0
	: > /run/udhcpd-usb.leases
	if command -v udhcpd >/dev/null; then
		udhcpd /run/udhcpd-usb.conf
	elif command -v busybox-extras >/dev/null; then
		busybox-extras udhcpd /run/udhcpd-usb.conf
	else
		log "usb: no udhcpd; the host needs a fixed address in $pfx.0/24"
	fi
	log "usb: $USB_RNDIS on $ifc"
}

# t5_wifi_store_records <xml>: the networks in an Android WifiConfigStore, three
# lines each on stdout - S:<name>, K:<key management>, P:<key> - with the name
# and the key still in the form Android wrote them (a quoted string, or hex for
# a name Android could not spell). P: is empty for a network with no key.
#
# Android's store is a record per network and the fields have to be read a record
# at a time. Taking the first <string name="SSID"> in the file together with the
# first <string name="PreSharedKey"> pairs the name of one network with the
# passphrase of another as soon as an open network is saved ahead of the secured
# one - the unit then cannot associate, spends its boot attempts on a network
# that was never real, and lands in rescue.
#
# The sed ahead of awk puts every element on its own line, because Android has
# written that file both pretty printed and all on one line.
t5_wifi_store_records() {
	sed 's|><|>\n<|g' "$1" | awk '
	function unent(s) {
		gsub(/&quot;/, "\"", s); gsub(/&apos;/, "\047", s)
		gsub(/&lt;/, "<", s); gsub(/&gt;/, ">", s)
		gsub(/&amp;/, "\\&", s)
		return s
	}
	function val(s) { sub(/^[^>]*>/, "", s); sub(/<\/string>.*$/, "", s); return unent(s) }
	/<Network>/ { inrec = 1; ssid = ""; key = ""; kind = "" }
	inrec && /<string name="SSID">/          { ssid = val($0) }
	inrec && /<string name="PreSharedKey">/  { key  = val($0) }
	inrec && /<string name="ConfigKey">/     { kind = val($0); sub(/^.*"/, "", kind) }
	/<\/Network>/ {
		if (inrec && ssid != "") { print "S:" ssid; print "K:" kind; print "P:" key }
		inrec = 0
	}'
}

# t5_wifi_from_store <xml>: a whole wpa_supplicant configuration on stdout, one
# network= stanza per network Android saved, in the order Android had them, so
# the unit joins whichever of them it can hear.
#
# A name goes in as hex: that is the one form wpa_supplicant reads back exactly
# as it was written, and it is the form echod's wifi package writes, which
# rewrites this same file when somebody picks a network on the screen. A key is
# Android's own text and already in the supplicant's own syntax - a quoted
# passphrase, or the 64 hex digits of a key - so it is passed through as it
# stands. A network with no key is an open one and says so; anything else with
# no key wants a certificate or a WEP key this cannot supply, and is left out.
t5_wifi_from_store() {
	printf 'ctrl_interface=/run/wpa\nupdate_config=0\n'
	t5_wifi_store_records "$1" | while IFS= read -r rec; do
		case "$rec" in
		S:*) name=${rec#S:}; continue ;;
		K:*) kind=${rec#K:}; continue ;;
		P:*) key=${rec#P:} ;;
		*)   continue ;;
		esac
		case "$name" in
		'"'*'"')
			bare=${name#\"}; bare=${bare%\"}
			hexname=$(printf %s "$bare" | od -An -v -tx1 | tr -d ' \n')
			;;
		*)
			# Android keeps a name it cannot spell as text in hex already.
			hexname=$name
			;;
		esac
		printf %s "$hexname" | grep -Eq '^([0-9a-fA-F]{2}){1,32}$' || continue
		if [ -n "$key" ]; then
			printf 'network={\n\tssid=%s\n\tscan_ssid=1\n\tpsk=%s\n}\n' "$hexname" "$key"
		elif [ "$kind" = NONE ] || [ "$kind" = OWE ]; then
			printf 'network={\n\tssid=%s\n\tscan_ssid=1\n\tkey_mgmt=NONE\n}\n' "$hexname"
		fi
	done
}

# t5_wifi_conf <file>: write a wpa_supplicant configuration from the networks
# Android had saved on userdata, unless <file> holds a network already. Nothing
# is typed and nothing leaves the device.
#
# WIFI_STORES (device.conf) names more places to look, after the usual two: on
# athena /data is a directory of Fire OS's userdata, so Fire OS's own store is
# under /store/userdata (in a slot) or /userdata (in rescue). With WIFI_STORES
# set, a file with no network in it (the header written when there was nothing
# to import) is tried again, so a store that turns up later is still taken; but
# only until one import has worked (.wifi-imported beside <file>), so networks
# forgotten on the screen afterwards stay forgotten.
t5_wifi_conf() {
	out=$1
	grep -q '^network={' "$out" 2>/dev/null && return 0
	if [ -s "$out" ]; then
		[ -n "${WIFI_STORES:-}" ] || return 0
		[ -e "$(dirname "$out")/.wifi-imported" ] && return 0
	fi
	xml=
	for c in /data/misc/apexdata/com.android.wifi/WifiConfigStore.xml /data/misc/wifi/WifiConfigStore.xml \
		${WIFI_STORES:-}; do
		[ -r "$c" ] && { xml=$c; break; }
	done
	if [ -z "$xml" ]; then
		[ -s "$out" ] && return 1
		# Nothing to take one from: a unit installed from TWRP, or one that has moved house. An empty
		# configuration still lets the supplicant start, so the screen's Wi-Fi page can find and join a
		# network; without one the page would have nothing to talk to.
		mkdir -p "$(dirname "$out")"
		umask 077
		printf 'ctrl_interface=/run/wpa\nupdate_config=0\n' > "$out"
		umask 022
		log "wifi: no saved network and no Android store; waiting for one from the screen"
		return 1
	fi
	mkdir -p "$(dirname "$out")"
	umask 077
	t5_wifi_from_store "$xml" > "$out.tmp"
	umask 022
	n=$(grep -c '^network={' "$out.tmp" 2>/dev/null)
	if [ "${n:-0}" -lt 1 ]; then
		rm -f "$out.tmp"
		log "wifi: none of Android's saved networks in $xml is one this can join"
		# The same empty configuration as with no store at all: without a file the supplicant never
		# starts and the screen's Wi-Fi page (the first-run step too) has nothing to scan with (#575).
		if [ ! -s "$out" ]; then
			umask 077
			printf 'ctrl_interface=/run/wpa\nupdate_config=0\n' > "$out"
			umask 022
			log "wifi: no saved network; waiting for one from the screen"
		fi
		return 1
	fi
	mv -f "$out.tmp" "$out"
	: > "$(dirname "$out")/.wifi-imported"
	log "wifi: configuration written from $n of Android's saved networks"
}

# t5_wifi_watch <file>: a running supplicant that read <file> while it held no network keeps none,
# however many are written into it later; it needs a reconfigure. This watches for exactly that: the
# file holding networks the supplicant does not have (by count), steady for a few seconds, while no
# one is choosing a network on the screen (/run/techo5/wifi-setup). The daemon's own writes
# (lib/wifi) reconfigure as they go, so the counts already agree there, and a join it is in the middle
# of (which pins one network with select_network) is never undone from here. An edit that only
# changes a passphrase keeps the count and is not seen: reconfigure by hand, or reboot. Runs in the
# background for good; device.conf turns it on (WIFI_CONF_WATCH=1, athena).
t5_wifi_watch() {
	conf=$1
	(
		while true; do
			sleep 5
			[ -e /run/techo5/wifi-setup ] && continue
			pidof wpa_supplicant >/dev/null || continue
			want=$(grep -c '^network={' "$conf" 2>/dev/null)
			[ "${want:-0}" -gt 0 ] || continue
			have=$(wpa_cli -p /run/wpa -i wlan0 list_networks 2>/dev/null | grep -c '^[0-9]')
			[ "$want" = "$have" ] && continue
			# Not while it is being written: the file must be the same 5 s later.
			a=$(cksum < "$conf" 2>/dev/null); sleep 5; b=$(cksum < "$conf" 2>/dev/null)
			[ "$a" = "$b" ] || continue
			if wpa_cli -p /run/wpa -i wlan0 reconfigure >/dev/null 2>&1; then
				log "wifi: $conf holds $want networks, the supplicant had $have; reconfigured"
				# The lease client started with no network is still asking; one that gave up is
				# started again.
				pidof udhcpc >/dev/null || udhcpc -i wlan0 $(t5_dhcp_bcast) -b -R -p /run/udhcpc.pid \
					-s "${UDHCPC_SCRIPT:-/usr/share/udhcpc/default.script}" $(t5_dhcp_args) > $(t5_tmp)/udhcpc.log 2>&1
			else
				log "wifi: reconfigure after a change to $conf failed"
			fi
		done
	) &
}

# t5_ipv6_private <interface>: keep this device's IPv6 addresses from spelling out its MAC, and keep
# its own address the same from one boot to the next.
#
# Linux builds an interface identifier out of the hardware address by default, so a global address
# reads as the prefix the ISP handed out followed by the device's own MAC (EUI-64: the first octet's
# universal bit flipped and ff:fe pushed through the middle). That address names the hardware, and
# goes on naming it through every prefix the ISP ever changes - a satellite in somebody's house
# should not be announcing which one it is.
#
# Stable privacy addresses (RFC 7217, addr_gen_mode 2) take the identifier from a hash of the prefix,
# the interface and a secret of the device's own instead: nothing in it names the hardware, it changes
# with every prefix, and on one network it stays the same across reboots, so Home Assistant set up
# with the device's IPv6 address finds it again (#1063). The secret is made once, 16 random bytes,
# and kept at /data/misc/techo5/ipv6-secret (T5_IPV6_SECRET), root's alone; a wiped /data makes a
# new one. Without it, addr_gen_mode 3 makes up a new secret at every boot, and the "stable"
# address with it. Temporary addresses (RFC 4941, use_tempaddr 2) stay on either way, for the
# connections the device itself starts.
#
# The secret wants Linux 4.0 and addr_gen_mode 4.5 (an earlier kernel that has the secret uses it as
# soon as it is written); where the secret cannot be kept, mode 3 as before, and a kernel that can
# do neither says so in the log rather than quietly differing.
#
# On "default" as well as the interface, so an interface the driver makes again later (the sign-in
# hotspot reloads it, wifi-ap.sh) takes the same secret. Before the link comes up, because the
# identifier is chosen when the address is generated and an address already there does not change.
t5_ipv6_private() {
	ifc=$1; mode=; want=3
	# T5_IPV6_CONF: the tests' stand-in for the kernel's tree (tools/test_ipv6_private.py).
	c=${T5_IPV6_CONF:-/proc/sys/net/ipv6/conf}
	secret=
	[ -e "$c/default/stable_secret" ] && t5_ipv6_secret "${T5_IPV6_SECRET:-/data/misc/techo5/ipv6-secret}"
	for w in default "$ifc"; do
		d=$c/$w
		[ -d "$d" ] || continue
		[ -e "$d/use_tempaddr" ] && echo 2 > "$d/use_tempaddr" 2>/dev/null
		# The secret first: the kernel refuses mode 2 while there is none.
		if [ -n "$secret" ] && echo "$secret" > "$d/stable_secret" 2>/dev/null; then
			want=2
			mode=2
		fi
		[ -e "$d/addr_gen_mode" ] || continue
		echo $want > "$d/addr_gen_mode" 2>/dev/null
		mode=$(cat "$d/addr_gen_mode" 2>/dev/null)
	done
	case "$mode" in
	2) log "ipv6: stable private addresses, from this device's own secret, not its MAC" ;;
	3) log "ipv6: addresses take a random identifier, not this device's MAC; a new one each boot" ;;
	"") log "ipv6: this kernel has no addr_gen_mode; addresses carry this device's MAC" ;;
	*) log "ipv6: addr_gen_mode stayed $mode; addresses may still carry this device's MAC" ;;
	esac
}

# t5_ipv6_secret <file>: set secret to the device's IPv6 stable secret (t5_ipv6_private), making it the first
# time: 16 bytes from the kernel's random source, written as an IPv6 address, which is how the kernel
# takes it. One small file, written once, 0600; written beside itself and moved into place, so a
# power cut leaves either no secret or a whole one. Returns non-zero, secret empty, when there is
# no secret and none can be kept. A variable, not printed: a caller's log() may print.
t5_ipv6_secret() {
	_t5_f=$1; secret=
	_t5_s=$(cat "$_t5_f" 2>/dev/null)
	_t5_re='^[0-9a-f]{4}(:[0-9a-f]{4}){7}$'
	if ! printf '%s\n' "$_t5_s" | grep -qE "$_t5_re"; then
		_t5_d=${_t5_f%/*}
		[ -d "$_t5_d" ] || mkdir -p -m 0700 "$_t5_d" 2>/dev/null || return 1
		_t5_s=$(od -An -N16 -tx1 /dev/urandom 2>/dev/null | tr -d ' \n' | sed 's/..../&:/g; s/:$//')
		printf '%s\n' "$_t5_s" | grep -qE "$_t5_re" || return 1
		rm -f "$_t5_f.new"
		if ! (umask 077; printf '%s\n' "$_t5_s" > "$_t5_f.new") || ! mv -f "$_t5_f.new" "$_t5_f"; then
			rm -f "$_t5_f.new"
			return 1
		fi
		log "ipv6: a stable secret made for this device's addresses"
	fi
	secret=$_t5_s
}

# t5_wifi_mac <iface>: the Echo Spot's bcmdhd comes up with Broadcom's placeholder address
# (00:90:4c:...), the same on every Spot, so two Spots on one network share one DHCP lease and
# knock each other off. Give it the factory address from IDME. The link has to be down, and the
# driver refuses (EBUSY) until its firmware is in: returns 1 then, to be tried again; any other
# refusal is logged and the placeholder kept. Other
# addresses are left alone, so a Show or a Dot keeps the one its router reservation is for.
t5_wifi_mac() {
	# Placeholders the drivers come up with instead of the unit's own address: Broadcom's on the Echo
	# Spot, and MediaTek's default 00:0c:43:26:60:00 on athena's MT7663 under mainline (every unit
	# the same, so two units on one network took the same DHCP lease; unit 1 and 2, 2026-10-15).
	case "$(cat "/sys/class/net/$1/address" 2>/dev/null)" in 00:90:4c:*|00:0c:43:26:60:00) ;; *) return 0 ;; esac
	mac=$(t5_idme_mac mac_addr | tr 'A-F' 'a-f')
	# Twelve digits, not all zeros, and not a group address.
	case "$mac" in 000000000000|?[13579bdf]*) mac= ;; esac
	[ ${#mac} -eq 12 ] || { log "wifi: no factory address in IDME; keeping the placeholder"; return 0; }
	# A running supplicant holds the link: changing it under one would drop the network.
	pidof wpa_supplicant >/dev/null && return 0
	ip link set "$1" down 2>/dev/null
	if ! ip link set "$1" address "$(echo "$mac" | sed 's/../&:/g; s/:$//')" 2>$(t5_tmp)/ifmac.err; then
		grep -qi busy $(t5_tmp)/ifmac.err && return 1
		log "wifi: factory address refused: $(cat $(t5_tmp)/ifmac.err)"
		return 0
	fi
	log "wifi: factory address set"
}

# t5_wifi_cfg_mac <module.ko>: the Show 5 2nd gen's MT7668 driver on 6.18 (mt76x8_wlan.ko) no longer
# reads the factory address from IDME as Amazon's 4.9 build did, and it cannot be given one later
# (no set-address hook: "ioctl 0x8924 failed: Not supported"), so it came up with MediaTek's default
# 00:0c:43:26:60:00 and missed the router's reservation (2026-12-14). It takes MacOverride/MacAddr from
# the wifi.cfg it loads at probe, which sysinit writes to the firmware view in /run (T5_FW_CFG), so
# the address from IDME is added there before the driver loads. No file there (4.9) changes nothing.
t5_wifi_cfg_mac() {
	case "$(basename "${1:-}")" in mt76x8_wlan.ko) ;; *) return 0 ;; esac
	_t5_c=${T5_FW_CFG:-/run/fw/wifi.cfg}
	[ -f "$_t5_c" ] || return 0
	_t5_mac=$(t5_idme_mac mac_addr | tr 'A-F' 'a-f')
	# Twelve digits, not all zeros, and not a group address.
	case "$_t5_mac" in 000000000000|?[13579bdf]*) _t5_mac= ;; esac
	[ ${#_t5_mac} -eq 12 ] || { log "wifi: no factory address in IDME; the driver keeps its own"; return 0; }
	_t5_mac=$(echo "$_t5_mac" | sed 's/../&:/g; s/:$//')
	# Done already (the keeper's later calls), unless a vendor file brought an override of its own.
	grep -qx "MacAddr $_t5_mac" "$_t5_c" && grep -qx 'MacOverride 1' "$_t5_c" && return 0
	if { grep -Ev '^[[:space:]]*Mac(Override|Addr)([[:space:]]|$)' "$_t5_c"; echo "MacOverride 1"
		echo "MacAddr $_t5_mac"; } > "$_t5_c.tmp" && chmod 0644 "$_t5_c.tmp" && mv -f "$_t5_c.tmp" "$_t5_c"; then
		log "wifi: factory address in wifi.cfg"
	else
		rm -f "$_t5_c.tmp"
		log "wifi: could not add the factory address to $_t5_c"
	fi
}

# _t5_wifi_cfg_mounted: whether /vendor/firmware/wifi.cfg has a bind mount over it.
# Checks /proc/mounts rather than mountpoint(1), because busybox mountpoint rejects regular files.
_t5_wifi_cfg_mounted() {
	awk '$2 == "/vendor/firmware/wifi.cfg" { ok = 1 } END { exit !ok }' "${T5_MOUNTS:-/proc/mounts}" 2>/dev/null
}

# t5_wifi_reloading: whether a Wi-Fi driver reload currently holds /run/techo5/wifi-reload.lock.
# A lock older than 180 s or whose holder process is gone is cleared as stale so the network keeper
# never stalls for good after a killed reload. Only touches _t5_* variables.
t5_wifi_reloading() {
	_t5_lk="$(t5_tmp)/wifi-reload.lock"
	[ -d "$_t5_lk" ] || return 1
	if [ ! -r "$_t5_lk/owner" ]; then
		# Give a holder that just ran mkdir a moment to write its owner stamp.
		sleep 1
		[ -d "$_t5_lk" ] || return 1
		if [ ! -r "$_t5_lk/owner" ]; then
			log "wifi: clearing stale reload lock (no owner stamp)"
			rm -rf "$_t5_lk"
			return 1
		fi
	fi
	_t5_now=$(cut -d. -f1 /proc/uptime 2>/dev/null)
	case "$_t5_now" in ''|*[!0-9]*) _t5_now=0 ;; esac
	read -r _t5_pid _t5_at < "$_t5_lk/owner" 2>/dev/null
	case "$_t5_pid" in ''|*[!0-9]*) _t5_pid= ;; esac
	case "$_t5_at" in ''|*[!0-9]*) _t5_at=0 ;; esac
	if [ $(( _t5_now - _t5_at )) -lt 180 ] && [ -n "$_t5_pid" ] && kill -0 "$_t5_pid" 2>/dev/null; then
		return 0
	fi
	log "wifi: clearing stale reload lock (pid=${_t5_pid:-?}, age=$(( _t5_now - _t5_at ))s)"
	rm -rf "$_t5_lk"
	return 1
}

# t5_wifi_p2p_off <module.ko>: on MT7668 boards (mt76x8_wlan.ko), bind-mount a copy of
# /vendor/firmware/wifi.cfg with RegP2pIfAtProbe set to 0 before the driver loads so it creates
# wlan0 alone without p2p0 or ap0. Nearby Apple devices' AirDrop/AWDL action frames otherwise flood
# p2p0 and panic the kernel (#917). Everything lives under /run (no eMMC writes); skipped once
# /run/techo5/wifi-p2p-on marks that the sign-in hotspot switched P2P/AP back on for this boot.
t5_wifi_p2p_off() {
	case "$(basename "${1:-}")" in mt76x8_wlan.ko) ;; *) return 0 ;; esac
	_t5_run=$(t5_tmp)
	[ -e "$_t5_run/wifi-p2p-on" ] && return 0
	_t5_wifi_cfg_mounted && return 0
	grep -q '^mt76x8_wlan ' /proc/modules 2>/dev/null && return 0
	[ -r /vendor/firmware/wifi.cfg ] || return 0
	grep -Eq '^[[:space:]]*RegP2pIfAtProbe[[:space:]]+1([[:space:]]|$)' /vendor/firmware/wifi.cfg || return 0
	_t5_cfg="$_t5_run/wifi.cfg"
	if ! sed -E 's/^([[:space:]]*RegP2pIfAtProbe[[:space:]]+)1([[:space:]]|$)/\10\2/' /vendor/firmware/wifi.cfg > "$_t5_cfg.tmp" ||
		! grep -Eq '^[[:space:]]*RegP2pIfAtProbe[[:space:]]+0([[:space:]]|$)' "$_t5_cfg.tmp"; then
		rm -f "$_t5_cfg.tmp"
		log "wifi: could not prepare $_t5_cfg with RegP2pIfAtProbe 0"
		return 1
	fi
	chmod 644 "$_t5_cfg.tmp" 2>/dev/null
	mv -f "$_t5_cfg.tmp" "$_t5_cfg"
	if mount --bind "$_t5_cfg" /vendor/firmware/wifi.cfg 2>"$_t5_run/wifi-cfg.err"; then
		log "wifi: RegP2pIfAtProbe 0 active for mt76x8_wlan (bind-mounted $_t5_cfg)"
		return 0
	fi
	log "wifi: could not bind-mount $_t5_cfg over /vendor/firmware/wifi.cfg: $(cat "$_t5_run/wifi-cfg.err")"
	rm -f "$_t5_cfg"
	return 1
}

# t5_wifi_p2p_on <module.ko> <wpa.conf>: switch mt76x8_wlan back to RegP2pIfAtProbe 1 for the
# sign-in hotspot so the driver registers ap0 again. Unmounts the /run/techo5/wifi.cfg override,
# unloads and reloads the driver (~30 s offline), and waits up to 20 s for /sys/class/net/ap0.
# Holds /run/techo5/wifi-reload.lock so the network keeper skips its round while this runs.
# Never unloads mt76x8_wlan when p2p0 is missing unless the RegP2pIfAtProbe 0 override was active
# (deleting p2p0 with iw after RegP2pIfAtProbe 1 makes rmmod panic in p2pNetUnregister).
t5_wifi_p2p_on() {
	_t5_mod=$1; _t5_conf=$2
	[ -e /sys/class/net/ap0 ] && return 0
	case "$(basename "${_t5_mod:-}")" in
	mt76x8_wlan.ko) ;;
	*) log "wifi: p2p_on is only for mt76x8_wlan, not ${_t5_mod:-none}"; return 1 ;;
	esac
	if t5_wifi_reloading; then
		log "wifi: another Wi-Fi reload is already in progress"
		return 1
	fi
	_t5_run=$(t5_tmp)
	_t5_lk="$_t5_run/wifi-reload.lock"
	if ! mkdir "$_t5_lk" 2>/dev/null; then
		log "wifi: could not acquire reload lock"
		return 1
	fi
	printf '%s %s\n' "$$" "$(cut -d. -f1 /proc/uptime 2>/dev/null || echo 0)" > "$_t5_lk/owner"
	_t5_mounted=0
	_t5_wifi_cfg_mounted && _t5_mounted=1
	_t5_had_override=0
	if [ "$_t5_mounted" = 1 ] || [ -e "$_t5_run/wifi.cfg" ]; then
		_t5_had_override=1
	fi
	# Guard against the iw-deleted-p2p0 case that panics rmmod in p2pNetUnregister: refuse unload
	# only when neither the bind mount nor /run/techo5/wifi.cfg is present (the file stays until a
	# switch finishes, so a retry after a reload killed post-umount is still allowed).
	if grep -q '^mt76x8_wlan ' /proc/modules 2>/dev/null && [ ! -e /sys/class/net/p2p0 ] && [ "$_t5_had_override" = 0 ]; then
		log "wifi: p2p0 is missing without the RegP2pIfAtProbe 0 override; refusing rmmod"
		rm -rf "$_t5_lk"
		return 1
	fi
	: > "$_t5_run/wifi-p2p-on"
	if [ "$_t5_mounted" = 1 ]; then
		if ! umount /vendor/firmware/wifi.cfg 2>"$_t5_run/wifi-cfg.err"; then
			log "wifi: could not unmount /vendor/firmware/wifi.cfg: $(cat "$_t5_run/wifi-cfg.err")"
			rm -rf "$_t5_lk"
			return 1
		fi
	fi
	log "wifi: reloading mt76x8_wlan with RegP2pIfAtProbe 1 for sign-in hotspot"
	killall udhcpc wpa_supplicant 2>/dev/null
	rm -f "$_t5_run/prefer5-pin" "$_t5_run/prefer5-pin.miss"
	_t5_n=0
	while [ $_t5_n -lt 10 ] && { pidof wpa_supplicant >/dev/null || pidof udhcpc >/dev/null; }; do
		sleep 1; _t5_n=$((_t5_n + 1))
	done
	if pidof wpa_supplicant >/dev/null || pidof udhcpc >/dev/null; then
		killall -9 udhcpc wpa_supplicant 2>/dev/null
		sleep 1
	fi
	ip link set wlan0 down 2>/dev/null
	if grep -q '^mt76x8_wlan ' /proc/modules 2>/dev/null; then
		if ! rmmod mt76x8_wlan 2>"$_t5_run/rmmod.err"; then
			log "wifi: rmmod mt76x8_wlan failed: $(cat "$_t5_run/rmmod.err")"
			[ "$_t5_had_override" = 1 ] && [ -e "$_t5_run/wifi.cfg" ] && ! _t5_wifi_cfg_mounted && mount --bind "$_t5_run/wifi.cfg" /vendor/firmware/wifi.cfg 2>/dev/null
			_t5_ww=${WIFI_WAIT:-}; _t5_lw=${WIFI_LEASE_WAIT:-}
			WIFI_WAIT=${_t5_ww:-45}; WIFI_LEASE_WAIT=${_t5_lw:-25}
			t5_wifi_up "$_t5_mod" "$_t5_conf"
			if [ -n "$_t5_ww" ]; then WIFI_WAIT=$_t5_ww; else unset WIFI_WAIT; fi
			if [ -n "$_t5_lw" ]; then WIFI_LEASE_WAIT=$_t5_lw; else unset WIFI_LEASE_WAIT; fi
			rm -rf "$_t5_lk"
			return 1
		fi
	fi
	sleep 2
	_t5_ww=${WIFI_WAIT:-}; _t5_lw=${WIFI_LEASE_WAIT:-}
	WIFI_WAIT=${_t5_ww:-45}; WIFI_LEASE_WAIT=${_t5_lw:-25}
	t5_wifi_up "$_t5_mod" "$_t5_conf"
	if [ -n "$_t5_ww" ]; then WIFI_WAIT=$_t5_ww; else unset WIFI_WAIT; fi
	if [ -n "$_t5_lw" ]; then WIFI_LEASE_WAIT=$_t5_lw; else unset WIFI_LEASE_WAIT; fi
	_t5_n=0
	while [ $_t5_n -lt 20 ] && [ ! -e /sys/class/net/ap0 ]; do
		sleep 1; _t5_n=$((_t5_n + 1))
	done
	rm -f "$_t5_run/wifi.cfg" "$_t5_run/wifi-cfg.err" "$_t5_run/rmmod.err"
	rm -rf "$_t5_lk"
	if [ -e /sys/class/net/ap0 ]; then
		log "wifi: mt76x8_wlan reloaded; ap0 is present"
		return 0
	fi
	log "wifi: mt76x8_wlan reloaded but ap0 did not appear"
	return 1
}

# t5_wifi_up <module.ko> <wpa.conf>: load the vendor driver if wlan0 is not
# there yet, associate, and take a DHCP lease (udhcpc stays running to renew
# it). Sets IP. The vendor driver's first full scan alone takes several
# seconds; association is allowed WIFI_WAIT seconds (60), and the lease WIFI_LEASE_WAIT (30).
t5_wifi_up() {
	mod=$1; conf=$2; IP=
	# Loopback first: nothing brought it up before (the kernel leaves it down and no init script of
	# Android's runs), and the video player's guard proxy (feature/video/guard.go) listens on it. Up,
	# it is what it is on any Linux: 127.0.0.1, which nothing on the network reaches.
	ip link set lo up 2>/dev/null
	# builtin: a driver in the kernel (athena on mainline), which makes wlan0 once its firmware is in.
	if [ "$mod" = builtin ]; then
		n=0; while [ $n -lt 20 ] && ! ip link show wlan0 >/dev/null 2>&1; do sleep 1; n=$((n+1)); done
		ip link show wlan0 >/dev/null 2>&1 || { log "wifi: no wlan0 from the built-in driver"; return 1; }
	else
		# A module must match the running kernel; retain the vendor path for 4.9.
		kernel_mod=/lib/modules/$(uname -r)/extra/mt76x8_wlan.ko
		[ -f "$kernel_mod" ] && mod=$kernel_mod
	fi
	if ! ip link show wlan0 >/dev/null 2>&1; then
		[ -e "$mod" ] || { log "wifi: driver not found at $mod"; return 1; }
		t5_wifi_cfg_mac "$mod"
		until t5_wifi_load "$mod"; do
			t5_wifi_reset "$mod" || return 1
		done
		log "wifi: driver loaded, wlan0 present"
	fi
	[ -r "$conf" ] || { log "wifi: no configuration"; return 1; }
	mkdir -p /run/wpa
	t5_ipv6_private wlan0
	n=0; until t5_wifi_mac wlan0; do
		n=$((n+1)); [ $n -ge 15 ] && { log "wifi: factory address not set: $(cat $(t5_tmp)/ifmac.err)"; break; }
		sleep 1
	done
	# The Echo Spot's bcmdhd is a USB device that downloads its firmware at insmod, drops off the bus
	# and comes back: wlan0 exists before it can be opened, and bringing it up then fails with EBUSY,
	# which leaves wpa_supplicant unable to start. Wait for the open to succeed. The Show's mt76x8 is
	# up on the first try.
	n=0; until ip link set wlan0 up 2>$(t5_tmp)/ifup.err; do
		n=$((n+1)); [ $n -ge 30 ] && { log "wifi: wlan0 would not come up: $(cat $(t5_tmp)/ifup.err)"; return 1; }
		sleep 1
	done
	[ $n -gt 0 ] && log "wifi: wlan0 up after ${n}s"
	# Power save is on in the kernel's default: the radio sleeps between beacons and the access point holds
	# what it is sent until the next one, which adds delay and jitter that received audio can stall on.
	# device.conf WIFI_POWER_SAVE=off (athena on mainline) turns it off.
	if [ "${WIFI_POWER_SAVE:-}" = off ]; then
		ps_err=$(iw dev wlan0 set power_save off 2>&1) || log "wifi: power save not turned off: $ps_err"
	fi
	if ! pidof wpa_supplicant >/dev/null; then
		wpa_supplicant -B -i wlan0 -c "$conf" -P /run/wpa.pid > $(t5_tmp)/wpa.log 2>&1
	fi
	# No network to wait for: the supplicant is up for the screen to add one, and waiting out
	# WIFI_WAIT would only hold the rest of the boot back.
	# The lease client is started too, in the background: a network joined from the screen asks it for
	# an address (lib/wifi renews it), and it keeps trying until there is one.
	if ! grep -q '^network={' "$conf"; then
		pidof udhcpc >/dev/null || udhcpc -i wlan0 $(t5_dhcp_bcast) -b -R -p /run/udhcpc.pid -s "${UDHCPC_SCRIPT:-/usr/share/udhcpc/default.script}" $(t5_dhcp_args) > $(t5_tmp)/udhcpc.log 2>&1
		log "wifi: no network saved yet"
		return 1
	fi
	n=0; while [ $n -lt ${WIFI_WAIT:-60} ]; do
		wpa_cli -p /run/wpa -i wlan0 status 2>/dev/null | grep -q '^wpa_state=COMPLETED' && break
		sleep 1; n=$((n+1))
	done
	if ! wpa_cli -p /run/wpa -i wlan0 status 2>/dev/null | grep -q '^wpa_state=COMPLETED'; then
		log "wifi: not associated ($(wpa_cli -p /run/wpa -i wlan0 status 2>/dev/null | grep wpa_state))"
		# The supplicant goes on joining; the lease client is started now so the join, when it comes, gets
		# an address without waiting for the keeper. techo5-net stops it for a fixed address once joined.
		pidof udhcpc >/dev/null || udhcpc -i wlan0 $(t5_dhcp_bcast) -b -R -p /run/udhcpc.pid -s "${UDHCPC_SCRIPT:-/usr/share/udhcpc/default.script}" $(t5_dhcp_args) > $(t5_tmp)/udhcpc.log 2>&1
		return 1
	fi
	# A mainline kernel's radio starts on the world domain (country 00), where 5 GHz is passive scan only
	# and at low power; the country goes in once joined, from the network (t5_wifi_country). The vendor
	# 4.9 drivers keep their own.
	[ "$mod" = builtin ] && t5_wifi_country
	# The address: fixed when the setting says so (techo5-net, which falls back to DHCP if the fixed
	# one does not work), else a lease.
	# The lease client starts beside the wait below rather than before it (T5_DHCP_BG, #1063): run in the
	# foreground it held this until a lease or its 10 tries of 3 s, and only then did the wait start.
	# The wait is longer by those 30 s (T5_DHCP_TRIES_S), so no lease is waited for less than before.
	if [ -x "${T5_NET:-/usr/local/sbin/techo5-net}" ]; then
		T5_DHCP_BG=1 "${T5_NET:-/usr/local/sbin/techo5-net}" up
	elif ! pidof udhcpc >/dev/null; then
		(udhcpc -i wlan0 $(t5_dhcp_bcast) -b -R -t 10 -p /run/udhcpc.pid -s "${UDHCPC_SCRIPT:-/usr/share/udhcpc/default.script}" $(t5_dhcp_args)) < /dev/null > $(t5_tmp)/udhcpc.log 2>&1 &
	fi
	t5_lease_wait $(( ${WIFI_LEASE_WAIT:-30} + ${T5_DHCP_TRIES_S:-30} ))
	case $? in
	2) log "wifi: no IPv4 lease after ${T5_V6_GRACE:-5}s, but on IPv6; not waiting longer"; return 1 ;;
	1) log "wifi: associated but no lease"; return 1 ;;
	esac
	log "wifi: $IP on wlan0"
}

# t5_lease_wait <seconds>: wait up to that long for an IPv4 address on wlan0, left in IP. Returns 0 with
# one, 1 without. Only when the caller asks for it (T5_V6_EARLY=1, the normal boot in boot.sh), a
# network with no IPv4 at all (#1063) ends the wait early, returning 2, once it is plainly IPv6 only:
# an address and a route of its own (t5_ipv6_up), and still no lease after T5_V6_GRACE seconds (5),
# which a router that hands out both has long answered by. The rescue initramfs and the keeper's
# restarts wait for IPv4 as long as before. The lease client goes on in the background for a lease
# that comes later.
t5_lease_wait() {
	IP=
	n=0; while [ $n -lt "$1" ]; do
		IP=$(ip -4 addr show wlan0 2>/dev/null | sed -n 's/.*inet \([0-9.]*\).*/\1/p' | head -1)
		[ -n "$IP" ] && return 0
		[ "${T5_V6_EARLY:-0}" = 1 ] && [ $n -ge ${T5_V6_GRACE:-5} ] && t5_ipv6_up wlan0 && return 2
		sleep 1; n=$((n+1))
	done
	return 1
}

# t5_wifi_load <module.ko>: load the Wi-Fi driver and wait for its wlan0.
t5_wifi_load() {
	insmod "$1" 2>$(t5_tmp)/insmod.err || { log "wifi: insmod failed: $(cat $(t5_tmp)/insmod.err)"; return 1; }
	n=0; while [ $n -lt 10 ] && ! ip link show wlan0 >/dev/null 2>&1; do sleep 1; n=$((n+1)); done
	ip link show wlan0 >/dev/null 2>&1 || { log "wifi: driver loaded but no wlan0"; return 1; }
}

# t5_wifi_reset <module.ko>: after a driver that made no wlan0, power the chip off and on and let
# t5_wifi_load try again, twice a boot at most. On the Show 5 the MT7668's Wi-Fi half failed so on
# 5 boots of about 260 (2026-10-17..19; Bluetooth, on the same SDIO card, came up), and the network
# keeper rebooted 15 minutes later, which always fixed it. Unbinding the SDIO host (WIFI_SDIO_HOST,
# its device in its platform driver) takes the card's supply, the chip's power, off; binding it powers
# the chip up and probes both halves again (Bluetooth's settings are made later, by t5_bt_up). The
# kernel's account of the failure is kept first, the last five in /data/techo5-linux/wifi-fail.
t5_wifi_reset() {
	h=${WIFI_SDIO_HOST:-}
	# The host itself, not only its driver: Amazon's kernels may name theirs mtk-msdc too.
	[ -n "$h" ] && [ -e "$h" ] && [ -w "${h%/*}/bind" ] || return 1
	tries=$(cat /run/techo5/wifi-resets 2>/dev/null || echo 0)
	[ "$tries" -lt 2 ] || { log "wifi: no wlan0 after two resets of the chip"; return 1; }
	echo $((tries + 1)) > /run/techo5/wifi-resets
	d=/data/techo5-linux/wifi-fail
	mkdir -p $d
	# Numbered as the crash records are (boot.sh): the clock is not set yet.
	n=$(($(cat $d/.count 2>/dev/null || echo 0) + 1))
	echo $n > $d/.count
	dmesg > "$d/$(printf %05d $n)-$(cut -c1-8 /proc/sys/kernel/random/boot_id 2>/dev/null).txt" 2>/dev/null
	ls -1 $d/[0-9][0-9][0-9][0-9][0-9]-* 2>/dev/null | sort -r | tail -n +6 | while read -r f; do rm -f "$f"; done
	m=$(basename "$1" .ko | tr - _)
	grep -q "^$m " /proc/modules && rmmod "$m" 2>/dev/null
	[ -e "$h" ] && echo "${h##*/}" > "${h%/*}/unbind"
	sleep 2
	echo "${h##*/}" > "${h%/*}/bind"
	n=0; while [ $n -lt 20 ] && [ -z "$(ls /sys/bus/sdio/devices 2>/dev/null)" ]; do sleep 1; n=$((n+1)); done
	log "wifi: no wlan0; the chip powered off and on (reset $((tries + 1))), its card back after ${n}s"
}

# t5_wifi_guarded: whether the Wi-Fi guard runs here (boot.sh): the board's Wi-Fi can leave the kernel stuck
# (the boards t5_wifi_reset runs on), and its kernel is one whose watchdog ends a restart that hangs
# (WIFI_GUARD, device.conf). Without that, the forced restart could turn an offline unit into a dead one. So the
# kernel that runs has to be the image's own (etc/techo5/kernel-build, the "#N" of uname -v): after an update an
# older one runs until the new one is written, and for good where that one was given up.
t5_own_kernel() { _t5_kb=$(cat "${T5_KERNEL_BUILD:-/etc/techo5/kernel-build}" 2>/dev/null) && [ -n "$_t5_kb" ] && case "$(uname -v)" in "#$_t5_kb "*) ;; *) false;; esac; }
t5_wifi_guarded() { t5_own_kernel && [ "${WIFI_GUARD:-}" = 1 ] && [ -n "${WIFI_SDIO_HOST:-}" ] && [ -e "$WIFI_SDIO_HOST" ] && [ "${WIFI_MODULE:-}" != builtin ]; }

# t5_ip: the current IPv4 address on wlan0, empty if none.
t5_ip() { ip -4 addr show wlan0 2>/dev/null | sed -n 's/.*inet \([0-9.]*\).*/\1/p' | head -1; }

# t5_ipv6_up [interface]: whether the interface is on an IPv6 network on its own: a global address (a
# unique local one counts) that is in use - not temporary, deprecated, still being checked or failed -
# and a default route out of it, as a router's advertisement gives. Read from the kernel's own lists
# (/proc/net/if_inet6 and ipv6_route) rather than from ip's words, which busybox and iproute2 spell
# differently. Only for a network with no IPv4 at all (#1063): see t5_ipv6_only.
t5_ipv6_up() {
	_t5_i=${1:-wlan0}
	_t5_p=${T5_PROC_NET:-/proc/net}
	awk -v i="$_t5_i" '
	function hx(s,  n, k) { n = 0; s = tolower(s); for (k = 1; k <= length(s); k++) n = n * 16 + index("0123456789abcdef", substr(s, k, 1)) - 1; return n }
	# Scope 00 is global; flags 01 temporary, 08 failed, 20 deprecated, 40 tentative.
	$6 == i && $4 == "00" { f = hx($5); if (f % 2 == 0 && int(f / 8) % 2 == 0 && int(f / 32) % 2 == 0 && int(f / 64) % 2 == 0) ok = 1 }
	END { exit !ok }' "$_t5_p/if_inet6" 2>/dev/null || return 1
	awk -v i="$_t5_i" '$1 == "00000000000000000000000000000000" && $2 == "00" && $10 == i { ok = 1 } END { exit !ok }' \
		"$_t5_p/ipv6_route" 2>/dev/null
}

# t5_ipv6_only [interface]: no IPv4 address on wlan0, but on IPv6 (t5_ipv6_up). A network that gives a
# device no IPv4 lease at all is one it can still be reached on over IPv6 (#1063); the boot's lease wait
# and the network keeper take this as a network, where they took any device without IPv4 as offline.
# Anything with an IPv4 address never gets here.
t5_ipv6_only() {
	[ -z "$(t5_ip)" ] && t5_ipv6_up "${1:-wlan0}"
}

# t5_wifi_joined: whether the supplicant is associated. An address alone does not say so: a lease
# stays on wlan0 after the link is lost, until it runs out.
t5_wifi_joined() { wpa_cli -p /run/wpa -i wlan0 status 2>/dev/null | grep -q '^wpa_state=COMPLETED'; }

# t5_wifi_country: set the Wi-Fi regulatory country once joined: the one the access point announces in
# its beacons, which is the rule where the radio is, or else the one zone.tab gives the device's time zone
# when it is a zone name (America/Chicago is US). Home Assistant mostly sends its zone as a rule
# (CST6CDT,...), which no country can be read from. With neither the radio stays on the world domain, as
# before. Setting it while joined keeps the link: the network's own channel is allowed in its country.
#
# A built-in cfg80211 asks for regulatory.db once, at boot, while the root is still the ramdisk, which
# does not have it; the failure is kept, and a country set after it falls back to CRDA, which is not
# here. reload reads the database again from the real root first.
#
# The scan results are read up to T5_COUNTRY_TRIES times [5], a second apart, until the joined network
# has a country in them: asked once, the moment the supplicant says it has joined, they now and then
# do not have it yet, and a network that does announce its country was read as announcing none (one
# of two units joined to the same access point, at the same point of the same boot script). The radio
# then stayed on the world domain until the next boot. A network that announces none costs the wait,
# and the time zone is asked as before.
t5_wifi_country() {
	_t5_cn=0
	while :; do
		cc=$(iw dev wlan0 scan dump 2>/dev/null | awk '/^BSS / { joined = /associated/ } joined && /Country:/ { print $2; exit }')
		_t5_cn=$((_t5_cn+1))
		{ [ -n "$cc" ] && [ "$cc" != XX ]; } || [ $_t5_cn -ge "${T5_COUNTRY_TRIES:-5}" ] && break
		sleep 1
	done
	from="the network"
	if [ -z "$cc" ] || [ "$cc" = XX ]; then
		zone=$(cat /data/misc/techo5/timezone 2>/dev/null)
		cc=$(awk -v z="$zone" '!/^#/ && $3 == z { print $1; exit }' /usr/share/zoneinfo/zone.tab 2>/dev/null)
		from="the time zone $zone"
	fi
	if [ -z "$cc" ]; then
		log "wifi: no country from the network or the time zone; the radio stays on the world domain"
		return 0
	fi
	err=$(iw reg reload 2>&1) || log "wifi: the regulatory database did not load: $err"
	if ! err=$(iw reg set "$cc" 2>&1); then
		log "wifi: country $cc not set: $err"
		return 0
	fi
	# The kernel takes the request whatever comes of it: say what is in force.
	now=$(iw reg get 2>/dev/null | awk '/^country / { sub(":", "", $2); print $2; exit }')
	log "wifi: country $cc asked, from $from; in force: ${now:-unknown}"
}

# t5_wifi_pin_clear <network id>: the network's pin comes off in the running supplicant: the channel, and
# the radio where t5_wifi_prefer5 pins that as well (WIFI_PIN_BSSID).
t5_wifi_pin_clear() {
	wpa_cli -p /run/wpa -i wlan0 set_network "$1" freq_list "" >/dev/null 2>&1
	[ -z "${WIFI_PIN_BSSID:-}" ] || wpa_cli -p /run/wpa -i wlan0 set_network "$1" bssid any >/dev/null 2>&1
}

# t5_wifi_unpin: take off the channel pin t5_wifi_prefer5 made, for the keeper once Prefer 5 GHz is off
# (echod, feature/wifiband): the supplicant looks on every band again. Taking it off the network in use
# does not drop the link.
t5_wifi_unpin() {
	pin=/run/techo5/prefer5-pin
	[ -s $pin ] || return 0
	t5_wifi_pin_clear "$(cut -d' ' -f1 $pin)"
	rm -f $pin $pin.miss
}

# t5_wifi_age <bssid>: how many seconds ago a scan last saw that radio, by the supplicant's list; 0 from a
# supplicant that lists it without an age, and nothing for a radio it does not list.
t5_wifi_age() {
	wpa_cli -p /run/wpa -i wlan0 bss "$1" 2>/dev/null |
		awk -F= '$1 == "id" || $1 == "bssid" {on = 1} $1 == "age" {age = $2} END {if (on) print age + 0}'
}

# t5_wifi_seen <bssid>: whether a scan has just seen that radio, making one if need be. The list keeps a
# radio for three minutes after it was last seen, and a scan made while connected does not find every radio
# each time. An older entry's age stays ahead of the seconds counted here until a scan sees the radio again.
t5_wifi_seen() {
	[ -n "$1" ] || return 1
	_t5_age=$(t5_wifi_age "$1")
	[ -n "$_t5_age" ] && [ "$_t5_age" -le 2 ] && return 0
	wpa_cli -p /run/wpa -i wlan0 scan >/dev/null 2>&1
	_t5_n=0
	while [ $_t5_n -lt 20 ]; do
		sleep 1; _t5_n=$((_t5_n+1))
		_t5_age=$(t5_wifi_age "$1")
		[ -n "$_t5_age" ] && [ "$_t5_age" -le $((_t5_n+1)) ] && return 0
	done
	return 1
}

# t5_wifi_prefer5: keep the link on the network's strongest worthwhile radio, 5 GHz first.
#
# The supplicant picks a radio at connect time and often takes 2.4 GHz, where the Bluetooth half of the
# same chip shares its antenna and spectrum: on the bench that was 1-4 MB/s against 3-12 MB/s on 5 GHz
# with earbuds connected (2026-09-16). It can also take a far 5 GHz radio: the bench once booted onto one
# at -70 dBm, took 70 s to get a lease and ran at 20-40 Mbit/s, next to a -34 dBm 2.4 GHz radio.
#
# Called by the keeper every minute. A 5 GHz radio at T5_5G_MIN dBm or better is strong: the link moves
# to the strongest one when it is on 2.4 GHz or on a weak 5 GHz radio, and from a strong one to another
# on another channel that is T5_STEP dB (8) stronger still. On a network with no strong 5 GHz radio, a
# 2.4 GHz link moves to the network's strongest 2.4 GHz radio on another channel when that is T5_STEP
# dB stronger. Only by channel: a stronger radio on the link's own channel is left to the supplicant. With no strong 5 GHz radio, a
# weak 5 GHz link moves to 2.4 GHz when that is T5_2G_GAIN dB stronger and at T5_2G_MIN or better. Until
# the link is on a strong 5 GHz radio it keeps scanning, every five minutes, so a 5 GHz radio that comes
# back (or was never listed: a connected supplicant stops scanning) is found. A move pins the running
# supplicant to the chosen channel, nothing is saved; if it does not associate there within 30 s it
# goes back to every band and leaves it for 30 minutes.
#
# Only to a radio a scan has just seen (t5_wifi_seen): the supplicant joins from its newest scan alone. Told
# to move to one that scan missed, it gave up a good link, joined nothing for 30 s, and on the way back an
# Echo Show 5 (1st gen) took a farther radio that passed almost no traffic (2026-12-23). A radio not seen is left for
# five minutes and the link is not touched. Nor is it when that scan changed the choice: an Echo Show 5 (2nd
# gen) had just moved itself to the 5 GHz radio at -35 dBm when it was sent to one at -59 (2026-12-24).
#
# A pin outlives the channel it was made for: a router on automatic channels moves its 5 GHz radio
# (radar on a DFS channel, a channel scan), and a supplicant pinned to the old channel never finds it
# again (#111). So once the link has been gone at two checks in a row, the pin comes off and the
# supplicant looks on every band again. A link on another channel than the pin's is one the pin no
# longer holds: a network joined or forgotten since reloads the supplicant without it.
#
# WIFI_PIN_BSSID=1 (device.conf) pins the strongest radio on the chosen channel by its address too, for a
# driver that takes the supplicant's choice of radio only as a hint: the Smart Clock's MT7668 driver
# joins the network's strongest radio by name whatever the channel list says, so without it a move to
# 5 GHz ends in "Authentication ... timed out". It comes off wherever the channel pin does.
t5_wifi_prefer5() {
	w="wpa_cli -p /run/wpa -i wlan0"
	pin=/run/techo5/prefer5-pin
	if [ -s $pin ]; then
		if t5_wifi_joined; then
			rm -f $pin.miss
			on=$(iw dev wlan0 link 2>/dev/null | sed -n 's/.*freq: \([0-9]*\).*/\1/p')
			# Cleared on its network as well, in case the supplicant went to another saved network
			# on its own, with no reload: the pinned one would keep only the old channel until a
			# reboot. Clearing it on the network in use does not drop the link.
			if [ -n "$on" ] && [ "${on%%.*}" != "$(cut -d' ' -f2 $pin)" ]; then
				t5_wifi_pin_clear "$(cut -d' ' -f1 $pin)"
				rm -f $pin
			fi
		elif [ -e $pin.miss ]; then
			log "wifi: not associated while pinned to $(cut -d' ' -f2 $pin) MHz; back to every band"
			t5_wifi_pin_clear "$(cut -d' ' -f1 $pin)"
			$w reassociate >/dev/null 2>&1
			rm -f $pin $pin.miss
			return 0
		else
			: > $pin.miss
		fi
	fi
	# Never while the sign-in hotspot runs (feature/portal: its leases are there only then): where the
	# hotspot shares the link's channel (the Spot, the Show 8 2nd gen), a move would take it down.
	[ -e /run/techo5/portal/leases ] && return 0
	link=$(iw dev wlan0 link 2>/dev/null)
	freq=$(echo "$link" | sed -n 's/.*freq: \([0-9]*\).*/\1/p'); freq=${freq%%.*}
	sig=$(echo "$link" | sed -n 's/.*signal: \(-*[0-9]*\).*/\1/p')
	[ -n "$freq" ] && [ -n "$sig" ] || return 0
	strong=${T5_5G_MIN:--65}
	step=${T5_STEP:-8}
	onstrong=0
	[ "$freq" -gt 4000 ] && [ "$sig" -ge "$strong" ] && onstrong=1
	now=$(cut -d. -f1 /proc/uptime)
	mkdir -p /run/techo5
	[ "$now" -ge "$(cat /run/techo5/prefer5-after 2>/dev/null || echo 0)" ] || return 0
	id=$($w list_networks 2>/dev/null | awk -F'\t' 'NR>1 && $4 ~ /CURRENT/ {print $1}')
	ssid=$($w status 2>/dev/null | sed -n 's/^ssid=//p')
	[ -n "$id" ] && [ -n "$ssid" ] || return 0

	# The strongest radio of this network on each band, as "signal freq".
	best5=$($w scan_results 2>/dev/null | awk -F'\t' -v s="$ssid" 'NR>1 && $5 == s && $2 > 4000 {print $3, $2}' | sort -n | tail -1)
	best2=$($w scan_results 2>/dev/null | awk -F'\t' -v s="$ssid" 'NR>1 && $5 == s && $2 < 4000 {print $3, $2}' | sort -n | tail -1)
	sig5=${best5%% *}; f5=${best5##* }
	sig2=${best2%% *}; f2=${best2##* }

	# Keep looking: the list ages out, and radios come and go. Not on a strong 5 GHz radio, where a scan
	# would cost the link for nothing most of the time; what the list still has is looked at all the same.
	if [ $onstrong = 0 ] && [ "$now" -ge "$(cat /run/techo5/prefer5-scan 2>/dev/null || echo 0)" ]; then
		$w scan >/dev/null 2>&1
		echo $((now + 300)) > /run/techo5/prefer5-scan
	fi

	target=
	if [ -n "$sig5" ] && [ "$sig5" -ge "$strong" ] && [ "$f5" != "$freq" ] &&
		{ [ $onstrong = 0 ] || [ $((sig5 - sig)) -ge "$step" ]; }; then
		target=$f5
		log "wifi: on $freq MHz at $sig dBm while '$ssid' has 5 GHz at $sig5 dBm; moving to $f5 MHz"
	elif [ $onstrong = 0 ] && [ "$freq" -gt 4000 ] && [ -n "$sig2" ] && [ "$sig2" -ge "${T5_2G_MIN:--60}" ] &&
		[ $((sig2 - sig)) -ge "${T5_2G_GAIN:-20}" ]; then
		target=$f2
		log "wifi: on a weak 5 GHz radio ($sig dBm) while '$ssid' has 2.4 GHz at $sig2 dBm; moving to $f2 MHz"
	elif [ "$freq" -lt 4000 ] && [ -n "$sig2" ] && [ "$f2" != "$freq" ] && [ $((sig2 - sig)) -ge "$step" ]; then
		# A network on 2.4 GHz alone (a hotel's or guest network often is): the strongest of its radios
		# there, when it is clearly stronger. The supplicant took one 8 dB weaker beside it, an outdoor
		# radio that heard the device at -86 dBm while the device heard it at -50 (2026-11-30).
		target=$f2
		log "wifi: on $freq MHz at $sig dBm while '$ssid' has $f2 MHz at $sig2 dBm; moving to $f2 MHz"
	fi
	[ -n "$target" ] || return 0
	# The radio the choice was made for: the strongest one there.
	bss=$($w scan_results 2>/dev/null | awk -F'\t' -v s="$ssid" -v f="$target" 'NR>1 && $5 == s && $2 == f {print $3, $1}' | sort -n | tail -1)
	bss=${bss##* }
	if ! t5_wifi_seen "$bss"; then
		log "wifi: a new scan does not see $target MHz; staying on $freq MHz"
		echo $((now + 300)) > /run/techo5/prefer5-after
		return 0
	fi
	# The scan can change what the choice was made on: the supplicant moves by itself on a new one, and a
	# radio the old list did not have can be the better one. Then it is chosen again at the next check.
	on=$(iw dev wlan0 link 2>/dev/null | sed -n 's/.*freq: \([0-9]*\).*/\1/p')
	more=$($w scan_results 2>/dev/null | awk -F'\t' -v s="$ssid" -v f="$target" -v b="$bss" '
		NR>1 && $5 == s && ($2 > 4000) == (f > 4000) {if ($1 == b) {mine = $3; got = 1} if (top == "" || $3 > top) top = $3}
		END {if (got) print top - mine}')
	if [ "${on%%.*}" != "$freq" ] || [ "${more:-$step}" -ge "$step" ]; then
		log "wifi: the new scan changed the choice of $target MHz; now on ${on:-no} MHz, looking again in a minute"
		return 0
	fi

	$w set_network "$id" freq_list "$target" >/dev/null 2>&1
	[ -z "${WIFI_PIN_BSSID:-}" ] || $w set_network "$id" bssid "$bss" >/dev/null 2>&1
	$w reassociate >/dev/null 2>&1
	n=0
	while [ $n -lt 30 ]; do
		sleep 2; n=$((n+2))
		f=$(iw dev wlan0 link 2>/dev/null | sed -n 's/.*freq: \([0-9]*\).*/\1/p')
		if [ "${f%%.*}" = "$target" ] && t5_wifi_joined; then
			log "wifi: on $target MHz"
			echo "$id $target" > $pin
			rm -f $pin.miss
			return 0
		fi
	done
	log "wifi: no association on $target MHz in 30 s; back to every band for 30 minutes"
	t5_wifi_pin_clear "$id"
	$w reassociate >/dev/null 2>&1
	rm -f $pin $pin.miss
	echo $((now + 1800)) > /run/techo5/prefer5-after
}

# t5_ntp_ip: whether $1 is an address a time server can have: four decimal octets, 0-255, no leading
# zeros; not 0/8, 127/8, or 224.0.0.0 and above (multicast, reserved, broadcast). The DHCP scripts and the
# setup page's reader (feature/timezone DHCPServers) apply the same rule.
t5_ntp_ip() {
	case "$1" in "" | *[!0-9.]* | .* | *. | *..*) return 1 ;; esac
	_t5_ifs=$IFS; IFS=.
	set -- $1
	IFS=$_t5_ifs
	[ $# -eq 4 ] || return 1
	_t5_first=$1
	for _t5_o in "$@"; do
		case "$_t5_o" in 0) continue ;; 0* | ????*) return 1 ;; esac
		[ "$_t5_o" -le 255 ] || return 1
	done
	[ "$_t5_first" -ne 0 ] && [ "$_t5_first" -ne 127 ] && [ "$_t5_first" -lt 224 ]
}

# t5_ntp_peers: the time servers, as ntpd's -p arguments. Several: busybox ntpd
# takes one address for each name, so pool.ntp.org alone is one pool member, and
# one that never answers left the clock at 2010 until the next reboot (#77).
# The home's own time server, set on the setup page (echod feature/timezone), is asked first, then
# NTP_SERVER from device.conf. The file holds one name or address, checked when it was saved.
# With none set there, the servers the network offered (DHCP option 42, saved in RAM by the udhcpc
# script, only dotted addresses) come first; a server set on the page always wins.
t5_ntp_peers() {
	t5_own_ntp=$(head -n 1 /data/misc/techo5/ntp-server 2>/dev/null | tr -cd 'A-Za-z0-9.:-')
	t5_dhcp_ntp=
	if [ -z "$t5_own_ntp" ]; then
		# Anything but digits and dots becomes a blank, so it cannot join two lines into an address; the
		# valid addresses are counted, so a bad one does not use up one of the four.
		t5_ntp_n=0
		for t5_ntp_s in $(head -n 16 "${T5_RUN:-/run/techo5}/ntp-dhcp" 2>/dev/null | tr -c '0-9.' ' '); do
			t5_ntp_ip "$t5_ntp_s" || continue
			t5_dhcp_ntp="$t5_dhcp_ntp $t5_ntp_s"
			t5_ntp_n=$((t5_ntp_n + 1))
			[ $t5_ntp_n -lt 4 ] || break
		done
	fi
	for s in $t5_own_ntp $t5_dhcp_ntp $NTP_SERVER time.cloudflare.com time.google.com 0.pool.ntp.org 1.pool.ntp.org 2.pool.ntp.org; do
		printf ' -p %s' "$s"
	done
}

# t5_ntp: set the clock once from NTP (the RTC is not trusted), then write it
# to the RTC so the next boot starts closer. Bounded: an unreachable server
# must not hold the boot. The RTC keeps UTC: the kernel reads it as UTC at boot,
# so local time written there started a warm reboot hours off.
t5_ntp() {
	timeout -s KILL ${NTP_WAIT:-40} ntpd -n -q $(t5_ntp_peers) > $(t5_tmp)/ntpd.log 2>&1 || {
		log "clock: ntp failed"
		# For the setup page's time server card (RAM only).
		echo "$(date +%s) none" > "${T5_RUN:-/run/techo5}/ntp-err" 2>/dev/null
		return 1
	}
	# A board that can go back to an older kernel reading the RTC its own way (device.conf RTC_GUARD=1:
	# the Show 5 2nd gen on 6.18, which 4.9 reads after a rollback) writes it only once it has been proven
	# to agree (marker file /etc/techo5/rtc-proven). Every other board writes it, as echod does
	# (feature/timezone rtcWritable).
	if [ "${RTC_GUARD:-0}" != 1 ] || [ -e /etc/techo5/rtc-proven ]; then
		hwclock -w -u 2>/dev/null
	fi
	# Tells echod NTP has set the clock, so Home Assistant's time leaves it alone (feature/timezone).
	: > "${T5_RUN:-/run/techo5}/ntp-set" 2>/dev/null
	log "clock: $(date)"
}

# t5_clock_start: the boot's clock, once there is a network (boot.sh): one bounded try, 15 s, not the 40
# later tries get - a network that wants a sign-in on a web page lets no time server through until
# somebody signs in - and then ntpd, which sets the clock when it can.
t5_clock_start() {
	NTP_WAIT=15
	t5_ntp
	unset NTP_WAIT
	ntpd -S /etc/techo5/ntp-event.sh $(t5_ntp_peers) > /dev/null 2>&1
}

# t5_clock_keep: the network keeper's minute for the clock, on any network it takes as up (an IPv4
# address, or IPv6 alone, #1063). When Wi-Fi takes longer than the boot script to come up, the clock is
# set here: without it the clock stays years behind, and the update check, like anything that checks a
# certificate, needs it right. A clock still before 2020 is one the running ntpd has never set: its
# servers are not answering, so it is started again, and asks them afresh (#77). Each try is bounded
# by t5_ntp's 40 s, once a minute at most.
t5_clock_keep() {
	if [ "$(date +%Y)" -lt 2020 ] && pidof ntpd >/dev/null; then
		killall ntpd 2>/dev/null
		sleep 1
	fi
	if ! pidof ntpd >/dev/null; then
		t5_ntp
		ntpd -S /etc/techo5/ntp-event.sh $(t5_ntp_peers) > /dev/null 2>&1
	fi
}

# t5_dropbear <keydir> [extra args]: SSH on port 22 with host keys kept in
# <keydir> (on userdata, so the host key is stable across images and slots).
# /etc/dropbear is a symlink to <keydir> in the rootfs; in the initramfs it is
# a directory and gets links to the keys.
t5_dropbear() {
	keydir=$1; shift
	mkdir -p "$keydir" /etc/dropbear
	for t in rsa ed25519; do
		[ -e "$keydir/dropbear_${t}_host_key" ] || dropbearkey -t $t -f "$keydir/dropbear_${t}_host_key" >/dev/null 2>&1
		[ -L /etc/dropbear ] || ln -sf "$keydir/dropbear_${t}_host_key" /etc/dropbear/dropbear_${t}_host_key
	done
	pidof dropbear >/dev/null && return 0
	dropbear -R -p 22 "$@" > $(t5_tmp)/dropbear.log 2>&1 && log "ssh: dropbear listening on :22" || { log "ssh: dropbear failed to start"; return 1; }
}

# The factory Bluetooth address from idme, as 12 hex digits, or nothing. Amazon's kernels serve idme
# as /proc/idme. athena's mainline kernel has no idme driver, so there it is read off the eMMC's
# second boot area, read only (T5_IDME_DEV, for tests). The layout is the one echod reads
# (internal/layout/athena_mainline.go parseIdme): "beefdeed", the item count as a 32-bit word at
# 0x0c, then from 0x10 one item after another: a 16-byte name, the value's size and two more 32-bit
# words, then the value, NUL padded.
t5_bt_idme_addr() { t5_idme_mac bt_mac_addr; }

# t5_idme_mac <field>: a 12-hex-digit address from idme, from /proc/idme on Amazon's kernels or read
# off the eMMC's second boot partition where /proc/idme is missing (athena on mainline), or nothing.
# Only the value's hex digits count, as t5_wifi_mac always took them: whatever else idme pads or
# separates it with (NULs, a newline, colons) is dropped before twelve digits are required.
t5_idme_mac() {
	field=$1
	if [ -r "/proc/idme/$field" ]; then
		v=$(tr -dc '0-9A-Fa-f' < "/proc/idme/$field")
	else
		dev=${T5_IDME_DEV:-/dev/mmcblk0boot1}
		v=
		[ -r "$dev" ] && [ "$(dd if="$dev" bs=8 count=1 2>/dev/null | tr -d '\0')" = beefdeed ] || return 0
		n=$(od -A n -t u4 -j 12 -N 4 "$dev" | tr -d ' ')
		off=16; i=0
		while [ "$i" -lt "${n:-0}" ] && [ "$i" -lt 256 ]; do
			name=$(dd if="$dev" bs=1 skip=$off count=16 2>/dev/null | tr -d '\0')
			size=$(od -A n -t u4 -j $((off + 16)) -N 4 "$dev" | tr -d ' ')
			case "$size" in ''|*[!0-9]*) return 0;; esac
			[ "$size" -le 4096 ] || return 0
			if [ "$name" = "$field" ]; then
				v=$(dd if="$dev" bs=1 skip=$((off + 28)) count="$size" 2>/dev/null | tr -dc '0-9A-Fa-f')
				break
			fi
			off=$((off + 28 + size)); i=$((i + 1))
		done
	fi
	case "$v" in
	[0-9a-fA-F][0-9a-fA-F][0-9a-fA-F][0-9a-fA-F][0-9a-fA-F][0-9a-fA-F][0-9a-fA-F][0-9a-fA-F][0-9a-fA-F][0-9a-fA-F][0-9a-fA-F][0-9a-fA-F])
		echo "$v";;
	esac
}

# Bluetooth modules after Wi-Fi (BT_MODULE=modules). The MT7668's Bluetooth function shares its SDIO card
# with Wi-Fi, and a Bluetooth core brought up before the Wi-Fi firmware runs stalled Wi-Fi TX (cronos
# trial 6): so nothing is loaded until wlan0 exists (t5_wifi_up ran first and loaded the Wi-Fi
# driver), then btmtk.ko (the helper) and btmtksdio.ko, in that order. Without wlan0 after
# BT_WIFI_WAIT seconds (default 30) Bluetooth stays off.
t5_bt_modules() {
	[ -d "${T5_SYS_BT:-/sys/class/bluetooth}/hci0" ] && return 0
	d=/lib/modules/$(uname -r)/extra
	n=0; while [ $n -lt "${BT_WIFI_WAIT:-30}" ] && ! ip link show wlan0 >/dev/null 2>&1; do sleep 1; n=$((n+1)); done
	ip link show wlan0 >/dev/null 2>&1 || { log "bt: no wlan0, so no Wi-Fi firmware running; Bluetooth not loaded"; return 1; }
	[ -f "$d/btmtk.ko" ] && [ -f "$d/btmtksdio.ko" ] || { log "bt: no btmtk.ko + btmtksdio.ko in $d"; return 1; }
	insmod "$d/btmtk.ko" 2>$(t5_tmp)/insmod-bt.err || { log "bt: insmod btmtk.ko failed: $(cat $(t5_tmp)/insmod-bt.err)"; return 1; }
	insmod "$d/btmtksdio.ko" 2>$(t5_tmp)/insmod-bt.err || { log "bt: insmod btmtksdio.ko failed: $(cat $(t5_tmp)/insmod-bt.err)"; return 1; }
	log "bt: btmtk.ko and btmtksdio.ko loaded after wlan0"
}

# Bluetooth from the kernel's own driver (BT_MODULE=builtin, device.conf: athena on mainline, whose
# btmtksdio registers hci0 itself): no vendor module, no btbridge, no vhci. What btbridge did on the
# way through is done here instead: the factory address goes to the controller through the kernel
# (mgmt Set Public Address; btmtksdio passes it on with MediaTek's 0xFC1A command), before bluetoothd
# starts, since the kernel takes a new address only while the controller is off.
t5_bt_native() {
	n=0; while [ $n -lt 20 ] && [ ! -d /sys/class/bluetooth/hci0 ]; do sleep 1; n=$((n+1)); done
	[ -d /sys/class/bluetooth/hci0 ] || { log "bt: no hci0 from the kernel's driver"; return 1; }
	command -v btmgmt >/dev/null || { log "bt: no btmgmt"; return 1; }
	a=$(t5_bt_idme_addr | sed 's/../&:/g; s/:$//' | tr a-f A-F)
	[ -n "$a" ] || { log "bt: no factory address in idme; keeping the controller's own"; return 0; }
	# The driver's first setup can still be running when hci0 appears (athena's MT7663 registers
	# 8 s after boot, after Wi-Fi), and mgmt opened during it left hci0 out of mgmt's index list for
	# good (unit 1, 2026-10-15). So nothing talks mgmt for 3 s after hci0 appears; if mgmt still does
	# not list it, the driver is bound again once, which lists it (seen on the unit).
	sleep 3
	t5_bt_listed() { n=0; while [ $n -lt 10 ]; do t5_btmgmt 3 info 2>/dev/null | grep -q '^hci0:' && return 0; sleep 1; n=$((n+1)); done; return 1; }
	if ! t5_bt_listed; then
		f=$(basename "$(readlink -f /sys/class/bluetooth/hci0/device 2>/dev/null)")
		d=$(readlink -f "/sys/bus/sdio/devices/$f/driver" 2>/dev/null)
		if [ -n "$f" ] && [ -d "$d" ]; then
			log "bt: hci0 not listed by mgmt; binding $f again"
			echo "$f" > "$d/unbind"; sleep 2; echo "$f" > "$d/bind"
			n=0; while [ $n -lt 20 ] && [ ! -d /sys/class/bluetooth/hci0 ]; do sleep 1; n=$((n+1)); done
			sleep 3
			t5_bt_listed || log "bt: hci0 still not listed by mgmt"
		fi
	fi
	# The kernel powers hci0 up once to set it up and off again two seconds later; until then
	# the index is busy or powered, and the address is refused. Tried for up to 15 seconds.
	n=0
	while [ $n -lt 15 ]; do
		cur=$(t5_btmgmt 3 -i hci0 info 2>/dev/null | awk '$1 == "addr" { print $2; exit }')
		[ "$cur" = "$a" ] && { log "bt: factory address in place"; return 0; }
		t5_btmgmt 3 -i hci0 power off >/dev/null 2>&1
		t5_btmgmt 5 -i hci0 public-addr "$a" >/dev/null 2>&1
		# The kernel programs a new address on the next power-on; without one the check above
		# only passed when something else happened to power hci0 up in time.
		t5_btmgmt 5 -i hci0 power on >/dev/null 2>&1
		sleep 1; n=$((n+1))
	done
	log "bt: the factory address was not taken; keeping the controller's own"
	return 0
}

# Bluetooth: the vendor driver gives a raw H4 channel (/dev/stpbt); btbridge
# turns it into hci0 through the kernel's vhci driver; BlueZ and bluez-alsa
# sit on top. Needs a kernel with CONFIG_BT + CONFIG_BT_HCIVHCI — without
# /dev/vhci this quietly does nothing, so an older boot image keeps working.
# With BT_MODULE=builtin hci0 comes from the kernel's own driver instead (t5_bt_native).
t5_bt_up() {
	mod=$1; logdir=${2:-$(t5_tmp)}
	# modules (device.conf: cronos on Linux 6.18): btmtk.ko and btmtksdio.ko are modules, loaded here, after
	# Wi-Fi, from the kernel's module tree; hci0 then comes from the kernel's own driver as for builtin.
	if [ "$mod" = modules ]; then
		t5_bt_modules || return 1
		mod=builtin
	fi
	# builtin, or a kernel whose own driver already made hci0 (btmtksdio on the cronos mainline build).
	if [ "$mod" = builtin ] || [ -d "${T5_SYS_BT:-/sys/class/bluetooth}/hci0" ]; then
		t5_bt_native || return 1
	else
		if [ "${BT_STACK:-}" = modules ]; then t5_bt_guard || return 1; fi
		t5_bt_bridge "$mod" "$logdir" || return 1
	fi
	t5_bt_stack "$logdir"
}

# t5_bt_early: t5_bt_up in the background, so the daemon starts meanwhile (BT_EARLY=1, device.conf: the
# ThinkSmart View, whose Bluetooth has a UART of its own and holds the boot up about 5 s, #1348). Not for
# the MediaTek boards, whose Bluetooth shares a chip with Wi-Fi. The marker is t5_bt_again's: until it is
# gone the daemon keeps off the controller (lib/bluez starting.go), since a scan or a pairing started now
# would be lost in t5_bt_stack's power off and on. It is there before this returns, so before the daemon.
t5_bt_early() {
	echo boot > /run/techo5-bt-again.busy
	(t5_bt_up "$@"
	[ "$(cat /run/techo5-bt-again.busy 2>/dev/null)" = boot ] && rm -f /run/techo5-bt-again.busy) &
	return 0
}

# A guard for Bluetooth modules built for a stock kernel (BT_STACK=modules): one that takes the kernel down
# as it loads would do it again at every start, with nobody able to reach the unit for long. So a marker goes
# on userdata right before the first module (t5_bt_guard_set), and comes off once the daemon has run
# T5_BT_SETTLE seconds in one go. A start that finds the marker of an earlier one goes without Bluetooth, and
# takes the marker off the same way: the start after that tries again. So a crash costs one restart, never a
# loop, and a power cut in those first minutes costs Bluetooth for one start; a restart on purpose takes the
# marker off itself (shutdown.sh). A marker that cannot be kept (no disk behind it, not writable) means no
# Bluetooth either. Removing it by hand and restarting tries at once.
#
# t5_bt_guard looks for an earlier start's marker, before anything else about Bluetooth.
t5_bt_guard() {
	_t5_gm=${T5_BT_GUARD_DIR:-/data/techo5-linux}/bluetooth-loading
	[ -e "$_t5_gm" ] || [ -L "$_t5_gm" ] || return 0
	t5_bt_guard_ours && return 0
	log "bt: the last start did not get past loading Bluetooth ($_t5_gm); this one goes without it"
	t5_bt_guard_clear "$_t5_gm" &
	return 1
}

# t5_bt_guard_ours: the marker is there and this very start's.
t5_bt_guard_ours() {
	_t5_gm=${T5_BT_GUARD_DIR:-/data/techo5-linux}/bluetooth-loading
	_t5_gb=$(cat "${T5_BOOT_ID:-/proc/sys/kernel/random/boot_id}" 2>/dev/null)
	[ -n "$_t5_gb" ] && [ "$(cat "$_t5_gm" 2>/dev/null)" = "$_t5_gb" ]
}

# t5_bt_guard_set: writes this start's marker, once. For right before an insmod, so that a unit that never
# loads a module never gets one.
t5_bt_guard_set() {
	_t5_gd=${T5_BT_GUARD_DIR:-/data/techo5-linux}
	t5_bt_guard_ours && return 0
	[ -n "$_t5_gb" ] || { log "bt: no boot id for the guard; Bluetooth not loaded"; return 1; }
	# On a disk: without userdata /data is a tmpfs, which forgets the marker with the crash.
	case $(df -P "$_t5_gd" 2>/dev/null | awk 'NR == 2 { print $1 }') in
	/dev/*) ;;
	*) log "bt: $_t5_gd is not on a disk; Bluetooth not loaded"; return 1 ;;
	esac
	if ! echo "$_t5_gb" | dd of="$_t5_gm.new" conv=fsync 2>/dev/null || ! mv "$_t5_gm.new" "$_t5_gm" 2>/dev/null ||
		! sync || [ "$(cat "$_t5_gm" 2>/dev/null)" != "$_t5_gb" ]; then
		rm -f "$_t5_gm.new" 2>/dev/null
		log "bt: the marker could not be written in $_t5_gd; Bluetooth not loaded"
		return 1
	fi
	t5_bt_guard_clear "$_t5_gm" &
	return 0
}

# t5_bt_guard_clear <marker>: takes it off once one daemon has run T5_BT_SETTLE seconds without a restart. The
# start logo's program is the same file, so pidof finds it too: it doesn't count (t5_daemon_pid, boot.sh).
t5_bt_guard_clear() {
	_t5_gp=; _t5_gn=0
	while [ $_t5_gn -lt "${T5_BT_SETTLE:-300}" ]; do
		sleep 10
		_t5_gq=
		for _t5_gc in $(pidof techo5 | tr ' ' '\n' | sort -n); do
			[ "$(cat "/proc/$_t5_gc/comm" 2>/dev/null)" = boot-mark ] || { _t5_gq=$_t5_gc; break; }
		done
		if [ -n "$_t5_gq" ] && [ "$_t5_gq" = "$_t5_gp" ]; then _t5_gn=$((_t5_gn+10)); else _t5_gp=$_t5_gq; _t5_gn=0; fi
	done
	if rm -f "$1" 2>/dev/null && sync; then log "bt: start settled; Bluetooth loads at the next one too"
	else log "bt: the marker $1 could not be removed; the next start goes without Bluetooth"; fi
}

# The kernel's own Bluetooth stack as modules (BT_STACK=modules, device.conf: sparrow), for a stock kernel
# built without one: bluetooth.ko, hci_vhci.ko and rfcomm.ko from the root filesystem's module tree, built
# for that kernel (tools/linux/sparrow/build-bt-modules.sh). As in t5_bt_modules, nothing loads until wlan0
# exists, since the chip is shared with Wi-Fi. Without the vendor driver $1 there is no radio to bridge, and
# nothing is loaded.
t5_bt_stack_modules() {
	[ -e "$1" ] || { log "bt: driver not found at $1"; return 1; }
	[ -e "${T5_VHCI:-/dev/vhci}" ] && return 0
	d=${T5_MODULES:-/lib/modules/$(uname -r)}/extra
	for m in bluetooth hci_vhci rfcomm; do
		[ -f "$d/$m.ko" ] || { log "bt: no $m.ko in $d"; return 1; }
	done
	n=0; while [ $n -lt "${BT_WIFI_WAIT:-30}" ] && ! ip link show wlan0 >/dev/null 2>&1; do sleep 1; n=$((n+1)); done
	ip link show wlan0 >/dev/null 2>&1 || { log "bt: no wlan0, so no Wi-Fi firmware running; Bluetooth not loaded"; return 1; }
	for m in bluetooth hci_vhci rfcomm; do
		grep -q "^$m " "${T5_PROC_MODULES:-/proc/modules}" && continue
		t5_bt_guard_set || return 1
		insmod "$d/$m.ko" 2>$(t5_tmp)/insmod-bt.err || { log "bt: insmod $m.ko failed: $(cat $(t5_tmp)/insmod-bt.err)"; return 1; }
	done
	mdev -s
	log "bt: bluetooth.ko, hci_vhci.ko and rfcomm.ko loaded after wlan0"
}

# A Bluetooth address for a unit whose controller has none and that keeps no factory one (BT_ADDR=wifi,
# device.conf: sparrow, whose Android made one up at first boot): Wi-Fi's with the locally administered
# bit flipped, so it is the same at every boot and no other maker's. 12 hex digits, or nothing.
t5_bt_wifi_addr() {
	_t5_a=$(tr -d ':\n' < "${T5_SYS_NET:-/sys/class/net}/wlan0/address" 2>/dev/null)
	case "$_t5_a" in ""|000000000000|*[!0-9a-fA-F]*) return 0 ;; esac
	[ ${#_t5_a} -eq 12 ] || return 0
	_t5_r=${_t5_a#??}
	printf '%02x%s\n' $(( 0x${_t5_a%"$_t5_r"} ^ 2 )) "$_t5_r"
}

# hci0 from the vendor driver through btbridge and vhci (t5_bt_up).
t5_bt_bridge() {
	mod=$1; logdir=${2:-$(t5_tmp)}
	t5_private_logs "$logdir" btbridge.log
	if [ "${BT_STACK:-}" = modules ]; then t5_bt_stack_modules "$mod" || return 1; fi
	[ -e /dev/vhci ] || { log "bt: no /dev/vhci (kernel without Bluetooth); skipping"; return 1; }
	# BT_UART (device.conf): a Broadcom controller on a tty, which btbridge patches and brings up itself
	# (the Echo Spot); otherwise the MediaTek driver module and its /dev/stpbt.
	if [ -n "${BT_UART:-}" ]; then
		[ -e "$BT_UART" ] || { log "bt: no $BT_UART"; return 1; }
	elif [ ! -e /dev/stpbt ]; then
		[ -e "$mod" ] || { log "bt: driver not found at $mod"; return 1; }
		if [ "${BT_STACK:-}" = modules ]; then t5_bt_guard_set || return 1; fi
		insmod "$mod" 2>$(t5_tmp)/insmod-bt.err || { log "bt: insmod failed: $(cat $(t5_tmp)/insmod-bt.err)"; return 1; }
		n=0; while [ $n -lt 10 ] && [ ! -e /dev/stpbt ]; do sleep 1; n=$((n+1)); done
		[ -e /dev/stpbt ] || { log "bt: driver loaded but no /dev/stpbt"; return 1; }
	fi
	command -v btbridge >/dev/null || { log "bt: no btbridge"; return 1; }
	# The factory address from IDME; the firmware otherwise comes up with a random one.
	addr=$(tr -d "\n\0" 2>/dev/null < /proc/idme/bt_mac_addr)
	[ -z "$addr" ] && [ "${BT_ADDR:-}" = wifi ] && addr=$(t5_bt_wifi_addr)
	if [ -n "${BT_UART:-}" ]; then
		# After each restart of the bridge, t5_bt_again, as on the Shows below.
		(while true; do
			btbridge -uart "$BT_UART" ${BT_HCD:+-hcd "$BT_HCD"} ${BT_BAUD:+-baud "$BT_BAUD"} ${addr:+-bdaddr "$addr"} >> "$logdir/btbridge.log" 2>&1
			sleep 2
			t5_bt_again &
		done) &
	else
		# -p192-keys: a phone's link key reaches the kernel as the kind the controller's E0 encryption
		# satisfies, so a phone can stay connected to play to the Show (#105; btbridge h4.go p192Key).
		# After each restart of the bridge, t5_bt_again puts the new hci0 right.
		(while true; do
			btbridge -p192-keys ${addr:+-bdaddr "$addr"} >> "$logdir/btbridge.log" 2>&1
			sleep 2
			t5_bt_again &
		done) &
	fi
	n=0; while [ $n -lt 20 ] && [ ! -d /sys/class/bluetooth/hci0 ]; do sleep 1; n=$((n+1)); done
	[ -d /sys/class/bluetooth/hci0 ] || { log "bt: bridge up but no hci0"; return 1; }
}

# BlueZ and bluez-alsa on hci0, however it came up (t5_bt_up).
t5_bt_stack() {
	logdir=${1:-$(t5_tmp)}
	t5_private_logs "$logdir" dbus.log bluetoothd.log bluealsa.log
	# Pairings and bluez-alsa's state must survive reboots and slot changes: keep
	# them on userdata (the root is read-only).
	mkdir -p /run/dbus /data/misc/techo5/bluetooth /data/misc/techo5/bluealsa
	mountpoint -q /var/lib/bluetooth || mount --bind /data/misc/techo5/bluetooth /var/lib/bluetooth
	# Alpine's bluez-alsa was built with /usr/var as its state directory.
	for d in /var/lib/bluealsa /usr/var/lib/bluealsa; do
		[ -d "$d" ] && { mountpoint -q "$d" || mount --bind /data/misc/techo5/bluealsa "$d"; }
	done
	t5_bt_cache
	# The daemon starts the bus too, for AirPlay and Spotify Connect (feature/streaming): whichever
	# holds /run/techo5-dbus-starting starts it, and the other waits for it.
	if ! pidof dbus-daemon >/dev/null; then
		if mkdir /run/techo5-dbus-starting 2>/dev/null; then
			pidof dbus-daemon >/dev/null || dbus-daemon --system --nofork --nopidfile >> "$logdir/dbus.log" 2>&1 &
			sleep 1
			rmdir /run/techo5-dbus-starting
		else
			n=0; while [ $n -lt 5 ] && [ ! -S /run/dbus/system_bus_socket ]; do sleep 1; n=$((n+1)); done
			# Whoever held it died holding it: start the bus after all.
			if [ ! -S /run/dbus/system_bus_socket ] && ! pidof dbus-daemon >/dev/null; then
				rmdir /run/techo5-dbus-starting 2>/dev/null
				dbus-daemon --system --nofork --nopidfile >> "$logdir/dbus.log" 2>&1 &
				sleep 1
			fi
		fi
	fi
	# Beside the daemon (t5_bt_early) the bus can be one it has only just started, and bluetoothd ends at
	# once without its socket.
	if [ "${BT_EARLY:-}" = 1 ]; then
		n=0; while [ $n -lt 5 ] && [ ! -S /run/dbus/system_bus_socket ]; do sleep 1; n=$((n+1)); done
	fi
	# On the 4.9 Shows (Echo Show 5, Echo Show 8 1st gen) hid-core keeps a DualShock 4, and
	# pads that say they are one (an 8BitDo Pro 2 in A mode), for the Sony driver, which first asks the
	# pad for its calibration; a third-party pad never answers ("HIDP GET_REPORT request timed out") and
	# got no input. Newer kernels have no such list and hand the pad to hid-generic, as this does. It
	# counts when a device is added, so it is set before bluetoothd can hand a pad over. Keyboards and
	# mice with drivers of their own (Apple, Logitech) then run as plain HID devices here too. Not on the
	# Echo Spot (no board here; game controllers are not offered there).
	_t5_hsd=/sys/module/hid/parameters/ignore_special_drivers
	case $(t5_board) in checkers | crown | cronos) [ -w "$_t5_hsd" ] && echo 1 > "$_t5_hsd" ;; esac
	bd=$(command -v bluetoothd || echo /usr/lib/bluetooth/bluetoothd)
	# Audio plus input and hog for controllers and keyboards explicitly paired on this device (the
	# daemon's BlueZ agent refuses HID profiles for phones and unapproved peers); no PAN networking,
	# no SIM access.
	[ -x "$bd" ] && "$bd" -n --noplugin=network,sap >> "$logdir/bluetoothd.log" 2>&1 &
	# Seen on the bench: after the first power-on the controller answers commands but never
	# reports an inquiry result or an advertisement until it has been powered off and on once.
	n=0; while [ $n -lt 10 ] && ! t5_btmgmt 3 info 2>/dev/null | grep -q "current settings: powered"; do sleep 1; n=$((n+1)); done
	t5_btmgmt 5 power off >/dev/null 2>&1; sleep 1; t5_btmgmt 5 power on >/dev/null 2>&1
	t5_btmgmt 5 pairable off >/dev/null 2>&1
	t5_btmgmt 5 discov off >/dev/null 2>&1
	# BT_SC=off (device.conf: athena on mainline): no Secure Connections on BR/EDR, so a phone pairs
	# with a P-192 key. It does what btbridge's -p192-keys does on the other Shows (#105), without a
	# bridge to rewrite the key on its way: a MediaTek controller that makes a P-256 key but encrypts
	# with E0 has the kernel drop the phone ("Missing AES-CCM usage"). After bluetoothd has set the
	# controller up, which turns it on; the kernel keeps it across power cycles.
	[ "${BT_SC:-}" = off ] && t5_btmgmt 5 sc off >/dev/null 2>&1
	# bluez-alsa registers its A2DP endpoints with bluetoothd, so it must come after it. A source, to
	# play to earbuds and speakers, and a sink, so a phone can play to the device, which then says it
	# is a loudspeaker (major 4, audio/video; minor 5, loudspeaker). btmgmt takes the minor as the
	# class byte, shifted left two bits: 5 is 20. Given 5 it refused (Invalid Parameters), and the
	# Shows went out as miscellaneous devices. The Spot's Broadcom took a phone the same way, without
	# the Shows' -p192-keys (a Pixel played to it on a unit 2026-10-14). bluetoothd's main.conf says
	# loudspeaker too (mkrootfs.sh), so each new hci0 comes up as one before anything here runs.
	command -v bluealsa >/dev/null && bluealsa -p a2dp-source -p a2dp-sink >> "$logdir/bluealsa.log" 2>&1 &
	# Tried until it takes: written once, it could meet the kernel still adding bluez-alsa's services
	# (Busy), and a phone that paired then remembers the device as having no type (#105). In the
	# background, since five tries that time out are half a minute the boot would otherwise wait.
	(t5_bt_cache
	n=1
	while ! t5_bt_class; do
		[ $n -lt 5 ] || { log "bt: the loudspeaker class did not take"; break; }
		sleep 1; n=$((n+1))
	done
	log "bt: hci0 up; bluetoothd and bluealsa started; class $(t5_btmgmt 3 info 2>/dev/null | sed -n 's/.*class \(0x[0-9a-f]*\).*/\1/p' | head -1)") &
	return 0
}

# t5_bt_again: a bridge that restarted brings up a new hci0 with bluetoothd's saved settings. The class
# goes back to bluetoothd's default, so it is set again, and tried until it takes: the Spot's bridge
# loads a firmware patch first, which can outlast a fixed wait. And it is made unfindable: a pairing
# window open when the bridge went down was ended meanwhile by the daemon's timer, and the "not
# findable" that ended it reached no controller. A window still open loses its findability early,
# which a window can lose; staying findable with none open is what must not happen. Both are written
# twice, 5 s apart, since bluetoothd puts its own back as the adapter registers. Only the newest call
# carries on: a bridge failing over and over restarts every 2 s, and the hci0 that matters is the
# last one. A count in /run says which is newest, with no lock to be left behind.
t5_bt_again() {
	g=$(( $(cat /run/techo5-bt-again 2>/dev/null || echo 0) + 1 ))
	echo $g > /run/techo5-bt-again
	# Busy while this runs: the daemon leaves the controller alone until it is gone (btaudio
	# secureconn.go), since a power cycle for Secure Connections in the middle would undo it.
	echo $g > /run/techo5-bt-again.busy
	t5_bt_cache
	t5_bt_again_pass $g
	# A newer pass has written its own number in it: that one removes it.
	[ "$(cat /run/techo5-bt-again.busy 2>/dev/null)" = "$g" ] && rm -f /run/techo5-bt-again.busy
	return 0
}

# t5_bt_again_pass: t5_bt_again's work for generation $1, which a newer generation cuts short.
t5_bt_again_pass() {
	g=$1
	sleep 5
	n=1
	while :; do
		[ "$(cat /run/techo5-bt-again 2>/dev/null)" = "$g" ] || return 0
		t5_bt_class && break
		[ $n -lt 12 ] || break
		sleep 5
		n=$((n+1))
	done
	t5_btmgmt 5 pairable off >/dev/null 2>&1
	t5_btmgmt 5 discov off >/dev/null 2>&1
	sleep 5
	[ "$(cat /run/techo5-bt-again 2>/dev/null)" = "$g" ] || return 0
	t5_bt_class
	t5_btmgmt 5 pairable off >/dev/null 2>&1
	t5_btmgmt 5 discov off >/dev/null 2>&1
}

# t5_ext4_sb_errors <dev>: whether an unmounted ext4 superblock on <dev> already records errors
# (EXT2_ERROR_FS in s_state at offset 58, or a non-zero s_error_count at offset 404). e2fsck -p skips
# a filesystem whose state bit is clean even when s_error_count > 0, which would leave errors_count
# non-zero on every mount; reading the superblock sector directly needs neither dumpe2fs nor tune2fs.
t5_ext4_sb_errors() {
	_t5_sb="$(t5_tmp)/ext4.sb"
	dd if="$1" bs=512 skip=2 count=1 of="$_t5_sb" 2>/dev/null || { rm -f "$_t5_sb"; return 1; }
	set -- $(od -An -tu1 -j 56 -N 3 "$_t5_sb" 2>/dev/null)
	if [ $# -ne 3 ] || [ "$1" != 83 ] || [ "$2" != 239 ]; then
		rm -f "$_t5_sb"
		return 1
	fi
	if [ $(( $3 & 2 )) -ne 0 ]; then
		rm -f "$_t5_sb"
		return 0
	fi
	set -- $(od -An -tu1 -j 404 -N 4 "$_t5_sb" 2>/dev/null)
	rm -f "$_t5_sb"
	[ $# -eq 4 ] && [ "$1$2$3$4" != "0000" ]
}

# _t5_e2fsck <args...>: e2fsck bounded to T5_FSCK_TIMEOUT seconds (default 90, inside the boot layer's
# 120 s kernel watchdog window) where timeout is available.
_t5_e2fsck() {
	if command -v timeout >/dev/null 2>&1; then
		timeout "${T5_FSCK_TIMEOUT:-90}" e2fsck "$@"
	else
		e2fsck "$@"
	fi
}

_t5_is_mounted() {
	_t5_mf=${T5_MOUNTS:-/proc/mounts}
	[ -r "$_t5_mf" ] || return 1
	_t5_real=$(readlink -f "$1" 2>/dev/null || echo "$1")
	while read -r _t5_src _t5_rest; do
		if [ "$_t5_src" = "$1" ] || [ "$_t5_src" = "$_t5_real" ]; then
			return 0
		fi
		# A source mounted through a link (by-name/userdata) is the same device under another name.
		case "$_t5_src" in /dev/*)
			[ "$(readlink -f "$_t5_src" 2>/dev/null)" = "$_t5_real" ] && return 0 ;;
		esac
	done < "$_t5_mf"
	return 1
}

# t5_fsck_dev <dev> [force]: check an unmounted ext4 userdata device before mounting it. A clean
# superblock gets e2fsck -p (superblock read only, no flash writes); a superblock with errors, a
# scheduled full check ("force"), or uncorrected errors under -p (exit bit 4: deleted inode, bogus
# i_mode) gets e2fsck -fy. Output is staged in /run/techo5/fsck.out only when something was repaired,
# forced or failed, so routine clean boots write nothing to flash.
t5_fsck_dev() {
	[ -n "${1:-}" ] || return 0
	[ -b "$1" ] || { [ -n "${T5_FSCK_ALLOW_FILE:-}" ] && [ -f "$1" ]; } || return 0
	command -v e2fsck >/dev/null 2>&1 || return 0
	_t5_is_mounted "$1" && return 0
	_t5_d=$1
	_t5_force=${2:-}
	_t5_run=$(t5_tmp)
	_t5_body="$_t5_run/fsck.body"
	_t5_why=
	_t5_keep=0
	_t5_rc=0
	if [ "$_t5_force" = force ]; then
		_t5_why="scheduled check"
		_t5_keep=1
		_t5_e2fsck -fy "$_t5_d" > "$_t5_body" 2>&1 || _t5_rc=$?
	elif [ "$_t5_force" = errors ]; then
		_t5_why="mounted with errors"
		_t5_keep=1
		_t5_e2fsck -fy "$_t5_d" > "$_t5_body" 2>&1 || _t5_rc=$?
	elif t5_ext4_sb_errors "$_t5_d"; then
		_t5_why="superblock has errors"
		_t5_keep=1
		_t5_e2fsck -fy "$_t5_d" > "$_t5_body" 2>&1 || _t5_rc=$?
	else
		_t5_e2fsck -p "$_t5_d" > "$_t5_body" 2>&1 || _t5_rc=$?
		if [ $_t5_rc -ne 0 ]; then
			_t5_keep=1
		fi
		if [ $_t5_rc -lt 64 ] && [ $(( $_t5_rc & 8 )) -eq 0 ] && [ $(( $_t5_rc & 4 )) -ne 0 ]; then
			_t5_why="preen left uncorrected errors (rc=$_t5_rc)"
			_t5_keep=1
			_t5_rc=0
			_t5_e2fsck -fy "$_t5_d" >> "$_t5_body" 2>&1 || _t5_rc=$?
		fi
	fi
	case $_t5_rc in
	0)
		case $_t5_why in
		"superblock has errors"|"mounted with errors") _t5_st=repaired ;;
		*) if [ "$_t5_keep" = 1 ]; then _t5_st=checked; else _t5_st=clean; fi ;;
		esac
		;;
	1|2|3)
		_t5_st=repaired
		_t5_keep=1
		;;
	*)
		_t5_st="failed (rc=$_t5_rc)"
		_t5_keep=1
		;;
	esac
	printf '%s\n' "$_t5_st" > "$_t5_run/fsck-status"
	: > "$_t5_run/fsck-ran"
	: > "$_t5_run/fsck-capable"
	if [ "$_t5_keep" = 1 ]; then
		_t5_up=$(cut -d' ' -f1 /proc/uptime 2>/dev/null || echo 0)
		{
			printf '=== boot fsck %s: %s%s (rc=%d, uptime=%ss) ===\n' \
				"$_t5_d" "$_t5_st" "${_t5_why:+, $_t5_why}" "$_t5_rc" "$_t5_up"
			tail -c 32768 "$_t5_body" 2>/dev/null
		} >> "$_t5_run/fsck.out"
		log "data: fsck $_t5_d: $_t5_st${_t5_why:+ ($_t5_why)} (rc=$_t5_rc)"
	fi
	rm -f "$_t5_body"
	case $_t5_rc in 0|1|2|3) return 0 ;; *) return 1 ;; esac
}

# t5_fsck_flush_log [<logdir>]: append any staged /run/techo5/fsck.out to <logdir>/fsck.log (root-only
# 0600, rotating past 64 KiB to fsck.log.1, never following symlinks).
t5_fsck_flush_log() {
	_t5_ld=${1:-/data/techo5-linux}
	_t5_run=$(t5_tmp)
	[ -s "$_t5_run/fsck.out" ] || return 0
	if [ -L "$_t5_ld" ]; then
		return 0
	fi
	mkdir -p -m 0700 "$_t5_ld" 2>/dev/null || return 0
	for _t5_f in "$_t5_ld/fsck.log" "$_t5_ld/fsck.log.1"; do
		if [ -L "$_t5_f" ]; then
			rm -f "$_t5_f"
		fi
	done
	if [ -f "$_t5_ld/fsck.log" ]; then
		_t5_sz=$(wc -c < "$_t5_ld/fsck.log" 2>/dev/null | tr -d ' ')
		if [ "${_t5_sz:-0}" -gt 65536 ] 2>/dev/null; then
			mv -f "$_t5_ld/fsck.log" "$_t5_ld/fsck.log.1" 2>/dev/null || true
		fi
	fi
	if (umask 077; cat "$_t5_run/fsck.out" >> "$_t5_ld/fsck.log" 2>/dev/null); then
		rm -f "$_t5_run/fsck.out"
	fi
	chmod 600 "$_t5_ld/fsck.log" 2>/dev/null || true
	if [ -f "$_t5_ld/fsck.log.1" ]; then
		chmod 600 "$_t5_ld/fsck.log.1" 2>/dev/null || true
	fi
}

# t5_data_fsck [<logdir>]: check userdata and ensure /data is mounted. When /data is not mounted yet,
# t5_fsck_dev runs before mounting. When an older boot image or store init already mounted /data before
# handing over to the slot, nothing holds files open on /data yet at the start of boot.sh: if ext4
# reports errors in /sys/fs/ext4/<bdev>/errors_count or <logdir>/fsck-next-boot asks for a check, /data
# (and /store/userdata on boards that bind /data from it) is unmounted, repaired with e2fsck -fy, and
# mounted back with its flags preserved. Clean boots without a marker touch nothing.
t5_data_fsck() {
	_t5_ld=${1:-/data/techo5-linux}
	_t5_mounts=${T5_MOUNTS:-/proc/mounts}
	_t5_sys=${T5_EXT4_SYS:-/sys/fs/ext4}
	_t5_run=$(t5_tmp)
	if ! mountpoint -q /data && [ -n "${DATA_DEV:-}" ]; then
		t5_fsck_dev "$DATA_DEV" || true
		mount -t ext4 -o noatime,commit=60 "$DATA_DEV" /data 2>/dev/null ||
			mount -t ext4 -o noatime "$DATA_DEV" /data || true
	fi
	mountpoint -q /data || return 0
	if command -v e2fsck >/dev/null 2>&1; then
		: > "$_t5_run/fsck-capable"
	fi
	t5_fsck_flush_log "$_t5_ld"
	if [ -L "$_t5_ld/fsck-next-boot" ]; then
		rm -f "$_t5_ld/fsck-next-boot"
	fi
	_t5_asked=
	if [ -f "$_t5_ld/fsck-next-boot" ]; then
		_t5_asked=1
	fi
	_t5_line=$(awk '$2 == "/data" && $3 == "ext4" { d = $1; o = $4 } END { if (d != "") print d " " o }' "$_t5_mounts" 2>/dev/null)
	[ -n "$_t5_line" ] || return 0
	_t5_dev=${_t5_line%% *}
	_t5_do=${_t5_line#* }
	_t5_real=$(readlink -f "$_t5_dev" 2>/dev/null || true)
	[ -n "$_t5_real" ] || _t5_real=$_t5_dev
	_t5_bdev=${_t5_real##*/}
	_t5_errs=$(cat "$_t5_sys/$_t5_bdev/errors_count" 2>/dev/null | tr -d ' \n')
	case $_t5_errs in ''|*[!0-9]*) _t5_errs=0 ;; esac
	if [ -z "$_t5_asked" ]; then
		[ "$_t5_errs" -gt 0 ] 2>/dev/null || return 0
		[ ! -e "$_t5_run/fsck-ran" ] || return 0
	fi
	command -v e2fsck >/dev/null 2>&1 || return 0
	if ! awk -v d="$_t5_dev" '$1 == d && $2 != "/data" && $2 != "/store/userdata" { bad = 1 } END { exit bad }' "$_t5_mounts" 2>/dev/null; then
		log "data: $_t5_dev is mounted outside /data; skipping live unmount fsck"
		return 0
	fi
	_t5_uo=$(awk -v d="$_t5_dev" '$1 == d && $2 == "/store/userdata" && $3 == "ext4" { o = $4 } END { print o }' "$_t5_mounts" 2>/dev/null)
	sync
	if ! umount /data 2>/dev/null; then
		log "data: could not unmount /data for fsck (errors=$_t5_errs)"
		return 0
	fi
	if [ -n "$_t5_uo" ] && ! umount /store/userdata 2>/dev/null; then
		mount --bind /store/userdata/techo5 /data 2>/dev/null || true
		log "data: could not unmount /store/userdata for fsck (errors=$_t5_errs)"
		return 0
	fi
	_t5_mode=errors
	if [ -n "$_t5_asked" ]; then
		_t5_mode=force
	fi
	t5_fsck_dev "$_t5_dev" "$_t5_mode" || true
	if [ -n "$_t5_uo" ]; then
		_t5_uf=$(echo "$_t5_uo" | tr , '\n' | grep -xE 'noatime|nodiratime|relatime|nosuid|nodev|noexec' | tr '\n' , || true)
		{ mount -t ext4 -o "rw,${_t5_uf}commit=60" "$_t5_dev" /store/userdata 2>/dev/null ||
			mount -t ext4 -o "rw${_t5_uf:+,${_t5_uf%,}}" "$_t5_dev" /store/userdata; } &&
			mkdir -p /store/userdata/techo5 && mount --bind /store/userdata/techo5 /data || true
	else
		_t5_df=$(echo "$_t5_do" | tr , '\n' | grep -xE 'noatime|nodiratime|relatime|nosuid|nodev|noexec' | tr '\n' , || true)
		mount -t ext4 -o "rw,${_t5_df}commit=60" "$_t5_dev" /data 2>/dev/null ||
			mount -t ext4 -o "rw${_t5_df:+,${_t5_df%,}}" "$_t5_dev" /data || true
	fi
	if mountpoint -q /data; then
		if [ -n "$_t5_asked" ]; then
			rm -f "$_t5_ld/fsck-next-boot" 2>/dev/null || true
		fi
		t5_fsck_flush_log "$_t5_ld"
	fi
}

# Userdata is mounted with commit=60: ext4 commits its journal every 60 s rather than every 5 s. eMMC
# wears with what is written to it, and each commit writes journal blocks however little changed: a
# Show 8 measured about 770 MB a day written to userdata, much of it small writes a commit multiplies.
# What syncs itself is unaffected (state.json and the alive marker fsync as they are written, and the
# daemon's log is flushed after every warning or error, feature/maintenance). A power cut can lose up to
# 60 s of writes nothing synced, such as routine log lines. No lazytime: the Dot 2's 3.18 kernel does
# not know it, and every board mounts userdata the same way. Each initramfs mounts it so; t5_data_commit
# puts it right on a userdata an older initramfs mounted without it.
t5_data_commit() {
	o=$(awk '$2 == "/data" && $3 == "ext4" { o = $4 } END { print o }' "${T5_MOUNTS:-/proc/mounts}" 2>/dev/null)
	[ -n "$o" ] || return 0
	case ,$o, in *,commit=60,*) return 0 ;; esac
	# The mount's own flags are given again, so remounting cannot drop noatime, nosuid or nodev.
	f=$(echo "$o" | tr , '\n' | grep -xE 'rw|ro|noatime|nodiratime|relatime|nosuid|nodev|noexec' | tr '\n' ,)
	mount -o "remount,${f}commit=60" /data 2>/dev/null || log "data: commit=60 refused; ext4 commits every 5 s"
}

# t5_bt_cache: bluetoothd's cache of the devices it has heard (/var/lib/bluetooth/<adapter>/cache) in
# RAM. The BLE proxy scans through BlueZ, and bluetoothd rewrites a device's cache file (a new file,
# fsynced and renamed over the old one) each time a device nearby advertises another name: a Show 8
# measured about 4,800 rewrites a day, some 650 MB of flash and most of what it wrote to userdata.
# eMMC wears with what is written to it. The cache is only names and services bluetoothd learns again
# when it next hears a device, so it starts empty at each boot and nothing is copied back; pairings
# (<adapter>/<device>/info) and the adapter's settings stay on userdata. The adapter's directory is
# named for its address, which is only certain once hci0 is up, so this runs before bluetoothd starts,
# again once it has powered the controller (in case the address changed under it), and after each
# restart of the bridge. 4 MB holds about a thousand devices; past that bluetoothd only fails to cache
# a name. What the cache held on userdata from before is stale and would lie hidden under the tmpfs,
# so it is removed the first time.
t5_bt_cache() {
	a=$(t5_btmgmt 3 -i hci0 info 2>/dev/null | awk '$1 == "addr" { print $2; exit }')
	x=[0-9A-F][0-9A-F]
	case $a in $x:$x:$x:$x:$x:$x) ;; *) return 0 ;; esac
	[ "$a" = 00:00:00:00:00:00 ] && return 0
	d=/var/lib/bluetooth/$a/cache
	mountpoint -q "$d" && return 0
	# The adapter's folder is 0700, as bluetoothd makes it, when it is made here first.
	[ -d "${d%/cache}" ] || mkdir -p -m 0700 "${d%/cache}"
	mkdir -p "$d" && rm -rf "$d"/*
	mount -t tmpfs -o size=4m,mode=0700 tmpfs "$d" || log "bt: the cache for $a stays on userdata"
}

# t5_btmgmt <seconds> <command...>: btmgmt under a timeout, with a stdin that stays open while it
# runs. btmgmt (bluez 5.86, the Surface RT's Alpine) quits as soon as its stdin ends, before the
# controller has answered: in a background job (stdin /dev/null) "class" and "info" did nothing and
# printed nothing, so the class never took. The sleep holds the pipe open and is left to run out.
t5_btmgmt() { _t5_bt_t=$1; shift; { sleep "$_t5_bt_t" & } | timeout "$_t5_bt_t" btmgmt "$@"; }

# t5_bt_class: say the device is a loudspeaker (major 4, audio/video; minor 5, given to btmgmt as the
# class byte: 20), and report whether the controller took it.
t5_bt_class() { t5_btmgmt 5 class 4 20 2>/dev/null | grep -q succeeded; }

# --- The boot layer (U-Boot with abboot, github.com/nuno407/u-boot-amazon-echo; opt-in). Where it
# is installed it picks the slot, counts its tries in an A/B record in misc and starts the slot's own
# kernel, and says so on the kernel command line: ab.slot=<x> for a slot, ab.kernel= for which
# kernel (ab.kernel=rescue, no ab.slot=, when no slot could be booted). Without it neither word is
# there, and everything that depends on these functions stays off. T5_CMDLINE: another file (tests).

# t5_ab_slot: the slot the boot layer booted. Prints nothing and returns non-zero without one.
t5_ab_slot() {
	for w in $(cat "${T5_CMDLINE:-/proc/cmdline}" 2>/dev/null); do
		case $w in ab.slot=a|ab.slot=b) echo "${w#ab.slot=}"; return 0 ;; esac
	done
	return 1
}

# t5_boot_layer: whether the boot layer started this kernel (a slot's, or its rescue kernel).
t5_boot_layer() {
	for w in $(cat "${T5_CMDLINE:-/proc/cmdline}" 2>/dev/null); do
		case $w in ab.slot=?*|ab.kernel=?*) return 0 ;; esac
	done
	return 1
}

# t5_watchdog: open /dev/watchdog and feed it, for good. The boot layer starts a slot's kernel with
# watchdog.open_timeout=120 and nowayout: the kernel feeds the watchdog only until user space opens
# it, and for 120 s at most, so a slot that hangs before then resets the unit and the boot layer
# counts the try. Busybox's watchdog daemon, a 31 s timeout fed every 5 s. Call it after anything
# that kills every process (the init's hand-over), so it lives on under the slot. If it cannot
# start, the unit resets 120 s into the boot and the boot layer counts the try, as for a hang.
t5_watchdog() {
	[ -c /dev/watchdog ] || { log "watchdog: no /dev/watchdog"; return 0; }
	if ${BB:-busybox} watchdog -T 31 -t 5 /dev/watchdog 2>/dev/null; then
		log "watchdog: busybox feeds it (31 s timeout, every 5 s)"
	else
		log "watchdog: busybox's watchdog did not start; the unit will reset"
	fi
}

# The daemon takes the watchdog over (WATCHDOG_HANDOVER=1, device.conf: cronos618, checkers618, rook618). The 6.18
# release init leaves busybox's watchdog daemon feeding /dev/watchdog across switch_root; the daemon (echod,
# hwdog) has to hold the device itself, so that a daemon that freezes resets the board, as on 4.9. techo5-run
# stops busybox's daemon right before it execs the daemon (t5_wdog_handover), and starts it again whenever
# nobody holds the device (t5_wdog_guard): at each start of techo5-run (after a crash or a stop on purpose
# closed the device) and once more a while after the exec (t5_wdog_guard_later), for a daemon that never
# opens it. Release kernels have no nowayout: busybox's daemon writes the magic 'V' and closes on SIGTERM,
# so the hardware stops until the daemon opens it; the hand-over keeps that gap to the daemon's start.
# T5_WDOG_DEV moves the device (tests).

# t5_wdog_holders: the processes that hold the watchdog device open, by their open files in /proc.
t5_wdog_holders() {
	_d=${T5_WDOG_DEV:-/dev/watchdog}
	for _f in /proc/[0-9]*/fd/*; do
		[ "$(readlink "$_f" 2>/dev/null)" = "$_d" ] || continue
		_p=${_f#/proc/}; echo "${_p%%/*}"
	done | sort -u
}

# t5_wdog_busybox: the pids of busybox's watchdog daemons. By the command line, from /proc: the init's
# daemon is "/bin/busybox watchdog ..." (its name is busybox, so pidof/pgrep -x watchdog miss it), and its
# pidfile was in the initramfs, gone after switch_root.
# Only among the processes that hold the device: nothing else named watchdog is ever signaled.
t5_wdog_busybox() {
	for _p in $(t5_wdog_holders); do
		_a0=$(tr '\0' '\n' < "/proc/$_p/cmdline" 2>/dev/null | sed -n 1p)
		_a1=$(tr '\0' '\n' < "/proc/$_p/cmdline" 2>/dev/null | sed -n 2p)
		case "${_a0##*/}" in
		watchdog) echo "$_p" ;;
		busybox) [ "$_a1" = watchdog ] && echo "$_p" ;;
		esac
	done
}

# t5_wdog_handover: stop busybox's watchdog daemons and wait (2 s at most) until they are gone, so the
# daemon's own open does not find the device busy. Returns 1 if one is still there.
t5_wdog_handover() {
	_pids=$(t5_wdog_busybox)
	[ -n "$_pids" ] || return 0
	kill -TERM $_pids 2>/dev/null
	_n=0
	while [ $_n -lt 20 ]; do
		[ -z "$(t5_wdog_busybox)" ] && { log "watchdog: busybox's daemon stopped; the daemon takes the watchdog"; return 0; }
		sleep 0.1; _n=$((_n+1))
	done
	log "watchdog: busybox's daemon did not stop"
	return 1
}

# t5_wdog_guard: if nobody holds the watchdog device, busybox's daemon feeds it again (31 s timeout, every 5 s).
t5_wdog_guard() {
	_d=${T5_WDOG_DEV:-/dev/watchdog}
	[ -e "$_d" ] || return 0
	[ -z "$(t5_wdog_holders)" ] || return 0
	${BB:-busybox} watchdog -T 31 -t 5 "$_d" 2>/dev/null
	# busybox daemonizes before it opens the device: the launcher's exit says nothing; the holder does.
	_n=0
	while [ $_n -lt 20 ] && [ -z "$(t5_wdog_holders)" ]; do sleep 0.1; _n=$((_n+1)); done
	if [ -n "$(t5_wdog_busybox)" ]; then
		log "watchdog: nobody held it; busybox's daemon feeds it again"
	elif [ -n "$(t5_wdog_holders)" ]; then
		log "watchdog: the daemon took it first"
	else
		log "watchdog: busybox's watchdog did not take the device"
	fi
}

# t5_wdog_guard_later secs pid: t5_wdog_guard once, secs from now, in the background, as a child of init's (so
# the daemon about to be exec'd never has it as a child to reap), and only while pid (techo5-run's own, which
# the exec keeps for the daemon) still runs: once that daemon is gone, the next techo5-run guards for itself,
# and a late guard could take the device from the next daemon in the moment before it opens it.
t5_wdog_guard_later() {
	( (sleep "$1"; kill -0 "$2" 2>/dev/null && t5_wdog_guard) </dev/null >/dev/null 2>&1 & )
}

# t5_store_has_vdec_libs: whether the store already holds the unit's own hardware video decoder libraries
# (/store/vendor/vdec: libmtk_drvb.so, libvcodec_utility.so, libvcodecdrv.so) and their SHA-256 manifest,
# /store/vendor/vdec.sha256, naming exactly those three, with every file a regular file (no symlinks) whose
# hash is the recorded one. Reads about 1 MiB; never mounts or writes flash.
T5_VDEC_LIBS="libmtk_drvb.so libvcodec_utility.so libvcodecdrv.so"
t5_store_has_vdec_libs() {
	_t5_store=${T5_STORE:-/store}
	_t5_dst=$_t5_store/vendor/vdec
	_t5_sums=$_t5_store/vendor/vdec.sha256
	[ -f "$_t5_sums" ] && [ ! -L "$_t5_sums" ] && [ -s "$_t5_sums" ] && [ -d "$_t5_dst" ] && [ ! -L "$_t5_dst" ] || return 1
	_t5_n=0
	while read -r _t5_h _t5_rel; do
		[ -n "$_t5_rel" ] || continue
		_t5_rel=${_t5_rel#\*}
		case $_t5_h in ''|*[!0-9a-f]*) return 1 ;; esac
		[ "${#_t5_h}" -eq 64 ] || return 1
		case " $T5_VDEC_LIBS " in *" $_t5_rel "*) ;; *) return 1 ;; esac
		[ -f "$_t5_dst/$_t5_rel" ] && [ ! -L "$_t5_dst/$_t5_rel" ] || return 1
		_t5_dh=$(sha256sum "$_t5_dst/$_t5_rel" 2>/dev/null | awk '{print $1}')
		[ "$_t5_dh" = "$_t5_h" ] || return 1
		_t5_n=$((_t5_n + 1))
	done < "$_t5_sums"
	[ "$_t5_n" -eq 3 ]
}

# t5_adopt_vdec_libs: copy only the three decoder libraries from the unit's own vendor tree into
# /store/vendor/vdec once (the tree is found at T5_VDEC_SRC if set, else /store/vendor/lib, the slots' vendor/lib
# and /vendor/lib; a source directory or a library that is a symlink is not used), checking each copy against its
# source and recording the SHA-256 of each in /store/vendor/vdec.sha256. The directory is swapped in whole and
# the store is read-write only while writing; every step can be interrupted: what is left is either the old
# state or an incomplete one that the next boot (which finds the manifest or a hash wrong) redoes. Nothing is
# mounted or written when the store already has good copies. They are Amazon's and never ship in an image.
t5_adopt_vdec_libs() {
	t5_store_has_vdec_libs && return 0
	_t5_store=${T5_STORE:-/store}
	_t5_dst=$_t5_store/vendor/vdec
	_t5_sums=$_t5_store/vendor/vdec.sha256
	_t5_src=
	for _t5_d in ${T5_VDEC_SRC:-$_t5_store/vendor/lib $_t5_store/slots/a/vendor/lib $_t5_store/slots/b/vendor/lib /vendor/lib}; do
		if [ -L "$_t5_d" ]; then
			[ -e "$_t5_d" ] && log "vendor vdec: $_t5_d is a symlink; not used"
			continue
		fi
		_t5_all=1
		for _t5_l in $T5_VDEC_LIBS; do
			if [ -L "$_t5_d/$_t5_l" ]; then
				log "vendor vdec: $_t5_d/$_t5_l is a symlink; $_t5_d not used"
				_t5_all=
				break
			fi
			[ -f "$_t5_d/$_t5_l" ] || { _t5_all=; break; }
		done
		[ -n "$_t5_all" ] && { _t5_src=$_t5_d; break; }
	done
	if [ -z "$_t5_src" ]; then
		log "vendor vdec: the decoder libraries are not on this unit; video decodes in software"
		return 1
	fi
	if ! mount -o remount,rw "$_t5_store" 2>/dev/null; then
		log "vendor vdec: $_t5_store could not be made writable"
		return 1
	fi
	_t5_ok=1
	rm -rf "$_t5_dst.new" "$_t5_sums.tmp"
	mkdir -p "$_t5_dst.new" && chmod 755 "$_t5_dst.new" || _t5_ok=
	if [ -n "$_t5_ok" ]; then
		for _t5_l in $T5_VDEC_LIBS; do
			cp "$_t5_src/$_t5_l" "$_t5_dst.new/$_t5_l" && chmod 644 "$_t5_dst.new/$_t5_l" || { _t5_ok=; break; }
			_t5_sh=$(sha256sum "$_t5_src/$_t5_l" 2>/dev/null | awk '{print $1}')
			_t5_dh=$(sha256sum "$_t5_dst.new/$_t5_l" 2>/dev/null | awk '{print $1}')
			if [ -z "$_t5_sh" ] || [ "$_t5_sh" != "$_t5_dh" ]; then
				_t5_ok=
				break
			fi
			printf '%s  %s\n' "$_t5_dh" "$_t5_l" >> "$_t5_sums.tmp" || { _t5_ok=; break; }
		done
	fi
	# Swap: a leftover .old goes first, then the old directory steps aside, the new one steps in, the manifest
	# follows. Stopped anywhere, the next boot's check (manifest and hashes) fails or passes on what is there.
	if [ -n "$_t5_ok" ] && chmod 644 "$_t5_sums.tmp"; then
		rm -rf "$_t5_dst.old"
		[ -L "$_t5_dst" ] && rm -f "$_t5_dst"
		if { [ ! -e "$_t5_dst" ] || mv "$_t5_dst" "$_t5_dst.old"; } &&
			mv "$_t5_dst.new" "$_t5_dst" && mv "$_t5_sums.tmp" "$_t5_sums"; then
			rm -rf "$_t5_dst.old"
			log "vendor vdec: copied 3 libraries from $_t5_src into $_t5_dst (hashes in $_t5_sums)"
		else
			_t5_ok=
		fi
	else
		_t5_ok=
	fi
	if [ -z "$_t5_ok" ]; then
		[ -e "$_t5_dst.old" ] && [ ! -e "$_t5_dst" ] && mv "$_t5_dst.old" "$_t5_dst"
		rm -rf "$_t5_dst.new" "$_t5_sums.tmp" "$_t5_dst.old"
		log "vendor vdec: copying the libraries from $_t5_src into $_t5_store failed"
	fi
	sync
	mount -o remount,ro "$_t5_store" 2>/dev/null || log "vendor vdec: $_t5_store stayed writable"
	[ -n "$_t5_ok" ]
}
