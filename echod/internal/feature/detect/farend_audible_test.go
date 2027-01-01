package detect

import (
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/feature/phone"
	"github.com/HuskerMinion/techo5/echod/internal/lib/wake"
)

// What a word heard during a call reads, as OnDetect, ReportAddonWake and hangUp put it together: the
// far end talking on the network, whether the echo reference can be trusted to follow the speaker, and
// whether the canceller is running. An idle canceller never reports near-end speech.
type farEndCase struct {
	name               string
	trusted, canceling bool
	blocks             bool // the far end keeps the word out
}

var farEndCases = []farEndCase{
	{"trusted reference, canceller idle (volume 0, #948)", true, false, false},
	{"trusted reference, far end in the speaker", true, true, true},
	{"Panel, canceller idle", false, false, true},
	{"Bluetooth sink, canceller idle", false, false, true},
	{"canceller switched off", false, false, true},
}

// A wake word during a call opens a turn while the far end talks and nothing of it plays here; where
// the reference cannot be trusted, or the far end is in the speaker, it is ignored as the far end's.
func TestWakeWordOnACallWithASilentSpeaker(t *testing.T) {
	for _, c := range farEndCases {
		audible := phone.FarEndAudibleIn(c.trusted, c.canceling)
		h := heard{phase: phone.Talking, callWake: true, farEnd: phone.FarEndBlocks(true, audible, false)}
		want := routeTurn
		if c.blocks {
			want = routeFarEnd
		}
		if got := routeFor(0, h); got != want {
			t.Errorf("%s: got route %d, want %d", c.name, got, want)
		}
	}
}

// The hang-up word hangs up while the far end talks and nothing of it plays here; with an idle canceller
// and a reference that cannot be trusted the far end holds it out as before (farEndHolds).
func TestHangUpWordWithASilentSpeaker(t *testing.T) {
	for _, c := range farEndCases {
		audible := phone.FarEndAudibleIn(c.trusted, c.canceling)
		// A canceller taking the far end off well, where it runs; nothing where it is idle.
		erle := 0.0
		if c.canceling {
			erle = 20
		}
		farEnd := farEndBlocks(audible, c.canceling, erle, false)
		if farEnd != c.blocks {
			t.Errorf("%s: far end blocks %v, want %v", c.name, farEnd, c.blocks)
		}
		if got := hangupHeard(phone.Talking, false, farEnd, false, false); got == c.blocks {
			t.Errorf("%s: hangs up %v, want %v", c.name, got, !c.blocks)
		}
	}
}

// An add-on's wake word reads the same gate, and only on a call. It never opens a turn during one,
// audible far end or not (docs/addon-wake-plan.md); with no call the far end is not asked about.
func TestAddonWakeReadsWhetherTheFarEndIsAudible(t *testing.T) {
	d, _ := newAddonDetectRig(t)
	d.lib.SetAddonWords([]wake.Model{{ID: "addon_w_alexa", Phrase: "Alexa (Wake)", Kind: wake.KindAddon, Addon: "w", Tail: true}})
	d.load([]string{"addon_w_alexa"})

	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	var (
		phoneSt      = phone.State{Phase: phone.Idle}
		audible      bool
		asked, woken int
	)
	no := func() bool { return false }
	d.addonGates = &addonWakeGates{
		now:          func() time.Time { return now },
		muted:        no,
		softwareCut:  no,
		listening:    no,
		turnOpen:     no,
		canAnswer:    func(int) bool { return true },
		phoneState:   func() phone.State { return phoneSt },
		farEnd:       func() bool { return true },
		farAudible:   func() bool { asked++; return audible },
		nearOverEcho: no,
		talkBack:     no,
		ringing:      no,
		takes:        no,
		stopHang:     no,
		commands:     func() int { return 0 },
		wakeCrossed: func(int, float64, float64, time.Time, uint64, bool) uint64 {
			woken++
			return uint64(woken)
		},
		trigger: func(int, time.Time, uint64, bool, func(func())) {},
	}

	phoneSt = phone.State{Phase: phone.Talking}
	for _, a := range []bool{true, false} {
		audible = a
		was := asked
		if slot, _ := d.ReportAddonWake("w", "addon_w_alexa", 0.9, 0.5, now, 1000); slot != 0 {
			t.Errorf("far end audible %v: an add-on word opened a turn during a call", a)
		}
		if asked != was+1 {
			t.Errorf("far end audible %v: asked %d times whether it is audible, want once", a, asked-was)
		}
	}

	phoneSt = phone.State{Phase: phone.Idle}
	was := asked
	if slot, reason := d.ReportAddonWake("w", "addon_w_alexa", 0.9, 0.5, now, 1000); slot == 0 {
		t.Errorf("no call: refused, %s", reason)
	}
	if asked != was {
		t.Error("no call: asked whether the far end is audible")
	}
}

// The hang-up word reads the far end as a wake word does: loud in the speaker's reference counts even once
// the far end's talking flag has let go, and nothing counts at a speaker the far end is not heard from.
func TestHangUpWordFarEndIncludesALoudReference(t *testing.T) {
	for _, c := range []struct {
		talking, refLoud, audible, want bool
	}{
		{false, false, true, false},
		{true, false, true, true},
		{false, true, true, true}, // the far end's own word playing after FarEndTalking let go (#948)
		{true, true, false, false},
	} {
		if got := hangupFarEnd(c.talking, c.refLoud, c.audible); got != c.want {
			t.Errorf("talking %v ref loud %v audible %v: far end %v, want %v", c.talking, c.refLoud, c.audible, got, c.want)
		}
		farEnd := farEndBlocks(hangupFarEnd(c.talking, c.refLoud, c.audible), true, 20, false)
		if got := hangupHeard(phone.Talking, false, farEnd, false, false); got == c.want {
			t.Errorf("talking %v ref loud %v audible %v: hangs up %v, want %v", c.talking, c.refLoud, c.audible, got, !c.want)
		}
	}
}
