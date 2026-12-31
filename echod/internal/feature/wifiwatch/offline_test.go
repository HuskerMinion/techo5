package wifiwatch

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/lib/wifi"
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
	restarted error
	carrier   bool
	addressed bool
	ha        bool
	stream    bool
	traffic   bool // packets keep coming in
	packets   uint64
	did       []string // what was done and when, from the start: "ask 3m0s", "restart 5m0s"
	others    int      // access points of the network heard
	pinned    bool
	answers   int // which of them lets it in when pinned to, counted from 1; none is 0
	start     time.Time
	said      []string
}

func newOffWorld() *offWorld {
	at := time.Date(2026, 12, 30, 14, 0, 0, 0, time.UTC)
	return &offWorld{now: at, start: at, state: "disconnected", saved: true, restarted: errors.New("exit status 1")}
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
		reassociate: func(context.Context) error { act("ask"); ow.pinned = false; return ow.askErr },
		restart:     func(context.Context) error { act("restart"); ow.pinned = false; return ow.restarted },
		pinned:      func() bool { return ow.pinned },
		unpin:       func(context.Context) error { act("unpin"); ow.pinned = false; return nil },
		pinNext: func(_ context.Context, tried map[string]bool) (wifi.AP, error) {
			n := len(tried) + 1
			if n > ow.others {
				return wifi.AP{}, wifi.ErrNoOther
			}
			tried[strconv.Itoa(n)] = true
			act("pin " + strconv.Itoa(n))
			ow.joined, ow.pinned = n == ow.answers, true
			return wifi.AP{Freq: 5180, Signal: -55}, nil
		},
		carrier:     func() bool { return ow.carrier },
		addressed:   func() bool { return ow.addressed },
		haConnected: func() bool { return ow.ha },
		streaming:   func() bool { return ow.stream },
		received: func() uint64 {
			if ow.traffic {
				ow.packets++
			}
			return ow.packets
		},
		record: func(context.Context, string) {},
		say:    func(msg string, _ ...any) { ow.said = append(ow.said, msg) },
		wait:   offFirstWait,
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

// Everything look calls is there on a device too, not only in offWorld.
func TestNewOfflineIsWhole(t *testing.T) {
	v := reflect.ValueOf(newOffline()).Elem()
	for i := range v.NumField() {
		if f := v.Field(i); f.Kind() == reflect.Func && f.IsNil() {
			t.Errorf("newOffline leaves %s out", v.Type().Field(i).Name)
		}
	}
}

// The access point the driver insists on never answers: the others are tried one by one, and the link is
// kept to the one that answers. Gone for a minute, that one is let go of, and the steps start from there.
func TestASilentAccessPointIsGoneAround(t *testing.T) {
	ow := newOffWorld()
	ow.others, ow.answers = 3, 2
	o := ow.watch()
	ow.run(o, 30*time.Minute)
	ow.want(t, "ask 3m0s", "pin 1 5m0s", "pin 2 6m0s")
	if !ow.pinned {
		t.Error("the link is not kept to the one that answered")
	}
	ow.joined, ow.others = false, 0
	ow.run(o, 10*time.Minute) // off from 30
	ow.want(t, "ask 3m0s", "pin 1 5m0s", "pin 2 6m0s", "unpin 31m0s", "ask 33m0s", "restart 35m0s")
}

// With none answering the supplicant is started again, and each round after it tries them again, a few
// at most.
func TestEveryRoundTriesTheAccessPointsAgain(t *testing.T) {
	ow := newOffWorld()
	ow.others = 9
	o := ow.watch()
	ow.run(o, 25*time.Minute)
	ow.want(t, "ask 3m0s", "pin 1 5m0s", "pin 2 6m0s", "pin 3 7m0s", "pin 4 8m0s", "restart 9m0s",
		"pin 1 19m0s", "pin 2 20m0s", "pin 3 21m0s", "pin 4 22m0s", "restart 23m0s")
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

	// The new one is asked for the network's access points before the back-off, once.
	ow = newOffWorld()
	ow.state, ow.askErr = "no supplicant", errors.New("wpa_cli reassociate: exit status 255")
	ow.others, ow.answers = 2, 2
	ow.run(ow.watch(), 20*time.Minute)
	ow.want(t, "ask 3m0s", "restart 3m0s", "pin 1 5m0s", "pin 2 6m0s")

	ow = newOffWorld()
	ow.state, ow.askErr = "no supplicant", errors.New("wpa_cli reassociate: exit status 255")
	ow.run(ow.watch(), 30*time.Minute)
	ow.want(t, "ask 3m0s", "restart 3m0s", "restart 5m0s", "restart 15m0s")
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
		{"a gateway that answers with a supplicant that does not, on a link that works", func(ow *offWorld) { ow.state, ow.gateway = "no supplicant", true }},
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
// hours or a setup are over. One that begins during a step (wifi.ErrHeld) ends it, with no restart after
// a failed ask, and starts the count over.
func TestTimeOffOnPurposeIsNotCounted(t *testing.T) {
	ow := newOffWorld()
	o := ow.watch()
	ow.onPurpose = true
	ow.run(o, time.Hour)
	ow.onPurpose = false
	ow.run(o, 3*time.Minute)
	ow.want(t)
	ow.askErr = wifi.ErrHeld
	ow.run(o, every)
	if len(ow.did) != 1 || !strings.HasPrefix(ow.did[0], "ask") || !o.offAt.IsZero() {
		t.Fatalf("did %q, off since %v; want one ask and the count over", ow.did, o.offAt)
	}
	ow.did, ow.askErr, ow.restarted = nil, nil, wifi.ErrHeld
	ow.run(o, 5*time.Minute+every)
	if len(ow.did) != 2 || !o.offAt.IsZero() || o.wait != offFirstWait || !o.notTill.Before(ow.now) {
		t.Fatalf("did %q, off since %v, wait %v; want an ask and a restart that counts for nothing", ow.did, o.offAt, o.wait)
	}
}

// wpa_cli that fails says nothing of the link: one the kernel has associated, that takes in packets and
// has an address (an IPv6 network, a router that answers no ping) or something using it, is left alone.
func TestALinkThatWorksIsLeftAloneWhateverWpaCliSays(t *testing.T) {
	for _, tc := range []struct {
		name string
		set  func(*offWorld)
	}{
		{"an address", func(ow *offWorld) { ow.addressed = true }},
		{"Home Assistant connected", func(ow *offWorld) { ow.ha = true }},
		{"a stream, with the supplicant saying otherwise", func(ow *offWorld) { ow.stream, ow.state = true, "scanning" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ow := newOffWorld()
			ow.state, ow.askErr = wifi.Unreadable, errors.New("wpa_cli: timed out")
			ow.carrier, ow.traffic = true, true
			tc.set(ow)
			ow.run(ow.watch(), 3*time.Hour)
			ow.want(t)
		})
	}
}

// What a dead link leaves behind does not keep it from being brought back.
func TestLeftoversOfALinkDoNotStopIt(t *testing.T) {
	for _, tc := range []struct {
		name string
		set  func(*offWorld)
		ask  string
	}{
		{"an address and a connection with no carrier", func(ow *offWorld) { ow.addressed, ow.ha, ow.traffic = true, true, true }, "ask 3m0s"},
		{"an old address while the supplicant tries to join", func(ow *offWorld) { ow.carrier, ow.addressed, ow.traffic = true, true, true }, "ask 3m0s"},
		{"a connection with nothing coming in", func(ow *offWorld) { ow.carrier, ow.ha, ow.state = true, true, wifi.Unreadable }, "ask 10m0s"},
		{"an old connection while the supplicant tries to join", func(ow *offWorld) { ow.carrier, ow.ha, ow.traffic = true, true, true }, "ask 10m0s"},
		{"an address with nothing coming in", func(ow *offWorld) { ow.carrier, ow.addressed, ow.state = true, true, wifi.Unreadable }, "ask 10m0s"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ow := newOffWorld()
			tc.set(ow)
			ow.run(ow.watch(), 11*time.Minute)
			if len(ow.did) == 0 || ow.did[0] != tc.ask {
				t.Fatalf("did %q, want %q first", ow.did, tc.ask)
			}
		})
	}
}

// A restart that brought the link up does not make the next wait longer.
func TestARestartThatWorkedDoesNotGrowTheWait(t *testing.T) {
	ow := newOffWorld()
	ow.restarted = nil
	o := ow.watch()
	ow.run(o, 6*time.Minute)
	ow.want(t, "ask 3m0s", "restart 5m0s")
	if o.wait != offFirstWait {
		t.Errorf("the wait grew to %v", o.wait)
	}
}

// The watcher goes by the same connection and streams as the others.
func TestItIsToldOfHomeAssistantAndStreams(t *testing.T) {
	w := New()
	if w.of == nil {
		t.Skip("not a Dot build")
	}
	ha, stream := false, false
	w.haConnected, w.streaming = func() bool { return ha }, func() bool { return stream }
	ha = true
	if !w.of.haConnected() || w.of.streaming() {
		t.Error("Home Assistant connected is not told as that")
	}
	ha, stream = false, true
	if w.of.haConnected() || !w.of.streaming() {
		t.Error("a stream is not told as that")
	}
}

// Only the Dots' builds have it: everywhere else the boot scripts' keeper does this.
func TestOnlyTheDotsBringALinkBack(t *testing.T) {
	if got := New().of != nil; got != refreshAfterReassociate {
		t.Errorf("a watcher for a link that stays off: %v, on a Dot build: %v", got, refreshAfterReassociate)
	}
}
