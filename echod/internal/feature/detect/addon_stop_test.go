package detect

import (
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/feature/phone"
	"github.com/HuskerMinion/techo5/echod/internal/lib/wake"
)

// An add-on's "<word>, stop" (wake.report with stop) is TECHO5's stop word only right after a wake of
// that word it accepted: refused for another word, before or more than 2 s after the wake, with
// nothing sounding, while muted, in a call, a camera talk-back or takes, and a second time for one
// wake. Accepted, it goes to voice.Interrupt as the stop word does.
func TestReportAddonStop(t *testing.T) {
	d, _ := newAddonDetectRig(t)
	d.lib.SetAddonWords([]wake.Model{
		{ID: "addon_w_alexa", Phrase: "Alexa (Wake)", Kind: wake.KindAddon, Addon: "w"},
		{ID: "addon_w_echo", Phrase: "Echo (Wake)", Kind: wake.KindAddon, Addon: "w"},
	})
	d.load([]string{"addon_w_alexa", "addon_w_echo"})

	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	var (
		muted, softCut, talkBack, takesHeld, sounding bool
		phoneSt                                       = phone.State{Phase: phone.Idle}
		interrupts                                    int
	)
	d.addonGates = &addonWakeGates{
		now:          func() time.Time { return now },
		muted:        func() bool { return muted },
		softwareCut:  func() bool { return softCut },
		listening:    func() bool { return false },
		turnOpen:     func() bool { return false },
		canAnswer:    func(int) bool { return true },
		phoneState:   func() phone.State { return phoneSt },
		farEnd:       func() bool { return false },
		farAudible:   func() bool { return false },
		nearOverEcho: func() bool { return false },
		talkBack:     func() bool { return talkBack },
		ringing:      func() bool { return false },
		takes:        func() bool { return takesHeld },
		stopHang:     func() bool { return false },
		commands:     func() int { return 0 },
		wakeCrossed: func(int, float64, float64, time.Time, uint64, bool) uint64 {
			return 1
		},
		trigger:   func(int, time.Time, uint64, bool, func(open func())) {},
		sounding:  func() bool { return sounding },
		interrupt: func() { interrupts++ },
	}
	stop := func(word string, endSample uint64) (int, string) {
		t.Helper()
		return d.ReportAddonStop("w", word, endSample)
	}
	refused := func(what, word string, endSample uint64) {
		t.Helper()
		if slot, reason := stop(word, endSample); slot != 0 || reason == "" {
			t.Fatalf("%s: got (%d, %q), want a refusal", what, slot, reason)
		}
	}

	// Before any wake there is nothing for a stop to follow.
	sounding = true
	refused("no wake", "addon_w_alexa", 16000)

	const wakeEnd = 48000
	if slot, reason := d.ReportAddonWake("w", "addon_w_alexa", 1, 0, now, wakeEnd); slot != 1 || reason != "" {
		t.Fatalf("wake: got (%d, %q), want (1, \"\")", slot, reason)
	}

	// Wrong word: another word of the same add-on, selected but not the one that woke; a word of
	// another add-on; a word not selected at all.
	refused("wrong word", "addon_w_echo", wakeEnd+8000)
	if slot, _ := d.ReportAddonStop("impostor", "addon_w_alexa", wakeEnd+8000); slot != 0 {
		t.Fatal("accepted a stop from an add-on that does not own the word")
	}
	refused("unselected word", "addon_w_other", wakeEnd+8000)

	// Too early or too late: at or before the wake's end, or more than 2 s after it.
	refused("at the wake's end", "addon_w_alexa", wakeEnd)
	refused("before the wake's end", "addon_w_alexa", wakeEnd-320)
	refused("too late", "addon_w_alexa", wakeEnd+addonStopWindow+1)

	// Nothing sounding: "Alexa, stop the timer" stays a request.
	sounding = false
	refused("nothing sounding", "addon_w_alexa", wakeEnd+8000)
	sounding = true

	// Muted, SoftwareCut, in a call, camera talk-back, takes.
	muted = true
	refused("muted", "addon_w_alexa", wakeEnd+8000)
	muted = false
	softCut = true
	refused("software cut", "addon_w_alexa", wakeEnd+8000)
	softCut = false
	phoneSt = phone.State{Phase: phone.Talking}
	refused("in a call", "addon_w_alexa", wakeEnd+8000)
	phoneSt = phone.State{Phase: phone.Idle, Waiting: true}
	refused("call waiting to be dialed", "addon_w_alexa", wakeEnd+8000)
	phoneSt = phone.State{Phase: phone.Idle}
	talkBack = true
	refused("camera talk-back", "addon_w_alexa", wakeEnd+8000)
	talkBack = false
	takesHeld = true
	refused("takes", "addon_w_alexa", wakeEnd+8000)
	takesHeld = false

	if interrupts != 0 {
		t.Fatalf("a refused stop interrupted %d times", interrupts)
	}

	// Accepted at the window's edge, as the stop word.
	if slot, reason := stop("addon_w_alexa", wakeEnd+addonStopWindow); slot != 1 || reason != "" {
		t.Fatalf("stop: got (%d, %q), want (1, \"\")", slot, reason)
	}
	if interrupts != 1 {
		t.Fatalf("interrupts = %d, want 1", interrupts)
	}

	// One stop per wake.
	refused("second stop for one wake", "addon_w_alexa", wakeEnd+addonStopWindow+160)
	if interrupts != 1 {
		t.Fatalf("interrupts = %d after a second stop, want 1", interrupts)
	}

	// A wake of the other word replaces the one a stop may follow.
	now = now.Add(Refractory)
	if slot, reason := d.ReportAddonWake("w", "addon_w_alexa", 1, 0, now, 96000); slot != 1 || reason != "" {
		t.Fatalf("second wake: got (%d, %q)", slot, reason)
	}
	if slot, reason := d.ReportAddonWake("w", "addon_w_echo", 1, 0, now, 97600); slot != 2 || reason != "" {
		t.Fatalf("echo wake: got (%d, %q)", slot, reason)
	}
	refused("stop for a word whose wake was replaced", "addon_w_alexa", 99200)
	if slot, reason := stop("addon_w_echo", 99200); slot != 2 || reason != "" {
		t.Fatalf("echo stop: got (%d, %q), want (2, \"\")", slot, reason)
	}
}
