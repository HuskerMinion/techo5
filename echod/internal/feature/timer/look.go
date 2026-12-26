package timer

import (
	"log/slog"
	"math"
	"slices"
	"sync/atomic"
	"time"

	esphome "github.com/ygelfand/go-esphome-device"

	"github.com/HuskerMinion/techo5/echod/internal/component"
	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/feature/light"
	"github.com/HuskerMinion/techo5/echod/internal/feature/ring"
	"github.com/HuskerMinion/techo5/echod/internal/hardware/led"
)

// previewFor is how long the ring shows a color just chosen.
const previewFor = 2 * time.Second

// style is how the countdown shrinks: around the ring, or mirrored, on both sides to the front.
type style bool

const (
	styleCircular style = false
	styleMirrored style = true
)

func (s style) Label() string {
	if s == styleMirrored {
		return "Mirrored"
	}
	return "Circular"
}

// look is how the ring shows a running timer and anything that rings, as Home Assistant sets it.
type look struct {
	countdown, ringing *colorPick

	style    *esphome.Select
	mirrored atomic.Bool

	// changed draws the running countdown again.
	changed func()
}

func newLook(changed func()) *look {
	l := &look{changed: changed}

	l.countdown = newColorPick("timer_countdown_color", "Timer countdown color", "mdi:timer-sand",
		config.DefaultTimerCountdown, func(config.Shade) { changed() }, config.Set().Ring().TimerCountdown)
	l.ringing = newColorPick("ringing_color", "Ringing color", "mdi:bell-ring-outline",
		config.DefaultRinging, ringIn, config.Set().Ring().Ringing)
	l.ringing.light.Effects = append([]string{component.EffectNone}, led.EffectNames()...)
	// Both colors depend on adaptive brightness, which the ring light announces as a change of its color.
	light.Get().OnColor(func() {
		l.countdown.reapply()
		l.ringing.reapply()
	})

	l.style = &esphome.Select{
		Base: esphome.Base{
			ObjectID: "timer_countdown_style",
			DeviceID: component.DeviceRing,
			Name:     "Timer countdown style",
			Icon:     "mdi:circle-slice-5",
			Category: esphome.CategoryConfig,
		},
	}
	component.Bind(l.style, []style{styleCircular, styleMirrored}, l.setStyle,
		func(chosen style) error { return config.Set().Ring().TimerMirrored(bool(chosen)) })
	return l
}

func (l *look) entities() []esphome.Entity {
	if !led.HasRing {
		return nil
	}
	out := []esphome.Entity{l.countdown.light, l.ringing.light}
	if led.HasFront() {
		out = append(out, l.style)
	}
	return out
}

func (l *look) restore(saved config.Ring) {
	l.countdown.restore(saved.TimerCountdown)
	l.ringing.restore(saved.Ringing)
	component.Restore(l.style, style(saved.TimerMirrored && led.HasFront()), l.setStyle)
}

func (l *look) setStyle(chosen style) style {
	l.mirrored.Store(bool(chosen))
	l.changed()
	return chosen
}

func (l *look) frame(left, total time.Duration, color led.Color) []led.Color {
	if l.mirrored.Load() {
		return mirroredFrame(left, total, color, led.Front)
	}
	return frame(left, total, color)
}

// mirroredFrame is frame with the end at the front: the light goes out at the back first, and then on both
// sides at the same time.
func mirroredFrame(left, total time.Duration, color led.Color, front float64) []led.Color {
	lit := led.Segments * left.Seconds() / math.Max(total.Seconds(), 1)

	out := make([]led.Color, led.Segments)
	for segment := range out {
		around := math.Mod(float64(segment)-front+led.Segments, led.Segments)
		distance := min(around, led.Segments-around)
		// Each distance is a pair of segments, except exactly at the front and the back, where it is one.
		from, to := max(2*distance-1, 0), min(2*distance+1, led.Segments)
		if part := min((lit-from)/(to-from), 1); part > 0 {
			out[segment] = dim(color, part)
		}
	}
	return out
}

// colorPick is a color set in Home Assistant. It is a light because that is ESPHome's only entity with a
// color picker, so it is always on: a command to turn it off changes nothing.
type colorPick struct {
	light    *esphome.Light
	fallback config.Shade
	apply    func(config.Shade)
}

func newColorPick(id, name, icon string, fallback config.Shade, apply func(config.Shade), save func(config.Shade) error) *colorPick {
	pick := &colorPick{
		light: &esphome.Light{
			Base: esphome.Base{
				ObjectID: id,
				DeviceID: component.DeviceRing,
				Name:     name,
				Icon:     icon,
				Category: esphome.CategoryConfig,
			},
			SupportedColorModes: []esphome.ColorMode{esphome.ColorModeRGB},
		},
		fallback: fallback,
		apply:    apply,
	}
	pick.set(fallback)
	pick.light.OnCommand = func(state esphome.LightState) {
		chosen := shadeOf(state)
		if !state.On || light.ColorOf(state) == (led.Color{}) || !pick.offers(chosen.Effect) {
			pick.light.Set(pick.light.Get())
			return
		}
		pick.set(chosen)
		pick.apply(chosen)
		preview(chosen)
		if err := save(chosen); err != nil {
			slog.Error("saving a setting failed", "setting", id, "err", err)
		}
		slog.Info("setting changed", "setting", id, "using", pick.color(), "effect", chosen.Effect)
	}
	return pick
}

// offers is whether effect can be chosen here. A light without effects offers only the empty one.
func (p *colorPick) offers(effect string) bool {
	return effect == "" && len(p.light.Effects) == 0 || slices.Contains(p.light.Effects, effect)
}

func lightOf(shade config.Shade) ring.Light {
	on := ring.Light{Color: light.ColorOf(stateOf(shade)), Effect: shade.Effect}
	if on.Effect == component.EffectNone {
		on.Effect = ""
	}
	return on
}

func ringIn(shade config.Shade) { ring.SetLight(lightOf(shade)) }

// previewing is the preview on the ring, or the last one that was.
var previewing atomic.Pointer[led.Claim]

// preview shows a shade for previewFor, in place of an earlier preview. Each takes a new claim, because a
// claim is released for good when its time is up.
func preview(shade config.Shade) *led.Claim {
	claim := led.Get().Claim(led.PriorityNotice)
	claim.ShowFor(lightOf(shade).Content(), previewFor)
	if earlier := previewing.Swap(claim); earlier != nil {
		earlier.Release()
	}
	return claim
}

func stateOf(shade config.Shade) esphome.LightState {
	return esphome.LightState{
		On:         true,
		ColorMode:  esphome.ColorModeRGB,
		Brightness: shade.Brightness,
		Red:        shade.Red,
		Green:      shade.Green,
		Blue:       shade.Blue,
		Effect:     shade.Effect,
	}
}

func shadeOf(state esphome.LightState) config.Shade {
	return config.Shade{Brightness: state.Brightness, Red: state.Red, Green: state.Green, Blue: state.Blue, Effect: state.Effect}
}

func (p *colorPick) set(shade config.Shade) { p.light.Set(stateOf(shade)) }

func (p *colorPick) reapply() { p.apply(shadeOf(p.light.Get())) }

func (p *colorPick) restore(saved config.Shade) {
	if light.ColorOf(stateOf(saved)) == (led.Color{}) {
		saved = p.fallback
	}
	if !p.offers(saved.Effect) {
		saved.Effect = p.fallback.Effect
	}
	p.set(saved)
	p.apply(saved)
	slog.Info("restored", "what", p.light.ObjectID, "using", p.color(), "effect", saved.Effect)
}

func (p *colorPick) color() led.Color { return light.ColorOf(p.light.Get()) }
