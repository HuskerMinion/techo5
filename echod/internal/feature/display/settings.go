//go:build !dot && !spot

package display

import (
	"cmp"
	"log/slog"
	"net"
	"os"
	"strings"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/feature/bluetooth"
	"github.com/HuskerMinion/techo5/echod/internal/feature/btaudio"
	"github.com/HuskerMinion/techo5/echod/internal/feature/home"
	"github.com/HuskerMinion/techo5/echod/internal/feature/media"
	"github.com/HuskerMinion/techo5/echod/internal/feature/mute"
	"github.com/HuskerMinion/techo5/echod/internal/feature/sendspin"
	"github.com/HuskerMinion/techo5/echod/internal/layout"
	"github.com/HuskerMinion/techo5/echod/internal/lib/bootreason"
	"github.com/HuskerMinion/techo5/echod/internal/lib/wake"
	"github.com/HuskerMinion/techo5/echod/internal/lib/wifi"
)

// gather collects what the settings sheet shows. Cheap enough per frame: a few reads and one
// interface listing.
func (d *Display) gather(s scene, restartArm time.Time) settings {
	d.mu.Lock()
	st := settings{cat: d.cat, picker: d.picker, cardScroll: d.cardScroll, pickScroll: d.pickScroll, checking: d.checking, colors: d.colors, folder: d.folder, brightness: d.ceiling, auto: d.autoOn, now: s.now, restartArm: restartArm, forgetArm: d.forgetArm, forgetInAddr: d.forgetInAddr, forgetInArm: d.forgetInArm}
	d.mu.Unlock()
	if st.brightness == 0 {
		st.brightness = config.DefaultScreenBrightness
	}
	st.muted, _ = mute.Get().Muted()
	st.volume = media.Get().Volume()

	c := config.Get()
	st.name = c.Device.Name
	if st.name == "" {
		st.name = "TECHO5"
	}
	st.wakeWord = strings.ReplaceAll(c.Wake.Slot(0).ID, "_", " ")
	if m, ok := wake.Find(wake.Lib().AssistantModels(), c.Wake.Slot(0).ID); ok && m.Phrase != "" {
		st.wakeWord = m.Phrase
	}
	if st.wakeWord == "" {
		st.wakeWord = "off"
	}
	st.weather = home.Get().WeatherSource()
	st.version = layout.Version
	st.night = config.Get().Screen.Night
	d.mu.Lock()
	st.wifi = wifiSummary(d.wifi.status)
	st.wifiName = cmp.Or(d.wifi.status.SSID, tr("not_connected"))
	if ws := d.wifi.status; !ws.Connected && ws.SSID != "" && ws.State != "" {
		st.wifiName = ws.SSID + " · " + ws.State
	}
	d.mu.Unlock()
	st.wifiOK = wifi.Available()
	if st.wifiOK {
		if wifi.AddressSupported() {
			st.addressSet = tr("ui_address_mode_automatic")
			if a := wifi.LoadAddress(); a.Fixed {
				st.addressSet = a.String()
			}
		}
	}
	st.btProxy = bluetooth.Get().Enabled()
	st.btSCOff, st.btSCFixed = c.Bluetooth.SecureConnectionsOff, !btaudio.Get().SecureConnectionsHere()
	st.address = address()
	st.ipv6 = firstIPv6()
	if !wifi.Available() {
		st.wifi = st.address
		if st.address != "" && st.address != "-" {
			st.wifiName = tr("wifi_connected")
		} else {
			st.wifiName = tr("not_connected")
		}
	}
	st.sendspin = sendspin.Get().Enabled()
	st.insecureTLS = c.Diag.InsecureTLS
	st.slot = slotName()

	return st
}

// slotName is which rootfs slot booted, from the file the initramfs leaves; empty on Android.
func slotName() string {
	b, err := os.ReadFile("/run/techo5/slot")
	if err != nil {
		return "-"
	}
	return strings.TrimSpace(string(b))
}

// address is the device's IPv4 address, which is how people find it on the network: the network
// stack's, and on a panel the app's (address_panel.go). A variable, for tests.
var address = stackAddress

// stackAddress is the first IPv4 address of an interface that is up, as the network stack lists them.
func stackAddress() string {
	ifaces, err := net.Interfaces()
	if err != nil {
		return "-"
	}
	for _, i := range ifaces {
		if i.Flags&net.FlagLoopback != 0 || i.Flags&net.FlagUp == 0 {
			continue
		}
		addrs, _ := i.Addrs()
		for _, a := range addrs {
			if ipn, ok := a.(*net.IPNet); ok && ipn.IP.To4() != nil {
				return ipn.IP.String()
			}
		}
	}
	return "-"
}

// restart reboots the device the plain way; the slot store and the daemon's state are on disk
// already, and what waits in memory (the wake clips) is saved first (bootreason.Reboot).
func restart() {
	if err := bootreason.Reboot(bootreason.Restart); err != nil {
		slog.Error("restart failed", "err", err)
	}
}
