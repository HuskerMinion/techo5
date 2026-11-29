//go:build !dot && !spot

package display

import (
	"image"
	"image/png"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/feature/home"
	"github.com/HuskerMinion/techo5/echod/internal/feature/portal"
	"github.com/HuskerMinion/techo5/echod/internal/hardware/touch"
)

// The sign-in pages draw on every panel; with SHOW_PREVIEW set each is written there to look at. The
// names, the password and the address are made up.
func TestPortalPagesDraw(t *testing.T) {
	previewFont(t)
	at := time.Date(2026, 9, 16, 14, 7, 0, 0, time.Local)
	sky := home.Weather{Condition: "partlycloudy", Temp: "72°"}
	mac := "02:00:00:00:ab:12"
	running := &portalView{page: portalRunning, episode: 1, capable: true, mac: mac, name: "TECHO5-AB12",
		password: "k7mq3vtx9cwe", code: "WIFI:T:WPA;S:TECHO5-AB12;P:k7mq3vtx9cwe;;", left: 9*time.Minute + 41*time.Second, phones: 1}
	scenes := map[string]scene{
		"clock-portal-pill":        {now: at, phase: "idle", weather: sky, linkDown: linkPortal},
		"portal-notice":            {now: at, phase: "idle", linkDown: linkPortal, portal: &portalView{page: portalNotice, episode: 1, capable: true, mac: mac}},
		"portal-notice-no-hotspot": {now: at, phase: "idle", linkDown: linkPortal, portal: &portalView{page: portalNotice, episode: 1, mac: mac}},
		"portal-starting":          {now: at, phase: "idle", linkDown: linkPortal, portal: &portalView{page: portalStarting, episode: 1, capable: true}},
		"portal-hotspot":           {now: at, phase: "idle", linkDown: linkPortal, portal: running},
		"portal-online":            {now: at, phase: "idle", portal: &portalView{page: portalOnline, episode: 1, capable: true}},
		"portal-failed":            {now: at, phase: "idle", linkDown: linkPortal, portal: &portalView{page: portalFailed, episode: 1, mac: mac}},
	}
	dir := os.Getenv("SHOW_PREVIEW")
	for _, panel := range []struct {
		name       string
		wide, high int
	}{
		{"-show5", showWide, showHigh},
		{"-show8", show8Wide, show8High},
		{"-skylight", skylightWide, skylightHigh},
	} {
		for name, s := range scenes {
			img := image.NewRGBA(image.Rect(0, 0, panel.wide, panel.high))
			r := newRenderer(img)
			r.draw(s)
			if name == "clock-portal-pill" && r.portalPillAt().Empty() {
				t.Errorf("%s%s: the pill's place was not kept for its tap", name, panel.name)
			}
			if dir == "" {
				continue
			}
			f, err := os.Create(filepath.Join(dir, name+panel.name+".png"))
			if err != nil {
				t.Fatal(err)
			}
			if err := png.Encode(f, img); err != nil {
				t.Fatal(err)
			}
			if err := f.Close(); err != nil {
				t.Fatal(err)
			}
		}
	}
}

// The notice is up for a finding until it is put away, and comes back for the next one; a hotspot's
// pages are up whatever was put away.
func TestPortalNoticeOncePerFinding(t *testing.T) {
	st := portal.State{Detected: true, Episode: 3, Capable: true}
	saved := portalState
	portalState = func() portal.State { return st }
	t.Cleanup(func() { portalState = saved })
	d := &Display{}
	now := time.Now()
	if v := d.portalViewAt(now); v == nil || v.page != portalNotice {
		t.Fatalf("a finding: %+v", v)
	}
	d.portalPut = 3
	if v := d.portalViewAt(now); v != nil {
		t.Errorf("put away, still %+v", v)
	}
	st.Hotspot = portal.Hotspot{Phase: portal.Running, Name: "TECHO5-AB12", Until: now.Add(time.Minute)}
	if v := d.portalViewAt(now); v == nil || v.page != portalRunning || v.left != time.Minute {
		t.Errorf("a hotspot: %+v", v)
	}
	st.Hotspot = portal.Hotspot{}
	st.Episode = 4
	if v := d.portalViewAt(now); v == nil || v.page != portalNotice {
		t.Errorf("the next finding: %+v", v)
	}
	st.Detected = false
	if v := d.portalViewAt(now); v != nil {
		t.Errorf("no finding: %+v", v)
	}
}

// The longest languages' words fit the pages: German and Turkish, and Japanese, which has no spaces to
// wrap at.
func TestPortalPagesInOtherLanguages(t *testing.T) {
	previewFont(t)
	config.Use(filepath.Join(t.TempDir(), "state.json"))
	t.Cleanup(func() { _ = config.Set().Screen().Language("") })
	at := time.Date(2026, 9, 16, 14, 7, 0, 0, time.Local)
	scenes := map[string]scene{
		"portal-notice": {now: at, phase: "idle", portal: &portalView{page: portalNotice, episode: 1, capable: true, mac: "02:00:00:00:ab:12"}},
		"portal-hotspot": {now: at, phase: "idle", portal: &portalView{page: portalRunning, episode: 1, capable: true, name: "TECHO5-AB12",
			password: "k7mq3vtx9cwe", code: "WIFI:T:WPA;S:TECHO5-AB12;P:k7mq3vtx9cwe;;", left: 9 * time.Minute, phones: 2}},
	}
	dir := os.Getenv("SHOW_PREVIEW")
	for _, lang := range []string{"de", "tr", "ja"} {
		if err := config.Set().Screen().Language(lang); err != nil {
			t.Fatal(err)
		}
		for name, s := range scenes {
			img := image.NewRGBA(image.Rect(0, 0, showWide, showHigh))
			newRenderer(img).draw(s)
			if dir == "" {
				continue
			}
			f, err := os.Create(filepath.Join(dir, name+"-"+lang+"-show5.png"))
			if err != nil {
				t.Fatal(err)
			}
			if err := png.Encode(f, img); err != nil {
				t.Fatal(err)
			}
			_ = f.Close()
		}
	}
}

// A tap on the pill that says the network wants a sign-in brings the notice back; a tap anywhere while
// no such pill is drawn is left to the page.
func TestPortalPillBringsTheNoticeBack(t *testing.T) {
	img := image.NewRGBA(image.Rect(0, 0, showWide, showHigh))
	d := &Display{r: newRenderer(img), portalPut: 3}
	tap := func(x, y int) bool { return d.portalPillGesture(touch.Gesture{Kind: touch.Tap, X: x, Y: y}) }
	if tap(5, 5) || d.portalPut != 3 {
		t.Fatal("a tap in the corner, with no pill, was taken for one")
	}
	d.r.setPortalPill(image.Rect(300, 4, 660, 32))
	if !tap(480, 18) || d.portalPut != 0 {
		t.Error("a tap on the pill did not bring the notice back")
	}
	if tap(480, 200) {
		t.Error("a tap under the pill was taken for one")
	}
}
