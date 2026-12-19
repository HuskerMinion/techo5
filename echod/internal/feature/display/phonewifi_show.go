//go:build !dot && !spot

package display

import (
	"image"
	"image/draw"

	"github.com/HuskerMinion/techo5/echod/internal/feature/improv"
)

// openPhoneWifi puts the page up over the network list and starts the offer.
func (d *Display) openPhoneWifi() {
	improv.Open()
	st := improv.Now()
	d.mu.Lock()
	if d.wifiOpen {
		d.wifi.phone, d.wifi.phoneStatus, d.wifi.err = true, st, ""
	}
	d.mu.Unlock()
	d.wake()
}

// phoneWifiChanged follows the offer: the page goes back to the list when the offer ends by itself.
func (d *Display) phoneWifiChanged() {
	st := improv.Now()
	d.mu.Lock()
	up := d.wifiOpen && d.wifi.phone
	if up {
		d.wifi.phone, d.wifi.phoneStatus = st.Phase != improv.Off, st
	}
	d.mu.Unlock()
	if !up {
		return
	}
	if st.Phase == improv.Joined {
		go d.refreshWifi()
	}
	d.wake()
}

// phoneWifiTap is a finger on the page, which only its buttons answer.
func (d *Display) phoneWifiTap(x, y int) {
	at, done := image.Pt(x, y), d.r.portalCancelRect()
	if !at.In(done) {
		return
	}
	d.mu.Lock()
	d.wifi.phone = false
	d.mu.Unlock()
	improv.Close()
	go d.wifiScan()
	d.wake()
}

func (r *renderer) phoneWifiPage(st improv.Status) {
	say, note, button := phoneWifiWords(st)
	// Identify: a frame round the screen, blinking.
	if st.Lit {
		t, lit := r.s(18), image.NewUniform(amber)
		for _, b := range []image.Rectangle{
			image.Rect(0, 0, r.w, t), image.Rect(0, r.h-t, r.w, r.h),
			image.Rect(0, t, t, r.h-t), image.Rect(r.w-t, t, r.w, r.h-t),
		} {
			draw.Draw(r.dst, b, lit, image.Point{}, draw.Src)
		}
	}
	r.portalWords(tr("ui_improv_title"), say, note)
	r.portalAnswer(r.portalCancelRect(), button, btnSecondary)
}
