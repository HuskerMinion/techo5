package wifiwatch

import (
	"context"
	"errors"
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
// supplicant to join again. If that does not help within settle, it tries the network's access points one
// by one (wifi.PinNext), the one last joined first: the driver may be stuck on one that does not answer,
// as the Echo 2nd gen's was. The link then keeps to the one that let it in until that is gone for pinGrace.
// If none does, it starts the supplicant and the DHCP
// client again as the image's boot does (wifi.RestartNet), and backs off, since a router that is simply
// off looks the same from here. The Wi-Fi driver is never reloaded and the device never restarted.
//
// wpa_cli can also fail on a link that works. So with no word from the supplicant, a link the kernel has
// associated that takes in packets, and has an address or Home Assistant connected, is up; so is one
// something streams over, whatever the supplicant says. One that only looks in use gets offDoubt before
// it is seen to, and what is left over from a link the kernel no longer has counts for nothing.
//
// It leaves a link alone that is down on purpose: a setup or the hotspot holds it, Wi-Fi quiet hours are
// on, the interface has been turned off, or no network is saved.

const (
	// offLong is how long the Wi-Fi may be off before it is seen to, the keeper's three minutes: a
	// router that restarts is back within that, and the supplicant joins it by itself.
	offLong = 3 * time.Minute

	// offDoubt is how long a link the kernel has associated may be off by the supplicant's word, with no
	// packet taken in, while something still seems to use it: a connection that died is noticed by its
	// own end within a few minutes.
	offDoubt = 10 * time.Minute

	// offFirstWait is how long after a restart of the supplicant before another, doubling to offMostWait
	// until the link has stayed up for steadyHA.
	offFirstWait = 10 * time.Minute
	offMostWait  = time.Hour

	// pinWait is what one access point gets to let the device in, and pinMost how many are tried before the
	// supplicant is started again.
	pinWait = time.Minute
	pinMost = 4

	// pinGrace is how long a link kept to one access point may be off before it may use any again.
	pinGrace = time.Minute
)

// offline brings back a link that stays off, with what it asks the world for as functions so a test
// can be the world.
type offline struct {
	now         func() time.Time
	link        func(context.Context) (joined bool, state string)
	keeper      func() bool   // whether the boot scripts' network keeper sees to the link
	onPurpose   func() bool   // whether the device is off the network on purpose, or being set up
	saved       func() bool   // whether there is a network to join
	carrier     func() bool   // whether the kernel has the link associated
	received    func() uint64 // how many packets the link has taken in
	addressed   func() bool   // whether it has an address, IPv4, or IPv6 with a route
	haConnected func() bool   // whether Home Assistant is connected
	streaming   func() bool   // whether something heard lately streams here
	gatewayUp   func(context.Context) bool
	reassociate func(context.Context) error
	pinNext     func(ctx context.Context, tried map[string]bool) (wifi.AP, error)
	pinned      func() bool // whether the link is kept to one access point
	unpin       func(context.Context) error
	restart     func(context.Context) error
	record      func(ctx context.Context, when string)
	say         func(msg string, args ...any)

	offAt   time.Time // when the link was first seen off; zero while it is up or off on purpose
	upAt    time.Time // when the link was first seen up; zero while it is off
	asked   bool      // the supplicant has been asked to join again since offAt
	acted   bool      // something has been done since offAt, and what came of it has not been said
	notTill time.Time // nothing more before this
	wait    time.Duration
	tried   map[string]bool // the access points tried since offAt, or since the last restart
	packets uint64          // received at the last look the link was off
}

func newOffline() *offline {
	var last string // the access point last joined
	joined := func(ctx context.Context) bool { return wifi.Current(ctx).Connected }
	warn := func(msg string, args ...any) { slog.Warn(msg, args...) }
	// One rejoiner for every try, as it keeps two refreshes from running at once; look is one goroutine.
	var (
		tried map[string]bool
		ap    wifi.AP
	)
	pinNext := rejoiner(func(ctx context.Context) (err error) {
		ap, err = wifi.PinNext(ctx, last, tried)
		return err
	}, joined, wifi.RefreshRxFilter, warn)
	return &offline{
		now: time.Now,
		link: func(ctx context.Context) (bool, string) {
			st := wifi.Current(ctx)
			if st.Connected && st.BSSID != "" {
				last = st.BSSID
			}
			return st.Connected, st.State
		},
		keeper:      wifi.HasKeeper,
		onPurpose:   func() bool { return wifi.Held() || wifi.Paused() },
		saved:       func() bool { return len(wifi.Saved()) > 0 },
		carrier:     wifi.Carrier,
		received:    wifi.Received,
		addressed:   func() bool { return wifi.HasAddress() || wifi.OnIPv6() },
		haConnected: func() bool { return false },
		streaming:   func() bool { return false },
		gatewayUp: func(ctx context.Context) bool {
			gw := wifi.Gateway()
			return gw != nil && wifi.Answers(ctx, gw)
		},
		reassociate: rejoiner(wifi.Rejoin, joined, wifi.RefreshRxFilter, warn),
		pinNext: func(ctx context.Context, t map[string]bool) (wifi.AP, error) {
			tried = t
			err := pinNext(ctx)
			return ap, err
		},
		pinned:  wifi.Pinned,
		unpin:   rejoiner(wifi.Unpin, joined, wifi.RefreshRxFilter, warn),
		restart: wifi.RestartNet,
		record:  func(context.Context, string) {},
		say:     warn,
		wait:    offFirstWait,
	}
}

// forget starts the count of the time off over. The back-off stays.
func (o *offline) forget() {
	o.offAt, o.asked, o.acted, o.tried = time.Time{}, false, false, nil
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
		o.forget()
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
		o.forget()
		return
	}
	last := o.packets
	o.packets = o.received()
	// A stream is proof by itself, being heard. Against a supplicant that does say it is not joined, the
	// rest is not: the packets can be its own tries, and the address and Home Assistant's connection what
	// the link before left. Those get offDoubt at most.
	carrier := o.carrier()
	stream, ha := carrier && o.streaming(), carrier && o.haConnected()
	silent := carrier && state == wifi.Unreadable && (ha || o.addressed())
	if o.offAt.IsZero() {
		o.offAt = now
		return
	}
	if o.packets > last && (stream || silent) {
		o.forget()
		o.offAt = now // counted from here
		return
	}
	if len(o.tried) == 0 && !carrier && now.Sub(o.offAt) >= pinGrace && o.pinned() {
		// The access point it was kept to is gone. The count goes on: any other may not answer either.
		err := o.unpin(ctx)
		if errors.Is(err, wifi.ErrHeld) {
			o.forget()
			return
		}
		if err != nil {
			o.say("wifi: letting go of the access point it was kept to failed", "err", err)
		} else {
			o.say("wifi: the access point it was kept to is gone; any will do again")
			return
		}
	}
	if now.Sub(o.offAt) < offLong || now.Before(o.notTill) {
		return
	}
	if (stream || ha || silent) && now.Sub(o.offAt) < offDoubt {
		return
	}
	if o.gatewayUp(ctx) {
		return // a supplicant that does not answer, on a link that works
	}

	off := now.Sub(o.offAt).Round(time.Second)
	o.acted = true
	if !o.asked {
		o.say("wifi: not joined; asking to join again", "off_for", off, "state", state)
		o.record(ctx, "off")
		err := o.reassociate(ctx)
		if errors.Is(err, wifi.ErrHeld) {
			o.forget() // quiet hours or a setup began meanwhile
			return
		}
		o.asked = true
		if err == nil {
			o.notTill = o.now().Add(settle)
			return
		}
		// No supplicant to ask: only a new one helps.
		o.say("wifi: reassociating failed", "err", err)
	} else if len(o.tried) < pinMost {
		if o.tried == nil {
			o.tried = map[string]bool{}
		}
		ap, err := o.pinNext(ctx, o.tried)
		if errors.Is(err, wifi.ErrHeld) {
			o.forget()
			return
		}
		if err == nil {
			o.say("wifi: still not joined; trying one access point", "off_for", off, "state", state, "freq", ap.Freq, "signal", ap.Signal)
			o.notTill = o.now().Add(pinWait)
			return
		}
		if !errors.Is(err, wifi.ErrNoOther) {
			o.say("wifi: trying one access point failed", "err", err)
		}
	}
	o.say("wifi: still not joined; starting the supplicant and the DHCP client again", "off_for", off, "state", state)
	err := o.restart(ctx)
	if errors.Is(err, wifi.ErrHeld) {
		o.forget()
		return
	}
	untried := o.tried == nil
	o.tried = nil
	if err != nil && untried {
		// There was no supplicant to try the access points with. There is one now, and the driver may be
		// stuck on one of them, so that comes next rather than after the back-off.
		o.say("wifi: starting the supplicant again did not bring the link up", "err", err, "next_try_in", settle)
		o.notTill = o.now().Add(settle)
		return
	}
	o.notTill = o.now().Add(o.wait)
	if err != nil {
		o.say("wifi: starting the supplicant again did not bring the link up", "err", err, "next_try_in", o.wait)
		o.wait = min(o.wait*2, offMostWait)
	}
}
