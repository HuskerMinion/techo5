package wifiwatch

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"
)

// offWorld is what the watcher for a link that stays off sees, set by the test.
type offWorld struct {
	now       time.Time
	joined    bool
	state     string
	keeper    bool
	onPurpose bool
	saved     bool
	gateway   bool
	askErr    error
	did       []string // what was done and when, from the start: "ask 3m0s", "restart 5m0s"
	start     time.Time
	said      []string
}

func newOffWorld() *offWorld {
	at := time.Date(2026, 12, 30, 14, 0, 0, 0, time.UTC)
	return &offWorld{now: at, start: at, state: "disconnected", saved: true}
}

func (ow *offWorld) watch() *offline {
	act := func(what string) { ow.did = append(ow.did, what+" "+ow.now.Sub(ow.start).String()) }
	return &offline{
		now:         func() time.Time { return ow.now },
		link:        func(context.Context) (bool, string) { return ow.joined, ow.state },
		keeper:      func() bool { return ow.keeper },
		onPurpose:   func() bool { return ow.onPurpose },
		saved:       func() bool { return ow.saved },
		gatewayUp:   func(context.Context) bool { return ow.gateway },
		reassociate: func(context.Context) error { act("ask"); return ow.askErr },
		restart:     func(context.Context) error { act("restart"); return nil },
		record:      func(context.Context, string) {},
		say:         func(msg string, _ ...any) { ow.said = append(ow.said, msg) },
		wait:        offFirstWait,
	}
}

// run looks every 30 seconds for d.
func (ow *offWorld) run(o *offline, d time.Duration) {
	for end := ow.now.Add(d); ow.now.Before(end); ow.now = ow.now.Add(every) {
		o.look(context.Background())
	}
}

func (ow *offWorld) want(t *testing.T, did ...string) {
	t.Helper()
	if !slices.Equal(ow.did, did) {
		t.Fatalf("did %q, want %q", ow.did, did)
	}
}

// The unit that stayed off for 53 minutes, until it was unplugged: the supplicant is asked first, then
// started again, then again with the wait doubling to an hour.
func TestALinkThatStaysOffIsBroughtBackInSteps(t *testing.T) {
	ow := newOffWorld()
	o := ow.watch()
	ow.run(o, 3*time.Minute)
	ow.want(t)
	ow.run(o, 4*time.Hour)
	ow.want(t, "ask 3m0s", "restart 5m0s", "restart 15m0s", "restart 35m0s", "restart 1h15m0s", "restart 2h15m0s", "restart 3h15m0s")
}

// A link that comes back ends it, and is said once; one that drops again straight away keeps the wait
// it had, and one that has stayed up starts it over.
func TestALinkThatComesBackEndsIt(t *testing.T) {
	ow := newOffWorld()
	o := ow.watch()
	ow.run(o, 6*time.Minute) // asked at 3, restarted at 5
	ow.joined = true
	ow.run(o, time.Minute)
	if n := strings.Count(strings.Join(ow.said, "\n"), "wifi: joined again"); n != 1 {
		t.Errorf("said %d times that the link is back, want once: %q", n, ow.said)
	}
	ow.joined = false
	ow.run(o, 7*time.Minute) // to 14
	ow.want(t, "ask 3m0s", "restart 5m0s")
	ow.run(o, 4*time.Minute) // to 18
	ow.want(t, "ask 3m0s", "restart 5m0s", "ask 15m0s", "restart 17m0s")

	ow.joined = true
	ow.run(o, steadyHA+every)
	if o.wait != offFirstWait || !o.notTill.IsZero() {
		t.Errorf("a link that stayed up kept the wait: %v, not till %v", o.wait, o.notTill)
	}
}

// A supplicant that is gone cannot be asked: a new one is started right away.
func TestNoSupplicantIsStartedWithoutWaiting(t *testing.T) {
	ow := newOffWorld()
	ow.state, ow.askErr = "no supplicant", errors.New("wpa_cli reassociate: exit status 255")
	ow.run(ow.watch(), 5*time.Minute)
	ow.want(t, "ask 3m0s", "restart 3m0s")
}

func TestItLeavesALinkAloneThatIsNotItsBusiness(t *testing.T) {
	for _, tc := range []struct {
		name string
		set  func(*offWorld)
	}{
		{"a board with the network keeper", func(ow *offWorld) { ow.keeper = true }},
		{"quiet hours, a setup or the hotspot", func(ow *offWorld) { ow.onPurpose = true }},
		{"no network saved", func(ow *offWorld) { ow.saved = false }},
		{"the interface turned off", func(ow *offWorld) { ow.state = "interface_disabled" }},
		{"a supplicant that does not answer on a link that works", func(ow *offWorld) { ow.state, ow.gateway = "no supplicant", true }},
		{"a link that is up", func(ow *offWorld) { ow.joined = true }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ow := newOffWorld()
			tc.set(ow)
			ow.run(ow.watch(), 3*time.Hour)
			ow.want(t)
		})
	}
}

// Off on purpose does not count toward the time off: the supplicant gets its three minutes once quiet
// hours or a setup are over. One that starts while the gateway is being asked stops the step.
func TestTimeOffOnPurposeIsNotCounted(t *testing.T) {
	ow := newOffWorld()
	o := ow.watch()
	ow.onPurpose = true
	ow.run(o, time.Hour)
	ow.onPurpose = false
	ow.run(o, 3*time.Minute)
	ow.want(t)
	o.gatewayUp = func(context.Context) bool { ow.onPurpose = true; return false }
	ow.run(o, time.Hour)
	ow.want(t)
}

// Only the Dots' builds have it: everywhere else the boot scripts' keeper does this.
func TestOnlyTheDotsBringALinkBack(t *testing.T) {
	if got := New().of != nil; got != refreshAfterReassociate {
		t.Errorf("a watcher for a link that stays off: %v, on a Dot build: %v", got, refreshAfterReassociate)
	}
}
