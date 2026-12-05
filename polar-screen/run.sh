#!/bin/sh
# Keeps Polar's screen running. While it is not, the daemon draws its own pages.
here=$(dirname "$0")
export TZ="${TZ:-CET-1CEST,M3.5.0,M10.5.0/3}"
while true; do
	"$here/polar-screen"
	sleep 5
done
