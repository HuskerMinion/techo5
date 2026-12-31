//go:build !dot && !spot

package display

import (
	"image"
	"log/slog"
	"math"
	"sync"
	"sync/atomic"
	"time"

	esphome "github.com/ygelfand/go-esphome-device"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/feature/skyview"
	"github.com/HuskerMinion/techo5/echod/internal/hardware/touch"
)

// The Sky screen, a custom screen (custom_screens.go): feature/skyview's View for a frame, render_sky.go's
// page, and what a finger on it does. A finger moving drags the map (follow mode reports it as Hold, Drag
// and Release); a tap on a button does what it says, on an aircraft picks it (or lets it go), and two
// taps in a moment zoom in where they land. The aircraft glide along their tracks, so it is drawn a
// second at a time.
//
// It is there only with the Sky switch on (config's screen.sky), which Home Assistant has: off, as it is
// unless turned on, there is no screen, no Idle screen select and nothing fetched.

const (
	skyID = "sky"

	// doubleTap is how soon a second tap has to come, and how near, to be a double tap on the map.
	doubleTap     = 350 * time.Millisecond
	doubleTapNear = 40
)

// skyTouch is the Sky screen between frames: the finger dragging the map, the last tap (for a double
// tap), the aircraft picked.
var skyTouch struct {
	sync.Mutex
	dragAt   image.Point
	dragging bool
	tapAt    image.Point
	tapTime  time.Time
	selected string
}

// skyFrame is what a frame of the Sky screen shows.
type skyFrame struct {
	view     skyview.View
	selected string
}

// skyFrameOf is the Sky screen's frame in the scene, the empty one in a frame that is not Sky's.
func skyFrameOf(s scene) skyFrame {
	f, _ := s.custom.data.(skyFrame)
	return f
}

// skyOn is the Sky switch, read each frame without the config.
var skyOn atomic.Bool

// skySwitch is the Sky switch in Home Assistant.
func skySwitch(d *Display) *esphome.Switch {
	return &esphome.Switch{
		Base: esphome.Base{
			ObjectID: "screen_sky",
			Name:     "Sky screen",
			Icon:     "mdi:airplane",
			Category: esphome.CategoryConfig,
		},
		OnCommand: d.setSky,
	}
}

// setSky saves the Sky switch, puts the screen away as it goes off, and has Home Assistant read Idle
// screen again, which comes, goes or changes with it.
func (d *Display) setSky(on bool) {
	if err := config.Set().Screen().Sky(on); err != nil {
		slog.Error("saving a setting failed", "setting", "screen_sky", "err", err)
		d.skySw.Set(config.Get().Screen.Sky)
		return
	}
	d.skySw.Set(on)
	if skyOn.Swap(on) == on {
		return
	}
	slog.Info("setting changed", "setting", "screen_sky", "on", on)
	if !on {
		d.dropCustom(skyID)
	}
	d.refreshIdleScreen()
	d.wake()
}

func init() {
	registerScreen(customScreen{
		id: skyID, label: "Sky", rank: 20,
		offered: skyOn.Load,
		listen:  func(changed func()) { skyview.Get().Changed.Listen(func(struct{}) { changed() }) },
		fill: func(d *Display, v *customView) {
			if d.r == nil {
				return
			}
			skyview.Get().Looked(d.r.w, d.r.h)
			skyTouch.Lock()
			v.data = skyFrame{view: skyview.Get().View(d.r.w, d.r.h), selected: skyTouch.selected}
			skyTouch.Unlock()
		},
		draw:    func(r *renderer, s scene) []customZone { return r.skyPage(s) },
		gesture: (*Display).skyGesture,
		next:    func(scene) time.Duration { return time.Second },
		follow:  true,
	})
}

func (d *Display) skyGesture(g touch.Gesture, at image.Point) {
	sky := skyview.Get()
	switch g.Kind {
	case touch.Hold:
		skyTouch.Lock()
		skyTouch.dragAt, skyTouch.dragging = at, true
		skyTouch.Unlock()
	case touch.Drag:
		skyTouch.Lock()
		from, dragging := skyTouch.dragAt, skyTouch.dragging
		skyTouch.dragAt = at
		skyTouch.Unlock()
		if dragging {
			sky.Pan(at.X-from.X, at.Y-from.Y)
			d.wake()
		}
	case touch.Release:
		skyTouch.Lock()
		if skyTouch.dragging {
			sky.Pan(at.X-skyTouch.dragAt.X, at.Y-skyTouch.dragAt.Y)
		}
		skyTouch.dragging = false
		skyTouch.Unlock()
	case touch.Tap:
		z, hit := customZoneAt(at)
		if hit {
			switch z.kind {
			case "zoomin":
				sky.ZoomAt(+1, image.Pt(d.r.w/2, d.r.h/2))
				return
			case "zoomout":
				sky.ZoomAt(-1, image.Pt(d.r.w/2, d.r.h/2))
				return
			case "home":
				sky.Home()
				return
			case "card":
				skyTouch.Lock()
				skyTouch.selected = ""
				skyTouch.Unlock()
				return
			}
		}
		skyTouch.Lock()
		double := time.Since(skyTouch.tapTime) < doubleTap &&
			math.Hypot(float64(at.X-skyTouch.tapAt.X), float64(at.Y-skyTouch.tapAt.Y)) < float64(d.r.s(doubleTapNear))
		skyTouch.tapAt, skyTouch.tapTime = at, time.Now()
		if double {
			skyTouch.tapTime = time.Time{}
		}
		switch {
		case double:
		case hit && z.kind == "plane":
			if skyTouch.selected == z.id {
				skyTouch.selected = ""
			} else {
				skyTouch.selected = z.id
			}
		default:
			skyTouch.selected = ""
		}
		skyTouch.Unlock()
		if double {
			sky.ZoomAt(+1, at)
		}
	}
}
