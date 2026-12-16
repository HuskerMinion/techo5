package wifi

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/lib/rootonly"
)

// restartTimeout covers stopping wpa_supplicant (up to 10 s), associating (WIFI_WAIT=60 s) and
// taking an address (WIFI_LEASE_WAIT=30 s), with headroom.
const restartTimeout = 2 * time.Minute

// Variables for the tests.
var (
	keeperLib    = "/lib/techo5-lib.sh"
	restartPause = time.Second
	runCmd       = func(ctx context.Context, name string, args ...string) (string, error) {
		cmd := exec.CommandContext(ctx, name, args...)
		// Background daemons started by t5_wifi_up (wpa_supplicant, udhcpc) must not hold the
		// output pipe open after the shell exits.
		cmd.WaitDelay = 5 * time.Second
		out, err := cmd.CombinedOutput()
		return strings.TrimSpace(string(out)), err
	}
)

// keeperRestartScript is the network keeper's full Wi-Fi restart in boot.sh, step for step and
// nothing more: stop udhcpc and wpa_supplicant, clear any prefer5 channel pin, wait for
// wpa_supplicant to exit, and run t5_wifi_up. Keep it in step with boot.sh's keeper loop. WIFI_SDIO_HOST is cleared so a failure never power-cycles a combo chip's
// Bluetooth half.
const keeperRestartScript = `PATH=/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin
export PATH
export UDHCPC_SCRIPT=/etc/techo5/udhcpc.sh
LOGDIR=/data/techo5-linux
log() { echo "<14>techo5-wifi: $*" > /dev/kmsg 2>/dev/null; echo "$(cut -d' ' -f1 /proc/uptime 2>/dev/null) $*" >> /run/boot.log 2>/dev/null; }
WIFI_MODULE=/vendor/lib/modules/mt76x8_wlan.ko
[ -r /etc/techo5/device.conf ] && . /etc/techo5/device.conf
WIFI_SDIO_HOST=
. "$1"
t5_wifi_reloading && exit 0
killall udhcpc wpa_supplicant 2>/dev/null
rm -f /run/techo5/prefer5-pin /run/techo5/prefer5-pin.miss
n=0; while [ $n -lt 10 ] && pidof wpa_supplicant >/dev/null; do sleep 1; n=$((n+1)); done
t5_wifi_up "$WIFI_MODULE" "$3"
`

// Restart does the full Wi-Fi restart the boot scripts' network keeper uses: stop udhcpc and
// wpa_supplicant, clear any channel pin, and run t5_wifi_up so the supplicant and address client
// come up afresh. On boards without the keeper's library (or an interface other than wlan0) it
// does nothing and returns ErrNoRestart.
//
// While it runs, SetupFlag is held ("restart") so the shell network keeper and t5_wifi_watch do
// not race with it.
func Restart(ctx context.Context) error {
	if iface() != "wlan0" || !rootonly.File(keeperLib) {
		// Without the keeper's library nothing restarts Wi-Fi here: the reassociation already
		// tried is as far as this goes, so no other board's Wi-Fi driver sees anything new.
		return ErrNoRestart
	}
	Hold("restart", true)
	defer Hold("restart", false)

	rctx, cancel := context.WithTimeout(ctx, restartTimeout)
	defer cancel()

	return restartKeeper(rctx)
}

// ErrNoRestart is Restart on a board without the network keeper's library.
var ErrNoRestart = errors.New("wifi: no network keeper on this board to restart Wi-Fi with")

func restartKeeper(ctx context.Context) error {
	out, err := runCmd(ctx, "/bin/sh", "-c", keeperRestartScript, "wifi-restart", keeperLib, iface(), Conf)
	if err != nil {
		return fmt.Errorf("wifi: restart: %w: %s", err, out)
	}
	return nil
}
