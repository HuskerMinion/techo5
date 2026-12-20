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
	# page's time server card. Only dotted addresses are kept, four at most: the file ends up as ntpd's
	# arguments, and a network's answer is not trusted to be only addresses. A renew with the same servers changes nothing, so ntpd is not restarted for it.
	ntp=
	n=0
	for s in $ntpsrv; do
		case "$s" in *[!0-9.]* | "") continue ;; esac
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
