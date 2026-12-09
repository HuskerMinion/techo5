package nearest

import (
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/feature/announce"
)

// confirmBelow sets confirming and Confirm below nearest-device score for one test, and puts both back.
func confirmBelow(t *testing.T, confirm bool, below int) {
	t.Helper()
	set := func(c bool, b int) {
		if err := config.Set().OnHA().Confirm(c); err != nil {
			t.Fatal(err)
		}
		if err := config.Set().OnHA().ConfirmBelowScore(b); err != nil {
			t.Fatal(err)
		}
	}
	set(confirm, below)
	t.Cleanup(func() { set(false, 0) })
}

// A wake this device wins with a score under the setting is handed over to be asked about (#503), with
// when it was heard; one over it, or with the setting off or confirming off, opens as before.
func TestAFaintWinIsAskedAbout(t *testing.T) {
	cases := []struct {
		name    string
		confirm bool
		below   int
		score   float64
		slot    int
		asked   bool
	}{
		{"under the setting", true, 8, 3.7, 0, true},
		{"over it", true, 8, 14.3, 0, false},
		{"at it", true, 8, 8, 0, false},
		{"setting off", true, 0, 3.7, 0, false},
		{"confirming off", false, 8, 3.7, 0, false},
		{"the second wake word", true, 8, 3.7, 1, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := newHouse(t)
			confirmBelow(t, tc.confirm, tc.below)
			h.n.score = func() float64 { return tc.score }
			heard := h.now
			h.n.Woke(tc.slot)
			h.wait(300 * time.Millisecond)
			if tc.asked {
				if len(h.faint) != 1 || len(h.opened) != 0 || !h.faint[0].Equal(heard) {
					t.Fatalf("asked %v, opened %v; want asked once from %v", h.faint, h.opened, heard)
				}
				return
			}
			if len(h.faint) != 0 || len(h.opened) != 1 {
				t.Fatalf("asked %v, opened %v; want opened once", h.faint, h.opened)
			}
		})
	}
}

// The offset leans the decision between devices, not how clearly this one heard the word: a device with
// +6 dB that heard it at 4 is still faint, and one with -6 that heard it at 12 is not.
func TestAFaintWinIgnoresTheOffset(t *testing.T) {
	for _, tc := range []struct {
		offset int
		clear  float64
		asked  bool
	}{{6, 4, true}, {-6, 12, false}} {
		h := newHouse(t)
		confirmBelow(t, true, 8)
		if err := config.Set().Nearest().Offset(tc.offset); err != nil {
			t.Fatal(err)
		}
		h.n.score = func() float64 { return tc.clear }
		h.n.Woke(0)
		h.wait(300 * time.Millisecond)
		if asked := len(h.faint) == 1; asked != tc.asked || len(h.faint)+len(h.opened) != 1 {
			t.Errorf("heard at %v with %+d dB against 8: asked %v, opened %v", tc.clear, tc.offset, h.faint, h.opened)
		}
	}
}

// Losing to a device that heard it better is unchanged: neither asked about nor opened.
func TestAFaintLossIsNotAskedAbout(t *testing.T) {
	h := newHouse(t)
	confirmBelow(t, true, 8)
	h.n.score = func() float64 { return 3 }
	h.n.Woke(0)
	h.claimFrom("Kitchen", 20)
	h.wait(300 * time.Millisecond)
	if len(h.faint) != 0 || len(h.opened) != 0 {
		t.Fatalf("beaten: asked %v, opened %v", h.faint, h.opened)
	}
}

// With nobody to compare with there is no score, and the wake opens at once as it always has.
func TestAFaintWakeWithNobodyToAskOpensAtOnce(t *testing.T) {
	h := newHouse(t)
	confirmBelow(t, true, 8)
	h.n.score = func() float64 { return 1 }
	h.n.peers = func() []announce.Peer { return nil }
	h.n.Woke(0)
	if h.at0 != 1 || len(h.faint) != 0 {
		t.Fatalf("alone: at once %d, asked %v", h.at0, h.faint)
	}
}

// A faint win waits on Home Assistant before it is this device's answer (#944): a clearer device's claim
// that comes meanwhile, after this device decided, is accepted and kept rather than told the word was
// answered here, and at Home Assistant's yes this device steps aside for it.
func TestAFaintWinAcceptsABetterClaimAndStepsAside(t *testing.T) {
	h := newHouse(t)
	confirmBelow(t, true, 8)
	h.n.score = func() float64 { return 2 }
	heard := h.now
	h.n.Woke(0)
	h.wait(300 * time.Millisecond)
	if len(h.faint) != 1 {
		t.Fatalf("asked %v, want the faint win asked about", h.faint)
	}
	h.now = h.now.Add(50 * time.Millisecond)
	if h.claimFrom("Lounge", 18) {
		t.Fatal("a faint win still waiting on home assistant turned a better claim away as answered here")
	}
	h.n.mu.Lock()
	kept := len(h.n.others)
	h.n.mu.Unlock()
	if kept != 1 {
		t.Fatalf("kept %d claims, want the better one kept", kept)
	}
	h.now = h.now.Add(600 * time.Millisecond)
	by, theirs, beaten := h.n.BeatenSince(heard)
	if !beaten || by != "Lounge" || theirs != 18 {
		t.Fatalf("at home assistant's yes: beaten %v by %q at %v, want beaten by Lounge at 18", beaten, by, theirs)
	}
	// Stepped aside, it does not tell a later claim the word was answered here.
	if h.claimFrom("Kitchen", 10) {
		t.Error("told a later claim the word was answered here after stepping aside")
	}
}

// A faint win that no device beat is answered at Home Assistant's yes, as before, and from then on a later
// claim for the word is told it was answered here.
func TestAFaintWinNobodyBeatAnswers(t *testing.T) {
	h := newHouse(t)
	confirmBelow(t, true, 8)
	h.n.score = func() float64 { return 5 }
	heard := h.now
	h.n.Woke(0)
	h.claimFrom("Kitchen", 3)
	h.wait(300 * time.Millisecond)
	if len(h.faint) != 1 {
		t.Fatalf("asked %v, want the faint win asked about", h.faint)
	}
	h.now = h.now.Add(50 * time.Millisecond)
	if h.claimFrom("Hall", 4) {
		t.Fatal("a worse claim was turned away before home assistant said yes")
	}
	h.now = h.now.Add(400 * time.Millisecond)
	if by, _, beaten := h.n.BeatenSince(heard); beaten {
		t.Fatalf("beaten by %q with no better claim", by)
	}
	if !h.claimFrom("Hall", 4) {
		t.Error("a claim after home assistant's yes was not told the word was answered here")
	}
}

// A faint win that opens without being asked (Home Assistant away) is answered here at once.
func TestAFaintWinOpenedWithoutAskingIsAnswered(t *testing.T) {
	h := newHouse(t)
	confirmBelow(t, true, 8)
	h.n.score = func() float64 { return 2 }
	heard := h.now
	h.n.Woke(0)
	h.wait(300 * time.Millisecond)
	h.n.FaintAnswered(heard)
	if !h.claimFrom("Lounge", 18) {
		t.Error("a faint win that opened was not held as answered here")
	}
	// Answered already, Home Assistant's yes (were there one) does not take it back.
	if _, _, beaten := h.n.BeatenSince(heard); beaten {
		t.Error("an answered wake was beaten afterwards")
	}
}

// A clear win is answered at once, as before: a later better claim is told so.
func TestAClearWinIsNotProvisional(t *testing.T) {
	h := newHouse(t)
	confirmBelow(t, true, 8)
	h.n.score = func() float64 { return 12 }
	heard := h.now
	h.n.Woke(0)
	h.wait(300 * time.Millisecond)
	if len(h.opened) != 1 || !h.claimFrom("Lounge", 18) {
		t.Fatalf("opened %v; a clear win must turn a later claim away", h.opened)
	}
	if _, _, beaten := h.n.BeatenSince(heard); beaten {
		t.Error("a clear win was weighed again")
	}
}

// A device telling this one it had already answered while Home Assistant was asked beats the faint win.
func TestAFaintWinToldAnsweredElsewhereStepsAside(t *testing.T) {
	h := newHouse(t)
	confirmBelow(t, true, 8)
	h.n.score = func() float64 { return 3 }
	heard := h.now
	h.n.Woke(0)
	h.wait(300 * time.Millisecond)
	h.n.mu.Lock()
	mine := h.n.mine
	h.n.mu.Unlock()
	h.n.answeredElsewhere(mine, "Lounge")
	if by, _, beaten := h.n.BeatenSince(heard); !beaten || by != "Lounge" {
		t.Fatalf("beaten=%v by %q, want beaten by Lounge", beaten, by)
	}
}

// A better claim that came in before a faint win opened without being asked keeps it from opening.
func TestAFaintWinOpenedWithoutAskingStillStepsAside(t *testing.T) {
	h := newHouse(t)
	confirmBelow(t, true, 8)
	h.n.score = func() float64 { return 2 }
	heard := h.now
	h.n.Woke(0)
	h.wait(300 * time.Millisecond)
	h.now = h.now.Add(50 * time.Millisecond)
	h.claimFrom("Lounge", 18)
	if by, _, beaten := h.n.FaintAnswered(heard); !beaten || by != "Lounge" {
		t.Fatalf("beaten=%v by %q, want beaten by Lounge", beaten, by)
	}
}
