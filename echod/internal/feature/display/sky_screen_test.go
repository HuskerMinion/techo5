//go:build !dot && !spot

package display

import (
	"image"
	"math"
	"path/filepath"
	"slices"
	"testing"
	"time"

	esphome "github.com/ygelfand/go-esphome-device"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/feature/skyview"
)

// skyWorld is a place's world pixel at a zoom, in Web Mercator as skyview places the map.
func skyWorld(lat, lon float64, zoom int) (float64, float64) {
	n := 256 * math.Pow(2, float64(zoom))
	phi := lat * math.Pi / 180
	return (lon + 180) / 360 * n, (1 - math.Log(math.Tan(phi)+1/math.Cos(phi))/math.Pi) / 2 * n
}

// withSky runs a test with the Sky switch at on, and puts it back.
func withSky(t *testing.T, on bool) {
	was := skyOn.Swap(on)
	t.Cleanup(func() { skyOn.Store(was) })
}

// The Sky screen draws on every panel, with somewhere to tap for each aircraft and button, and a card
// for the aircraft picked.
func TestSkyDraws(t *testing.T) {
	useConfig(t, filepath.Join(t.TempDir(), "state.json"))
	withSky(t, true)
	at := time.Date(2026, 10, 31, 9, 41, 0, 0, time.Local)
	planes := []skyview.Aircraft{
		{ID: "a", Callsign: "TST1234", AltFt: 9000, SpeedKt: 260, Track: 45, Lat: 51.58, Lon: -0.08, At: at},
		{ID: "b", Callsign: "TST8QF", AltFt: 34000, SpeedKt: 450, Track: 200, Lat: 51.38, Lon: -0.38, At: at,
			Trail: [][2]float64{{51.48, -0.28}, {51.43, -0.33}}},
		{ID: "c", Callsign: "N712PH", Ground: true, Lat: 51.55, Lon: -0.11, At: at},
	}
	for _, size := range []image.Point{{showWide, showHigh}, {1280, 800}, {skylightWide, skylightHigh}} {
		v := skyview.View{Zoom: 9, W: size.X, H: size.Y, HomeOK: true, HomeLat: 51.5, HomeLon: -0.12, Aircraft: planes, Source: "adsb.lol"}
		x, y := skyWorld(51.5, -0.12, 9)
		v.X0, v.Y0 = x-float64(size.X)/2, y-float64(size.Y)/2
		r := newRenderer(image.NewRGBA(image.Rect(0, 0, size.X, size.Y)))
		for name, want := range map[string]map[string]int{
			"map":     {"plane": 3, "zoomin": 1, "zoomout": 1, "home": 1, "card": 1, "tab": 1, "close": 1},
			"no home": {"plane": 0, "zoomin": 0, "tab": 1, "close": 1},
		} {
			f := skyFrame{view: v, selected: "a"}
			if name == "no home" {
				f.view = skyview.View{Waiting: "Waiting for home's place"}
			}
			r.draw(scene{now: at, phase: "idle", custom: customView{name: skyID, data: f}})
			customHits.Lock()
			kinds := map[string]int{}
			for _, z := range customHits.zones {
				kinds[z.kind]++
			}
			customHits.Unlock()
			for k, n := range want {
				if kinds[k] != n {
					t.Errorf("%v, %s: %d of %q, want %d (%v)", size, name, kinds[k], k, n, kinds)
				}
			}
		}
	}
}

// Off, as it is unless turned on, there is no Sky screen: not offered, not among Idle screen's choices,
// and nothing drawn even when it is the idle screen kept in the config. On, it is all three.
func TestSkyIsOffUnlessTurnedOn(t *testing.T) {
	useConfig(t, filepath.Join(t.TempDir(), "state.json"))
	if config.Get().Screen.Sky {
		t.Fatal("on in a new config")
	}
	withSky(t, false)
	if err := config.Set().Screen().IdleScreen(skyID); err != nil {
		t.Fatal(err)
	}
	d := &Display{poke: make(chan struct{}, 1)}
	d.skySw = &esphome.Switch{}
	shown := func() string {
		s := scene{now: time.Now(), phase: "idle"}
		d.customScene(&s, s.now)
		return s.custom.name
	}
	if got := idleScreenOptions(); !slices.Equal(got, []string{"Clock"}) || idleScreenIndex() != 0 || shown() != "" {
		t.Fatalf("off: options %v, %q shown", got, shown())
	}
	d.setSky(true)
	if got := idleScreenOptions(); !config.Get().Screen.Sky || !slices.Equal(got, []string{"Clock", "Sky"}) || shown() != skyID {
		t.Fatalf("on: options %v, %q shown", got, shown())
	}
	d.setSky(false)
	if config.Get().Screen.Sky || shown() != "" || d.customs.shown != "" || d.customs.follow {
		t.Fatalf("off again: %q shown, %+v", shown(), d.customs)
	}
}
