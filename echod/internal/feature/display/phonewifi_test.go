//go:build !dot && !spot

package display

import (
	"image"
	"image/png"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/feature/improv"
)

// The Wi-Fi page's bar has Bluetooth between the QR scan and Done, and each still answers its own part.
func TestWifiBarOffersBluetooth(t *testing.T) {
	r := newRenderer(image.NewRGBA(image.Rect(0, 0, showWide, showHigh)))
	barY := r.h - r.wifiDoneBar()/2
	for _, camera := range []bool{false, true} {
		setWifiQRCamera(t, camera)
		for _, it := range r.wifiBar() {
			h := r.wifiListHit((it.x0+it.x1)/2, barY)
			got := map[string]bool{"rescan": h.rescan, "qr": h.scanQR, "phone": h.phone, "done": h.done}
			for act, hit := range got {
				if hit != (act == it.act) {
					t.Fatalf("camera=%v: a tap on %s hit %+v", camera, it.act, h)
				}
			}
		}
		if n := len(r.wifiBar()); n != 3 && !camera || n != 4 && camera {
			t.Fatalf("camera=%v: %d answers", camera, n)
		}
	}
}

// The page over Bluetooth on both Shows; with SHOW_PREVIEW set, each is written there to look at.
func TestPhoneWifiPreviews(t *testing.T) {
	previewFont(t)
	setWifiQRCamera(t, true)
	dir := os.Getenv("SHOW_PREVIEW")
	at := time.Date(2026, 11, 7, 9, 30, 0, 0, time.UTC)
	for _, panel := range []struct {
		name       string
		wide, high int
	}{
		{"", showWide, showHigh},
		{"-show8", show8Wide, show8High},
	} {
		for name, w := range map[string]wifiState{
			"wifi-bar-phone":    {},
			"phonewifi-waiting": {phone: true, phoneStatus: improv.Status{Phase: improv.Waiting, Name: "Kitchen Show"}},
			"phonewifi-joined":  {phone: true, phoneStatus: improv.Status{Phase: improv.Joined, Name: "Kitchen Show"}},
		} {
			img := image.NewRGBA(image.Rect(0, 0, panel.wide, panel.high))
			newRenderer(img).wifiPage(scene{now: at, wifi: w})
			if dir == "" {
				continue
			}
			out, err := os.Create(filepath.Join(dir, name+panel.name+".png"))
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
	}
}
