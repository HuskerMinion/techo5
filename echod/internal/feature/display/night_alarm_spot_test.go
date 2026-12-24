//go:build spot

package display

import (
	"image"
	"image/png"
	"math"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/feature/alarm"
	"github.com/HuskerMinion/techo5/echod/internal/feature/home"
)

// spotAlarmFrames are the clocks that say the next alarm: each night style and the Classic day face, on a
// 12-hour and a 24-hour clock, with an alarm today, a snoozed one, and one far off, whose words are longest.
func spotAlarmFrames(draw func(name string, h24 bool, s roundScene)) {
	at := time.Date(2026, 12, 14, 22, 47, 0, 0, time.Local) // a Monday
	nexts := map[string]*alarm.Upcoming{
		"today":   {At: time.Date(2026, 12, 15, 7, 30, 0, 0, time.Local)},
		"snoozed": {At: time.Date(2026, 12, 14, 22, 56, 0, 0, time.Local), Snoozed: true},
		"far":     {At: time.Date(2027, 2, 24, 10, 30, 0, 0, time.Local)},
	}
	for when, next := range nexts {
		for _, h24 := range []bool{false, true} {
			name := when + "-12h"
			if h24 {
				name = when + "-24h"
			}
			for style, label := range map[string]string{nightStylePlain: "red", nightStyleLED: "led", nightStyleFlip: "flip"} {
				draw("night-"+label+"-"+name, h24, roundScene{now: at, phase: "idle", redClock: true, redStyle: style, redBrightness: 100, nextAlarm: next})
			}
			draw("day-"+name, h24, roundScene{now: at, phase: "idle", nextAlarm: next, weather: home.Weather{Temp: "41°", Condition: "rainy"}})
		}
	}
}

// The next alarm is on every night style and on the Classic day face, inside the ring and clear of what is
// above it; with no alarm nothing is there. With SPOT_PREVIEW set, each is written there to look at.
func TestSpotClockSaysTheNextAlarm(t *testing.T) {
	was := clock24.Load()
	t.Cleanup(func() { clock24.Store(was) })
	dir := os.Getenv("SPOT_PREVIEW")
	spotAlarmFrames(func(name string, h24 bool, s roundScene) {
		clock24.Store(h24)
		with, without := image.NewRGBA(image.Rect(0, 0, side, side)), image.NewRGBA(image.Rect(0, 0, side, side))
		newRoundRenderer(with).draw(s)
		s.nextAlarm = nil
		newRoundRenderer(without).draw(s)
		n := 0
		for y := range side {
			for x := range side {
				if with.RGBAAt(x, y) == without.RGBAAt(x, y) {
					continue
				}
				n++
				if d := math.Hypot(float64(x-center), float64(y-center)); d > rimIn {
					t.Fatalf("%s: drawn at %d,%d, on the ring", name, x, y)
				}
				if c := without.RGBAAt(x, y); int(c.R)+int(c.G)+int(c.B) > 90 {
					t.Fatalf("%s: drawn over the clock at %d,%d (%v)", name, x, y, c)
				}
			}
		}
		if n < 200 {
			t.Errorf("%s: %d pixels of an alarm", name, n)
		}
		if dir != "" {
			f, err := os.Create(filepath.Join(dir, "alarm-"+name+".png"))
			if err != nil {
				t.Fatal(err)
			}
			png.Encode(f, with)
			f.Close()
		}
	})
}

// With the setting off nothing is said, and a reminder never is: it is spoken, not rung.
func TestSpotNextAlarmSetting(t *testing.T) {
	useConfig(t, filepath.Join(t.TempDir(), "state.json"))
	v := alarm.View{NextAlarm: &alarm.Upcoming{Key: "a1"}, Next: &alarm.Upcoming{Key: "a reminder"}}
	if got := nextAlarm(v); got != v.NextAlarm {
		t.Errorf("says %v, want the next alarm that rings", got)
	}
	if err := config.Set().Screen().NoNightAlarm(true); err != nil {
		t.Fatal(err)
	}
	if got := nextAlarm(v); got != nil {
		t.Errorf("with the setting off it says %v", got)
	}
}

// On the Classic face a missed call and a photo source's trouble keep their places: the alarm is left out
// where they would go off the foot of the circle.
func TestSpotNextAlarmGivesWay(t *testing.T) {
	at := time.Date(2026, 12, 14, 22, 47, 0, 0, time.Local)
	drawn := func(s roundScene) bool {
		a, b := image.NewRGBA(image.Rect(0, 0, side, side)), image.NewRGBA(image.Rect(0, 0, side, side))
		newRoundRenderer(a).draw(s)
		s.nextAlarm = nil
		newRoundRenderer(b).draw(s)
		return !slices.Equal(a.Pix, b.Pix)
	}
	s := roundScene{now: at, phase: "idle", weather: home.Weather{Temp: "41°", Condition: "rainy"}, nextAlarm: &alarm.Upcoming{At: at.Add(8 * time.Hour)}}
	if s.missed = "Missed call"; !drawn(s) {
		t.Error("no alarm beside a missed call, with room for both")
	}
	if s.slideshowTrouble = "No photos"; drawn(s) {
		t.Error("an alarm that pushes the last line off the circle")
	}
}
