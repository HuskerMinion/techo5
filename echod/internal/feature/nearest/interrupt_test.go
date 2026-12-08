package nearest

import (
	"encoding/json"
	"strings"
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

// Over is omitted from JSON when false (keeping idle claims unchanged on the wire), round-trips when
// true, and decodes as false for an older device's claim that lacks the field (#102).
func TestOverClaimJSONOmitsFalseAndDecodesOldClaims(t *testing.T) {
	plain, err := json.Marshal(claim{From: "Office", Turn: "t", Word: "okay_nabu", Score: 20})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(plain), "over") {
		t.Fatalf("claim without Over carried \"over\" on the wire: %s", plain)
	}

	busy, err := json.Marshal(claim{From: "Kitchen", Turn: "t", Word: "okay_nabu", Score: 7, Over: true})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(busy), `"over":true`) {
		t.Fatalf("claim with Over=true missing \"over\":true on the wire: %s", busy)
	}
	var decodedBusy claim
	if err := json.Unmarshal(busy, &decodedBusy); err != nil || !decodedBusy.Over {
		t.Fatalf("unmarshal Over=true: %+v, err=%v", decodedBusy, err)
	}

	var old claim
	if err := json.Unmarshal([]byte(`{"from":"Kitchen","turn":"t","word":"okay_nabu","score":12}`), &old); err != nil {
		t.Fatal(err)
	}
	if old.Over {
		t.Fatalf("old claim without \"over\" decoded with Over=true: %+v", old)
	}
}

// A claiming device sets Over when it has a turn running (listening, thinking or replying) and leaves it
// false when idle, without changing Score semantics (#102).
func TestBusyClaimSetsOverAndIdleDoesNot(t *testing.T) {
	for _, tc := range []struct {
		name         string
		busy         bool
		interrupting bool
		wantOver     bool
		wantScore    float64
	}{
		{"idle", false, false, false, 20},
		{"listening", true, false, true, 20},
		{"replying", true, true, true, 20 + overTurnLead},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newHouse(t)
			h.n.busy = func() bool { return tc.busy }
			h.n.interrupting = func() bool { return tc.interrupting }
			h.n.Woke(0)
			if len(h.sent) != 1 || h.sent[0].Over != tc.wantOver || h.sent[0].Score != tc.wantScore {
				t.Fatalf("claims sent %+v, want one with Over=%v Score=%v", h.sent, tc.wantOver, tc.wantScore)
			}
		})
	}
}

// A claim from a busy peer marks the contest so this device, winning it while idle, opens its turn
// without wake word audio — even when a third idle peer outscored the busy one, when the busy claim
// arrived just before the wake word, or through WokeGated (#102).
func TestWinningOverABusyPeerOpensWithoutWakeAudio(t *testing.T) {
	t.Run("busy peer in window", func(t *testing.T) {
		h := newHouse(t)
		h.n.Woke(0)
		h.n.took(claim{From: "Kitchen", Turn: "t", Word: "okay_nabu", Score: 7, Over: true})
		h.wait(300 * time.Millisecond)
		if len(h.opened) != 1 || len(h.overTurn) != 1 || !h.overTurn[0] {
			t.Fatalf("opened=%d overTurn=%v, want one turn with overTurn=true", len(h.opened), h.overTurn)
		}
	})

	t.Run("busy peer outscored by another idle peer", func(t *testing.T) {
		h := newHouse(t)
		h.n.Woke(0) // scores 20
		h.n.took(claim{From: "Kitchen", Turn: "t1", Word: "okay_nabu", Score: 7, Over: true})
		h.n.took(claim{From: "Lounge", Turn: "t2", Word: "okay_nabu", Score: 15})
		h.wait(300 * time.Millisecond)
		if len(h.opened) != 1 || len(h.overTurn) != 1 || !h.overTurn[0] {
			t.Fatalf("opened=%d overTurn=%v, want one turn with overTurn=true", len(h.opened), h.overTurn)
		}
	})

	t.Run("busy peer claimed just before this wake", func(t *testing.T) {
		h := newHouse(t)
		h.n.took(claim{From: "Kitchen", Turn: "t", Word: "okay_nabu", Score: 7, Over: true})
		h.now = h.now.Add(150 * time.Millisecond)
		h.n.Woke(0)
		h.wait(300 * time.Millisecond)
		if len(h.opened) != 1 || len(h.overTurn) != 1 || !h.overTurn[0] {
			t.Fatalf("opened=%d overTurn=%v, want one turn with overTurn=true", len(h.opened), h.overTurn)
		}
	})

	t.Run("gated wake won against a busy peer", func(t *testing.T) {
		h := newHouse(t)
		h.n.WokeGated(0, h.now, func(open func()) { open() })
		h.n.took(claim{From: "Kitchen", Turn: "t", Word: "okay_nabu", Score: 7, Over: true})
		h.wait(300 * time.Millisecond)
		if len(h.opened) != 1 || len(h.overTurn) != 1 || !h.overTurn[0] {
			t.Fatalf("opened=%d overTurn=%v, want one turn with overTurn=true", len(h.opened), h.overTurn)
		}
	})
}

// Winning with no busy claim in the contest keeps wake word audio: an idle peer, an old busy claim from
// before the window, and a busy peer on a different wake word do not suppress wake audio (#102).
func TestWinningWithNoBusyClaimKeepsWakeAudio(t *testing.T) {
	t.Run("idle peer", func(t *testing.T) {
		h := newHouse(t)
		h.n.Woke(0)
		h.claimFrom("Kitchen", 12)
		h.wait(300 * time.Millisecond)
		if len(h.opened) != 1 || len(h.overTurn) != 1 || h.overTurn[0] {
			t.Fatalf("opened=%d overTurn=%v, want one turn with overTurn=false", len(h.opened), h.overTurn)
		}
	})

	t.Run("old busy claim outside window", func(t *testing.T) {
		h := newHouse(t)
		h.n.took(claim{From: "Kitchen", Turn: "t", Word: "okay_nabu", Score: 7, Over: true})
		h.now = h.now.Add(2 * time.Second)
		h.n.Woke(0)
		h.wait(300 * time.Millisecond)
		if len(h.opened) != 1 || len(h.overTurn) != 1 || h.overTurn[0] {
			t.Fatalf("opened=%d overTurn=%v, want one turn with overTurn=false", len(h.opened), h.overTurn)
		}
	})

	t.Run("busy peer on another wake word", func(t *testing.T) {
		h := newHouse(t)
		h.n.Woke(0)
		h.n.took(claim{From: "Kitchen", Turn: "t", Word: "hey_jarvis", Score: 7, Over: true})
		h.wait(300 * time.Millisecond)
		if len(h.opened) != 1 || len(h.overTurn) != 1 || h.overTurn[0] {
			t.Fatalf("opened=%d overTurn=%v, want one turn with overTurn=false", len(h.opened), h.overTurn)
		}
	})
}

// This device winning while busy itself (wonOver, listening or replying) also opens without wake word
// audio (#102).
func TestWinningWhileBusyItselfOpensWithoutWakeAudio(t *testing.T) {
	for _, tc := range []struct {
		name         string
		interrupting bool
	}{
		{"listening", false},
		{"replying", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newHouse(t)
			h.n.busy = func() bool { return true }
			h.n.interrupting = func() bool { return tc.interrupting }
			h.n.Woke(0)
			h.claimFrom("Kitchen", 10)
			h.wait(300 * time.Millisecond)
			if len(h.opened) != 1 || len(h.overTurn) != 1 || !h.overTurn[0] {
				t.Fatalf("opened=%d overTurn=%v, want one turn with overTurn=true", len(h.opened), h.overTurn)
			}
		})
	}
}
