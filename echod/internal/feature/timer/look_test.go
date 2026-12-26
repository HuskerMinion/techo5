package timer

import (
	"slices"
	"testing"
	"time"

	esphome "github.com/ygelfand/go-esphome-device"

	"github.com/HuskerMinion/techo5/echod/internal/component"
	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/hardware/led"
)

var defaultCountdown = lightOf(config.DefaultTimerCountdown).Color

// The mirrored countdown goes out at the back first and ends at the front, which can be between two
// segments.
func TestTheMirroredCountdownEndsAtTheFront(t *testing.T) {
	half := dim(defaultCountdown, 0.5)
	for _, testCase := range []struct {
		front   float64
		minutes int
		lit     []int
		dimmed  []int
	}{
		{front: 5, minutes: 12, lit: []int{0, 1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11}},
		{front: 5, minutes: 11, lit: []int{0, 1, 2, 3, 4, 5, 6, 7, 8, 9, 10}},
		{front: 5, minutes: 4, lit: []int{4, 5, 6}, dimmed: []int{3, 7}},
		{front: 5, minutes: 1, lit: []int{5}},
		{front: 5, minutes: 0},
		{front: 6.5, minutes: 10, lit: []int{2, 3, 4, 5, 6, 7, 8, 9, 10, 11}},
		{front: 6.5, minutes: 3, lit: []int{6, 7}, dimmed: []int{5, 8}},
		{front: 6.5, minutes: 2, lit: []int{6, 7}},
	} {
		got := mirroredFrame(time.Duration(testCase.minutes)*time.Minute, 12*time.Minute, defaultCountdown, testCase.front)
		for segment, color := range got {
			want := led.Color{}
			switch {
			case slices.Contains(testCase.lit, segment):
				want = defaultCountdown
			case slices.Contains(testCase.dimmed, segment):
				want = half
			}
			if color != want {
				t.Errorf("front %v, %d minutes left: segment %d is %v, want %v", testCase.front, testCase.minutes, segment, color, want)
			}
		}
	}
}

// A running countdown changes at once with the color and the style.
func TestTheCountdownTakesTheColorAndStyleSet(t *testing.T) {
	timers := build()
	id := timers.Start("Pasta", time.Hour)
	t.Cleanup(func() { timers.Cancel(id) })
	shown := func() []led.Color {
		timers.mu.Lock()
		defer timers.mu.Unlock()
		return timers.shown
	}

	blue := led.Color{B: 0xFF}
	timers.look.countdown.restore(config.Shade{Brightness: 1, Blue: 1})
	if got := shown(); got[0] != blue {
		t.Errorf("the countdown shows %v, want %v", got[0], blue)
	}

	timers.mu.Lock()
	timers.held[id].left = 30 * time.Minute
	timers.mu.Unlock()
	timers.look.setStyle(styleMirrored)
	front := led.Front
	if got := shown(); got[int(front)+2] != blue {
		t.Errorf("halfway, the mirrored countdown shows %v", got)
	}
}

// Turning the light off, or setting it to black, leaves the color as it was and the light on.
func TestAColorCannotBeTurnedOff(t *testing.T) {
	saves := 0
	pick := newColorPick("test_color", "Test color", "", config.DefaultTimerCountdown,
		func(config.Shade) { t.Error("a color was applied") },
		func(config.Shade) error { saves++; return nil })

	off := pick.light.Get()
	off.On = false
	black := pick.light.Get()
	black.Red, black.Green, black.Blue = 0, 0, 0
	for _, command := range []esphome.LightState{off, black} {
		pick.light.OnCommand(command)
		if !pick.light.Get().On || pick.color() != defaultCountdown {
			t.Errorf("after %+v the light is %+v", command, pick.light.Get())
		}
	}
	if saves != 0 {
		t.Errorf("saved %d times, want never", saves)
	}
}

func TestAChosenColorIsAppliedAndSaved(t *testing.T) {
	var applied, saved config.Shade
	pick := newColorPick("test_color", "Test color", "", config.DefaultTimerCountdown,
		func(shade config.Shade) { applied = shade }, func(shade config.Shade) error { saved = shade; return nil })

	pick.light.OnCommand(esphome.LightState{On: true, Brightness: 0.5, Blue: 1})
	want := config.Shade{Brightness: 0.5, Blue: 1}
	if applied != want || saved != want {
		t.Errorf("applied %+v and saved %+v, want %+v", applied, saved, want)
	}
	if got := pick.color(); got != (led.Color{B: 128}) {
		t.Errorf("the color is %v, want half blue", got)
	}
}

// The ring releases a preview when its time is up, and the next color still shows.
func TestEveryChosenColorIsPreviewed(t *testing.T) {
	for _, shade := range []config.Shade{{Brightness: 1, Blue: 1}, {Brightness: 1, Green: 1, Effect: component.EffectNone}} {
		claim := preview(shade)
		if got := claim.Showing().Frame; !slices.Equal(got, led.Solid(lightOf(shade).Color)) {
			t.Errorf("the ring previews %v, want all in %v", got, lightOf(shade).Color)
		}
		claim.Release()
	}
	earlier := preview(config.Shade{Brightness: 1, Red: 1})
	claim := preview(config.Shade{Brightness: 1, Blue: 1, Effect: led.EffectComet})
	if got := earlier.Showing(); len(got.Frame) != 0 {
		t.Errorf("the earlier preview still shows %v under the new one", got.Frame)
	}
	if got := claim.Showing(); got.Effect != led.EffectComet || got.Base != (led.Color{B: 0xFF}) {
		t.Errorf("the ring previews %q in %v, want a blue comet", got.Effect, got.Base)
	}
	claim.Release()
}

// Without a saved effect, or with one that this build does not have, the ringing light pulses.
func TestTheRingingLightKeepsAnEffectItHas(t *testing.T) {
	timers := build()
	for saved, want := range map[string]string{
		"": led.EffectPulse, "gone": led.EffectPulse, led.EffectComet: led.EffectComet, component.EffectNone: component.EffectNone,
	} {
		timers.look.ringing.restore(config.Shade{Brightness: 1, Blue: 1, Effect: saved})
		if got := timers.look.ringing.light.Get().Effect; got != want {
			t.Errorf("saved %q: the effect is %q, want %q", saved, got, want)
		}
	}
	t.Cleanup(func() { timers.look.ringing.restore(config.DefaultRinging) })
}

func TestASettingsFileWithoutColorsTakesTheDefaults(t *testing.T) {
	timers := build()
	timers.look.restore(config.Ring{})
	if got := timers.look.countdown.color(); got != defaultCountdown {
		t.Errorf("the countdown is %v, want %v", got, defaultCountdown)
	}
}

func TestAColorIsAppliedAgainForAdaptiveBrightness(t *testing.T) {
	var applied led.Color
	pick := newColorPick("test_color", "Test color", "", config.DefaultRinging,
		func(shade config.Shade) { applied = lightOf(shade).Color }, func(config.Shade) error { return nil })
	pick.restore(config.Shade{Brightness: 0.5, Blue: 1})
	t.Cleanup(func() { _ = led.Get().SetAdaptive(false, 1) })

	for _, change := range []struct {
		adaptive bool
		want     led.Color
	}{{true, led.Color{B: 255}}, {false, led.Color{B: 128}}} {
		if err := led.Get().SetAdaptive(change.adaptive, 1); err != nil {
			t.Fatal(err)
		}
		pick.reapply()
		if applied != change.want {
			t.Errorf("adaptive %v: %v, want %v", change.adaptive, applied, change.want)
		}
	}
}
