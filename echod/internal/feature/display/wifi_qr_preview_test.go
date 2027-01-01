//go:build !dot && !spot

package display

import (
	"image"
	"image/png"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/lib/wifi"
)

// The Wi-Fi page and the first run's Wi-Fi step with a camera present, so the "Scan a Wi-Fi QR code"
// button is drawn: the gate's machine has no camera, and without a stand-in no preview shows it.
func TestWifiQRPreviews(t *testing.T) {
	previewFont(t)
	setWifiQRCamera(t, true)
	dir := os.Getenv("SHOW_PREVIEW")
	at := time.Date(2026, 11, 7, 9, 30, 0, 0, time.UTC)
	save := func(name string, img *image.RGBA) {
		if dir == "" {
			return
		}
		out, err := os.Create(filepath.Join(dir, name+".png"))
		if err != nil {
			t.Fatal(err)
		}
		if err := png.Encode(out, img); err != nil {
			t.Fatal(err)
		}
		if err := out.Close(); err != nil {
			t.Fatal(err)
		}
	}
	for _, panel := range []struct {
		name       string
		wide, high int
	}{
		{"", showWide, showHigh},
		{"-show8", show8Wide, show8High},
	} {
		img := image.NewRGBA(image.Rect(0, 0, panel.wide, panel.high))
		r := newRenderer(img)
		r.wifiPage(scene{now: at, wifi: wifiState{
			status: wifi.Status{SSID: "Home", Connected: true},
			nets: []wifi.Network{
				{SSID: "Home", Signal: -48, Secured: true},
				{SSID: "Guest", Signal: -61},
				{SSID: "Upstairs", Signal: -72, Secured: true},
			},
		}})
		save("wifi-page-qr"+panel.name, img)

		d, _ := firstRunDisplay(t, false, false)
		setStep(t, frWifi)
		img = image.NewRGBA(image.Rect(0, 0, panel.wide, panel.high))
		r = newRenderer(img)
		r.firstRun(scene{now: at}, d.firstRunView(at))
		save("firstrun-wifi-none-qr"+panel.name, img)
	}
}
