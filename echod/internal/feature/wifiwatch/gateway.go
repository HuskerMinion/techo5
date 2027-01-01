package wifiwatch

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/lib/wifi"
)

// A radio can also stay associated while transmit is blocked forever. On the Echo Show 8 1st gen's
// MediaTek driver (mt76x8_wlan), a Channel Switch Announcement from the access point that never
// completes leaves the driver with TxAllowed FALSE while wpa_state stays COMPLETED on the same
// BSSID and received bytes keep climbing (#1040). The boot scripts' network keeper only restarts
// Wi-Fi after three minutes without association, and the watchers above only reassociate while the
// gateway still answers, so nothing recovers it.
//
// This watches the default gateway while the link stays associated on the same BSSID. Once the
// gateway has answered at least once on this association (leaving captive or odd networks whose
// gateway ignores probes alone), and past the settle window after joining, three consecutive failed
// probes over at least a minute trigger one reassociation. If the gateway is still unreachable
// after the settle window and another minute of failed probes while associated, it runs the full
// Wi-Fi restart the network keeper uses, then backs off starting at ten minutes so a network whose
// gateway is genuinely down does not get a loop. Recovery resets the state and the backoff.
//
// It never acts while the link is not associated: the keeper's three-minute rule owns that, or on the
// Dots, which have no keeper, offline.go.

const (
	// gwMisses is how many failed gateway probes in a row, over at least gwLoss, count as a
	// sustained loss while associated. Short drops that recover within a minute are left alone.
	gwMisses = 3
	gwLoss   = time.Minute

	// gwMissGap is the longest time between two failed probes that still count as consecutive:
	// a pause for setup or streaming breaks an older streak so a single miss afterward does not
	// fire on its own.
	gwMissGap = 2 * time.Minute

	// gwFirstWait is how long after a full Wi-Fi restart before another recovery cycle is tried,
	// doubling to gwMostWait while the gateway stays down.
	gwFirstWait = 10 * time.Minute
	gwMostWait  = time.Hour

	// gwCSARecent is how recent a "[CSA] TxAllowed = FALSE" kernel log line must be to note it as
	// the likely cause of a stall.
	gwCSARecent = 15 * time.Minute
)

type gwPhase int

const (
	gwIdle gwPhase = iota
	gwReassociated
	gwRestarted
)

// gateway watches for a default gateway that stops answering while Wi-Fi stays associated, with
// what it asks the world for as functions so a test can be the world.
type gateway struct {
	now         func() time.Time
	link        func(context.Context) (connected bool, bssid string)
	gatewayUp   func(context.Context) bool
	reassociate func(context.Context) error
	restart     func(context.Context) error
	record      func(ctx context.Context, when string)
	csaBlocked  func() (time.Time, bool)
	say         func(msg string, args ...any)
	// held is whether another watcher has just reassociated, so this one waits for that to settle.
	held func() bool

	associated  bool
	bssid       string
	joinedAt    time.Time
	gwSeen      bool // the gateway answered at least once on this association
	misses      int
	firstMissAt time.Time
	lastMissAt  time.Time

	phase       gwPhase
	triedAt     time.Time // when the last reassociation was triggered
	restartedAt time.Time // when the last full Wi-Fi restart finished
	notTill     time.Time // no recovery action before this
	wait        time.Duration
}

func newGateway() *gateway {
	return &gateway{
		now: time.Now,
		link: func(ctx context.Context) (bool, string) {
			st := wifi.Current(ctx)
			return st.Connected, st.BSSID
		},
		gatewayUp: func(ctx context.Context) bool {
			gw := wifi.Gateway()
			return gw != nil && wifi.Answers(ctx, gw)
		},
		reassociate: rejoiner(wifi.Reassociate, func(ctx context.Context) bool { return wifi.Current(ctx).Connected }, wifi.RefreshRxFilter, func(msg string, args ...any) { slog.Warn(msg, args...) }),
		restart:     wifi.Restart,
		record:      func(context.Context, string) {},
		csaBlocked:  wifi.CSABlocked,
		say:         func(msg string, args ...any) { slog.Warn(msg, args...) },
		held:        func() bool { return false },
		wait:        gwFirstWait,
	}
}

// forget starts over when the supplicant moves to a different saved network: a gateway heard on the
// old network says nothing of the new one.
func (g *gateway) forget() {
	if g == nil {
		return
	}
	g.associated, g.bssid, g.joinedAt, g.gwSeen = false, "", time.Time{}, false
	g.misses, g.firstMissAt, g.lastMissAt = 0, time.Time{}, time.Time{}
	g.phase, g.triedAt, g.restartedAt = gwIdle, time.Time{}, time.Time{}
	g.notTill, g.wait = time.Time{}, gwFirstWait
}

// settling reports whether a reassociation or Wi-Fi restart started by this watcher is still within
// its settle window.
func (g *gateway) settling(now time.Time) bool {
	if g == nil {
		return false
	}
	return (!g.triedAt.IsZero() && now.Sub(g.triedAt) < settle) ||
		(!g.restartedAt.IsZero() && now.Sub(g.restartedAt) < settle)
}

// look is one round: it probes the gateway while associated, reassociates once after a sustained
// loss, escalates to a full Wi-Fi restart if that did not bring the gateway back, and backs off.
func (g *gateway) look(ctx context.Context) {
	now := g.now()
	if g.held != nil && g.held() {
		g.misses, g.firstMissAt, g.lastMissAt = 0, time.Time{}, time.Time{}
		return
	}

	connected, bssid := g.link(ctx)
	if !connected {
		g.misses, g.firstMissAt, g.lastMissAt = 0, time.Time{}, time.Time{}
		// Keep gwReassociated or gwRestarted briefly while our own recovery is rejoining so a
		// short disconnect during reassociation does not erase escalation to a full restart.
		// If the link stays down past settle, the keeper's three-minute rule (or offline.go) owns it.
		if g.phase == gwReassociated && now.Sub(g.triedAt) < settle {
			return
		}
		if g.phase == gwRestarted && now.Sub(g.restartedAt) < settle {
			return
		}
		g.associated, g.bssid, g.joinedAt, g.gwSeen = false, "", time.Time{}, false
		g.phase, g.triedAt, g.restartedAt = gwIdle, time.Time{}, time.Time{}
		return
	}

	if !g.associated || bssid != g.bssid {
		// A different access point (a roam, or a reassociation that landed elsewhere) starts the
		// evidence over: its gateway has not answered yet, and an escalation begun on the old one
		// is not this one's. The back-off stays, so roaming cannot reset it.
		roamed := g.bssid != "" && bssid != g.bssid
		g.associated = true
		g.bssid = bssid
		g.joinedAt = now
		if g.phase == gwIdle || roamed {
			g.gwSeen = false
		}
		if roamed {
			g.phase, g.triedAt, g.restartedAt = gwIdle, time.Time{}, time.Time{}
		}
		g.misses, g.firstMissAt, g.lastMissAt = 0, time.Time{}, time.Time{}
	}

	if g.gatewayUp(ctx) {
		g.recovered(now)
		return
	}

	if g.phase == gwRestarted && now.Sub(g.restartedAt) >= settle {
		g.say("wifi: gateway still unreachable after restarting Wi-Fi",
			"after", now.Sub(g.restartedAt).Round(time.Second))
		g.record(ctx, "after")
		g.phase = gwIdle
		g.restartedAt = time.Time{}
	}

	if !g.gwSeen {
		return // never answered on this association: leave captive or probe-ignoring gateways alone
	}

	if g.misses == 0 || now.Sub(g.lastMissAt) > gwMissGap {
		g.misses = 1
		g.firstMissAt = now
	} else {
		g.misses++
	}
	g.lastMissAt = now

	if g.misses < gwMisses || now.Sub(g.firstMissAt) < gwLoss {
		return
	}
	if now.Before(g.notTill) {
		return
	}

	switch g.phase {
	case gwIdle:
		if now.Sub(g.joinedAt) < settle {
			return
		}
		args := []any{"misses", g.misses, "for", now.Sub(g.firstMissAt).Round(time.Second)}
		args = g.withCSAReason(now, args)
		g.say("wifi: gateway stopped answering while associated; reassociating", args...)
		g.record(ctx, "before")
		if err := g.reassociate(ctx); err != nil {
			g.say("wifi: reassociating failed", "err", err)
		}
		done := g.now()
		g.phase = gwReassociated
		g.triedAt = done
		g.misses, g.firstMissAt, g.lastMissAt = 0, time.Time{}, time.Time{}

	case gwReassociated:
		if now.Sub(g.triedAt) < settle {
			return
		}
		args := []any{"after", now.Sub(g.triedAt).Round(time.Second), "misses", g.misses}
		args = g.withCSAReason(now, args)
		g.say("wifi: gateway still unreachable after reassociating; restarting Wi-Fi", args...)
		g.record(ctx, "after")
		err := g.restart(ctx)
		done := g.now()
		if errors.Is(err, wifi.ErrNoRestart) {
			// Nothing was restarted: no "after restarting" to report, only the back-off.
			slog.Info("wifi: the gateway is still not answering; this board has no Wi-Fi restart beyond the reassociation")
			g.phase = gwIdle
			g.triedAt = time.Time{}
		} else {
			if err != nil {
				g.say("wifi: restarting Wi-Fi failed", "err", err)
			}
			g.phase = gwRestarted
			g.restartedAt = done
			g.triedAt = time.Time{}
			g.joinedAt = done
		}
		wait := g.wait
		if wait == 0 {
			wait = gwFirstWait
		}
		g.notTill = done.Add(wait)
		g.wait = min(wait*2, gwMostWait)
		g.misses, g.firstMissAt, g.lastMissAt = 0, time.Time{}, time.Time{}
	}
}

// recovered records that the gateway answered and resets any in-progress recovery and backoff.
func (g *gateway) recovered(now time.Time) {
	switch g.phase {
	case gwReassociated:
		g.say("wifi: gateway is back after reassociating", "after", now.Sub(g.triedAt).Round(time.Second))
	case gwRestarted:
		g.say("wifi: gateway is back after restarting Wi-Fi", "after", now.Sub(g.restartedAt).Round(time.Second))
	}
	g.gwSeen = true
	g.misses, g.firstMissAt, g.lastMissAt = 0, time.Time{}, time.Time{}
	g.phase, g.triedAt, g.restartedAt = gwIdle, time.Time{}, time.Time{}
	g.notTill = time.Time{}
	g.wait = gwFirstWait
}

func (g *gateway) withCSAReason(now time.Time, args []any) []any {
	if g.csaBlocked == nil {
		return args
	}
	if at, ok := g.csaBlocked(); ok {
		d := now.Sub(at)
		if d >= 0 && d <= gwCSARecent {
			args = append(args, "likely_reason", "[CSA] TxAllowed = FALSE")
		}
	}
	return args
}
