//go:build dot

package light

import (
	"math"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/hardware/led"
)

func TestAdaptiveLevelIsALineFromDarkToFull(t *testing.T) {
	for lux, want := range map[float64]float64{0: 0, 20: 0.2, 100: 1, 5000: 1} {
		adaptive := buildAdaptive(build(), led.NewDriver(led.New()), func() (float64, bool) { return lux, true })
		adaptive.set(true)
		if got := adaptive.applied; !got.On || math.Abs(got.Level-want) > 1e-9 {
			t.Errorf("%v lx: %+v, want level %v", lux, got, want)
		}
	}
}

func TestAdaptiveFadesToANewReadingAndKeepsTheLastOneWithoutASensor(t *testing.T) {
	lux, working := 10.0, true
	adaptive := buildAdaptive(build(), led.NewDriver(led.New()), func() (float64, bool) { return lux, working })
	adaptive.set(true)
	if adaptive.smoothed != 10 {
		t.Fatalf("starts at %v lx, want the first reading", adaptive.smoothed)
	}

	lux = 90
	adaptive.sample()
	adaptive.fade(adaptiveSmoothing)
	if want := 10 + 80*(1-math.Exp(-1)); math.Abs(adaptive.smoothed-want) > 1e-9 {
		t.Errorf("after one time constant: %v lx, want %v", adaptive.smoothed, want)
	}

	working = false
	adaptive.sample()
	adaptive.fade(time.Minute)
	if math.Abs(adaptive.smoothed-90) > 0.01 {
		t.Errorf("without a reading: %v lx, want the last one, 90", adaptive.smoothed)
	}
}

func TestAdaptiveDimsAtOnceFromAVeryBrightRoom(t *testing.T) {
	lux := 1000.0
	adaptive := buildAdaptive(build(), led.NewDriver(led.New()), func() (float64, bool) { return lux, true })
	adaptive.set(true)

	lux = 0
	adaptive.sample()
	adaptive.fade(adaptiveSmoothing)
	if got, want := adaptive.smoothed/adaptiveFullLux, math.Exp(-1); math.Abs(got-want) > 1e-9 {
		t.Errorf("after one time constant in the dark: level %v, want %v", got, want)
	}
}

func TestAdaptiveIgnoresTheBrightnessOfTheLight(t *testing.T) {
	light := build()
	var saved config.Config
	saved.Ring.Light = config.Light{Brightness: 0.5, Blue: 1}
	light.Restore(saved)

	if err := led.Get().SetAdaptive(true, 1); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = led.Get().SetAdaptive(false, 1) })
	if got, want := light.Base(), (led.Color{B: 255}); got != want {
		t.Errorf("adaptive: %v, want %v", got, want)
	}
	_ = led.Get().SetAdaptive(false, 1)
	if got, want := light.Base(), (led.Color{B: 128}); got != want {
		t.Errorf("not adaptive: %v, want %v", got, want)
	}
}

func TestAdaptiveSwitchNeedsASensor(t *testing.T) {
	if got := buildAdaptive(build(), led.Get(), nil).Entities(); got != nil {
		t.Errorf("without a sensor: %v", got)
	}
	if got := buildAdaptive(build(), led.Get(), func() (float64, bool) { return 0, true }).Entities(); len(got) != 1 {
		t.Errorf("with a sensor: %d entities, want 1", len(got))
	}
}
