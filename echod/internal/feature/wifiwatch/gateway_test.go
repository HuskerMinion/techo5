package wifiwatch

import (
	"github.com/HuskerMinion/techo5/echod/internal/lib/wifi"

	"context"
	"testing"
	"time"
)

type gwLog struct {
	msg  string
	args []any
}

// gwWorld is what the gateway watcher sees, set by the test.
type gwWorld struct {
	now       time.Time
	connected bool
	bssid     string
	gwUp      bool
	held      bool
	csa       bool
	csaAt     time.Time
	reassocs  int
	restarts  int
	recorded  []string
	logs      []gwLog
}

func newGwWorld() *gwWorld {
	return &gwWorld{
		now:       time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC),
		connected: true,
		bssid:     "02:00:00:00:00:01",
		gwUp:      true,
	}
}

func (gw *gwWorld) watch() *gateway {
	return &gateway{
		now:         func() time.Time { return gw.now },
		link:        func(context.Context) (bool, string) { return gw.connected, gw.bssid },
		gatewayUp:   func(context.Context) bool { return gw.gwUp },
		reassociate: func(context.Context) error { gw.reassocs++; return nil },
		restart:     func(context.Context) error { gw.restarts++; return nil },
		record:      func(_ context.Context, when string) { gw.recorded = append(gw.recorded, when) },
		csaBlocked:  func() (time.Time, bool) { return gw.csaAt, gw.csa },
		say:         func(msg string, args ...any) { gw.logs = append(gw.logs, gwLog{msg: msg, args: args}) },
		held:        func() bool { return gw.held },
		wait:        gwFirstWait,
	}
}

func (gw *gwWorld) step(g *gateway) {
	gw.now = gw.now.Add(every)
	g.look(context.Background())
}

func (gw *gwWorld) run(g *gateway, d time.Duration) {
	for end := gw.now.Add(d); gw.now.Before(end); {
		gw.step(g)
	}
}

func (gw *gwWorld) countMsg(msg string) int {
	n := 0
	for _, l := range gw.logs {
		if l.msg == msg {
			n++
		}
	}
	return n
}

func (l gwLog) arg(key string) (any, bool) {
	for i := 0; i+1 < len(l.args); i += 2 {
		if l.args[i] == key {
			return l.args[i+1], true
		}
	}
	return nil, false
}

// Sustained gateway loss while associated on the same BSSID triggers one reassociation after
// gwMisses probes over gwLoss, and escalates to a full Wi-Fi restart if the gateway is still
// unreachable past settle (#1040).
func TestGatewayStallReassociatesThenRestarts(t *testing.T) {
	gw := newGwWorld()
	g := gw.watch()
	gw.step(g)
	gw.run(g, settle)

	gw.gwUp = false
	gw.step(g) // miss 1 (0 s)
	gw.step(g) // miss 2 (30 s)
	if gw.reassocs != 0 || gw.restarts != 0 {
		t.Fatalf("acted before sustained loss: reassocs=%d restarts=%d", gw.reassocs, gw.restarts)
	}
	gw.step(g) // miss 3 (60 s) -> reassociate
	if gw.reassocs != 1 || gw.restarts != 0 {
		t.Fatalf("after 3 misses over 60 s: reassocs=%d restarts=%d, want 1 and 0", gw.reassocs, gw.restarts)
	}
	if len(gw.recorded) != 1 || gw.recorded[0] != "before" {
		t.Errorf("recorded = %v, want [before]", gw.recorded)
	}
	if _, ok := gw.logs[0].arg("likely_reason"); ok {
		t.Errorf("logged likely_reason without CSA signal: %+v", gw.logs[0])
	}

	// Gateway stays down: must wait out settle before escalating to a full Wi-Fi restart.
	gw.run(g, settle-every)
	if gw.reassocs != 1 || gw.restarts != 0 {
		t.Fatalf("restarted before settle after reassociation: reassocs=%d restarts=%d", gw.reassocs, gw.restarts)
	}
	gw.step(g) // settle reached -> full Wi-Fi restart
	if gw.reassocs != 1 || gw.restarts != 1 {
		t.Fatalf("after settle with gateway still down: reassocs=%d restarts=%d, want 1 and 1", gw.reassocs, gw.restarts)
	}
	if len(gw.recorded) != 2 || gw.recorded[1] != "after" {
		t.Errorf("recorded = %v, want [before after]", gw.recorded)
	}
}

// A recent "[CSA] TxAllowed = FALSE" kernel line is noted as the likely reason when acting, while a
// stale one is omitted and never blocks recovery.
func TestGatewayStallLogsCSAReasonWhenRecent(t *testing.T) {
	t.Run("recent CSA line is logged", func(t *testing.T) {
		gw := newGwWorld()
		g := gw.watch()
		gw.step(g)
		gw.run(g, settle)

		gw.csa = true
		gw.csaAt = gw.now
		gw.gwUp = false
		gw.run(g, 90*time.Second)
		if gw.reassocs != 1 {
			t.Fatalf("reassocs = %d, want 1", gw.reassocs)
		}
		if got, ok := gw.logs[0].arg("likely_reason"); !ok || got != "[CSA] TxAllowed = FALSE" {
			t.Errorf("reassociate log missing CSA reason: %+v", gw.logs[0])
		}

		gw.run(g, settle)
		if gw.restarts != 1 {
			t.Fatalf("restarts = %d, want 1", gw.restarts)
		}
		if got, ok := gw.logs[1].arg("likely_reason"); !ok || got != "[CSA] TxAllowed = FALSE" {
			t.Errorf("restart log missing CSA reason: %+v", gw.logs[1])
		}
	})

	t.Run("stale CSA line is ignored", func(t *testing.T) {
		gw := newGwWorld()
		g := gw.watch()
		gw.step(g)
		gw.run(g, settle)

		gw.csa = true
		gw.csaAt = gw.now.Add(-(gwCSARecent + time.Minute))
		gw.gwUp = false
		gw.run(g, 90*time.Second)
		if gw.reassocs != 1 {
			t.Fatalf("reassocs = %d, want 1", gw.reassocs)
		}
		if _, ok := gw.logs[0].arg("likely_reason"); ok {
			t.Errorf("stale CSA line was logged: %+v", gw.logs[0])
		}
	})
}

// A gateway that never answered on this association is left alone (captive or probe-ignoring
// networks), including after roaming to a new BSSID where it has not answered.
func TestGatewayNeverAnsweredIsLeftAlone(t *testing.T) {
	gw := newGwWorld()
	gw.gwUp = false
	g := gw.watch()
	gw.run(g, time.Hour)
	if gw.reassocs != 0 || gw.restarts != 0 {
		t.Fatalf("acted when gateway never answered: reassocs=%d restarts=%d", gw.reassocs, gw.restarts)
	}

	// Answered on BSSID 1, then roamed to BSSID 2 where the gateway never answers.
	gw = newGwWorld()
	g = gw.watch()
	gw.step(g)
	gw.run(g, settle)
	gw.bssid = "02:00:00:00:00:02"
	gw.gwUp = false
	gw.run(g, time.Hour)
	if gw.reassocs != 0 || gw.restarts != 0 {
		t.Fatalf("acted on a new BSSID where gateway never answered: reassocs=%d restarts=%d", gw.reassocs, gw.restarts)
	}
}

// The watcher never acts while not associated (the keeper's three-minute rule owns that), yet a
// brief disconnect while our own reassociation is rejoining still escalates to a restart if the
// gateway remains unreachable.
func TestGatewayDoesNotFireWhileNotAssociated(t *testing.T) {
	// Associated and healthy, then disassociated.
	gw := newGwWorld()
	g := gw.watch()
	gw.step(g)
	gw.run(g, settle)
	gw.connected = false
	gw.gwUp = false
	gw.run(g, time.Hour)
	if gw.reassocs != 0 || gw.restarts != 0 {
		t.Fatalf("acted while not associated: reassocs=%d restarts=%d", gw.reassocs, gw.restarts)
	}

	// Disassociated right after reassociation and stays down past settle: never restarts.
	gw = newGwWorld()
	g = gw.watch()
	gw.step(g)
	gw.run(g, settle)
	gw.gwUp = false
	gw.run(g, 90*time.Second)
	if gw.reassocs != 1 {
		t.Fatalf("reassocs = %d, want 1", gw.reassocs)
	}
	gw.connected = false
	gw.run(g, 5*time.Minute)
	if gw.restarts != 0 {
		t.Fatalf("restarted while unassociated: %d", gw.restarts)
	}
	// Rejoins later with a gateway that has not answered on this new association.
	gw.connected = true
	gw.run(g, 10*time.Minute)
	if gw.reassocs != 1 || gw.restarts != 0 {
		t.Fatalf("acted after returning from long disconnect without gateway answering: reassocs=%d restarts=%d", gw.reassocs, gw.restarts)
	}

	// Brief disconnect (< settle) during reassociation that rejoins with gateway still unreachable
	// still escalates to a full Wi-Fi restart.
	gw = newGwWorld()
	g = gw.watch()
	gw.step(g)
	gw.run(g, settle)
	gw.gwUp = false
	gw.run(g, 90*time.Second)
	if gw.reassocs != 1 {
		t.Fatalf("reassocs = %d, want 1", gw.reassocs)
	}
	gw.connected = false
	gw.step(g) // 30 s down during reassociation
	gw.connected = true
	gw.run(g, 90*time.Second) // 3 misses over 60 s, now at settle since triedAt
	if gw.restarts != 1 {
		t.Fatalf("restarts = %d after brief disconnect during reassociation, want 1", gw.restarts)
	}
}

// The settle period after joining is respected, and another watcher's active settle holds this one.
func TestGatewaySettlePeriodRespected(t *testing.T) {
	gw := newGwWorld()
	g := gw.watch()
	gw.step(g) // joinedAt = 12:00:30, gwSeen = true

	gw.gwUp = false
	gw.step(g) // 12:01:00 miss 1
	gw.step(g) // 12:01:30 miss 2
	gw.step(g) // 12:02:00 miss 3 (60 s loss, but 90 s < settle since join)
	if gw.reassocs != 0 {
		t.Fatalf("reassociated inside settle period after join: %d", gw.reassocs)
	}
	gw.step(g) // 12:02:30 miss 4 (120 s == settle)
	if gw.reassocs != 1 {
		t.Fatalf("reassocs = %d once settle elapsed, want 1", gw.reassocs)
	}
	if !g.settling(gw.now) || g.settling(gw.now.Add(settle)) {
		t.Errorf("settling() did not match settle window after reassociation")
	}

	// Another watcher holding the link suppresses probes and clears partial miss streaks.
	gw = newGwWorld()
	g = gw.watch()
	gw.step(g)
	gw.run(g, settle)
	gw.gwUp = false
	gw.held = true
	gw.run(g, 5*time.Minute)
	if gw.reassocs != 0 {
		t.Fatalf("reassociated while held: %d", gw.reassocs)
	}
	gw.held = false
	gw.step(g) // miss 1
	gw.step(g) // miss 2
	if gw.reassocs != 0 {
		t.Fatalf("fired before fresh 3 misses after hold ended: %d", gw.reassocs)
	}
	gw.step(g) // miss 3
	if gw.reassocs != 1 {
		t.Fatalf("reassocs = %d after 3 fresh misses, want 1", gw.reassocs)
	}
}

// On a network whose gateway is genuinely down, one reassociate + one restart are followed by a
// ten-minute backoff that doubles on repeated failure.
func TestGatewayBackoffHoldsOnDeadGateway(t *testing.T) {
	gw := newGwWorld()
	g := gw.watch()
	gw.step(g)
	gw.run(g, settle)

	gw.gwUp = false
	gw.run(g, 90*time.Second) // reassociate #1
	gw.run(g, settle)         // restart #1
	if gw.reassocs != 1 || gw.restarts != 1 {
		t.Fatalf("first cycle: reassocs=%d restarts=%d, want 1 and 1", gw.reassocs, gw.restarts)
	}

	// Inside the first 10-minute backoff: no further reassociation or restart.
	gw.run(g, gwFirstWait-every)
	if gw.reassocs != 1 || gw.restarts != 1 {
		t.Fatalf("acted inside first backoff: reassocs=%d restarts=%d", gw.reassocs, gw.restarts)
	}
	if gw.countMsg("wifi: gateway still unreachable after restarting Wi-Fi") != 1 {
		t.Errorf("did not log failed restart once: %+v", gw.logs)
	}

	// Once the 10-minute backoff expires: second cycle (1 reassociate + 1 restart).
	gw.step(g)
	if gw.reassocs != 2 || gw.restarts != 1 {
		t.Fatalf("after first backoff: reassocs=%d restarts=%d, want 2 and 1", gw.reassocs, gw.restarts)
	}
	gw.run(g, settle)
	if gw.reassocs != 2 || gw.restarts != 2 {
		t.Fatalf("second cycle restart: reassocs=%d restarts=%d, want 2 and 2", gw.reassocs, gw.restarts)
	}

	// Next backoff doubled to 20 minutes.
	gw.run(g, 2*gwFirstWait-every)
	if gw.reassocs != 2 || gw.restarts != 2 {
		t.Fatalf("acted inside doubled backoff: reassocs=%d restarts=%d", gw.reassocs, gw.restarts)
	}
	gw.step(g)
	if gw.reassocs != 3 {
		t.Fatalf("after doubled backoff: reassocs=%d, want 3", gw.reassocs)
	}
}

// Recovery resets misses, phase, and backoff so a later stall is handled promptly.
func TestGatewayRecoveryResetsState(t *testing.T) {
	t.Run("short drop resets misses without acting", func(t *testing.T) {
		gw := newGwWorld()
		g := gw.watch()
		gw.step(g)
		gw.run(g, settle)

		gw.gwUp = false
		gw.step(g) // miss 1
		gw.step(g) // miss 2
		gw.gwUp = true
		gw.step(g) // recovered
		gw.gwUp = false
		gw.step(g) // miss 1
		gw.step(g) // miss 2
		if gw.reassocs != 0 || gw.restarts != 0 {
			t.Fatalf("acted on short drops: reassocs=%d restarts=%d", gw.reassocs, gw.restarts)
		}
	})

	t.Run("recovery after reassociate resets phase", func(t *testing.T) {
		gw := newGwWorld()
		g := gw.watch()
		gw.step(g)
		gw.run(g, settle)

		gw.gwUp = false
		gw.run(g, 90*time.Second)
		if gw.reassocs != 1 {
			t.Fatalf("reassocs = %d, want 1", gw.reassocs)
		}
		gw.gwUp = true
		gw.step(g)
		if gw.countMsg("wifi: gateway is back after reassociating") != 1 {
			t.Errorf("missing recovery log after reassociating: %+v", gw.logs)
		}
		if g.phase != gwIdle || !g.notTill.IsZero() || g.wait != gwFirstWait {
			t.Errorf("state not reset: phase=%v notTill=%v wait=%v", g.phase, g.notTill, g.wait)
		}

		// A later stall triggers reassociate again, not restart.
		gw.gwUp = false
		gw.run(g, 90*time.Second)
		if gw.reassocs != 2 || gw.restarts != 0 {
			t.Fatalf("after second stall: reassocs=%d restarts=%d, want 2 and 0", gw.reassocs, gw.restarts)
		}
	})

	t.Run("recovery after restart resets backoff", func(t *testing.T) {
		gw := newGwWorld()
		g := gw.watch()
		gw.step(g)
		gw.run(g, settle)

		gw.gwUp = false
		gw.run(g, 90*time.Second) // reassociate
		gw.run(g, settle)         // restart, sets 10m backoff and wait=20m
		if gw.restarts != 1 || g.wait != 2*gwFirstWait || g.notTill.IsZero() {
			t.Fatalf("expected restart with doubled backoff: restarts=%d wait=%v notTill=%v", gw.restarts, g.wait, g.notTill)
		}

		gw.gwUp = true
		gw.step(g)
		if gw.countMsg("wifi: gateway is back after restarting Wi-Fi") != 1 {
			t.Errorf("missing recovery log after restarting Wi-Fi: %+v", gw.logs)
		}
		if g.phase != gwIdle || !g.notTill.IsZero() || g.wait != gwFirstWait {
			t.Errorf("backoff not reset on recovery: phase=%v notTill=%v wait=%v", g.phase, g.notTill, g.wait)
		}

		// Past settle, a later stall fires immediately rather than waiting out the old 10m backoff.
		gw.run(g, settle)
		gw.gwUp = false
		gw.run(g, 90*time.Second)
		if gw.reassocs != 2 {
			t.Fatalf("reassocs = %d after recovery and new stall, want 2", gw.reassocs)
		}
	})
}

// Moving to a different saved network resets the gateway watcher, and a nil watcher is safe.
func TestGatewayForgetAndMovedReset(t *testing.T) {
	var nilGW *gateway
	nilGW.forget()
	if nilGW.settling(time.Now()) {
		t.Errorf("nil gateway reported settling")
	}

	gw := newGwWorld()
	g := gw.watch()
	gw.step(g)
	if !g.gwSeen {
		t.Fatalf("expected gwSeen after healthy step")
	}

	ssid := "Old"
	w := &Watch{
		network: func(context.Context) (string, bool) { return ssid, true },
		renew:   func() {},
		say:     func(string, ...any) {},
		gw:      g,
	}
	w.moved(context.Background())
	if !g.gwSeen {
		t.Fatalf("initial network record cleared gwSeen")
	}
	ssid = "Main"
	w.moved(context.Background())
	if g.gwSeen || g.associated || g.phase != gwIdle {
		t.Errorf("moving to another network did not forget gateway state: seen=%v assoc=%v phase=%v", g.gwSeen, g.associated, g.phase)
	}
}

// A roam to another access point during the escalation starts the evidence over: the new access
// point's gateway has not answered yet, so nothing more is done there, and the back-off is kept
// (#1040 review: AP1 answered, missed, was reassociated; AP2 never answered).
func TestGatewayRoamStartsOver(t *testing.T) {
	gw := newGwWorld()
	g := gw.watch()
	gw.step(g)
	gw.run(g, settle)

	gw.gwUp = false
	gw.run(g, 3*every) // three misses on AP1 -> reassociate
	if gw.reassocs != 1 {
		t.Fatalf("reassocs = %d, want 1", gw.reassocs)
	}
	gw.bssid = "02:00:00:00:00:02" // the reassociation landed on AP2, whose gateway never answers
	gw.run(g, 3*settle)
	if gw.restarts != 0 || gw.reassocs != 1 {
		t.Fatalf("acted on AP2 whose gateway never answered: reassocs=%d restarts=%d", gw.reassocs, gw.restarts)
	}
	if g.phase != gwIdle {
		t.Errorf("phase = %v after the roam, want idle", g.phase)
	}
}

// A board with no Wi-Fi restart (wifi.ErrNoRestart) goes back to watching, with the back-off, and
// never reports itself as having restarted Wi-Fi.
func TestGatewayNoRestartBoardBacksOffQuietly(t *testing.T) {
	gw := newGwWorld()
	g := gw.watch()
	g.restart = func(context.Context) error { gw.restarts++; return wifi.ErrNoRestart }
	gw.step(g)
	gw.run(g, settle)

	gw.gwUp = false
	gw.run(g, 3*every)
	gw.run(g, settle)
	gw.step(g)
	if gw.restarts != 1 {
		t.Fatalf("restart asked %d times, want 1", gw.restarts)
	}
	if g.phase != gwIdle || !g.restartedAt.IsZero() {
		t.Errorf("after ErrNoRestart: phase=%v restartedAt=%v, want idle and zero", g.phase, g.restartedAt)
	}
	if !g.notTill.After(gw.now) {
		t.Errorf("no back-off after ErrNoRestart")
	}
	gw.run(g, 2*settle)
	if n := gw.countMsg("wifi: gateway still unreachable after restarting Wi-Fi"); n != 0 {
		t.Errorf("reported a restart that never happened (%d times)", n)
	}
	if gw.reassocs != 1 {
		t.Errorf("reassociated again inside the back-off: %d", gw.reassocs)
	}
}
