package nearest

import (
	"testing"
	"time"
)

// A wake word said over this device's own reply, or while it thinks, takes the turn over, and so it is
// claimed, leading by overTurnLead (3 dB, #102): it wins a word another device barely heard or a near
// tie, and loses to one that heard it 3+ dB better. Heard over its own reply, it is opened as an
// interruption always was, never asked about as faint.
func TestAWakeOverAReplyIsClaimedWithALead(t *testing.T) {
	if overTurnLead != 3 {
		t.Fatalf("overTurnLead = %v, want 3", overTurnLead)
	}
	for _, c := range []struct {
		name   string
		theirs float64
		opened bool
	}{
		{"barely heard elsewhere", 1.1, true},
		{"near tie elsewhere", 4 + overTurnLead - 0.5, true},
		{"heard 3+ dB better elsewhere", 4 + overTurnLead + 0.5, false},
		{"heard clearly better elsewhere", 4 + overTurnLead + 1, false},
	} {
		h := newHouse(t)
		confirmBelow(t, true, 8)
		h.n.busy = func() bool { return true }
		h.n.interrupting = func() bool { return true }
		h.n.score = func() float64 { return 4 } // the word, over the device's own reply
		heard := h.now
		h.n.Woke(0)
		if h.at0 != 0 || len(h.sent) != 1 || h.sent[0].Score != 4+overTurnLead {
			t.Fatalf("%s: answered at once %d times, claims sent %+v; want one claim at %v", c.name, h.at0, h.sent, 4+overTurnLead)
		}
		h.claimFrom("Kitchen", c.theirs)
		h.wait(300 * time.Millisecond)
		if got := len(h.opened) == 1; got != c.opened || len(h.faint) != 0 {
			t.Errorf("%s: opened %v (asked about %d), want opened %v", c.name, got, len(h.faint), c.opened)
		}
		if c.opened && !h.opened[0].Equal(heard) {
			t.Errorf("%s: opened from %v, want from the word at %v", c.name, h.opened[0], heard)
		}
	}
}

// A wake word over this device's own reply that another device heard 3+ dB better ends the reply here
// (#737, #102): left playing, it talks over the other device's turn. Won, the reply is ended by the turn
// it opens, not by a cancel; and a turn that has finished by the end of the window has nothing to end. A
// wake word that is not over a turn cancels nothing.
func TestAWakeOverAReplyLostElsewhereEndsTheReply(t *testing.T) {
	for _, c := range []struct {
		name                string
		theirs              float64
		stillBusy, canceled bool
	}{
		{"heard 3+ dB better elsewhere", 4 + overTurnLead + 0.5, true, true},
		{"heard 3+ dB better elsewhere, the reply over by then", 4 + overTurnLead + 0.5, false, false},
		{"near tie won here", 4 + overTurnLead - 0.5, true, false},
		{"won here", 1.1, true, false},
	} {
		h := newHouse(t)
		busy := true
		h.n.busy = func() bool { return busy }
		h.n.interrupting = func() bool { return true }
		h.n.score = func() float64 { return 4 }
		canceled := 0
		h.n.cancel = func() { canceled++ }
		h.n.Woke(0)
		h.claimFrom("Kitchen", c.theirs)
		busy = c.stillBusy
		h.wait(300 * time.Millisecond)
		if got := canceled == 1; got != c.canceled || canceled > 1 {
			t.Errorf("%s: canceled %d times, want canceled %v", c.name, canceled, c.canceled)
		}
	}

	h := newHouse(t)
	canceled := 0
	h.n.cancel = func() { canceled++ }
	h.n.Woke(0)
	h.claimFrom("Kitchen", 40)
	h.wait(300 * time.Millisecond)
	if canceled != 0 {
		t.Errorf("idle, lost elsewhere: canceled %d times", canceled)
	}
}

// A repeat wake word while this device is listening is claimed with no lead (#102): if another device
// heard it clearly better, this device's listening turn ends quietly so the other device's turn is the
// only one.
func TestAWakeWhileListeningLostElsewhereEndsTheTurn(t *testing.T) {
	for _, c := range []struct {
		name                string
		stillBusy, canceled bool
	}{
		{"still listening", true, true},
		{"turn ended before decision", false, false},
	} {
		h := newHouse(t)
		busy := true
		h.n.busy = func() bool { return busy }
		h.n.score = func() float64 { return 4 }
		canceled := 0
		h.n.cancel = func() { canceled++ }
		h.n.Woke(0)
		if h.at0 != 0 || len(h.sent) != 1 || h.sent[0].Score != 4 {
			t.Fatalf("%s: answered at once %d times, claims %+v; want one claim at 4 (no lead)", c.name, h.at0, h.sent)
		}
		if len(h.chimes) != 0 {
			t.Fatalf("%s: chimed early %v while listening", c.name, h.chimes)
		}
		h.claimFrom("Kitchen", 10)
		busy = c.stillBusy
		h.wait(300 * time.Millisecond)
		if len(h.opened) != 0 {
			t.Errorf("%s: opened %v after losing to Kitchen", c.name, h.opened)
		}
		if got := canceled == 1; got != c.canceled || canceled > 1 {
			t.Errorf("%s: canceled %d times, want canceled %v", c.name, canceled, c.canceled)
		}
	}
}

// A repeat wake word while listening that this device wins keeps the turn running: cancel is not called,
// no early chime sounds, it is never asked about as faint, and it is passed on to the voice feature
// (which ignores a wake word while listening as part of what is being said, #102).
func TestAWakeWhileListeningWonHereKeepsTheTurn(t *testing.T) {
	h := newHouse(t)
	confirmBelow(t, true, 8)
	h.n.busy = func() bool { return true }
	h.n.score = func() float64 { return 4 }
	canceled := 0
	h.n.cancel = func() { canceled++ }
	heard := h.now
	h.n.Woke(0)
	if h.at0 != 0 || len(h.sent) != 1 || h.sent[0].Score != 4 {
		t.Fatalf("answered at once %d times, claims %+v; want one claim at 4", h.at0, h.sent)
	}
	h.claimFrom("Kitchen", 1)
	h.wait(300 * time.Millisecond)
	if canceled != 0 {
		t.Errorf("won while listening, yet canceled %d times", canceled)
	}
	if len(h.chimes) != 0 || len(h.faint) != 0 {
		t.Errorf("chimed %v, faint %v; want neither while listening", h.chimes, h.faint)
	}
	if len(h.opened) != 1 || !h.opened[0].Equal(heard) || !h.chimedAt[0].IsZero() {
		t.Errorf("opened %v (chimed %v), want passed on from %v with no early chime", h.opened, h.chimedAt, heard)
	}
}

// Gated, a running turn (listening or replying) ends only through the gate: a command word that beat the
// wake word here keeps the turn (#102).
func TestAGatedWakeOverAReplyLostElsewhereEndsTheReplyThroughTheGate(t *testing.T) {
	for _, interrupting := range []bool{true, false} {
		for _, through := range []bool{true, false} {
			h := newHouse(t)
			h.n.busy = func() bool { return true }
			h.n.interrupting = func() bool { return interrupting }
			h.n.score = func() float64 { return 4 }
			canceled := 0
			h.n.cancel = func() { canceled++ }
			h.n.WokeGated(0, h.now, func(open func()) {
				if through {
					open()
				}
			})
			h.claimFrom("Kitchen", 40)
			h.wait(300 * time.Millisecond)
			if want := map[bool]int{true: 1, false: 0}[through]; canceled != want {
				t.Errorf("interrupting %v, gate open %v: canceled %d times, want %d", interrupting, through, canceled, want)
			}
		}
	}
}

// The device that barely heard the word, idle in another room, stands down to the one being
// interrupted: its claim, lead and all, is the one every device weighs the same way, an older one too.
func TestTheDeviceBarelyHearingStandsDownToTheOneTalking(t *testing.T) {
	h := newHouse(t)
	h.n.score = func() float64 { return 1.1 }
	h.n.Woke(0)
	h.claimFrom("Kitchen", 4+overTurnLead) // the claim the talking device sends
	h.wait(300 * time.Millisecond)
	if len(h.opened) != 0 || h.at0 != 0 {
		t.Errorf("opened %d (at once %d): the faint device answered over the one talking", len(h.opened), h.at0)
	}
}

// A wake word that arrived as a new word during this device's own running turn and lost to another
// device must not be reported as "already answered", even within kept of the original wake word that
// opened the turn (#102).
func TestLostRepeatOverRunningTurnDoesNotReportAlreadyAnswered(t *testing.T) {
	for _, tc := range []struct {
		name         string
		interrupting bool
		clarity      float64
		theirs       float64
	}{
		{"listening", false, 4, 10},
		{"replying", true, 2.6, 6.0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newHouse(t)
			busy := false
			h.n.busy = func() bool { return busy }
			canceled := 0
			h.n.cancel = func() { canceled++ }

			// Original wake word opens the turn here.
			h.n.Woke(0)
			h.wait(300 * time.Millisecond)
			if len(h.opened) != 1 {
				t.Fatalf("original wake opened %d turns, want 1", len(h.opened))
			}

			// 1.5 s into the running turn (still inside kept), a new wake word arrives here and loses.
			busy = true
			h.n.interrupting = func() bool { return tc.interrupting }
			h.now = h.now.Add(1500 * time.Millisecond)
			h.n.score = func() float64 { return tc.clarity }
			h.n.Woke(0)
			if h.claimFrom("Kitchen", tc.theirs) {
				t.Fatal("reported already answered during contention for a new wake word over a running turn")
			}
			h.wait(300 * time.Millisecond)
			if canceled != 1 || len(h.opened) != 1 {
				t.Fatalf("canceled %d, opened %d; want the running turn canceled and no new turn", canceled, len(h.opened))
			}
			// Even before busy clears, a late claim for the lost word must not be told it was answered here.
			if h.claimFrom("Lounge", tc.theirs+2) {
				t.Error("reported already answered after losing the repeat wake word")
			}
		})
	}
}

// A peer claim turned away as "already answered" for the original word of the turn (#661) is not kept
// in others: that peer is standing down, so a repeat firing here right after must not lose to that
// refused claim and cancel this turn, leaving nobody answering (#102).
func TestRefusedRepeatClaimDoesNotCancelThisTurn(t *testing.T) {
	h := newHouse(t)
	busy := false
	h.n.busy = func() bool { return busy }
	canceled := 0
	h.n.cancel = func() { canceled++ }

	h.n.Woke(0)
	h.wait(300 * time.Millisecond)
	busy = true
	h.now = h.now.Add(1500 * time.Millisecond)

	if !h.claimFrom("Kitchen", 25) {
		t.Fatal("a repeat claim 1.8 s into the turn was not told the original word was already answered here")
	}
	h.now = h.now.Add(50 * time.Millisecond)
	h.n.score = func() float64 { return 4 }
	h.n.Woke(0)
	h.wait(300 * time.Millisecond)
	if canceled != 0 {
		t.Errorf("canceled %d times against a claim already turned away as answered", canceled)
	}
}

// A second wake word heard here while the first is still deciding over a running turn replaces it
// without canceling the turn: no other device won (#102).
func TestSupersededWakeOverRunningTurnDoesNotCancel(t *testing.T) {
	h := newHouse(t)
	h.n.busy = func() bool { return true }
	canceled := 0
	h.n.cancel = func() { canceled++ }
	h.n.Woke(0)
	h.now = h.now.Add(50 * time.Millisecond)
	h.n.Woke(0)
	h.wait(300 * time.Millisecond)
	if canceled != 0 {
		t.Errorf("superseded by a newer wake here, yet canceled %d times", canceled)
	}
}

// Command words other than the wake word, such as the next song word, still act at once without a claim
// during a running turn (listening or replying, #102).
func TestCommandWordOverATurnStillActsAtOnce(t *testing.T) {
	for _, interrupting := range []bool{false, true} {
		h := newHouse(t)
		h.n.busy = func() bool { return true }
		h.n.interrupting = func() bool { return interrupting }
		acted := 0
		h.n.Answer("command:next_song_word", func() bool { return true }, func() { acted++ })
		if acted != 1 || len(h.sent) != 0 {
			t.Errorf("interrupting %v: acted %d, claims %v; want acted at once with no claim", interrupting, acted, h.sent)
		}
	}
}
