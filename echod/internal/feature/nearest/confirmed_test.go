package nearest

import (
	"math"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/feature/announce"
)

// A wake Home Assistant confirmed (#685) is claimed at the time it was heard, with the clarity measured
// then, and answers only if no device heard it better or had already answered it.

func TestAConfirmedWakeWithNoBetterClaimAnswers(t *testing.T) {
	h := newHouse(t)
	heard := h.now
	h.now = h.now.Add(900 * time.Millisecond) // Home Assistant took most of a second to hear it
	var answer *bool
	h.n.Confirmed(0, heard, 11, 11, nil, func(a, _, _ bool) { answer = &a })
	if len(h.sent) != 1 || h.sent[0].Score != 11 {
		t.Fatalf("claims sent: %+v, want one at the clarity measured at the candidate", h.sent)
	}
	if answer != nil {
		t.Fatal("decided before the window ended")
	}
	h.wait(300 * time.Millisecond)
	if answer == nil || !*answer {
		t.Fatalf("no better claim: answer %v, want true", answer)
	}
	if len(h.faint) != 0 || len(h.opened) != 0 {
		t.Error("a confirmed wake went the way of a wake heard here")
	}
}

func TestAConfirmedWakeLosesToABetterClaimFromBeforeIt(t *testing.T) {
	h := newHouse(t)
	heard := h.now
	h.claimFrom("Lounge", 30) // the device somebody stands next to claimed it as it heard it
	h.now = h.now.Add(900 * time.Millisecond)
	var answer *bool
	h.n.Confirmed(0, heard, 4, 4, nil, func(a, _, _ bool) { answer = &a })
	h.wait(300 * time.Millisecond)
	if answer == nil || *answer {
		t.Fatalf("a better claim from before: answer %v, want false", answer)
	}
}

func TestAConfirmedWakeStandsDownForOneAlreadyAnswered(t *testing.T) {
	h := newHouse(t)
	heard := h.now
	h.now = h.now.Add(900 * time.Millisecond)
	var answer *bool
	h.n.Confirmed(0, heard, 25, 25, nil, func(a, _, _ bool) { answer = &a })
	h.n.answeredElsewhere(h.mine, "Lounge")
	h.wait(300 * time.Millisecond)
	if answer == nil || *answer {
		t.Fatalf("told it was answered: answer %v, want false", answer)
	}
}

// With nobody to compare with, or the decision off, it answers at once.
func TestAConfirmedWakeAnswersAtOnceWithNobodyToAsk(t *testing.T) {
	h := newHouse(t)
	h.n.enabled = false
	var answer *bool
	h.n.Confirmed(0, h.now, 4, 4, nil, func(a, _, _ bool) { answer = &a })
	if answer == nil || !*answer || len(h.sent) != 0 {
		t.Fatalf("off: answer %v, claims %+v; want an answer at once and no claim", answer, h.sent)
	}
}

// A confirmed wake low on clarity is not asked about again: Home Assistant has heard it (#503).
func TestAConfirmedWakeIsNotFaint(t *testing.T) {
	h := newHouse(t)
	confirmBelow(t, true, 15)
	var answer *bool
	h.n.Confirmed(0, h.now, 4, 4, nil, func(a, _, _ bool) { answer = &a })
	h.wait(300 * time.Millisecond)
	if answer == nil || !*answer || len(h.faint) != 0 {
		t.Fatalf("answer %v, faint %v; want an answer and no second question", answer, h.faint)
	}
}

// A newer claim of this device's own takes a confirmed wake's place: that wake is told it lost, so the
// conversation does not wait on it.
func TestASupersededConfirmedWakeIsTold(t *testing.T) {
	h := newHouse(t)
	var answer *bool
	h.n.Confirmed(0, h.now, 11, 11, nil, func(a, _, _ bool) { answer = &a })
	h.n.Woke(0)
	h.wait(300 * time.Millisecond)
	if answer == nil || *answer {
		t.Fatalf("superseded: answer %v, want false", answer)
	}
	if len(h.opened) != 1 {
		t.Errorf("the newer wake opened %d turns, want 1", len(h.opened))
	}
}

// A confirmed wake answered at once, with no claim for the word (this device could not answer), takes
// back the unsure claim it made while asking, so a device waiting on it is not kept waiting.
func TestAConfirmedWakeAnsweredAtOnceTakesBackItsUnsureClaim(t *testing.T) {
	h := newHouse(t)
	h.n.canAnswer = func(int) bool { return false }
	var took, answer *bool
	h.n.Confirmed(0, h.now, 11, 11, func(c bool) { took = &c }, func(a, _, _ bool) { answer = &a })
	if answer == nil || !*answer {
		t.Fatal("a device that could not answer did not pass the confirmed wake on at once")
	}
	if took == nil || *took {
		t.Fatalf("the unsure claim was not taken back: settled %v", took)
	}
}

// A confirmed wake's claim carries the mean measured at the candidate, and none when nothing measured it.
func TestAConfirmedWakeSendsItsMean(t *testing.T) {
	h := newHouse(t)
	h.n.Confirmed(0, h.now, 11, 7, nil, func(bool, bool, bool) {})
	if len(h.sent) != 1 || h.sent[0].Mean == nil || *h.sent[0].Mean != 7 {
		t.Fatalf("claims sent: %+v, want one with mean 7", h.sent)
	}
	h = newHouse(t)
	h.n.Confirmed(0, h.now, 11, math.NaN(), nil, func(bool, bool, bool) {})
	if len(h.sent) != 1 || h.sent[0].Mean != nil {
		t.Fatalf("claims sent: %+v, want one with no mean", h.sent)
	}
}

// Two devices both hear a candidate under their wake thresholds (#832): the fainter one (3.4) gets Home
// Assistant's confirmation first, holds on the clearer device's early unsure claim (16.5), and notifies the
// clearer device via Confirmed=true so 16.5 enters Confirmed and beats 3.4.
func TestConfirmedCandidatesContestByClarityNotAskOrder(t *testing.T) {
	faint := newHouse(t)
	clear := newHouse(t)

	var clearNotified string
	clear.n.peerConfirmed = func(w string) { clearNotified = w }

	heard := faint.now
	// Both devices cross ConfirmAt and tell each other their unsure claims (clear: 16.5, faint: 3.4).
	clear.n.tell = func(_ []announce.Peer, c claim) { c.From = "Kitchen"; faint.n.took(c) }
	faint.n.tell = func(_ []announce.Peer, c claim) { c.From = "Living"; clear.n.took(c) }
	clearSettled := clear.n.Asking(0, 16.5, 12.0)
	faintSettled := faint.n.Asking(0, 3.4, 2.0)

	// Clear sees faint's active unsure claim.
	if active, conf := clear.n.PeerWake(0, heard.Add(-time.Second)); !active || conf {
		t.Fatalf("before HA answers: PeerWake=(%v,%v), want (true,false)", active, conf)
	}

	// Faint's question finishes first on Home Assistant (650 ms later) and sends its Confirmed claim.
	faint.now = heard.Add(650 * time.Millisecond)
	clear.now = faint.now
	faint.n.fanout = func(_ []announce.Peer, mine *pending) {
		c := mine.claim
		c.From = "Living"
		faint.sent = append(faint.sent, c)
		clear.n.took(c)
	}
	clear.n.fanout = func(_ []announce.Peer, mine *pending) {
		c := mine.claim
		c.From = "Kitchen"
		clear.sent = append(clear.sent, c)
		faint.n.took(c)
	}

	var faintAnswer, clearAnswer *bool
	faint.n.Confirmed(0, heard, 3.4, 2.0, faintSettled, func(a, _, _ bool) { faintAnswer = &a })
	if len(faint.sent) != 1 || !faint.sent[0].Confirmed {
		t.Fatalf("faint sent %+v, want Confirmed=true", faint.sent)
	}
	if clearNotified != "okay_nabu" {
		t.Fatalf("clear peerConfirmed=%q, want okay_nabu", clearNotified)
	}
	if active, conf := clear.n.PeerWake(0, heard.Add(-time.Second)); !active || !conf {
		t.Fatalf("after faint confirmed: PeerWake=(%v,%v), want (true,true)", active, conf)
	}

	// Faint's initial 300 ms window ends, but it holds on clear's unsure claim (16.5 > 3.4) rather than
	// answering prematurely.
	faint.until(300 * time.Millisecond)
	if faintAnswer != nil {
		t.Fatalf("faint answered %v while clear's unsure claim was still pending", *faintAnswer)
	}

	// Clear promotes into Confirmed (16.5); clear wins after its window and faint stands down on next poll.
	clear.now = faint.now
	clear.n.Confirmed(0, heard, 16.5, 12.0, clearSettled, func(a, _, _ bool) { clearAnswer = &a })
	faint.until(heldPoll)
	clear.until(300 * time.Millisecond)

	if faintAnswer == nil || *faintAnswer {
		t.Fatalf("faint answer=%v, want false (beaten by 16.5)", faintAnswer)
	}
	if clearAnswer == nil || !*clearAnswer {
		t.Fatalf("clear answer=%v, want true (16.5 beat 3.4)", clearAnswer)
	}
}

// A confirmed wake won in a contest where a peer had a turn running reports overTurn=true; one with no
// busy claim reports overTurn=false (#102).
func TestConfirmedWinReportsOverTurn(t *testing.T) {
	for _, peerBusy := range []bool{true, false} {
		h := newHouse(t)
		heard := h.now
		h.n.took(claim{From: "Kitchen", Turn: "t", Word: "okay_nabu", Score: 7, Over: peerBusy})
		h.now = h.now.Add(200 * time.Millisecond)
		var answer, claimed, overTurn bool
		var decided bool
		h.n.Confirmed(0, heard, 20, 12, nil, func(a, c, o bool) {
			answer, claimed, overTurn, decided = a, c, o, true
		})
		h.wait(300 * time.Millisecond)
		if !decided || !answer || !claimed || overTurn != peerBusy {
			t.Errorf("peerBusy=%v: decided=%v answer=%v claimed=%v overTurn=%v, want true/true/true/%v",
				peerBusy, decided, answer, claimed, overTurn, peerBusy)
		}
	}
}
