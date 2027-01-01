package voice

import (
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/feature/wakeword"
)

// contest stands in for feature/nearest's decision on a confirmed wake (#685): it records what was
// claimed and hands the decision to the test.
type contest struct {
	slot    int
	at      time.Time
	clarity float64
	decide  chan func(bool, bool, bool)
}

func withContest(t *testing.T) *contest {
	t.Helper()
	ct := &contest{decide: make(chan func(bool, bool, bool), 1)}
	SetConfirmedContest(func(slot int, at time.Time, clarity, _ float64, settled func(bool), decide func(bool, bool, bool)) {
		ct.slot, ct.at, ct.clarity = slot, at, clarity
		ct.decide <- decide
	})
	t.Cleanup(func() { confirmedContest.Store(nil) })
	return ct
}

// decision waits for the claim, decides it, and hands the conversation what it posted.
func (w *watcher) decision(ct *contest, answer bool) {
	w.t.Helper()
	w.decisionClaimed(ct, answer, true)
}

// decisionClaimed is decision saying whether the answer came of a claim.
func (w *watcher) decisionClaimed(ct *contest, answer, claimed bool) {
	w.t.Helper()
	select {
	case decide := <-ct.decide:
		decide(answer, claimed, false)
	case <-time.After(2 * time.Second):
		w.t.Fatal("the confirmed wake was never claimed")
	}
	w.drain()
}

// drain hands the conversation every event it posted itself.
func (w *watcher) drain() {
	for {
		select {
		case e := <-w.events:
			w.handle(e)
		default:
			return
		}
	}
}

// confirmedWake asks about a candidate heard now, then has Home Assistant hear it a moment later.
func (w *watcher) confirmedWake() (heard time.Time) {
	w.t.Helper()
	heard = w.at
	w.handle(event{kind: evCandidate, slot: 0, peak: 0.8})
	if w.watch == nil || w.watch.mode != watchConfirm {
		w.t.Fatalf("the candidate was not asked about: %+v", w.watch)
	}
	w.at = w.at.Add(900 * time.Millisecond)
	w.handle(event{kind: evWakeEnd})
	return heard
}

func TestAConfirmedWakeWaitsForTheDevicesAndOpensWhenItAnswers(t *testing.T) {
	ct := withContest(t)
	w := newWatcher(t, config.OnHA{Confirm: true})
	heard := w.confirmedWake()
	if w.phase != phaseIdle || w.deciding == nil || w.watch != nil {
		t.Fatalf("while the devices decide: phase %s, deciding %+v, watch %+v", w.phase, w.deciding, w.watch)
	}

	// Nothing else is asked about meanwhile, however soon the next question could otherwise go.
	w.nextConfirm = time.Time{}
	w.at = w.at.Add(100 * time.Millisecond)
	w.handle(event{kind: evCandidate, slot: 0, peak: 0.85})
	if w.watch != nil {
		t.Fatal("a candidate was asked about while the devices decided")
	}

	w.decision(ct, true)
	if !ct.at.Equal(heard) || ct.slot != 0 {
		t.Errorf("claimed slot %d at %v, want slot 0 at the candidate %v", ct.slot, ct.at, heard)
	}
	if w.phase != phaseListening || !w.woke || w.deciding != nil {
		t.Fatalf("answering: phase %s, woke %v, deciding %+v", w.phase, w.woke, w.deciding)
	}
	if !w.conversation.opened.Equal(heard) {
		t.Errorf("the turn opened at %v, want the candidate's %v", w.conversation.opened, heard)
	}
}

func TestAConfirmedWakeAnotherDeviceAnswersOpensNothing(t *testing.T) {
	ct := withContest(t)
	w := newWatcher(t, config.OnHA{Confirm: true})
	w.confirmedWake()
	w.decision(ct, false)
	if w.phase != phaseIdle || w.deciding != nil || !w.draining {
		t.Fatalf("another device answers: phase %s, deciding %+v, draining %v; want the run stopped",
			w.phase, w.deciding, w.draining)
	}
	if w.woke {
		t.Error("a turn opened for a wake another device answers")
	}
}

func TestALateDecisionOpensNothing(t *testing.T) {
	ct := withContest(t)
	w := newWatcher(t, config.OnHA{Confirm: true})
	w.confirmedWake()

	// The run ends before the devices have decided.
	w.handle(event{kind: evRunEnd})
	if w.deciding != nil {
		t.Fatal("still deciding after the run ended")
	}
	w.decision(ct, true)
	if w.phase != phaseIdle {
		t.Fatalf("a decision after the run ended opened a turn: phase %s", w.phase)
	}
}

func TestADecisionNeverMadeGivesTheRunUp(t *testing.T) {
	withContest(t)
	w := newWatcher(t, config.OnHA{Confirm: true})
	w.confirmedWake()
	w.later(decideMost + time.Second)
	if w.deciding != nil || !w.draining || w.phase != phaseIdle {
		t.Fatalf("no decision in time: deciding %+v, draining %v, phase %s", w.deciding, w.draining, w.phase)
	}
}

// Without the decision (feature/nearest not there), a confirmed wake opens as it did.
func TestAConfirmedWakeWithoutTheDecisionOpensAtOnce(t *testing.T) {
	w := newWatcher(t, config.OnHA{Confirm: true})
	w.confirmedWake()
	if w.phase != phaseListening || w.deciding != nil {
		t.Fatalf("no decision to wait on: phase %s, deciding %+v", w.phase, w.deciding)
	}
}

// A faint wake was claimed before it was asked about (#503): Home Assistant hearing it opens the turn.
func TestAFaintWakeIsNotClaimedAgain(t *testing.T) {
	ct := withContest(t)
	w := newWatcher(t, config.OnHA{Confirm: true})
	if err := config.Set().OnHA().ConfirmBelowScore(8); err != nil {
		t.Fatal(err)
	}
	if !w.confirmFaint(0, w.at, wakeClarity{}) {
		t.Fatal("the faint wake was not asked about")
	}
	w.handle(event{kind: evWakeEnd})
	if w.phase != phaseListening || w.deciding != nil {
		t.Fatalf("a faint wake Home Assistant heard: phase %s, deciding %+v", w.phase, w.deciding)
	}
	select {
	case <-ct.decide:
		t.Error("a faint wake was claimed a second time")
	default:
	}
}

// asking stands in for feature/nearest's unsure claim (#685): what it was told as each question ended.
func withAsking(t *testing.T) *[]bool {
	t.Helper()
	var settled []bool
	SetAskingClaim(func(int, float64, float64) func(bool) {
		return func(confirmed bool) { settled = append(settled, confirmed) }
	})
	t.Cleanup(func() { askingClaim.Store(nil) })
	return &settled
}

// A candidate Home Assistant does not hear takes its unsure claim back, once.
func TestAnUnheardCandidateTakesItsUnsureClaimBack(t *testing.T) {
	settled := withAsking(t)
	w := newWatcher(t, config.OnHA{Confirm: true})
	w.handle(event{kind: evCandidate, slot: 0, peak: 0.8})
	if w.watch == nil || w.watch.settled == nil {
		t.Fatal("no unsure claim made for the candidate asked about")
	}
	w.handle(event{kind: evUnconfirmed})
	w.handle(event{kind: evRunEnd})
	if len(*settled) != 1 || (*settled)[0] {
		t.Fatalf("settled %v, want taken back once", *settled)
	}
}

// One Home Assistant heard leaves its claim to the devices' decision, which stands in for it.
func TestAHeardCandidateLeavesItsUnsureClaimToTheDecision(t *testing.T) {
	settled := withAsking(t)
	ct := withContest(t)
	w := newWatcher(t, config.OnHA{Confirm: true})
	w.confirmedWake()
	w.decision(ct, true)
	if len(*settled) != 0 {
		t.Fatalf("settled %v, want nothing: the decision's claim stands in", *settled)
	}
}

// Without a decision to put it through, a heard one takes its claim back, so nobody waits on it.
func TestAHeardCandidateWithNoDecisionTakesItsClaimBack(t *testing.T) {
	settled := withAsking(t)
	w := newWatcher(t, config.OnHA{Confirm: true})
	w.confirmedWake()
	if len(*settled) != 1 || (*settled)[0] {
		t.Fatalf("settled %v, want taken back once", *settled)
	}
}

// The unsure claim goes out as the candidate's score first goes over (#685), and the question asked
// about it once it falls away keeps that claim rather than making another.
func TestAnEarlyUnsureClaimIsTheQuestionsOwn(t *testing.T) {
	var made int
	var settled []bool
	SetAskingClaim(func(int, float64, float64) func(bool) {
		made++
		return func(confirmed bool) { settled = append(settled, confirmed) }
	})
	t.Cleanup(func() { askingClaim.Store(nil) })
	w := newWatcher(t, config.OnHA{Confirm: true})
	w.handle(event{kind: evCandidateStart, slot: 0})
	if made != 1 || w.early == nil {
		t.Fatalf("made %d claims, early %+v: want one as the score went over", made, w.early)
	}
	w.at = w.at.Add(400 * time.Millisecond)
	w.handle(event{kind: evCandidate, slot: 0, peak: 0.8})
	if made != 1 || w.early != nil || w.watch == nil || w.watch.settled == nil {
		t.Fatalf("made %d claims, early %+v, watch %+v: want the question to keep the first", made, w.early, w.watch)
	}
	w.handle(event{kind: evUnconfirmed})
	if len(settled) != 1 || settled[0] {
		t.Fatalf("settled %v, want it taken back once", settled)
	}
}

// An early claim no question takes over, the word having gone over the threshold or fallen away
// unasked, is taken back.
func TestAnEarlyUnsureClaimWithNoQuestionIsTakenBack(t *testing.T) {
	settled := withAsking(t)
	w := newWatcher(t, config.OnHA{Confirm: true})
	w.handle(event{kind: evCandidateStart, slot: 0})
	w.at = w.at.Add(earlyFor + 100*time.Millisecond)
	w.consider()
	if w.early != nil || len(*settled) != 1 || (*settled)[0] {
		t.Fatalf("early %+v, settled %v: want it taken back", w.early, *settled)
	}
}

// With confirming off, nothing is claimed early.
func TestNoEarlyUnsureClaimWithConfirmOff(t *testing.T) {
	withAsking(t)
	w := newWatcher(t, config.OnHA{})
	w.handle(event{kind: evCandidateStart, slot: 0})
	if w.early != nil {
		t.Fatal("an early unsure claim with confirming off")
	}
}

// A confirmed wake whose early claim went as its score went over is claimed against the other devices
// from then, not from the question up to 600 ms later: the look back for a better claim starts at
// the word, where one made as it was said is (#802). The turn still reaches back to the question.
func TestAConfirmedWakeIsClaimedFromItsEarlyClaim(t *testing.T) {
	SetAskingClaim(func(int, float64, float64) func(bool) { return func(bool) {} })
	t.Cleanup(func() { askingClaim.Store(nil) })
	ct := withContest(t)
	w := newWatcher(t, config.OnHA{Confirm: true})
	early := w.at
	w.handle(event{kind: evCandidateStart, slot: 0})
	w.at = w.at.Add(500 * time.Millisecond)
	asked := w.confirmedWake()
	w.decision(ct, true)
	if !ct.at.Equal(early) {
		t.Errorf("claimed at %v, want the early claim's %v", ct.at, early)
	}
	if !w.conversation.opened.Equal(asked) {
		t.Errorf("the turn opened at %v, want the question's %v", w.conversation.opened, asked)
	}
}

// When a fainter device's candidate reaches Home Assistant first (#832), the clearer device's candidate is
// either still asking when the peer's confirmed claim arrives (evPeerConfirmed) or refused by Home Assistant
// with duplicate_wake_up_detected while the peer's unsure/confirmed claim is active. Either way it joins the
// nearest-device decision and opens a fresh STT run with no wake phrase so Home Assistant serves it.
func TestACandidatePromotesOnPeerConfirmationOrDuplicateAndOpensFreshRun(t *testing.T) {
	for _, mode := range []string{"peer_during_watch", "duplicate_during_watch", "peer_before_ask"} {
		t.Run(mode, func(t *testing.T) {
			settled := withAsking(t)
			ct := withContest(t)
			peerConf := mode == "peer_before_ask"
			SetPeerWake(func(int, time.Time) (bool, bool) { return true, peerConf })
			t.Cleanup(func() { peerWake.Store(nil) })

			w := newWatcher(t, config.OnHA{Confirm: true})
			var started []string
			w.ha.start = func(phrase string) error {
				started = append(started, phrase)
				return nil
			}
			early := w.at
			w.handle(event{kind: evCandidateStart, slot: 0})
			w.at = w.at.Add(300 * time.Millisecond)
			asked := w.at
			w.handle(event{kind: evCandidate, slot: 0, peak: 0.71})

			if mode != "peer_before_ask" {
				if w.watch == nil || w.watch.mode != watchConfirm {
					t.Fatalf("candidate was not asked about")
				}
				w.at = w.at.Add(250 * time.Millisecond)
				if mode == "duplicate_during_watch" {
					w.handle(event{kind: evError, code: errDuplicate, msg: "duplicate"})
				} else {
					peerConf = true
					w.handle(event{kind: evPeerConfirmed, text: "alexa"})
				}
			}
			if w.deciding == nil || w.deciding.continued {
				t.Fatalf("deciding %+v, want non-continued contest", w.deciding)
			}
			if len(*settled) != 0 {
				t.Fatalf("unsure claim was withdrawn (%v) instead of standing in for the contest", *settled)
			}

			if mode != "peer_before_ask" {
				// The stopped watch run closes on Home Assistant while the devices decide; deciding stays alive.
				w.handle(event{kind: evRunEnd})
				if w.deciding == nil {
					t.Fatalf("closing watch's RUN_END killed the nearest-device contest")
				}
			}

			w.decision(ct, true)
			w.flush()
			if !ct.at.Equal(early) {
				t.Errorf("claimed at %v, want early claim %v", ct.at, early)
			}
			if w.phase != phaseListening || !w.conversation.opened.Equal(asked) {
				t.Fatalf("phase %s, opened %v, want listening from %v", w.phase, w.conversation.opened, asked)
			}
			if len(started) != 1 || started[0] != "" {
				t.Fatalf("started runs %q, want one fresh run with empty phrase", started)
			}
		})
	}
}

// Home Assistant's check of the word (D912) saying no while the devices decide on a wake it confirmed:
// the run is stopped and the decision, when it comes, opens nothing.
func TestARejectedWakeWhileDecidingOpensNothing(t *testing.T) {
	ct := withContest(t)
	w := newWatcher(t, config.OnHA{Confirm: true})
	w.confirmedWake()
	if w.deciding == nil || w.phase != phaseIdle {
		t.Fatalf("not deciding: deciding %+v, phase %s", w.deciding, w.phase)
	}
	w.handle(event{kind: evWakeRejected})
	if w.deciding != nil || !w.draining {
		t.Fatalf("rejected while deciding: deciding %+v, draining %v; want the run stopped", w.deciding, w.draining)
	}
	w.decision(ct, true)
	if w.phase != phaseIdle || w.woke {
		t.Fatalf("a decision after the rejection opened a turn: phase %s, woke %v", w.phase, w.woke)
	}
}

// A peer's confirmed claim names the word as feature/nearest sends it, without a trial version on the
// end (wakeword.SharedName): a device whose own word is a trial build ("hey_alfred_v8test") still joins
// that decision, and one on another word does not (#832).
func TestAPeerConfirmationMatchesATrialWord(t *testing.T) {
	for _, tc := range []struct {
		peer string
		join bool
	}{
		{wakeword.SharedName("hey_alfred_v7test"), true},
		{"hey_alfred_v8test", true},
		{"okay_nabu", false},
	} {
		t.Run(tc.peer, func(t *testing.T) {
			withAsking(t)
			withContest(t)
			w := newWatcher(t, config.OnHA{Confirm: true})
			words := []string{"hey_alfred_v8test"}
			w.words.Store(&words)
			w.handle(event{kind: evCandidate, slot: 0, peak: 0.71})
			if w.watch == nil || w.watch.mode != watchConfirm {
				t.Fatal("candidate was not asked about")
			}
			w.handle(event{kind: evPeerConfirmed, text: tc.peer})
			if joined := w.deciding != nil; joined != tc.join {
				t.Fatalf("peer %q: joined %v, want %v", tc.peer, joined, tc.join)
			}
		})
	}
}

// A WAKE_WORD_REJECTED while the question is still open is its answer: the question closes at once,
// rather than waiting out confirmFor, and nothing opens.
func TestARejectionWhileAskingClosesTheQuestion(t *testing.T) {
	w := newWatcher(t, config.OnHA{Confirm: true})
	w.handle(event{kind: evCandidate, slot: 0, peak: 0.71})
	if w.watch == nil || w.watch.mode != watchConfirm {
		t.Fatal("candidate was not asked about")
	}
	unheard := w.unheard
	w.handle(event{kind: evWakeRejected})
	if w.watch != nil && !w.watch.closing {
		t.Fatal("the question stayed open after Home Assistant said no")
	}
	if w.phase != phaseIdle || w.woke || w.deciding != nil {
		t.Fatalf("a rejected question opened something: phase %s, woke %v, deciding %+v", w.phase, w.woke, w.deciding)
	}
	if w.unheard != unheard {
		t.Errorf("a rejection was counted as not heard: %d", w.unheard)
	}
	if !w.nextConfirm.After(w.at) {
		t.Errorf("the next question is not spaced out: next %v, now %v", w.nextConfirm, w.at)
	}
}
