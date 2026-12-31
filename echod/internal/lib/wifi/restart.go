package wifi

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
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
	if !HasKeeper() {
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

// HasKeeper is whether this board's boot scripts have the network keeper, which sees to a link that stays
// off by itself. The Echo Dots' images do not (RestartNet).
func HasKeeper() bool { return iface() == "wlan0" && rootonly.File(keeperLib) }

// Starting Wi-Fi again on a Dot is its image's own techo5-net, the script its boot joins with and wifi-set
// restarts with. It gives an old supplicant one second to go, and one still going then would keep the new
// one from starting, so netStopScript stops it first and waits for it, as the keeper does. Both this and
// techo5-net stop every supplicant and DHCP client there is, the hotspot's too, which is why neither runs
// while anything holds the network (giveway.go). T5_V6_EARLY is the boot's too: no long wait for an IPv4
// address on an IPv6 network.
const (
	netPath = `PATH=/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin
export PATH
`
	netStopScript = netPath + `killall udhcpc wpa_supplicant 2>/dev/null
n=0; while [ $n -lt 10 ] && pidof wpa_supplicant >/dev/null; do sleep 1; n=$((n+1)); done
pidof wpa_supplicant >/dev/null && killall -9 wpa_supplicant 2>/dev/null
exit 0
`
	netStartScript = netPath + `T5_V6_EARLY=1 exec "$1" restart
`
)

// Variables for the tests.
var (
	netStopTimeout = 15 * time.Second
	// newSupplicant is how long a restart that is to give way waits for the new supplicant to answer.
	newSupplicant     = 20 * time.Second
	newSupplicantPoll = 300 * time.Millisecond
	runNet            = func(ctx context.Context, name string, args ...string) (string, error) {
		cmd := exec.CommandContext(ctx, name, args...)
		ownGroup(cmd)
		cmd.WaitDelay = 5 * time.Second
		out, err := cmd.CombinedOutput()
		return strings.TrimSpace(string(out)), err
	}
)

// Rejoin is Reassociate for a link that is not up, unless something else works on the network or the
// device is off it on purpose (ErrHeld).
func Rejoin(ctx context.Context) error {
	b, err := beginBringBack("rejoin")
	if err != nil {
		return err
	}
	defer b.end()
	return Reassociate(ctx)
}

// RestartNet starts the supplicant and the DHCP client again on a board without the network keeper, the
// way a Dot's image starts them. It touches neither the driver nor the saved networks. It returns an
// error when the link was not up by the end, which is also what a router that is off gives: the new
// supplicant goes on looking. Where there is a keeper, or no techo5-net of the Dots' kind, it does
// nothing and returns ErrNoRestart, and ErrHeld as Rejoin does.
//
// Once the old supplicant is stopped it goes on until a new one answers, whatever comes: what gives way
// (or ends, with ctx) is only the wait for the network after that.
func RestartNet(ctx context.Context) error {
	if addressBuild || iface() != "wlan0" || HasKeeper() || !rootonly.File(netTool) {
		return ErrNoRestart
	}
	b, err := beginBringBack("restart")
	if err != nil {
		return err
	}
	defer b.end()

	whole := context.WithoutCancel(ctx)
	sctx, scancel := context.WithTimeout(whole, netStopTimeout)
	out, err := runNet(sctx, "/bin/sh", "-c", netStopScript, "wifi-stop")
	scancel()
	if err != nil {
		slog.Warn("wifi: stopping the supplicant failed", "err", err, "out", out)
	}
	forgetPin()

	rctx, cancel := context.WithTimeout(whole, restartTimeout)
	defer cancel()
	go func() {
		select {
		case <-rctx.Done():
			return
		case <-b.giveUp:
		case <-ctx.Done():
		}
		for end := time.Now().Add(newSupplicant); rctx.Err() == nil && time.Now().Before(end); {
			if _, err := cli(rctx, "status"); err == nil {
				break
			}
			time.Sleep(newSupplicantPoll)
		}
		cancel()
	}()
	out, err = runNet(rctx, "/bin/sh", "-c", netStartScript, "wifi-restart", netTool)
	// techo5-net starts the DHCP client only once joined. One is left running either way, for the
	// network that comes back later.
	startDHCP()
	switch {
	case err == nil:
		return nil
	case b.gaveWay():
		return errGaveWay
	case ctx.Err() == nil && Current(ctx).Connected:
		return nil // joined, with no IPv4 address: a network that has none, or the DHCP client is still asking
	}
	return fmt.Errorf("wifi: restart: %w: %s", err, out)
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
