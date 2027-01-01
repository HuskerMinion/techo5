#!/bin/sh
# udhcpc hook for the TECHO5 root filesystem. The root is read-only, so the
# resolver file lives on /run (/etc/resolv.conf is a symlink to it); busybox's
# stock script would try to write a temporary file next to it.
RESOLV=/run/resolv.conf

case "$1" in
deconfig)
	ip link set "$interface" up
	ip -4 addr flush dev "$interface"
	;;
leasefail)
	# A whole round and no answer: ask once the other way (techo5-dhcp-retry, #1193).
	[ -r /usr/local/sbin/techo5-dhcp-retry ] && sh /usr/local/sbin/techo5-dhcp-retry $PPID
	;;
bound|renew)
	ifconfig "$interface" "$ip" netmask "${subnet:-255.255.255.0}" ${broadcast:+broadcast $broadcast}
	if [ -n "$router" ]; then
		while ip route del default dev "$interface" 2>/dev/null; do :; done
		for r in $router; do
			ip route add default via "$r" dev "$interface" && break
		done
	fi
	{
		[ -n "$domain" ] && echo "search $domain"
		for d in $dns; do echo "nameserver $d"; done
	} > "$RESOLV.tmp" && mv -f "$RESOLV.tmp" "$RESOLV"
	# NTP servers the network offered (option 42), kept in RAM for the clock (t5_ntp_peers) and the setup
	# page's time server card. Only valid IPv4 addresses are kept (t5_ntp_ip, checked before the four are counted), four at most: the file ends up as ntpd's
	# arguments, and a network's answer is not trusted to be only addresses. A renew with the same servers changes nothing, so ntpd is not restarted for it.
	t5_ntp_ip() {
		# Four decimal octets, 0-255, no leading zeros; not 0/8, 127/8, or 224.0.0.0 and above (multicast,
		# reserved, broadcast), none of which a time server can be.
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
	ntp=
	n=0
	for s in $ntpsrv; do
		t5_ntp_ip "$s" || continue
		[ $n -lt 4 ] || break
		ntp="$ntp $s"
		n=$((n+1))
	done
	ntp=$(echo $ntp)
	if [ "$ntp" != "$(echo $(cat /run/techo5/ntp-dhcp 2>/dev/null))" ]; then
		mkdir -p /run/techo5
		if [ -n "$ntp" ]; then
			for s in $ntp; do echo "$s"; done > /run/techo5/ntp-dhcp.tmp && mv -f /run/techo5/ntp-dhcp.tmp /run/techo5/ntp-dhcp
		else
			rm -f /run/techo5/ntp-dhcp
		fi
		# ntpd starts again to ask them, unless a server set on the setup page wins; boot's network keeper
		# starts it within a minute.
		[ -s /data/misc/techo5/ntp-server ] || killall ntpd 2>/dev/null
	fi
	;;
esac
exit 0
