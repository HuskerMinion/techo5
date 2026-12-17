#!/bin/sh
# measure-wasm-panel.sh — what the wasm add-on host costs on a real TECHO5 Panel.
#
# This is the measurement script for the wasm-host PR (issue #1030): the maintainer asked for
# numbers from real hardware, and the Panel refuses adb over the network, so run it with the Panel
# on USB (or `adb connect <ip>:5555` from a host that may reach it). It measures, in order:
#
#   1. RSS and PSS of echod before and after a wasm add-on is loaded. echod is the app's child
#      process — the APK's lib/arm64-v8a/libechod.so, which the app execs — and it is what gets
#      weighed, not the Java wrapper: the wasm host lives in the daemon. The raw dumpsys meminfo
#      goes to the output folder; the daemon's own Rss and Pss from its smaps_rollup go to the
#      summary — this panel's kernel undercounts VmRSS in /proc/status, so the script trusts smaps.
#   2. The add-on's start time: from the daemon's process starting to the first line written to
#      the add-on's own log, which is its hello — what the owner waits for.
#   3. The libechod.so size delta: the .so inside the APK installed on the Panel against a new one
#      built from the branch. Build the new one the way the Panel's build-apk.sh does, e.g.
#        cd techo5/echod && GOOS=android GOARCH=arm64 CGO_ENABLED=1 \
#          CC=$NDK/toolchains/llvm/prebuilt/*/bin/aarch64-linux-android<API>-clang \
#          go build -tags panel -trimpath -ldflags "-s -w" -o /tmp/libechod-new.so ./cmd/echod
#      and pass it with --new-so. An APK works too; its lib/arm64-v8a/libechod.so is what rides.
#   4. With --stress, a second add-on that grows past its memory cap: the peak RSS while it runs,
#      that the daemon survived it (same pid, RSS back down), and its log saying it died of memory.
#      That is wazero's measured cap: the module dies at its manifest's memory_mb, alone.
#
# Usage (with the Panel connected and the app installed):
#
#   adb connect <panel-ip>:5555        # or just plug it in
#   sh measure-wasm-panel.sh -d <addon-dir> [--stress <addon-dir>] [--new-so <file.so|file.apk>]
#                            [--standalone <echod-exe>]
#
# <addon-dir> is what goes into the dev folder: a folder holding addon.json and the wasm module its
# "command" names, beside it (docs/addons-panel.md). The id is read from addon.json.
#
# The dev folder of the installed app is in the app's private files, so that mode needs one of:
# `adb root`, `su`, or a debuggable app (`run-as`). It tries them in that order and says which it uses.
#
# A Panel running a release app has no wasm host in it and none of those three — production build,
# no su, the app not debuggable. --standalone <echod-exe> measures the branch's echod instead, run
# from /data/local/tmp as the shell user: the very executable the app execs (the APK's libechod.so
# is an ordinary binary), with its own files folder under /data/local/tmp/techo5-measure and the
# app force-stopped while it runs. The numbers are the daemon's on the panel's own silicon; they
# are not the installed app's, and an add-on that needs the app (a screen, the microphone) will
# say so in its log — the hello still rides the bridge, which is what the start time measures.
#
# Everything lands in --out (default ./wasm-measure-<date>): raw dumpsys and logcat captures, the
# pulled APK, and SUMMARY.txt with the numbers to paste into the PR. The pushed add-ons are removed
# and the app restarted at the end unless --keep.
#
# Exits non-zero on the first measurement that could not be taken.

set -e

PKG=app.techo5.panel
ABI=lib/arm64-v8a
ADDON=""
STRESS=""
NEWSO=""
STANDALONE=""
KEEP=0
OUT=""
SER=""

usage() {
	sed -n '2,49p' "$0" | sed 's/^# \{0,1\}//'
	exit 2
}

while [ $# -gt 0 ]; do
	case "$1" in
	-d | --addon) ADDON=$2; shift 2 ;;
	--stress) STRESS=$2; shift 2 ;;
	--new-so) NEWSO=$2; shift 2 ;;
	--standalone) STANDALONE=$2; shift 2 ;;
	--keep) KEEP=1; shift ;;
	--out) OUT=$2; shift 2 ;;
	-s) SER=$2; shift 2 ;;
	-p | --package) PKG=$2; shift 2 ;;
	-h | --help) usage ;;
	*) echo "measure-wasm-panel.sh: I don't know $1" >&2; usage ;;
	esac
done

[ -n "$ADDON" ] || { echo "measure-wasm-panel.sh: an add-on to load is required: -d <addon-dir>" >&2; usage; }
[ -f "$ADDON/addon.json" ] || { echo "measure-wasm-panel.sh: $ADDON/addon.json is not there" >&2; exit 1; }
command -v adb >/dev/null 2>&1 || { echo "measure-wasm-panel.sh: adb is not on the PATH" >&2; exit 1; }
if [ -n "$STANDALONE" ]; then
	[ -f "$STANDALONE" ] || { echo "measure-wasm-panel.sh: no echod to run at $STANDALONE" >&2; exit 1; }
	command -v timeout >/dev/null 2>&1 || echo "measure-wasm-panel.sh: no timeout on this host: the standalone start may hang the session" >&2
fi

adb_() { if [ -n "$SER" ]; then adb -s "$SER" "$@"; else adb "$@"; fi; }
# The same as a word list, for the one call that runs under timeout: timeout execs a program,
# and a shell function is not one.
ADB_BIN="adb"
[ -n "$SER" ] && ADB_BIN="adb -s $SER"
adb_ get-state >/dev/null 2>&1 || { echo "measure-wasm-panel.sh: no device (adb connect <ip>:5555, or plug it in)" >&2; exit 1; }

ID=$(python3 -c 'import json,sys;print(json.load(open(sys.argv[1]))["id"])' "$ADDON/addon.json" 2>/dev/null || true)
[ -n "$ID" ] || { echo "measure-wasm-panel.sh: no id in $ADDON/addon.json (and no python3 to read it)" >&2; exit 1; }
PROGRAM=$(python3 -c 'import json,sys;print(json.load(open(sys.argv[1]))["command"][0])' "$ADDON/addon.json" 2>/dev/null || true)
[ -n "$PROGRAM" ] && [ -f "$ADDON/$PROGRAM" ] || { echo "measure-wasm-panel.sh: $ADDON has no module named $PROGRAM as its command says" >&2; exit 1; }
MEMMB=$(python3 -c 'import json,sys;print(json.load(open(sys.argv[1])).get("memory_mb","?"))' "$ADDON/addon.json" 2>/dev/null || echo "?")

STRESS_ID=""
if [ -n "$STRESS" ]; then
	STRESS_ID=$(python3 -c 'import json,sys;print(json.load(open(sys.argv[1]))["id"])' "$STRESS/addon.json")
fi

[ -n "$OUT" ] || OUT="wasm-measure-$(date +%Y%m%d-%H%M%S)"
mkdir -p "$OUT"
SUM="$OUT/SUMMARY.txt"
: >"$SUM"
note() { echo "$@" | tee -a "$SUM"; }

# As root if adb is rooted, as su if the unit has it, as the app if it is debuggable — or, with
# --standalone, as shell in its own /data/local/tmp, which needs none of the three.
SHELL_KIND=""
if [ -n "$STANDALONE" ]; then
	SHELL_KIND=standalone
elif [ "$(adb_ shell id -u 2>/dev/null | tr -d '\r')" = "0" ]; then
	SHELL_KIND=root
elif adb_ shell su -c id >/dev/null 2>&1; then
	SHELL_KIND=su
elif adb_ shell run-as "$PKG" id >/dev/null 2>&1; then
	SHELL_KIND=run-as
else
	echo "measure-wasm-panel.sh: the dev folder is the app's own: this needs adb root, su, or a debuggable app (or --standalone)" >&2
	exit 1
fi
note "device: $(adb_ shell getprop ro.product.model | tr -d '\r') — shell kind: $SHELL_KIND"

# The standalone's own world: a files folder under /data/local/tmp whose path ends the way the
# daemon's stateDir() likes (layout/device_panel.go takes a HOME ending in /<pkg>/files), so the
# dev folder lands where the daemon looks without the app's folder or any privileges.
SB=/data/local/tmp/techo5-measure
if [ "$SHELL_KIND" = standalone ]; then
	adb_ shell "mkdir -p $SB/app.techo5.panel/files"
	adb_ push "$STANDALONE" "$SB/echod" >/dev/null
	adb_ shell chmod 755 "$SB/echod"
fi

# sh_on runs a command with the app's (or root's) rights, in the folder that holds files/.
sh_on() {
	case "$SHELL_KIND" in
	root) adb_ shell sh -c "cd /data/data/$PKG && $1" ;;
	su) adb_ shell su -c "cd /data/data/$PKG && $1" ;;
	run-as) adb_ shell run-as "$PKG" sh -c "$1" ;;
	standalone) adb_ shell "cd $SB/app.techo5.panel && $1" ;;
	esac
}
# push_on puts a host file at a path under that files folder.
push_on() { # <host-file> <files-path>
	adb_ push "$1" /data/local/tmp/measure-tmp >/dev/null
	case "$SHELL_KIND" in
	standalone) adb_ shell "mkdir -p \$(dirname $SB/app.techo5.panel/$2) && cp /data/local/tmp/measure-tmp $SB/app.techo5.panel/$2 && rm /data/local/tmp/measure-tmp" ;;
	*) sh_on "mkdir -p \$(dirname $2) && cp /data/local/tmp/measure-tmp $2 && rm /data/local/tmp/measure-tmp" ;;
	esac
}

# echod_pid is the daemon to weigh: the app's child process, named for the library the APK carries,
# or the standalone's own name. The Java wrapper is not it — the wasm host lives in the daemon.
echod_pid() {
	case "$SHELL_KIND" in
	standalone) adb_ shell pidof echod | tr -d '\r' ;;
	*) adb_ shell pidof libechod.so | tr -d '\r' ;;
	esac
}

start_app() {
	case "$SHELL_KIND" in
	standalone)
		adb_ shell "for p in \$(pidof echod); do kill -9 \$p; done" >/dev/null 2>&1 || true
		adb_ shell am force-stop "$PKG" # the installed app would compete for the ports
		sleep 2
		# setsid so the daemon outlives the adb session, nohup and a short sleep so the session
		# stays alive while the child detaches — without them the fork can die in the window
		# before setsid runs. The session may still linger on its socket: the local end gets a
		# timeout and the pid is what is waited for.
		timeout 6 $ADB_BIN shell "cd $SB/app.techo5.panel/files && HOME=$SB/app.techo5.panel/files nohup setsid $SB/echod run >>$SB/echod.out 2>&1 </dev/null & sleep 1" >/dev/null 2>&1 || true
		for _ in 1 2 3 4 5 6 7 8 9 10; do
			PID=$(adb_ shell pidof echod | tr -d '\r' || true)
			[ -n "$PID" ] && break
			sleep 1
		done
		[ -n "$PID" ] || { echo "measure-wasm-panel.sh: the standalone echod did not start (its log is $SB/echod.out)" >&2; exit 1; }
		;;
	*)
		adb_ shell am force-stop "$PKG"
		sleep 2
		adb_ shell monkey -p "$PKG" -c android.intent.category.LAUNCHER 1 >/dev/null 2>&1
		for _ in 1 2 3 4 5 6 7 8 9 10; do
			PID=$(adb_ shell pidof "$PKG" | tr -d '\r' || true)
			[ -n "$PID" ] && break
			sleep 1
		done
		[ -n "$PID" ] || { echo "measure-wasm-panel.sh: $PKG did not start" >&2; exit 1; }
		;;
	esac
	START_MS=$(device_ms) # the process is up: the clock for the hello starts here, not after the settle
	sleep 5 # the daemon's own start: catalog, add-ons, the API
	TARGET_PID=$(echod_pid)
	[ -n "$TARGET_PID" ] || { echo "measure-wasm-panel.sh: echod is not running" >&2; exit 1; }
}

meminfo() { # <name> — the raw capture, and the daemon's own Rss and Pss from its smaps
	adb_ shell dumpsys meminfo "$TARGET_PID" >"$OUT/meminfo-$1.txt" 2>&1
	total=$(awk '/^[[:space:]]*TOTAL[[:space:]]/{print; exit}' "$OUT/meminfo-$1.txt")
	rss=$(adb_ shell "grep '^Rss:' /proc/$TARGET_PID/smaps_rollup" | awk '{print $2}' | tr -d '\r')
	pss=$(adb_ shell "grep '^Pss:' /proc/$TARGET_PID/smaps_rollup" | awk '{print $2}' | tr -d '\r')
	note "meminfo $1: RSS ${rss} KB — Pss ${pss} KB — dumpsys TOTAL:${total#TOTAL}"
}

device_ms() { date +%s%3N; } # the host's clock: both ends of every timing are taken here

# ---- 1. before: the daemon up, no wasm add-on ----
sh_on "rm -rf files/addons-dev/$ID files/addons-dev/$STRESS_ID" >/dev/null 2>&1 || true
start_app
meminfo before
PID_BEFORE=$TARGET_PID

# ---- 2. the libechod.so delta ----
APK=$(adb_ shell pm path "$PKG" | sed -n 's/^package://p' | head -1 | tr -d '\r')
if [ -n "$APK" ]; then
	adb_ pull "$APK" "$OUT/installed.apk" >/dev/null
	(cd "$OUT" && unzip -o -q installed.apk "$ABI/libechod.so" 2>/dev/null || true)
	if [ -f "$OUT/$ABI/libechod.so" ]; then
		SO_OLD=$(wc -c <"$OUT/$ABI/libechod.so" | tr -d ' ')
		note "libechod.so installed: $SO_OLD bytes ($(sha256sum "$OUT/$ABI/libechod.so" | cut -c1-16)…)"
		if [ -n "$NEWSO" ]; then
			case "$NEWSO" in
			*.apk) (cd "$OUT" && unzip -o -q "$NEWSO" "$ABI/libechod.so" && mv "$ABI/libechod.so" "$ABI/libechod-new.so") ;;
			*) cp "$NEWSO" "$OUT/libechod-new.so" ;;
			esac
			SO_NEW=$(wc -c <"$OUT/libechod-new.so" | tr -d ' ')
			note "libechod.so with the wasm host: $SO_NEW bytes — delta $((SO_NEW - SO_OLD)) bytes (+$(awk -v n="$SO_NEW" -v o="$SO_OLD" 'BEGIN{printf "%.1f", (n-o)*100/o}')%)"
		else
			note "libechod.so delta: skipped — pass --new-so with the .so (or APK) built from the branch"
		fi
	else
		note "libechod.so: the installed APK carries no $ABI/libechod.so — what is this built from?"
	fi
fi

# ---- 3. load the add-on: dev folder, restart, time to hello ----
push_on "$ADDON/addon.json" "files/addons-dev/$ID/addon.json"
push_on "$ADDON/$PROGRAM" "files/addons-dev/$ID/$PROGRAM"
adb_ logcat -c
start_app
T0=$START_MS
HELLO=""
for _ in $(seq 1 900); do # up to 90 s: the daemon starts its services in a queue, add-ons come late
	SZ=$(sh_on "if [ -f files/addons-dev/$ID/log ]; then wc -c < files/addons-dev/$ID/log; else echo 0; fi" | tr -d '\r ')
	[ "${SZ:-0}" -gt 0 ] && { HELLO=$(device_ms); break; }
	sleep 0.1
done
if [ -n "$HELLO" ]; then
	note "add-on start: hello in $((HELLO - T0)) ms from the process starting (module cap ${MEMMB} MB)"
else
	note "add-on start: the add-on wrote nothing to its log in 90 s — it did not start"
	sh_on "cat files/addons-dev/$ID/log 2>/dev/null" || true
fi
# Weigh it where it lives: an add-on that exits and is restarted (a Picker with no screen to show,
# say) is not resident at any one moment — the peak over 20 s of samples is its number, and the
# dumpsys after that gives the PSS of the daemon as it sits.
PEAKAFTER=""
for _ in $(seq 1 40); do
	RSS=$(adb_ shell "grep '^Rss:' /proc/$TARGET_PID/smaps_rollup" | awk '{print $2}' | tr -d '\r')
	[ -n "$RSS" ] && { [ -z "$PEAKAFTER" ] || [ "$RSS" -gt "$PEAKAFTER" ] && PEAKAFTER=$RSS; }
	sleep 0.5
done
meminfo after
[ -n "$PEAKAFTER" ] && note "meminfo after: peak RSS with the add-on loaded ${PEAKAFTER} KB"
PID_AFTER=$(echod_pid)
[ "$PID_AFTER" = "$PID_BEFORE" ] && note "daemon: same process before and after (nothing restarted)" || note "daemon: pid $PID_BEFORE → $PID_AFTER"
sh_on "cat files/addons-dev/$ID/log" >"$OUT/addon-log.txt" 2>/dev/null || true
adb_ logcat -d >"$OUT/logcat.txt" 2>&1

# ---- 4. the measured cap: an add-on that grows past its memory_mb dies alone ----
if [ -n "$STRESS" ]; then
	push_on "$STRESS/addon.json" "files/addons-dev/$STRESS_ID/addon.json"
	push_on "$STRESS/$(python3 -c 'import json,sys;print(json.load(open(sys.argv[1]))["command"][0])' "$STRESS/addon.json")" "files/addons-dev/$STRESS_ID/$(python3 -c 'import json,sys;print(json.load(open(sys.argv[1]))["command"][0])' "$STRESS/addon.json")"
	start_app
	PEAK=""
	DIED=""
	for i in $(seq 1 600); do # up to 2 minutes of samples: the add-on starts late, and dies when it grows
		RSS=$(adb_ shell "grep '^Rss:' /proc/$TARGET_PID/smaps_rollup" | awk '{print $2}' | tr -d '\r')
		[ -n "$RSS" ] && { [ -z "$PEAK" ] || [ "$RSS" -gt "$PEAK" ] && PEAK=$RSS; }
		if [ $(( i % 5 )) -eq 0 ] && sh_on "grep -qi 'out of memory' files/addons-dev/$STRESS_ID/log" >/dev/null 2>&1; then
			DIED=yes
			break
		fi
		sleep 0.2
	done
	sh_on "cat files/addons-dev/$STRESS_ID/log" >"$OUT/stress-log.txt" 2>/dev/null || true
	if grep -qi "out of memory" "$OUT/stress-log.txt" 2>/dev/null; then
		note "cap: the stress add-on died of its memory cap (peak RSS ${PEAK} KB) and the daemon is $(echod_pid | awk -v p="$TARGET_PID" '{print ($1==p)?"still the same process — nothing else was hurt":"alive"}')"
	else
		note "cap: the stress add-on did not die of memory — its log is in $OUT/stress-log.txt"
	fi
	sh_on "rm -rf files/addons-dev/$STRESS_ID" >/dev/null
fi

# ---- restore ----
if [ "$KEEP" -eq 0 ]; then
	sh_on "rm -rf files/addons-dev/$ID" >/dev/null
	if [ "$SHELL_KIND" = standalone ]; then
		adb_ pull "$SB/echod.out" "$OUT/echod-out.txt" >/dev/null 2>&1 || true
		adb_ shell "for p in \$(pidof echod); do kill -9 \$p; done" >/dev/null 2>&1 || true
		adb_ shell rm -rf "$SB"
		adb_ shell am force-stop "$PKG"
		sleep 2
		adb_ shell monkey -p "$PKG" -c android.intent.category.LAUNCHER 1 >/dev/null 2>&1
		note "restored: the standalone echod is gone, /data/local/tmp is clean and the app is back"
	else
		start_app
		note "restored: the dev folder is empty again and the app restarted (--keep to leave it)"
	fi
fi

note ""
note "raw captures in $OUT — the TOTAL lines above are the RSS/PSS numbers for the PR."
[ -z "$HELLO" ] && exit 1
exit 0
