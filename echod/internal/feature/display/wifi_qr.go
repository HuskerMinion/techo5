//go:build !dot && !spot

package display

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/feature/mute"
	"github.com/HuskerMinion/techo5/echod/internal/hardware/camera"
	"github.com/HuskerMinion/techo5/echod/internal/lib/wifi"
	"github.com/HuskerMinion/techo5/echod/internal/lib/wifiqr"
)

// Variables so tests can stand in a camera or observe the join hand-off without hardware.
var (
	wifiQRCamera  = camera.Available
	wifiJoinFunc  = wifi.Join
	wifiQRScanFor = 60 * time.Second
)

// wifiQROffered is whether this device can join Wi-Fi by scanning a QR code: a build with the QR
// scan page and a camera present.
func wifiQROffered() bool { return wifiQRCamera() }

// openWifiQR opens the QR scan page to read a Wi-Fi share code. Opened from first run it brings up
// the Wi-Fi page underneath so the connecting status or any refusal has its usual place to show, and
// closes it again if the user cancels or nothing is scanned.
func (d *Display) openWifiQR(fromFirstRun bool) {
	if !wifiQROffered() {
		return
	}
	if fromFirstRun {
		d.openWifi()
	} else {
		d.mu.Lock()
		if d.wifi.busy != "" {
			d.mu.Unlock()
			return
		}
		d.wifi.err = ""
		d.mu.Unlock()
	}
	if !d.startQRScan(wifiQRScanFor, true, func(code string, err error) {
		d.finishWifiQR(code, err, fromFirstRun)
	}) {
		if fromFirstRun {
			d.closeWifi()
		}
	}
}

func (d *Display) finishWifiQR(code string, err error, fromFirstRun bool) {
	if err != nil {
		if errors.Is(err, ErrNothingScanned) {
			if fromFirstRun {
				d.closeWifi()
			}
			return
		}
		msg := err.Error()
		if muted, _ := mute.Get().Muted(); muted {
			msg = tr("qr_scan_muted")
		}
		d.setWifiQRError(msg)
		return
	}

	net, perr := wifiqr.Parse(code)
	if perr != nil {
		// Never log the raw code: it may hold a passphrase or another secret.
		slog.Info("wifi qr: rejected", "err", perr)
		d.setWifiQRError(wifiQRErrorText(perr))
		return
	}

	slog.Info("wifi qr: joining", "ssid", net.SSID, "type", net.Type, "hidden", net.Hidden, "wpa3", net.WPA3)
	n := wifi.Network{SSID: net.SSID, Secured: net.Type != wifiqr.TypeOpen}
	if !net.WPA3 {
		d.wifiJoin(n, net.Passphrase)
		return
	}
	// Marked WPA3: joined as WPA2, which a WPA2/WPA3 router takes. A failure says the network may be
	// WPA3-only, which these devices cannot join, rather than suggest the passphrase is wrong.
	d.wifiJoining(n, func() error {
		if err := wifiJoinFunc(context.Background(), n.SSID, net.Passphrase); err != nil {
			slog.Info("wifi qr: join of a code marked WPA3 failed", "err", err)
			return errors.New(wifiQRErrorText(wifiqr.ErrWPA3))
		}
		return nil
	})
}

func (d *Display) setWifiQRError(msg string) {
	d.mu.Lock()
	if d.wifiOpen {
		d.wifi.err = msg
	}
	d.mu.Unlock()
	d.wake()
}

func wifiQRErrorText(err error) string {
	switch {
	case errors.Is(err, wifiqr.ErrNotWifi):
		return tr("ui_wifi_qr_not_wifi")
	case errors.Is(err, wifiqr.ErrWPA3):
		return tr("ui_wifi_qr_wpa3")
	case errors.Is(err, wifiqr.ErrWEP):
		return tr("ui_wifi_qr_wep")
	case errors.Is(err, wifiqr.ErrEnterprise):
		return tr("ui_wifi_qr_enterprise")
	default:
		return tr("ui_wifi_qr_invalid")
	}
}
