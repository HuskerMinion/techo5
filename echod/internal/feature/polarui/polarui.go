// Package polarui is Polar's side of the screen. It draws nothing itself: it tells the polar-screen
// program (polar-screen/ in the repository) what to show, carries out what is tapped there, and looks
// after the backlight.
package polarui

import (
	"context"
	"log/slog"
	"math"
	"sync"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/component"
	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/feature/addonhost"
	"github.com/HuskerMinion/techo5/echod/internal/feature/alarm"
	"github.com/HuskerMinion/techo5/echod/internal/feature/announce"
	"github.com/HuskerMinion/techo5/echod/internal/feature/assistant"
	"github.com/HuskerMinion/techo5/echod/internal/feature/doorbell"
	"github.com/HuskerMinion/techo5/echod/internal/feature/firmware"
	"github.com/HuskerMinion/techo5/echod/internal/feature/home"
	"github.com/HuskerMinion/techo5/echod/internal/feature/mute"
	"github.com/HuskerMinion/techo5/echod/internal/feature/setup"
	"github.com/HuskerMinion/techo5/echod/internal/feature/timer"
	"github.com/HuskerMinion/techo5/echod/internal/feature/video"
	"github.com/HuskerMinion/techo5/echod/internal/feature/voice"
	"github.com/HuskerMinion/techo5/echod/internal/hardware/ambient"
	"github.com/HuskerMinion/techo5/echod/internal/hardware/screen"
	"github.com/HuskerMinion/techo5/echod/internal/lib/safe"
	"github.com/HuskerMinion/techo5/echod/internal/service"
	"github.com/HuskerMinion/techo5/echod/pkg/addonapi"
	esphome "github.com/ygelfand/go-esphome-device"
)

const (
	// The picture's size, landscape, as the other program lays it out. Video is decoded at half of
	// it: the unit's software renderer scales it up.
	videoWidth, videoHeight = 640, 400
	panelWidth, panelHeight = 1280, 800

	// The least backlight a lit screen is given, and the room light that takes auto brightness from
	// its dimmest to its fullest.
	backlightFloor = 4
	darkLux        = 2.0
	brightLux      = 400.0
	dimmestShare   = 0.12
	autoSmooth     = 0.25

	// How often the state is looked at when nothing says it changed.
	tick = 200 * time.Millisecond

	// bootFor is how long the splash is up while the daemon settles.
	bootFor = 8 * time.Second
)

// UI is the screen.
type UI struct {
	light *esphome.Light
	auto  *esphome.Switch
	poke  chan struct{}
	link  link

	mu      sync.Mutex
	on      bool
	ceiling int // the brightness asked for, 1 to 100
	autoOn  bool
	level   float64 // the backlight as it is
	started time.Time
	touched time.Time // when a finger was last on the screen

	voice   voice.State
	voiceAt time.Time

	opened   opened // what somebody asked to see: a list, the weather, the Wi-Fi page
	settings settingsState
	wifi     wifiState
	entry    entryState
	update   updateState
	checked  updateCheck // the check asked for in the settings
	preview  time.Time   // an alarm's page shown for a look until then

	actions map[string]func(text string) // what the view on screen can do, the Run goroutine's
	frames  frames
	held    heldPosition
	// hadMusic is whether there was music at the last look.
	hadMusic bool
}

var (
	once   sync.Once
	shared *UI
)

// Get is the screen.
func Get() *UI {
	once.Do(func() { shared = build() })
	return shared
}

func init() {
	component.Register(component.Device, Get(), component.Order(60),
		component.Supervise(service.Restart(time.Second, 30*time.Second)))
}

func build() *UI {
	u := &UI{
		light: &esphome.Light{
			Base:                esphome.Base{ObjectID: "screen", Name: "Screen", Icon: "mdi:monitor"},
			SupportedColorModes: []esphome.ColorMode{esphome.ColorModeBrightness},
		},
		auto: &esphome.Switch{
			Base: esphome.Base{
				ObjectID: "screen_auto_brightness",
				Name:     "Screen auto-brightness",
				Icon:     "mdi:brightness-auto",
				Category: esphome.CategoryConfig,
			},
		},
		poke:    make(chan struct{}, 1),
		on:      true,
		ceiling: config.DefaultScreenBrightness,
		voice:   voice.State{Phase: "idle"},
	}
	u.light.OnCommand = u.command
	u.auto.OnCommand = func(on bool) { u.setAuto(on, true) }

	assistant.SetScreen(u.showPage)
	voice.Changed.Listen(u.voiceChanged)
	timer.Get().Changed.Listen(func(struct{}) { u.wake() })
	alarm.Get().Changed.Listen(func(struct{}) { u.wake() })
	home.Get().Changed.Listen(func(struct{}) { u.wake() })
	mute.Get().Changed.Listen(func(bool) { u.wake() })
	announce.Get().Changed.Listen(func(struct{}) { u.wake() })
	doorbell.Get().Changed.Listen(func(struct{}) { u.wake() })
	video.Listen(u.wake)
	ambient.Get().Lux.Listen(u.lux)
	addonhost.SetScreenState(u.addonScreen)
	setup.SetEchoScreen(setup.EchoScreen{
		Brightness: func() (int, bool) {
			u.mu.Lock()
			defer u.mu.Unlock()
			return u.ceiling, u.autoOn
		},
		Set: func(percent int, auto bool) {
			u.setAuto(auto, true)
			u.apply(true, percent, true)
		},
	})
	return u
}

// addonScreen is the screen as add-ons granted device.state are told of it. Polar has no idle dimming
// and no night clock, so the screen is on or off and it is never night.
func (u *UI) addonScreen() (state string, night bool) {
	u.mu.Lock()
	defer u.mu.Unlock()
	if !u.on {
		return addonapi.ScreenOff, false
	}
	return addonapi.ScreenOn, false
}

// Name is the component's.
func (u *UI) Name() string { return "screen" }

// Entities are what Home Assistant sees of the screen.
func (u *UI) Entities() []esphome.Entity { return []esphome.Entity{u.light, u.auto} }

// Restore puts the saved brightness back. The screen always starts lit: it is put out for the moment,
// and one saved as out would start dark, looking like a device that did not come up.
func (u *UI) Restore(c config.Config) {
	u.setAuto(c.Screen.Auto, false)
	u.apply(true, c.Screen.Brightness, false)
}

// Start opens the socket the screen program connects to, and starts that program.
func (u *UI) Start(context.Context) error {
	video.Get().UseScreen(video.Screen{W: videoWidth, H: videoHeight, PixFmt: "rgba"}, videoWidth, videoHeight)
	home.SetPanelSize(panelWidth, panelHeight) // covers and camera pictures are sized for it
	firmware.Get().SetProgressListener(u.updateChanged)
	u.mu.Lock()
	u.started = time.Now()
	u.mu.Unlock()
	return u.listen()
}

// Close stops listening.
func (u *UI) Close() error {
	u.link.close()
	return nil
}

// Run keeps the screen program running and up to date.
func (u *UI) Run(ctx context.Context) error {
	safe.Go("polar screen program", func() { u.supervise(ctx) })
	safe.Go("polar screen video", func() { u.playFrames(ctx) })
	for {
		u.refresh(time.Now())
		select {
		case <-ctx.Done():
			return nil
		case <-u.poke:
		case <-time.After(tick):
		}
	}
}

// wake has the screen looked at again now.
func (u *UI) wake() {
	select {
	case u.poke <- struct{}{}:
	default:
	}
}

func (u *UI) voiceChanged(s voice.State) {
	u.mu.Lock()
	// An answer stays on the screen for a while after its turn ends: keep its words.
	if s.Phase == "idle" && s.Heard == "" && s.Reply == "" && s.Failed == "" {
		s.Heard, s.Reply, s.Failed = u.voice.Heard, u.voice.Reply, u.voice.Failed
	}
	u.voice, u.voiceAt = s, time.Now()
	woken := s.Phase != "idle" && !u.on
	pct := u.ceiling
	u.mu.Unlock()
	if woken {
		u.apply(true, pct, false)
	}
	u.wake()
}

func (u *UI) command(s esphome.LightState) {
	pct := int(math.Round(float64(s.Brightness) * 100))
	if s.On && pct == 0 {
		pct = config.DefaultScreenBrightness
	}
	u.apply(s.On, pct, true)
}

// apply turns the screen on or off and sets how bright it is.
func (u *UI) apply(on bool, pct int, save bool) {
	pct = min(max(pct, 1), 100)
	u.mu.Lock()
	u.on, u.ceiling = on, pct
	u.mu.Unlock()
	u.relight(true)

	u.light.Set(esphome.LightState{On: on, Brightness: float32(pct) / 100, ColorMode: esphome.ColorModeBrightness})
	u.wake()
	if !save {
		return
	}
	if err := config.Set().Screen().On(on); err != nil {
		slog.Error("saving the screen state failed", "err", err)
	}
	if err := config.Set().Screen().Brightness(pct); err != nil {
		slog.Error("saving the screen brightness failed", "err", err)
	}
}

func (u *UI) setAuto(on, save bool) {
	u.mu.Lock()
	u.autoOn = on
	u.mu.Unlock()
	u.auto.Set(on)
	u.relight(true)
	u.wake()
	if save {
		if err := config.Set().Screen().Auto(on); err != nil {
			slog.Error("saving auto brightness failed", "err", err)
		}
	}
}

func (u *UI) lux(float64) {
	u.mu.Lock()
	follow := u.autoOn && u.on
	u.mu.Unlock()
	if follow {
		u.relight(false)
	}
}

// relight sets the backlight for the screen's state and the room's light, at once or a step toward it.
func (u *UI) relight(jump bool) {
	lux, _, haveLux := ambient.Get().Current()
	u.mu.Lock()
	target := 0.0
	if u.on {
		target = float64(u.ceiling) * screen.BacklightMax / 100
		if u.autoOn && haveLux {
			share := dimmestShare + (1-dimmestShare)*math.Log10(math.Max(lux, darkLux)/darkLux)/math.Log10(brightLux/darkLux)
			target *= math.Min(math.Max(share, dimmestShare), 1)
		}
		target = math.Max(target, backlightFloor)
	}
	if jump || u.level == 0 {
		u.level = target
	} else {
		u.level += (target - u.level) * autoSmooth
	}
	level := int(math.Round(u.level))
	u.mu.Unlock()
	if err := screen.SetBacklight(level); err != nil {
		slog.Debug("setting the backlight failed", "err", err)
	}
}
