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

// addonStopRig is a Detect with one add-on word selected and every gate open, for the stop's own tests.
func addonStopRig(t *testing.T) (d *Detect, now *time.Time, ringing, takesHeld *bool, interrupts *int) {
	t.Helper()
	d, _ = newAddonDetectRig(t)
	d.lib.SetAddonWords([]wake.Model{{ID: "addon_w_alexa", Phrase: "Alexa (Wake)", Kind: wake.KindAddon, Addon: "w"}})
	d.load([]string{"addon_w_alexa"})
	at := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	now, ringing, takesHeld, interrupts = &at, new(bool), new(bool), new(int)
	d.addonGates = &addonWakeGates{
		now:          func() time.Time { return *now },
		muted:        func() bool { return false },
		softwareCut:  func() bool { return false },
		listening:    func() bool { return false },
		turnOpen:     func() bool { return false },
		canAnswer:    func(int) bool { return true },
		phoneState:   func() phone.State { return phone.State{Phase: phone.Idle} },
		farEnd:       func() bool { return false },
		farAudible:   func() bool { return false },
		nearOverEcho: func() bool { return false },
		talkBack:     func() bool { return false },
		ringing:      func() bool { return *ringing },
		takes:        func() bool { return *takesHeld },
		stopHang:     func() bool { return false },
		commands:     func() int { return 0 },
		wakeCrossed:  func(int, float64, float64, time.Time, uint64, bool) uint64 { return 1 },
		trigger:      func(int, time.Time, uint64, bool, func(open func())) {},
		sounding:     func() bool { return true },
		interrupt:    func() { *interrupts++ },
	}
	return d, now, ringing, takesHeld, interrupts
}

// One "stop" heard both by TECHO5's stop word and by an add-on's engine interrupts once, whichever is
// first: two would end a ring and then pause the music under it. Over a second apart, both do.
func TestAddonStopAndStopWordInterruptOnce(t *testing.T) {
	d, now, _, _, interrupts := addonStopRig(t)
	wake := func(end uint64) {
		t.Helper()
		*now = now.Add(Refractory + time.Second)
		if slot, reason := d.ReportAddonWake("w", "addon_w_alexa", 1, 0, *now, end); slot != 1 {
			t.Fatalf("wake: got (%d, %q)", slot, reason)
		}
	}

	// The stop word first: the add-on's stop just after is refused, and its wake used up.
	wake(16000)
	if !d.ownStop() {
		t.Fatal("the stop word did not interrupt with no add-on stop before it")
	}
	*now = now.Add(stopOverlap - time.Millisecond)
	if slot, _ := d.ReportAddonStop("w", "addon_w_alexa", 24000); slot != 0 || *interrupts != 0 {
		t.Fatalf("add-on stop just after the stop word: slot %d, %d interrupts, want refused", slot, *interrupts)
	}
	if slot, _ := d.ReportAddonStop("w", "addon_w_alexa", 24320); slot != 0 {
		t.Fatal("a refused overlapping stop left its wake for another stop")
	}

	// The add-on's stop first: the stop word just after does not interrupt again.
	wake(160000)
	if slot, reason := d.ReportAddonStop("w", "addon_w_alexa", 168000); slot != 1 || *interrupts != 1 {
		t.Fatalf("add-on stop: got (%d, %q), %d interrupts", slot, reason, *interrupts)
	}
	*now = now.Add(stopOverlap - time.Millisecond)
	if d.ownStop() {
		t.Fatal("the stop word interrupted again just after the add-on's stop")
	}

	// A second or more apart they are two stops.
	*now = now.Add(stopOverlap)
	if !d.ownStop() {
		t.Fatal("the stop word did not interrupt a second after the add-on's stop")
	}
	*now = now.Add(stopOverlap)
	wake(320000)
	if slot, reason := d.ReportAddonStop("w", "addon_w_alexa", 328000); slot != 1 || *interrupts != 2 {
		t.Fatalf("add-on stop over a second after the stop word: got (%d, %q), %d interrupts", slot, reason, *interrupts)
	}
}

// During takes an add-on's stop is refused, except to end a ring, as the stop word is (routeFor).
func TestAddonStopDuringTakesEndsOnlyARing(t *testing.T) {
	d, now, ringing, takesHeld, interrupts := addonStopRig(t)
	if slot, reason := d.ReportAddonWake("w", "addon_w_alexa", 1, 0, *now, 16000); slot != 1 {
		t.Fatalf("wake: got (%d, %q)", slot, reason)
	}
	*takesHeld = true
	if slot, _ := d.ReportAddonStop("w", "addon_w_alexa", 24000); slot != 0 || *interrupts != 0 {
		t.Fatal("a stop during takes with no ring was taken")
	}
	*ringing = true
	if slot, reason := d.ReportAddonStop("w", "addon_w_alexa", 24320); slot != 1 || *interrupts != 1 {
		t.Fatalf("a stop during takes over a ring: got (%d, %q), %d interrupts", slot, reason, *interrupts)
	}
}

// A wake that loses the command-word contest leaves no last wake behind for a stop to follow: the last
// wake is recorded only after the contest.
func TestAddonWakeLosingTheContestLeavesNoStop(t *testing.T) {
	d, now, _, _, interrupts := addonStopRig(t)
	d.contest.now = func() time.Time { return *now }
	d.contest.cmdAt, d.contest.cmdMargin = *now, 1
	if slot, _ := d.ReportAddonWake("w", "addon_w_alexa", 1, 0, *now, 16000); slot != 0 {
		t.Fatal("the wake won against a command word heard more surely")
	}
	d.addonMu.Lock()
	_, left := d.addonLastWake["w"]
	d.addonMu.Unlock()
	if left {
		t.Fatal("a wake refused in the command-word contest left a last wake behind")
	}
	if slot, _ := d.ReportAddonStop("w", "addon_w_alexa", 24000); slot != 0 || *interrupts != 0 {
		t.Fatal("a stop followed a wake refused in the command-word contest")
	}
}

// A vendor engine's "<word>, stop" reuses the same stopAfterWake gates, sounding check, one-stop-per-wake
// rule, and overlap suppression with TECHO5's own stop word as ReportAddonStop.
func TestReportVendorStop(t *testing.T) {
	d, _ := newAddonDetectRig(t)
	if err := d.engine.Use(0, wake.Model{ID: "vendor_alexa", Phrase: "Alexa (Amazon's engine)", Kind: wake.KindVendor}); err != nil {
		t.Fatal(err)
	}

	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	var (
		muted, softCut, talkBack, ringing, takesHeld, sounding bool
		phoneSt                                                = phone.State{Phase: phone.Idle}
		interrupts                                             int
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
		ringing:      func() bool { return ringing },
		takes:        func() bool { return takesHeld },
		stopHang:     func() bool { return false },
		commands:     func() int { return 0 },
		sounding:     func() bool { return sounding },
		interrupt:    func() { interrupts++ },
	}
	refused := func(what, id string) {
		t.Helper()
		if slot, reason := d.reportVendorStop(id); slot != 0 || reason == "" {
			t.Fatalf("%s: got (%d, %q), want refusal", what, slot, reason)
		}
	}

	// Refused without an accepted wake or for an unselected word.
	sounding = true
	refused("no wake", "vendor_alexa")
	refused("unselected word", "vendor_other")

	d.noteVendorWake("vendor_alexa")

	// Refused when nothing is sounding, muted, softwareCut, in a call, camera talk-back, or takes.
	sounding = false
	refused("nothing sounding", "vendor_alexa")
	sounding = true
	muted = true
	refused("muted", "vendor_alexa")
	muted = false
	softCut = true
	refused("software cut", "vendor_alexa")
	softCut = false
	phoneSt = phone.State{Phase: phone.Talking}
	refused("in a call", "vendor_alexa")
	phoneSt = phone.State{Phase: phone.Idle}
	talkBack = true
	refused("camera talk-back", "vendor_alexa")
	talkBack = false
	takesHeld = true
	refused("takes without ring", "vendor_alexa")
	takesHeld = false

	if interrupts != 0 {
		t.Fatalf("refused stops interrupted %d times", interrupts)
	}

	// Accepted while sounding -> interrupts once, then refuses a second stop for the same wake.
	if slot, reason := d.reportVendorStop("vendor_alexa"); slot != 1 || reason != "" {
		t.Fatalf("vendor stop: got (%d, %q), want (1, \"\")", slot, reason)
	}
	if interrupts != 1 {
		t.Fatalf("interrupts = %d, want 1", interrupts)
	}
	refused("second stop for one wake", "vendor_alexa")

	// Overlap with TECHO5's own stop word: right after vendor stop, ownStop does not interrupt again.
	now = now.Add(stopOverlap - time.Millisecond)
	if d.ownStop() {
		t.Fatal("ownStop interrupted right after vendor stop")
	}
	now = now.Add(stopOverlap)
	if !d.ownStop() {
		t.Fatal("ownStop did not interrupt after stopOverlap")
	}
	// Right after ownStop, vendor stop is refused and consumes its wake.
	d.noteVendorWake("vendor_alexa")
	now = now.Add(stopOverlap - time.Millisecond)
	refused("vendor stop right after ownStop", "vendor_alexa")
	if interrupts != 1 {
		t.Fatalf("interrupts = %d after overlapping vendor stop, want 1", interrupts)
	}

	// Past vendorStopGrace, a stale wake is refused.
	now = now.Add(stopOverlap)
	d.noteVendorWake("vendor_alexa")
	now = now.Add(vendorStopGrace + time.Millisecond)
	refused("past vendorStopGrace", "vendor_alexa")

	// Unmute settle clears any pre-mute vendor wake.
	d.noteVendorWake("vendor_alexa")
	d.setAddonSettle(time.Second)
	refused("cleared by unmute settle", "vendor_alexa")

	// During takes with a ring sounding, vendor stop still ends the ring.
	d.noteVendorWake("vendor_alexa")
	takesHeld, ringing = true, true
	if slot, reason := d.reportVendorStop("vendor_alexa"); slot != 1 || reason != "" || interrupts != 2 {
		t.Fatalf("vendor stop during takes over ring: got (%d, %q), interrupts=%d", slot, reason, interrupts)
	}
}
