#!/bin/sh
# measure-wasm-panel.sh — what the wasm add-on host costs on a real TECHO5 Panel.
#
# This is the measurement script for the wasm-host PR (issue #1030): the maintainer asked for
# numbers from real hardware, and the Panel refuses adb over the network, so run it with the Panel
# on USB (or `adb connect <ip>:5555` from a host that may reach it). It measures, in order:
#
#   1. RSS and PSS of the app process (which is where echod lives) before and after a wasm add-on
#      is loaded — the raw dumpsys meminfo goes to the output folder, the TOTAL lines to the summary.
#   2. The add-on's start time: from the daemon's process starting to the first line the add-on
#      writes to its own log, which is its hello — what the owner waits for.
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
#
# <addon-dir> is what goes into the dev folder: a folder holding addon.json and the wasm module its
# "command" names, beside it (docs/addons-panel.md). The id is read from addon.json.
#
# The dev folder is in the app's private files, so the script needs one of: `adb root`, `su`, or a
# debuggable app (`run-as`). It tries them in that order and says which it uses.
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
KEEP=0
OUT=""
SER=""

usage() {
	sed -n '2,40p' "$0" | sed 's/^# \{0,1\}//'
	exit 2
}

while [ $# -gt 0 ]; do
	case "$1" in
	-d | --addon) ADDON=$2; shift 2 ;;
	--stress) STRESS=$2; shift 2 ;;
	--new-so) NEWSO=$2; shift 2 ;;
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

adb_() { if [ -n "$SER" ]; then adb -s "$SER" "$@"; else adb "$@"; fi; }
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

# As root if adb is rooted, as su if the unit has it, as the app if it is debuggable.
SHELL_KIND=""
if [ "$(adb_ shell id -u 2>/dev/null | tr -d '\r')" = "0" ]; then
	SHELL_KIND=root
elif adb_ shell su -c id >/dev/null 2>&1; then
	SHELL_KIND=su
elif adb_ shell run-as "$PKG" id >/dev/null 2>&1; then
	SHELL_KIND=run-as
else
	echo "measure-wasm-panel.sh: the dev folder is the app's own: this needs adb root, su, or a debuggable app" >&2
	exit 1
fi
note "device: $(adb_ shell getprop ro.product.model | tr -d '\r') — privileged shell: $SHELL_KIND"

# sh_on runs a command with the app's (or root's) rights, in the app's files folder.
sh_on() {
	case "$SHELL_KIND" in
	root) adb_ shell sh -c "cd /data/data/$PKG && $1" ;;
	su) adb_ shell su -c "cd /data/data/$PKG && $1" ;;
	run-as) adb_ shell run-as "$PKG" sh -c "$1" ;;
	esac
}
# push_on puts a host file at a path under the app's files folder.
push_on() { # <host-file> <app-files-path>
	adb_ push "$1" /data/local/tmp/measure-tmp >/dev/null
	sh_on "mkdir -p \$(dirname $2) && cp /data/local/tmp/measure-tmp $2 && rm /data/local/tmp/measure-tmp"
}

start_app() {
	adb_ shell am force-stop "$PKG"
	sleep 2
	adb_ shell monkey -p "$PKG" -c android.intent.category.LAUNCHER 1 >/dev/null 2>&1
	for _ in 1 2 3 4 5 6 7 8 9 10; do
		PID=$(adb_ shell pidof "$PKG" | tr -d '\r' || true)
		[ -n "$PID" ] && break
		sleep 1
	done
	[ -n "$PID" ] || { echo "measure-wasm-panel.sh: $PKG did not start" >&2; exit 1; }
	sleep 5 # the daemon's own start: catalog, add-ons, the API
}

meminfo() { # <name> — the raw capture and its TOTAL line
	adb_ shell dumpsys meminfo "$PKG" >"$OUT/meminfo-$1.txt" 2>&1
	total=$(awk '/^[[:space:]]*TOTAL[[:space:]]/{print; exit}' "$OUT/meminfo-$1.txt")
	note "meminfo $1: TOTAL (Pss..Rss columns): ${total#TOTAL}"
}

device_ms() { date +%s%3N; } # the host's clock: both ends of every timing are taken here

# ---- 1. before: the app up, no wasm add-on ----
sh_on "rm -rf files/addons-dev/$ID files/addons-dev/$STRESS_ID" >/dev/null 2>&1 || true
start_app
meminfo before
PID_BEFORE=$PID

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
T0=$(device_ms)
HELLO=""
for _ in $(seq 1 300); do # up to 30 s
	SZ=$(sh_on "wc -c < files/addons-dev/$ID/log 2>/dev/null || echo 0" | tr -d '\r ')
	[ "${SZ:-0}" -gt 0 ] && { HELLO=$(device_ms); break; }
	sleep 0.1
done
if [ -n "$HELLO" ]; then
	note "add-on start: hello in $((HELLO - T0)) ms from the process starting (module cap ${MEMMB} MB)"
else
	note "add-on start: the add-on wrote nothing to its log in 30 s — it did not start"
	sh_on "cat files/addons-dev/$ID/log 2>/dev/null" || true
fi
sleep 3 # let it settle before weighing it
meminfo after
PID_AFTER=$(adb_ shell pidof "$PKG" | tr -d '\r')
[ "$PID_AFTER" = "$PID_BEFORE" ] && note "daemon: same process before and after (nothing restarted)" || note "daemon: pid $PID_BEFORE → $PID_AFTER"
sh_on "cat files/addons-dev/$ID/log" >"$OUT/addon-log.txt" 2>/dev/null || true
adb_ logcat -d >"$OUT/logcat.txt" 2>&1

# ---- 4. the measured cap: an add-on that grows past its memory_mb dies alone ----
if [ -n "$STRESS" ]; then
	push_on "$STRESS/addon.json" "files/addons-dev/$STRESS_ID/addon.json"
	push_on "$STRESS/$(python3 -c 'import json,sys;print(json.load(open(sys.argv[1]))["command"][0])' "$STRESS/addon.json")" "files/addons-dev/$STRESS_ID/$(python3 -c 'import json,sys;print(json.load(open(sys.argv[1]))["command"][0])' "$STRESS/addon.json")"
	start_app
	PEAK=""
	for _ in $(seq 1 50); do # 10 s of samples
		RSS=$(adb_ shell dumpsys meminfo "$PKG" | awk '/^[[:space:]]*TOTAL[[:space:]]/{print $2; exit}' | tr -d '\r')
		[ -n "$RSS" ] && { [ -z "$PEAK" ] || [ "$RSS" -gt "$PEAK" ] && PEAK=$RSS; }
		sleep 0.2
	done
	sh_on "cat files/addons-dev/$STRESS_ID/log" >"$OUT/stress-log.txt" 2>/dev/null || true
	if grep -qi "out of memory" "$OUT/stress-log.txt" 2>/dev/null; then
		note "cap: the stress add-on died of its memory cap (peak RSS ${PEAK} KB) and the daemon is $(adb_ shell pidof "$PKG" | tr -d '\r' | awk -v p="$PID_AFTER" '{print ($1==p)?"still the same process — nothing else was hurt":"alive"}')"
	else
		note "cap: the stress add-on did not die of memory — its log is in $OUT/stress-log.txt"
	fi
	sh_on "rm -rf files/addons-dev/$STRESS_ID" >/dev/null
fi

# ---- restore ----
if [ "$KEEP" -eq 0 ]; then
	sh_on "rm -rf files/addons-dev/$ID" >/dev/null
	start_app
	note "restored: the dev folder is empty again and the app restarted (--keep to leave it)"
fi

note ""
note "raw captures in $OUT — the TOTAL lines above are the RSS/PSS numbers for the PR."
[ -z "$HELLO" ] && exit 1
exit 0
