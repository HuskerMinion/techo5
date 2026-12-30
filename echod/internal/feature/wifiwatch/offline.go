package wifiwatch

import (
	"context"
	"log/slog"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/lib/wifi"
)

// The other watchers act on a link that is joined and leave one that is not to the boot scripts' network
// keeper, which starts Wi-Fi again after three minutes without it. The Dots' images have no keeper: a
// supplicant that did not get back on by itself stayed off until the device was unplugged. An Echo 2nd
// gen did, after a reassociation in the middle of a network outage; why its supplicant did not rejoin
// is not known.
//
// So on the Dots this does the keeper's part, in steps. After offLong without a link it asks the
// supplicant to join again. If that does not help within settle, it starts the supplicant and the DHCP
// client again as the image's boot does (wifi.RestartNet), and backs off, since a router that is simply
// off looks the same from here. The Wi-Fi driver is never reloaded and the device never restarted.
//
// It leaves a link alone that is down on purpose: a setup or the hotspot holds it, Wi-Fi quiet hours are
// on, the interface has been turned off, or no network is saved.

const (
	// offLong is how long the Wi-Fi may be off before it is seen to, the keeper's three minutes: a
	// router that restarts is back within that, and the supplicant joins it by itself.
	offLong = 3 * time.Minute

	// offFirstWait is how long after a restart of the supplicant before another, doubling to offMostWait
	// until the link has stayed up for steadyHA.
	offFirstWait = 10 * time.Minute
	offMostWait  = time.Hour
)

// offline brings back a link that stays off, with what it asks the world for as functions so a test
// can be the world.
type offline struct {
	now         func() time.Time
	link        func(context.Context) (joined bool, state string)
	keeper      func() bool // whether the boot scripts' network keeper sees to the link
	onPurpose   func() bool // whether the device is off the network on purpose, or being set up
	saved       func() bool // whether there is a network to join
	gatewayUp   func(context.Context) bool
	reassociate func(context.Context) error
	restart     func(context.Context) error
	record      func(ctx context.Context, when string)
	say         func(msg string, args ...any)

	offAt   time.Time // when the link was first seen off; zero while it is up or off on purpose
	upAt    time.Time // when the link was first seen up; zero while it is off
	asked   bool      // the supplicant has been asked to join again since offAt
	acted   bool      // something has been done since offAt, and what came of it has not been said
	notTill time.Time // nothing more before this
	wait    time.Duration
}

func newOffline() *offline {
	return &offline{
		now: time.Now,
		link: func(ctx context.Context) (bool, string) {
			st := wifi.Current(ctx)
			return st.Connected, st.State
		},
		keeper:    wifi.HasKeeper,
		onPurpose: func() bool { return wifi.Held() || wifi.Paused() },
		saved:     func() bool { return len(wifi.Saved()) > 0 },
		gatewayUp: func(ctx context.Context) bool {
			gw := wifi.Gateway()
			return gw != nil && wifi.Answers(ctx, gw)
		},
		reassociate: rejoiner(wifi.Reassociate, func(ctx context.Context) bool { return wifi.Current(ctx).Connected }, wifi.RefreshRxFilter, func(msg string, args ...any) { slog.Warn(msg, args...) }),
		restart:     wifi.RestartNet,
		record:      func(context.Context, string) {},
		say:         func(msg string, args ...any) { slog.Warn(msg, args...) },
		wait:        offFirstWait,
	}
}

// look is one round: it counts how long the link has been off and takes the next step when it is due.
func (o *offline) look(ctx context.Context) {
	if o.keeper() {
		return
	}
	now := o.now()
	joined, state := o.link(ctx)
	if joined {
		if o.acted {
			o.say("wifi: joined again", "off_for", now.Sub(o.offAt).Round(time.Second))
		}
		o.offAt, o.asked, o.acted = time.Time{}, false, false
		if o.upAt.IsZero() {
			o.upAt = now
		}
		if now.Sub(o.upAt) >= steadyHA {
			o.notTill, o.wait = time.Time{}, offFirstWait
		}
		return
	}
	o.upAt = time.Time{}
	if o.onPurpose() || state == "interface_disabled" || !o.saved() {
		o.offAt, o.asked, o.acted = time.Time{}, false, false
		return
	}
	if o.offAt.IsZero() {
		o.offAt = now
		return
	}
	if now.Sub(o.offAt) < offLong || now.Before(o.notTill) {
		return
	}
	if o.gatewayUp(ctx) {
		return // a supplicant that does not answer, on a link that works
	}
	if o.onPurpose() {
		return // quiet hours or a setup started while the gateway was asked
	}

	off := now.Sub(o.offAt).Round(time.Second)
	o.acted = true
	if !o.asked {
		o.say("wifi: not joined; asking to join again", "off_for", off, "state", state)
		o.record(ctx, "off")
		o.asked = true
		err := o.reassociate(ctx)
		if err == nil {
			o.notTill = now.Add(settle)
			return
		}
		// No supplicant to ask: only a new one helps.
		o.say("wifi: reassociating failed", "err", err)
	}
	o.say("wifi: still not joined; starting the supplicant and the DHCP client again", "off_for", off, "state", state)
	if err := o.restart(ctx); err != nil {
		o.say("wifi: starting the supplicant again did not bring the link up", "err", err, "next_try_in", o.wait)
	}
	o.notTill = o.now().Add(o.wait)
	o.wait = min(o.wait*2, offMostWait)
}
