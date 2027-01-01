//go:build !dot

package presence

import (
	"context"
	"log/slog"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/hardware/camera"
)

// A board with a proximity sensor (the Lenovo Smart Display 8's VCNL4200, beside the screen) watches
// with it while its camera cannot: held off by the privacy switch or the lens cover, or not there at
// all. The sensor sees a hand or a face a hand's breadth or two away, not the room, so "somebody near"
// is somebody at the screen, and it holds for hold, as a movement the camera saw does. What it gives
// Home Assistant and the screen is the same: the Motion sensor, the screen lit again as somebody comes
// up to it and, with Screen off when nobody is near, put out after.
//
// Gestures and the sensitivity are the camera's and are not offered with the sensor alone.

// nearSensor is an open proximity sensor: read is its reading now, higher the nearer.
type nearSensor interface {
	read() (int, error)
	close() error
}

// openNear opens the board's proximity sensor; nil on a board without one (near_amber.go sets it).
var openNear func() (nearSensor, error)

// nearEvery is how often the sensor is read; nearOn is the reading that is somebody: on the Smart
// Display nothing reads about 10, and a hand a few centimeters off 200 to 900 (2026-12-20).
var (
	nearEvery = 200 * time.Millisecond
	nearOn    = 100
)

// cameraThere is camera.Available, a variable so a test can have a camera.
var cameraThere = camera.Available

// nearWanted is whether the proximity sensor may watch: only for somebody near (Presence detection),
// never for Gestures alone, which On also counts while there is a camera, blocked or not.
func nearWanted() bool { return config.Get().Presence.On }

// byNear is whether this device watches with a proximity sensor: it has one and no camera.
func byNear() bool { return openNear != nil && !cameraThere() }

// Available is whether this device can tell somebody is near at all: with its camera, or with a
// proximity sensor.
func Available() bool { return cameraThere() || byNear() }

// watchNear reads the proximity sensor until Presence detection goes off (nearWanted), ctx ends or until
// (nil for never) says to stop; one that cannot be opened or read is asked again after retry.
func (f *Feature) watchNear(ctx context.Context, until func() bool) {
	for nearWanted() && ctx.Err() == nil && (until == nil || !until()) {
		s, err := openNear()
		if err != nil {
			slog.Warn("presence: the proximity sensor is not available", "err", err)
			if !f.pause(ctx, retry) {
				return
			}
			continue
		}
		err = f.readNear(ctx, s, until)
		_ = s.close()
		if err == nil {
			return
		}
		slog.Warn("presence: reading the proximity sensor", "err", err)
		if !f.pause(ctx, retry) {
			return
		}
	}
}

// readNear reads s until Presence detection goes off, ctx ends, until says to stop or a read fails
// (returned).
func (f *Feature) readNear(ctx context.Context, s nearSensor, until func() bool) error {
	now := time.Now()
	f.mu.Lock()
	f.watching, f.watchFrom = true, now
	f.mu.Unlock()
	slog.Info("presence: watching", "with", "proximity sensor")
	defer func() {
		f.mu.Lock()
		f.watching, f.present, f.stoppedAt = false, false, time.Now()
		f.mu.Unlock()
		f.sensor.Set(false)
		f.Changed.Emit(struct{}{})
		slog.Info("presence: not watching")
	}()
	tick := time.NewTicker(nearEvery)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-f.wake:
			if !nearWanted() {
				return nil
			}
		case at := <-tick.C:
			if until != nil && until() {
				return nil
			}
			n, err := s.read()
			if err != nil {
				return err
			}
			f.nearStep(n, at)
		}
	}
}

// nearStep takes one reading: somebody is near from a reading of nearOn, and for hold after the last.
func (f *Feature) nearStep(n int, at time.Time) {
	f.mu.Lock()
	was := f.present
	if n >= nearOn {
		f.lastSeen, f.present = at, true
	} else if was && at.Sub(f.lastSeen) > hold {
		f.present = false
	}
	now := f.present
	f.mu.Unlock()
	switch {
	case now && !was:
		slog.Info("presence: somebody near", "proximity", n)
	case !now && was:
		slog.Info("presence: nobody near")
	default:
		return
	}
	f.sensor.Set(now)
	f.Changed.Emit(struct{}{})
}

// on is On for the presence config p: the camera watches for somebody near or for gestures, a proximity
// sensor only for somebody near.
func on(p config.Presence) bool {
	if cameraThere() {
		return p.On || p.Gestures
	}
	return byNear() && p.On
}
