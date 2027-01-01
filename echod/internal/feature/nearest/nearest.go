// Package nearest decides which device answers a wake word that several of them heard.
//
// Home Assistant keeps whichever device reaches it first and refuses the rest, which is the fastest
// device rather than the one somebody spoke to. With this on, a device that hears its wake word tells the
// others how well it heard it, waits a moment to hear from them, and only opens its turn if none of them
// heard it better. The others go back to listening.
//
// The wake sound does not wait for that (#727). A device that heard the word for sure and clearly chimes
// the moment it hears it, as it would with nobody to ask, and then takes part as before: the one that
// answers opens its turn without a second sound, and the others do nothing more, with no turn, nothing
// sent to Home Assistant and nothing on the screen or the ring. Two devices that both heard the word
// both chime, and that is the price of not making everybody wait for the decision; the sound of one
// that does not answer can be heard near the start of the request the other sends. A wake word that may
// still not open anything chimes only once it does, as before: one this device was not sure of (asked
// about), one heard faintly (asked about if it wins), one said over a turn of this device's own, and one
// held for a command word. So do a device on an older release and a wake word over a ringing alarm or
// timer (voice's ChimeNow); a slot that calls a contact makes no wake sound at all.
//
// How well is how far the word stood out from the device's own room (hardware/mic's Standout), plus an
// offset of the device's own for hardware that hears louder or quieter than the rest.
//
// A device that is not sure it heard its wake word asks Home Assistant, which takes most of a second
// (#685). It says so to the others as it asks, with how well it heard it: an unsure claim. A device that
// heard the word for sure, but less well than that, waits for the answer before it opens its turn: the
// unsure device's claim once Home Assistant has heard the word too, which it then loses to, or the unsure
// claim withdrawn, or unsureFor gone by, after which it answers. An unsure claim never makes a device
// stand down by itself, so a wake Home Assistant turns down costs the device somebody is talking to a
// moment's wait at most, never the answer. Its word is unsurePrefix and the wake word, which a device on
// an older release takes for another word and ignores.
//
// A device that has already answered keeps the turn. A claim that arrives after that, however much better,
// is told so, and the device that sent it stands down: taking the turn away would leave nobody answering,
// since Home Assistant refuses the same wake word from a second device for a moment after the first.
// A faint win, still waiting on Home Assistant's answer, has not answered yet (#944): a claim that arrives
// meanwhile is kept and accepted, and once Home Assistant hears the word the faint device steps aside if
// one of them heard it better.
//
// It fails open: with no house word, no other devices, a claim that does not arrive or anything else
// going wrong, a device answers exactly as it would without this. The most it can cost is the moment it
// waits, and what is said in that moment is sent from the microphone's history.
package nearest

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log/slog"
	"math"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"sync"
	"syscall"
	"time"

	esphome "github.com/ygelfand/go-esphome-device"

	"github.com/HuskerMinion/techo5/echod/internal/component"
	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/feature/announce"
	"github.com/HuskerMinion/techo5/echod/internal/feature/phone"
	"github.com/HuskerMinion/techo5/echod/internal/feature/voice"
	"github.com/HuskerMinion/techo5/echod/internal/feature/wakeword"
	"github.com/HuskerMinion/techo5/echod/internal/feature/web"
	"github.com/HuskerMinion/techo5/echod/internal/hardware/mic"
	"github.com/HuskerMinion/techo5/echod/internal/layout"
	"github.com/HuskerMinion/techo5/echod/internal/lib/safe"
	"github.com/HuskerMinion/techo5/echod/internal/lib/tlsskip"
	"github.com/HuskerMinion/techo5/echod/internal/lib/wake"
)

func init() {
	component.Register(component.Device, Get(), component.Order(40))
}

const (
	// path is where claims arrive, on the device's web port, which the Wi-Fi firewall already lets in.
	path = "/nearest"

	// turnPath is where turn-state messages arrive (#102): separate from path so devices on older
	// releases answer 404 and are otherwise untouched.
	turnPath = path + "/turn"

	// turnTTL is how long a peer's running turn state is believed without a refresh (#102), so a
	// device that restarts or goes quiet cannot leave peers believing it is mid-turn forever.
	turnTTL = 60 * time.Second

	// turnRefresh is how often a device with a running turn re-sends its running state (#102), well
	// inside turnTTL so a long reply stays fresh even if one message is dropped.
	turnRefresh = 20 * time.Second

	// heard is how far back the loudness is read at a wake: the word, which has just ended.
	heard = 1200 * time.Millisecond

	// kept is how long a claim from another device is remembered: longer than any window, so one that
	// arrived just before this device heard the word still counts.
	kept = 3 * time.Second

	// warnEvery is how often a claim that does not check out is written to the log, so a device on the
	// network sending them cannot fill it.
	warnEvery = time.Minute

	// bodyWithin is how long a signed-looking claim has to arrive whole: one is a few hundred bytes.
	bodyWithin = 2 * time.Second

	// maxPeers bounds the devices one wake word is told to, which mDNS alone decides. Well above a real
	// home: at 16, a house of 19 (peers are in name order) never told its last three about a wake word, so
	// a device named early and one named late both answered whenever the late one heard it worse
	// (2026-12-20, two Shows of the owner's 19 devices; #1090).
	maxPeers = 64

	// unsurePrefix makes an unsure claim's word: the wake word asked about, behind it.
	unsurePrefix = "unsure:"

	// unsureFor is how long an unsure claim is waited on. It is made as the unsure device's score
	// first goes over its confirm threshold, and the question goes once the score has fallen away, up
	// to 600 ms later (detect's CandidateFor); then Home Assistant hears the word, most often well
	// inside 1.5 s, and the claim that follows crosses the network. The microphones' history
	// (mic.Held) still reaches back to the word after it. A question can run longer than this (voice's
	// confirmStartFor and confirmFor, #795), but a device sure of the word does not wait that out: it
	// is held this long at most.
	unsureFor = 2200 * time.Millisecond

	// heldPoll is how often a device waiting on an unsure claim looks again.
	heldPoll = 50 * time.Millisecond
)

// claim is what a device says when it hears its wake word. Word is which wake word, so two people
// saying different ones to different devices at once are not taken for one person saying one.
//
// Withdrawn is an unsure claim taken back: Home Assistant did not hear the word, or the device gave up
// asking.
type claim struct {
	From      string  `json:"from"`
	Turn      string  `json:"turn"`
	Word      string  `json:"word,omitempty"`
	Score     float64 `json:"score"`
	Withdrawn bool    `json:"withdrawn,omitempty"`
	Confirmed bool    `json:"confirmed,omitempty"`

	// Over says this device had a turn running (listening, thinking or replying) when it heard the wake
	// word (#102). A device that wins a contest with any Over claim in it opens its turn without wake
	// word audio, since another device's reply may be underneath the word in its microphones and Home
	// Assistant's verifier would reject it. Older devices ignore the field.
	Over bool `json:"over,omitempty"`

	// Mean is how far the word stood over this device's floor on average, in dB, which breaks a near-tie
	// in score (better). An older device does not send it, and nor does a word that is not a wake word.
	Mean *float64 `json:"mean,omitempty"`
}

// arrived is a claim from another device and when it came.
type arrived struct {
	claim
	at time.Time
}

// turnState is what a device tells the others when a turn of its own opens, runs or ends (#102).
// Seq increases monotonically on the sender, so a late "ended" arriving out of order cannot clear a
// newer "started".
type turnState struct {
	From    string `json:"from"`
	Running bool   `json:"running"`
	Seq     uint64 `json:"seq"`
}

// peerTurn is the latest turn-state message accepted from one peer (#102).
type peerTurn struct {
	from    string
	running bool
	seq     uint64
	at      time.Time
}

// pending is this device's own claim for the wake word it heard last.
type pending struct {
	claim
	at     time.Time // when the word was heard
	window time.Duration
	wake   bool // a wake word rather than a command word (Answer, #102)
	addon  bool // an add-on wake word (wake1), never sent to Home Assistant's faint verifier

	// peers is how many devices were told of it, for the log.
	peers int
	told  int // the peers a claim goes to: peers, up to maxPeers

	// clarity is how clearly this device heard it, before the offset and any lead: what Confirm
	// below nearest-device score is measured against (#503), so an offset set to lean the decision
	// doesn't make every wake faint, or none.
	clarity float64

	// slot is the wake word's slot, -1 for a word that is not one (Answer).
	slot int

	// answered is set once the turn opened here; answeredAt when it did; elsewhere when a device that
	// already answered said so.
	answered, elsewhere bool
	// elsewhereBy names the device that said it had already answered (answeredElsewhere).
	elsewhereBy string
	answeredAt  time.Time

	// provisional is a faint win waiting on Home Assistant's answer (#503, #944): not answered yet, so a
	// claim that comes in meanwhile is kept and accepted rather than turned away, and one that beat it
	// is weighed again once Home Assistant hears the word (BeatenSince). Home Assistant's yes, or the
	// wake opening without being asked, makes it answered; anything else leaves it unanswered.
	provisional bool

	// posted is how many of the claim's sends to the others had finished, for the log.
	posted int

	// held is when this claim began waiting on an unsure one that beat it, zero while it has not.
	held time.Time

	// chimed is when the wake sound played as the word was heard (#727), zero when it did not: the
	// turn that opens here then plays none of its own.
	chimed time.Time

	// lost runs when another device has the word instead (beaten or already answered): for a confirmed
	// wake, which needs its answer, and for a wake said over a turn of this device's own, which ends
	// that turn (cutOff). A confirmed wake also runs it when a newer claim of this device's own takes
	// its place, so the conversation does not wait on it; a wake over a running turn does not, since
	// the newer claim is still deciding whether this device keeps the turn (#102). Nil for an idle wake
	// word heard here, which simply does not open.
	lost func()
}

// Nearest is the switch, its two settings and the claims.
type Nearest struct {
	on     *esphome.Switch
	window *esphome.Number
	offset *esphome.Number

	// The device, replaced in tests: which wakes open a turn, whether one could, how well this device
	// heard the word, whether it hears at all, the others, how a claim reaches them, and the clock.
	// wokeClear is woke for a wake this device won against the others, with how clearly it heard it
	// (pending.clarity), which the turn's event reports (#727), when its wake sound played if that was
	// as it was heard (chimed), zero if the turn is to play it, and whether any device in the contest
	// had a turn running when the word was heard (overTurn, #102); woke is for one nothing measured.
	woke      func(slot int, at time.Time)
	wokeClear func(slot int, at time.Time, clarity float64, chimed time.Time, overTurn bool)
	// chime plays the wake sound for a wake word as it is heard, ahead of the decision, and says when,
	// zero when it did not (voice's ChimeNow, #727).
	chime          func(slot int) time.Time
	wokeNow        func(slot int)
	wokeAddon      func(slot int, at time.Time, token uint64)
	wokeAddonClear func(slot int, at time.Time, clarity float64, chimed time.Time, overTurn bool, token uint64)
	dropCrossing   func(slot int, token uint64)
	faint          func(slot int, at time.Time, clarity float64, overTurn bool) // a faint win (won): asked about first, else wokeClear's (#503)
	busy           func() bool
	cancel         func() // ends the turn running here (cutOff)
	canAnswer      func(slot int) bool
	wakeWord       func(slot int) string
	score          func() float64
	mean           func() float64
	hears          func() bool
	// onCall is whether a call is up here and lets the wake word through (phone.WakeAllowed): a wake word
	// heard during one is most likely for this device, the one somebody wants to hang up, so its claim
	// leads by onCallLead. Only then: a device on a call that does not take wake words claims as any other.
	onCall func() bool
	// interrupting is whether a wake word heard now takes a turn here over (voice.Interruptible):
	// thinking or replying, not listening, when it is part of what is being said.
	interrupting func() bool
	peers        func() []announce.Peer
	// peersHeard is when any other device was last heard on the network (announce.LastHeard), for the
	// line a wake word with nobody to ask writes.
	peersHeard func() time.Time
	fanout     func(peers []announce.Peer, mine *pending)
	tell       func(peers []announce.Peer, c claim) // an unsure claim, or its withdrawal: nothing comes back
	// tellTurn sends a turn-state update to peers; fire-and-forget, nothing comes back (#102).
	tellTurn      func(peers []announce.Peer, ts turnState)
	peerConfirmed func(word string) // another device's wake confirmed by Home Assistant (#832)
	now           func() time.Time
	after         func(d time.Duration, f func())
	// afterRefresh schedules the periodic turn-state refresh while a turn runs, returning a stop func (#102).
	afterRefresh func(d time.Duration, f func()) func()

	mu        sync.Mutex
	enabled   bool
	others    []arrived
	peerTurns map[string]peerTurn // latest turn-state per peer, keyed by lowercase name (#102)
	mine      *pending

	// Local turn-state broadcasting (#102): turnRunning is whether this device currently has a turn
	// running, turnAnnounced whether peers were told it started, turnSeq numbers every message
	// monotonically, turnGen distinguishes turns for the periodic refresh timer, and stopTurnRefresh
	// cancels the pending refresh timer when the turn ends.
	turnRunning     bool
	turnAnnounced   bool
	turnSeq         uint64
	turnGen         uint64
	stopTurnRefresh func()

	// skipped is why the last wake word went to its turn at once, without a decision, and "" once one
	// has taken part since. Each of those ways was silent, so a device that answered over the one
	// somebody spoke to said nothing of why (#751); it is written when it changes, not at every wake.
	skipped string
}

var (
	once   sync.Once
	shared *Nearest
)

// Get is the one.
func Get() *Nearest {
	once.Do(func() {
		shared = build()
		// Watch this device's own turns so peers know when a turn is running here even if this device's
		// own reply drowns a wake word and it never sends a claim (#102).
		voice.Changed.Listen(func(s voice.State) {
			shared.turnStateChanged(s.Phase != "" && s.Phase != "idle")
		})
	})
	return shared
}

func build() *Nearest {
	n := &Nearest{
		on: &esphome.Switch{Base: esphome.Base{
			ObjectID: "nearest_device_answers", Name: "Nearest device answers", Icon: "mdi:account-voice",
			Category: esphome.CategoryConfig,
		}},
		window: &esphome.Number{
			Base: esphome.Base{ObjectID: "nearest_device_window", Name: "Nearest device window", Icon: "mdi:timer-sand",
				Category: esphome.CategoryConfig},
			Min: config.MinNearestWindowMs, Max: config.MaxNearestWindowMs, Step: 10, Unit: "ms",
			Mode: esphome.NumberBox,
		},
		offset: &esphome.Number{
			Base: esphome.Base{ObjectID: "nearest_device_offset", Name: "Nearest device offset", Icon: "mdi:tune-variant",
				Category: esphome.CategoryConfig},
			Min: config.MinNearestOffset, Max: config.MaxNearestOffset, Step: 1, Unit: "dB",
			Mode: esphome.NumberBox,
		},
		woke:    func(slot int, at time.Time) { voice.Get().WokeAt(slot, at) },
		wokeNow: func(slot int) { voice.Get().Woke(slot) },
		wokeClear: func(slot int, at time.Time, clarity float64, chimed time.Time, overTurn bool) {
			if overTurn {
				voice.Get().WokeOver(slot, at, clarity, chimed)
				return
			}
			voice.Get().WokeChimed(slot, at, clarity, chimed)
		},
		wokeAddon: func(slot int, at time.Time, token uint64) {
			voice.Get().WokeAddon(slot, at, token)
		},
		wokeAddonClear: func(slot int, at time.Time, clarity float64, chimed time.Time, overTurn bool, token uint64) {
			voice.Get().WokeAddonClear(slot, at, clarity, chimed, overTurn, token)
		},
		dropCrossing: func(slot int, token uint64) {
			voice.Get().DropWakeCrossing(slot, token)
		},
		chime: func(slot int) time.Time { return voice.Get().ChimeNow(slot) },
		faint: func(slot int, at time.Time, clarity float64, overTurn bool) {
			if overTurn {
				voice.Get().WokeFaintOver(slot, at, clarity)
				return
			}
			voice.Get().WokeFaint(slot, at, clarity)
		},
		busy:      func() bool { return voice.Get().Busy() },
		cancel:    func() { voice.Get().Cancel() },
		canAnswer: func(slot int) bool { return voice.Get().CanAnswer(slot) },
		wakeWord: func(slot int) string {
			if ids := voice.Get().ActiveWakeWords(); slot >= 0 && slot < len(ids) {
				return wordName(ids[slot])
			}
			return ""
		},
		score:        func() float64 { return mic.Get().Standout(heard) },
		mean:         func() float64 { return mic.Get().StandoutMean(heard) },
		hears:        layout.HasMicrophone,
		onCall:       func() bool { return phone.Get().Busy() && phone.Get().WakeAllowed() },
		interrupting: func() bool { return voice.Get().Interruptible() },
		peers:        announce.AllPeers, // a bridge that says calls=0 takes part here, and nowhere else
		peersHeard:   announce.LastHeard,
		now:          time.Now,
		after: func(d time.Duration, f func()) {
			time.AfterFunc(d, func() { safe.Go("nearest device decision", f) })
		},
		afterRefresh: func(d time.Duration, f func()) func() {
			t := time.AfterFunc(d, func() { safe.Go("nearest turn state refresh", f) })
			return func() { t.Stop() }
		},
	}
	n.fanout = func(peers []announce.Peer, mine *pending) {
		peers = capPeers(peers)
		for _, p := range peers {
			safe.Go("nearest claim", func() {
				there := post(p, mine.claim)
				n.mu.Lock()
				mine.posted++
				n.mu.Unlock()
				if there {
					n.answeredElsewhere(mine, p.Name)
				}
			})
		}
	}
	n.on.OnCommand = func(on bool) {
		n.set(on)
		if err := config.Set().Nearest().On(on); err != nil {
			slog.Error("saving nearest device answers failed", "err", err)
		}
	}
	n.window.OnCommand = func(v float32) {
		n.window.Set(v)
		if err := config.Set().Nearest().WindowMs(int(v)); err != nil {
			slog.Error("saving the nearest device window failed", "err", err)
		}
	}
	n.offset.OnCommand = func(v float32) {
		n.offset.Set(v)
		if err := config.Set().Nearest().Offset(int(v)); err != nil {
			slog.Error("saving the nearest device offset failed", "err", err)
		}
	}
	n.tell = func(peers []announce.Peer, c claim) {
		peers = capPeers(peers)
		for _, p := range peers {
			safe.Go("nearest unsure claim", func() { post(p, c) })
		}
	}
	n.tellTurn = func(peers []announce.Peer, ts turnState) {
		peers = capPeers(peers)
		for _, p := range peers {
			safe.Go("nearest turn state", func() { postTurn(p, ts) })
		}
	}
	n.peerConfirmed = func(word string) { voice.Get().PeerConfirmed(word) }
	web.Handle(path, "", n.open, n.receive)
	web.Handle(turnPath, "", n.open, n.receiveTurn)
	voice.SetConfirmedContest(n.Confirmed)
	voice.SetAskingClaim(n.Asking)
	voice.SetPeerWake(n.PeerWake)
	voice.SetFaintBeaten(n.BeatenSince)
	voice.SetFaintAnswered(n.FaintAnswered)
	return n
}

func (n *Nearest) Name() string { return "nearest device" }

func (n *Nearest) Entities() []esphome.Entity { return []esphome.Entity{n.on, n.window, n.offset} }

func (n *Nearest) Restore(c config.Config) {
	n.set(c.Nearest.Enabled())
	n.window.Set(float32(c.Nearest.Window() / time.Millisecond))
	n.offset.Set(float32(c.Nearest.Offset))
	slog.Info("restored", "what", n.on.ObjectID, "using", c.Nearest.Enabled())
}

// set turns taking part on or off. The loudness is measured from now on, so it has learned the room by
// the time a wake word comes; with no house word yet too, since nothing comes back here when one is set. A wake word already waiting on the others is still answered as it would
// have been: turning this off must not lose it.
func (n *Nearest) set(on bool) {
	if on {
		warm(config.Get().Home.HouseWord)
		if config.Get().Home.HouseWord == "" {
			slog.Warn("nearest device answers is on, but does nothing until this device has a house word")
		}
	}
	n.on.Set(on)
	mic.Get().SetStandout(on)
	n.mu.Lock()
	n.enabled = on
	if !on {
		n.others = nil
		n.peerTurns = nil
	}
	n.mu.Unlock()
	web.Wake()
}

// open is whether claims are taken: only while this device takes part, can hear a wake word at all
// (not a Skylight), and the house has a word to sign them with.
func (n *Nearest) open() bool { return n.closed() == "" }

// hearing is the others that could claim a wake word: a device without microphones (a Skylight) never
// does, and waiting on it would only cost the window. A device on an older release says nothing either
// way and is asked; one that had this off, as it was by default, still costs the window until it is
// updated.
func hearing(peers []announce.Peer) []announce.Peer {
	var out []announce.Peer
	for _, p := range peers {
		if p.Hears() {
			out = append(out, p)
		}
	}
	return out
}

// Woke is a wake word heard here, in place of voice's Woke. It opens the turn at once unless this device
// takes part, could answer, and has somebody to ask who could hear it too; otherwise it claims the word, and opens the turn
// after the window only if no device claimed it better or had already answered it.
//
// A wake word heard during a turn of this device's own (over: listening, thinking or replying) is
// contended like any other wake word (#102): if this device wins, the turn goes on or is interrupted as
// before; if another device wins, cutOff ends the running turn quietly so only the other device's turn
// runs. Claimed, it chimes at once (#727), unless it was said over a turn of this device's own, where a
// sound would land on the turn, or it was heard faintly (chimeAtOnce).
func (n *Nearest) Woke(slot int) {
	over := n.busy()
	var lost func()
	if over {
		lost = n.cutOff
	}
	var early func(clarity float64) time.Time
	if !over {
		early = func(clarity float64) time.Time { return n.chimeAtOnce(slot, clarity) }
	}
	n.contend(slot, n.wakeWord(slot), n.now(), true, over,
		func() bool { return n.canAnswer(slot) },
		func(at time.Time, score float64, chimed time.Time, overTurn bool) {
			n.wonOver(over, overTurn, slot, at, score, chimed)
		},
		func() { n.wokeNow(slot) }, lost, early)
}

// chimeAtOnce plays the wake sound for a wake word in slot that this device has just claimed, heard with
// clarity, and says when, zero when it did not (#727). A faint one is not chimed for: if it wins, Home
// Assistant is asked whether it heard the word too before anything sounds (won), and if it does not,
// nothing ever does. What the voice feature leaves out is ChimeNow's.
func (n *Nearest) chimeAtOnce(slot int, clarity float64) time.Time {
	if n.chime == nil || isFaint(slot, clarity) {
		return time.Time{}
	}
	return n.chime(slot)
}

// isFaint is whether a wake word in slot, heard with clarity, is asked about before it opens if this
// device wins it (#503): under Confirm below nearest-device score, for the first wake word only.
func isFaint(slot int, clarity float64) bool {
	below := config.Get().Wake.OnHA.FaintBelow()
	return below > 0 && slot == 0 && clarity < below
}

// cutOff is a wake word said over a turn of this device's own (listening, thinking or replying) that
// another device won (#737, #102): the turn there is the one somebody started, so this device's turn
// ends quietly, leaving the other device's turn as the only one. Left running, a reply would talk over
// the other device's turn, and a listening turn would stay open after somebody repeated the wake word
// to reach another device. Only while a turn is still running here: one that has finished since has
// nothing to end.
func (n *Nearest) cutOff() {
	if !n.busy() {
		return
	}
	slog.Info("nearest device: another heard the wake word over this turn better, ending the turn")
	n.cancel()
}

// WokeGated is Woke for a wake word whose turn may still be called off (detect's contest with a command
// word): the claim goes out at once, as Woke's does, and gate decides whether the turn opens once this
// device has won it, sending what was said since at from the history.
func (n *Nearest) WokeGated(slot int, at time.Time, gate func(open func())) {
	over := n.busy()
	// Lost over a running turn (#102), the turn ends as Woke's does, but through the gate too: a command
	// word that beat the wake word here means it was not a wake word after all, and the turn goes on.
	var lost func()
	if over {
		lost = func() { gate(n.cutOff) }
	}
	// No sound before the gate: the command word may yet be what was said, and then nothing opens. The
	// turn chimes as it opens, as it always has.
	n.contend(slot, n.wakeWord(slot), at, true, over,
		func() bool { return n.canAnswer(slot) },
		func(at time.Time, score float64, _ time.Time, overTurn bool) {
			gate(func() { n.wonOver(over, overTurn, slot, at, score, time.Time{}) })
		},
		func() { gate(func() { n.woke(slot, at) }) }, lost, nil)
}

// WokeAddon is Woke / WokeGated for a wake1 add-on detection carrying its crossing token. When
// another device wins the claim, dropCrossing clears the unconsumed crossing immediately.
func (n *Nearest) WokeAddon(slot int, at time.Time, token uint64, hold bool, gate func(open func())) {
	over := n.busy()
	lost := func() {
		if n.dropCrossing != nil {
			n.dropCrossing(slot, token)
		}
		if over {
			if hold && gate != nil {
				gate(n.cutOff)
				return
			}
			n.cutOff()
		}
	}
	openNow := func() {
		if n.wokeAddon != nil {
			n.wokeAddon(slot, at, token)
			return
		}
		n.woke(slot, at)
	}
	openWon := func(heardAt time.Time, score float64, chimed time.Time, overTurn bool) {
		n.wonAddon(over, overTurn, slot, heardAt, score, chimed, token)
	}
	if hold && gate != nil {
		n.contendAddon(slot, n.wakeWord(slot), n.now(), over,
			func() bool { return n.canAnswer(slot) },
			func(heardAt time.Time, score float64, _ time.Time, overTurn bool) {
				gate(func() { openWon(heardAt, score, time.Time{}, overTurn) })
			},
			func() { gate(openNow) }, lost, nil)
		return
	}
	var early func(clarity float64) time.Time
	if !over && n.chime != nil {
		// Add-on wake words are never sent to Home Assistant's faint verifier, so they chime at
		// once regardless of ConfirmBelowScore.
		early = func(float64) time.Time { return n.chime(slot) }
	}
	n.contendAddon(slot, n.wakeWord(slot), n.now(), over,
		func() bool { return n.canAnswer(slot) },
		openWon, openNow, lost, early)
}

func (n *Nearest) wonAddon(over, overTurn bool, slot int, at time.Time, score float64, chimed time.Time, token uint64) {
	if over {
		if n.wokeAddonClear != nil {
			n.wokeAddonClear(slot, at, score, time.Time{}, true, token)
			return
		}
		n.wokeClear(slot, at, score, time.Time{}, true)
		return
	}
	if n.wokeAddonClear != nil {
		n.wokeAddonClear(slot, at, score, chimed, overTurn, token)
		return
	}
	n.wokeClear(slot, at, score, chimed, overTurn)
}

// won is a wake word this device won, having heard it with score (pending.clarity). One under Confirm below
// nearest-device score is asked about first (#503): a TV across the room can score as highly on the
// model as somebody at the device, and far lower on how clearly it stood out here, while a person in
// another room scores low here too, so it is asked about rather than dropped. Only the first wake word's:
// Home Assistant is asked about that one alone. A word with nobody to compare with never gets here.
// chimed is when its wake sound played as it was heard, zero if it did not: never for a faint one
// (chimeAtOnce). overTurn is whether any claim weighed in the contest had Over set (#102).
func (n *Nearest) won(slot int, at time.Time, score float64, chimed time.Time, overTurn bool) {
	if isFaint(slot, score) {
		slog.Info("nearest device: heard it faintly, asking home assistant", "score", round(score),
			"below", config.Get().Wake.OnHA.FaintBelow())
		n.faint(slot, at, score, overTurn)
		return
	}
	// Faint when decided, the setting changed since: it opens now, so it is answered here, unless a
	// better claim came in meanwhile.
	if by, theirs, beaten := n.FaintAnswered(at); beaten {
		slog.Info("nearest device: another heard it better before the wake opened", "by", by, "score", round(theirs))
		return
	}
	n.wokeClear(slot, at, score, chimed, overTurn)
}

// wonOver is won for a wake word claimed over a turn of this device's own (over: busy when it was
// heard), which is never asked about: while listening, the voice feature ignores the word as part of
// what is being said (#102); while thinking or replying, how clearly it stood out was measured over
// this device's own reply, and a wake word that interrupts one has always opened at once. Nor did it
// chime as it was heard, and it opens without wake word audio (overTurn).
func (n *Nearest) wonOver(over, overTurn bool, slot int, at time.Time, score float64, chimed time.Time) {
	if over {
		n.wokeClear(slot, at, score, time.Time{}, true)
		return
	}
	n.won(slot, at, score, chimed, overTurn)
}

// Confirmed is a wake this device was not sure of that Home Assistant then heard too (#685), heard at at
// with clarity and mean, measured then. It takes part in the decision as a wake over the threshold does, claimed
// only now that Home Assistant has heard it: a candidate it turned down never makes the device somebody
// is talking to stand down. decide is told whether this device answers, whether that came of a claim,
// clarity weighed against the others (only then is it the turn's to report, #727), and whether any claim
// weighed in the contest had Over set (#102). Home Assistant has already confirmed it, so a faint one is
// not asked about again (#503).
func (n *Nearest) Confirmed(slot int, at time.Time, clarity, mean float64, settled func(confirmed bool), decide func(answer, claimed, overTurn bool)) {
	over := n.busy()
	n.contendHeard(slot, n.wakeWord(slot), at, clarity, finite(mean), true, true, over, false,
		func() bool { return n.canAnswer(slot) },
		func(_ time.Time, _ float64, _ time.Time, overTurn bool) { decide(true, true, overTurn) },
		func() {
			// Answered without a claim for the word (off, unable, nobody to ask): the unsure claim
			// is taken back, or a device that heard it for sure would wait unsureFor on it for nothing.
			if settled != nil {
				settled(false)
			}
			decide(true, false, over)
		},
		func() { decide(false, true, false) }, nil)
}

// PeerWake reports whether another device in the house has an active unsure claim or a Home Assistant-
// confirmed claim for slot's wake word since from (#832). When Home Assistant confirms the first device to
// ask, a second device that heard the same word clearly better may still be asking (or hit Home Assistant's
// duplicate check): knowing the wake was a house peer's lets it join the nearest-device decision instead of
// standing down on the order the questions reached Home Assistant.
func (n *Nearest) PeerWake(slot int, from time.Time) (active, confirmed bool) {
	if !n.open() {
		return false, false
	}
	word := n.wakeWord(slot)
	if word == "" {
		return false, false
	}
	want := unsurePrefix + word
	window := config.Get().Nearest.Window()
	now := n.now()
	n.mu.Lock()
	defer n.mu.Unlock()
	for i, a := range n.others {
		if a.at.Before(from) {
			continue
		}
		if a.Word == word && a.Confirmed && !a.Withdrawn && now.Sub(a.at) < 2*window {
			return true, true
		}
		if a.Word != want || a.Withdrawn || now.Sub(a.at) >= unsureFor {
			continue
		}
		settled := false
		for _, b := range n.others[i+1:] {
			if b.From == a.From && (b.Word == word || b.Word == want && b.Withdrawn && b.Turn == a.Turn) {
				settled = true
				break
			}
		}
		if !settled {
			active = true
		}
	}
	return active, false
}

// Asking is a wake this device was not sure of, being asked about now (#685), heard with clarity and
// mean, NaN when it was not measured. The claim carries the mean, so a device that sees an older one's
// unsure claim, which has none, knows early to weigh the word by score alone (bestSince). The
// others are told with an unsure claim, so one that heard it for sure but less well waits for Home
// Assistant's answer; settled, run when the question ends, takes the claim back unless Home Assistant
// heard the word (confirmed), when the claim Confirmed makes stands in for it. Nil when nobody is told.
func (n *Nearest) Asking(slot int, clarity, mean float64) (settled func(confirmed bool)) {
	if !n.open() || !n.canAnswer(slot) {
		return nil
	}
	peers := hearing(n.peers())
	if len(peers) == 0 {
		return nil
	}
	c := config.Get()
	u := claim{From: c.Device.Name, Turn: newTurn(), Word: unsurePrefix + n.wakeWord(slot),
		Score: clarity + float64(c.Nearest.Offset) + n.lead(true), Over: n.busy(), Mean: finite(mean)}
	n.tell(peers, u)
	return func(confirmed bool) {
		if confirmed {
			return
		}
		u.Withdrawn = true
		n.tell(peers, u)
	}
}

// Answer is the same question for something other than a wake word, the next song word: of the devices
// that heard word, only the one that heard it best acts. It acts at once when this device does not take
// part, cannot act, or has nobody to ask, and only the nearest does otherwise. What it does is act, run
// after the window, and the others hear nothing of it. Word names what was said, so it is not taken for
// a wake word or for another word.
func (n *Nearest) Answer(word string, can func() bool, act func()) {
	n.contend(-1, word, n.now(), false, false, can, func(time.Time, float64, time.Time, bool) { act() }, act, nil, nil)
}

// contend is the claim every word goes through; wake is whether it is a wake word, and over whether a
// turn of this device's own was running as the word was heard (#102). open runs after the window, with
// the time the word was heard, this device's clarity for it, when its wake sound played (zero if it did
// not), and whether any claim weighed in the contest had Over set, if this device is the nearest; now
// runs in its place when there is nobody to ask. A wake word is claimed even while a turn of this
// device's own is running (#102), while another word (Answer) still passes without a claim while busy.
// lost, if not nil, runs when another device has the word instead. early, if not nil, plays the wake
// sound once the word is claimed and says when (#727), which open is then given; open's third argument
// is zero otherwise.
func (n *Nearest) contend(slot int, word string, at time.Time, wake, over bool, can func() bool, open func(time.Time, float64, time.Time, bool), now, lost func(), early func(clarity float64) time.Time) {
	if n.passes(wake, can) {
		now()
		return
	}
	n.contendHeard(slot, word, at, n.score(), n.measured(wake), wake, false, over, false, can, open, now, lost, early)
}

func (n *Nearest) contendAddon(slot int, word string, at time.Time, over bool, can func() bool, open func(time.Time, float64, time.Time, bool), now, lost func(), early func(clarity float64) time.Time) {
	if n.passes(true, can) {
		now()
		return
	}
	n.contendHeard(slot, word, at, n.score(), n.measured(true), true, false, over, true, can, open, now, lost, early)
}

// measured is this device's mean standout for a wake word's claim, or nil for any other word or when it is
// not finite.
func (n *Nearest) measured(wake bool) *float64 {
	if !wake || n.mean == nil {
		return nil
	}
	return finite(n.mean())
}

// finite is v, or nil when it is not a number a claim can carry.
func finite(v float64) *float64 {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return nil
	}
	return &v
}

// passes is whether a word goes to its turn at once, without a claim: this device does not take part,
// a turn of its own is running and the word is not a wake word (Answer), or it could not answer. A wake
// word heard during a turn of this device's own (listening, thinking or replying) is always contended
// (#102), so repeating the wake word to another device can take the turn away instead of keeping it
// locked here. The order is the one the checks always had, so can, which may ask the voice feature, is
// asked last.
func (n *Nearest) passes(wake bool, can func() bool) bool {
	if why := n.closed(); why != "" {
		n.skip(wake, why)
		return true
	}
	if !wake && n.busy() {
		return true
	}
	if !can() {
		n.skip(wake, "this device could not answer it")
		return true
	}
	return false
}

// closed is why claims are not made here, "" when they are (open).
func (n *Nearest) closed() string {
	n.mu.Lock()
	on := n.enabled
	n.mu.Unlock()
	switch {
	case !on:
		return "nearest device answers is off"
	case !n.hears():
		return "this device has no microphones"
	case config.Get().Home.HouseWord == "":
		return "no house word"
	}
	return ""
}

// skip writes why a wake word went to its turn without a decision, when that is not why the last one
// did (skipped). Only for wake words: another word (Answer) is acted on at once just as quietly as it
// always was.
func (n *Nearest) skip(wake bool, why string, args ...any) {
	if !wake {
		return
	}
	n.mu.Lock()
	same := n.skipped == why
	n.skipped = why
	n.mu.Unlock()
	if !same {
		slog.Info("nearest device: answering at once, "+why, args...)
	}
}

// lastPeerHeard is peersHeard's answer, zero without one.
func (n *Nearest) lastPeerHeard() time.Time {
	if n.peersHeard == nil {
		return time.Time{}
	}
	return n.peersHeard()
}

// contendHeard is contend with how clearly this device heard the word already measured, and its mean
// standout, nil when it was not measured; confirmed marks a wake Home Assistant confirmed (#832), over
// marks a turn running here as the word was heard (#102), lost, if not nil, runs when another device has
// it instead, and early, if not nil, chimes as the word is claimed.
func (n *Nearest) contendHeard(slot int, word string, at time.Time, clarity float64, mean *float64, isWake, confirmed, over, addon bool, can func() bool, open func(time.Time, float64, time.Time, bool), now, lost func(), early func(clarity float64) time.Time) {
	if n.passes(isWake, can) {
		now()
		return
	}
	all := n.peers()
	peers := hearing(all)
	if len(peers) == 0 {
		// The others are found over mDNS (announce): a device whose looks stop hearing them forgets
		// them all, and from then on answers every wake word at once, over the one somebody spoke to.
		last := "never"
		if t := n.lastPeerHeard(); !t.IsZero() {
			last = n.now().Sub(t).Round(time.Second).String()
		}
		n.skip(isWake, "no other devices known", "devices", len(all), "last_heard_ago", last)
		now()
		return
	}

	c := config.Get()
	window := c.Nearest.Window()
	mine := &pending{
		claim: claim{From: c.Device.Name, Turn: newTurn(), Word: word, Confirmed: confirmed, Over: over,
			Score: clarity + float64(c.Nearest.Offset) + n.lead(isWake), Mean: mean},
		at:      at,
		window:  window,
		wake:    isWake,
		addon:   addon || strings.HasPrefix(word, wake.AddonPrefix),
		slot:    slot,
		clarity: clarity,
		peers:   len(peers),
		told:    min(len(peers), maxPeers),
		lost:    lost,
	}
	n.mu.Lock()
	prev := n.mine
	n.mine = mine
	n.skipped = ""
	n.mu.Unlock()

	n.fanout(peers, mine)
	// The sound goes as the claim does (#727), but not for a repeat: a detector can fire again on the
	// same words a second or two later (#661), and a device that lost the first, which has no turn to
	// ignore it with, would chime again for nothing. It is claimed all the same, as before.
	if early != nil && !repeats(prev, word, at) {
		chimed := early(clarity)
		n.mu.Lock()
		mine.chimed = chimed
		n.mu.Unlock()
	}
	n.after(window, func() { n.decide(word, mine, can, open) })
}

// repeats is whether a word heard at at is the same one as prev, this device's last claim: the same
// word, within kept of it. A turn that claim opened here may have ended by then, quickly canceled, and
// the word then opens its turn with its own sound, as before. Called without the lock: prev's word and
// time never change once it is made.
func repeats(prev *pending, word string, at time.Time) bool {
	if prev == nil || prev.Word != word {
		return false
	}
	return at.Sub(prev.at) < kept
}

// decide is the end of the window: the turn opens unless a claim heard since a window before the word
// beat this one, or a device had already answered it.
//
// Whether this device can still answer is asked again here: the window is long enough for Home Assistant
// to go, or a call to start. One that cannot does not claim the word as answered, so a later device that
// can is not told to stand down for it, and it is passed on all the same, to say so in the usual way.
func (n *Nearest) decide(word string, mine *pending, can func() bool, open func(time.Time, float64, time.Time, bool)) {
	n.mu.Lock()
	chimed := mine.chimed
	n.mu.Unlock()
	overTurn := mine.Over
	defer func() {
		// Whatever went wrong here, the wake word is still somebody talking to a device.
		if r := recover(); r != nil {
			slog.Error("nearest device: deciding failed, answering", "panic", r)
			open(mine.at, mine.clarity, chimed, overTurn)
		}
	}()

	able := can()
	// A faint win is asked about before it opens (won), and is only provisional until Home Assistant
	// hears it too (#944). Not one said over a turn of this device's own (wonOver), not an add-on
	// wake word (Home Assistant lacks the add-on's model), nor one Home Assistant already confirmed.
	faint := mine.wake && !mine.addon && mine.slot >= 0 && !mine.Confirmed && !mine.Over && isFaint(mine.slot, mine.clarity)
	now := n.now()
	var best, unsure arrived
	var inWindow, posted int
	var overBy string
	var beaten, elsewhere, current, hold, first bool
	func() {
		n.mu.Lock()
		defer n.mu.Unlock()
		if current = n.mine == mine; !current {
			return
		}
		from := mine.at.Add(-mine.window)
		best, beaten = n.bestSince(from, mine.claim)
		overTurn, overBy = n.overSince(from, mine.claim)
		if !overTurn && mine.wake {
			if by := n.runningPeer(now); by != "" {
				overTurn, overBy = true, by
			}
		}
		elsewhere = mine.elsewhere
		if !beaten && !elsewhere && able {
			unsure, hold = n.unsureSince(from, mine.claim, now)
			// However many unsure claims come, the wake word is held unsureFor at most in all: each new
			// one would otherwise start the wait again, and a device that kept sending them (a broken
			// one, or one that has lost track of its turns) would keep this one from ever answering.
			if hold && !mine.held.IsZero() && now.Sub(mine.held) >= unsureFor {
				hold = false
			}
			if hold {
				first = mine.held.IsZero()
				if first {
					mine.held = now
				}
			}
		}
		answer := !beaten && !elsewhere && able && !hold
		mine.provisional = answer && faint
		mine.answered = answer && !faint
		if mine.answered && mine.answeredAt.IsZero() {
			mine.answeredAt = now
		}
		inWindow = n.claimsSince(from, mine.claim)
		posted = mine.posted
	}()
	if current && hold {
		if first {
			slog.Info("nearest device: waiting on a device asking home assistant", "word", word,
				"mine", round(mine.Score), "theirs", round(unsure.Score), "by", unsure.From)
		}
		n.after(heldPoll, func() { n.decide(word, mine, can, open) })
		return
	}
	if !current {
		// A confirmed wake still needs its answer so the conversation does not wait on it; a wake
		// over a running turn was only replaced by a newer claim of this device's own, not lost to
		// another device, so it must not cancel the turn (#102).
		if mine.Confirmed && mine.lost != nil {
			mine.lost()
		}
		return
	}

	switch {
	case elsewhere:
		slog.Info("nearest device: another had already answered", "word", word, "score", round(mine.Score),
			"chimed_early", !chimed.IsZero())
		if mine.lost != nil {
			mine.lost()
		}
	case beaten:
		slog.Info("nearest device: another heard it better", "word", word, "mine", round(mine.Score),
			"theirs", round(best.Score), "by", best.From, "chimed_early", !chimed.IsZero())
		if mine.lost != nil {
			mine.lost()
		}
	case !able:
		slog.Info("nearest device: could not answer after all, passing it on", "word", word)
		open(mine.at, mine.clarity, chimed, overTurn)
	default:
		args := []any{
			"word", word, "score", round(mine.Score), "clarity", round(mine.clarity),
			"waited", now.Sub(mine.at).Round(time.Millisecond), "held", !mine.held.IsZero(), "peers", mine.peers,
			"chimed_early", !chimed.IsZero(), "over_turn", overTurn,
			"claims_in_window", inWindow, "sent", fmt.Sprintf("%d/%d", posted, mine.told),
		}
		if mine.provisional {
			args = append(args, "provisional", true)
		}
		if overBy != "" {
			args = append(args, "over_by", overBy)
		}
		slog.Info("nearest device: answering", args...)
		open(mine.at, mine.clarity, chimed, overTurn)
	}
}

// onCallLead is added to a claim from a device on a call, in the same dB of standout the claims are
// made of. Enough to win a word another device heard about as well, the call being what somebody most
// likely meant; not so much that a word somebody said to a device in another room, and heard faintly
// here, goes to the call.
const onCallLead = 6

// overTurnLead is added to a claim for a wake word said while this device is thinking or replying
// (#102). Its clarity is measured over its own reply, which buries the word, so a small lead keeps a
// wake word meant to interrupt this device from going to another that barely heard it, without locking
// the turn here when someone speaks to a device that hears them clearly better. While listening, nothing
// is playing here and there is no lead.
const overTurnLead = 3

// lead is what this device's claim for a word leads by: onCallLead on a call, and overTurnLead for a
// wake word said while this device is thinking or replying (#102). While listening, the lead is zero,
// so repeating the wake word to another device hands the turn over cleanly. Both count once: on a call
// it stays onCallLead, never stacked. It goes into the claim's Score, so a device on an older release
// weighs it as this one does, and every device still agrees on who answers.
func (n *Nearest) lead(wake bool) float64 {
	if n.onCall != nil && n.onCall() {
		return onCallLead
	}
	if wake && n.interrupting != nil && n.interrupting() {
		return overTurnLead
	}
	return 0
}

// bestSince is the best claim from another device since from, and whether it beats mine. Called with
// the lock held. The word is weighed by score alone (better) if any claim for it in the window has no
// mean, an unsure one included: a device on an older release sends its confirmed claim late, after some
// devices have decided, but its unsure claim early, so every device sees it in time and none switches
// order partway through.
func (n *Nearest) bestSince(from time.Time, mine claim) (arrived, bool) {
	var best arrived
	found := false
	measured := mine.Mean != nil
	unsure := unsurePrefix + mine.Word
	for _, a := range n.others {
		if !a.at.Before(from) && (a.Word == mine.Word || a.Word == unsure) {
			measured = measured && a.Mean != nil
		}
	}
	for _, a := range n.others {
		if a.at.Before(from) || a.Word != mine.Word {
			continue
		}
		if !found || better(a.claim, best.claim, measured) {
			best, found = a, true
		}
	}
	return best, found && better(best.claim, mine, measured)
}

// claimsSince is how many claims from other devices for mine's word, unsure ones included, came since
// from, for the log. Called with the lock held.
func (n *Nearest) claimsSince(from time.Time, mine claim) int {
	unsure := unsurePrefix + mine.Word
	count := 0
	for _, a := range n.others {
		if !a.at.Before(from) && (a.Word == mine.Word || a.Word == unsure) {
			count++
		}
	}
	return count
}

// BeatenSince is a faint win heard at at that Home Assistant has now heard too (#944), weighed again
// against every claim kept since a window before it: one from a device that heard it better, which may
// have come after this device decided, while Home Assistant was asked, means that device answers, and by
// and theirs name it. Otherwise the win is this device's answer from now on, and a later claim for the
// word is told so, as for any wake answered here. A wake this device no longer holds as a faint win is
// never beaten: it opens as it did before.
func (n *Nearest) BeatenSince(at time.Time) (by string, theirs float64, beaten bool) {
	return n.settleFaint(at)
}

// settleFaint turns the provisional faint win heard at at into an answer here, unless meanwhile a
// better claim came in or a device said it had already answered (a 409 to this device's own claim):
// then it is beaten, and the caller stands down. A win that is no longer this device's provisional
// one answers as before.
func (n *Nearest) settleFaint(at time.Time) (by string, theirs float64, beaten bool) {
	now := n.now()
	n.mu.Lock()
	defer n.mu.Unlock()
	mine := n.mine
	if mine == nil || !mine.provisional || !mine.at.Equal(at) {
		return "", 0, false
	}
	mine.provisional = false
	if mine.elsewhere {
		return mine.elsewhereBy, 0, true
	}
	from := mine.at.Add(-mine.window)
	fresh := n.others[:0]
	for _, a := range n.others {
		if now.Sub(a.at) < kept {
			fresh = append(fresh, a)
		}
	}
	n.others = fresh
	best, beaten := n.bestSince(from, mine.claim)
	if beaten {
		return best.From, best.Score, true
	}
	mine.answered, mine.answeredAt = true, now
	return "", 0, false
}

// FaintAnswered is a faint win heard at at that opens without Home Assistant being asked (#944): it
// is answered here, as any wake this device won, unless it was beaten while it waited to open
// (settleFaint), which it reports so the turn does not open.
func (n *Nearest) FaintAnswered(at time.Time) (by string, theirs float64, beaten bool) {
	return n.settleFaint(at)
}

// overSince reports whether any claim weighed in this contest since from — this device's own or a
// peer's for the same word, unsure claims included — was made while that device had a turn running,
// and names the device (#102). Called with the lock held. When true, another device's reply may be
// underneath the wake word in the winning device's microphones, so the turn opens without wake word
// audio.
func (n *Nearest) overSince(from time.Time, mine claim) (bool, string) {
	if mine.Over {
		return true, mine.From
	}
	unsure := unsurePrefix + mine.Word
	for _, a := range n.others {
		if !a.at.Before(from) && (a.Word == mine.Word || a.Word == unsure) && a.Over {
			return true, a.From
		}
	}
	return false, ""
}

// runningPeer returns the name of a peer known to be running a turn at now (whose latest turn-state
// message said Running and has not expired after turnTTL), or "" if none is (#102). Nearest device has
// no per-room hearing-range map, so any peer in the house whose turn is running counts. Called with the
// lock held. When more than one peer is running, the name that sorts first is returned so logs are
// stable.
func (n *Nearest) runningPeer(now time.Time) string {
	best := ""
	for _, pt := range n.peerTurns {
		if !pt.running || now.Sub(pt.at) >= turnTTL {
			continue
		}
		if best == "" || pt.from < best {
			best = pt.from
		}
	}
	return best
}

// tookTurn records a verified turn-state message from another device (#102). A message with an older
// or equal sequence number is ignored so a late "ended" arriving out of order cannot clear a newer
// "started". Receiving a peer's turn state never stops a turn running here: two people may be talking
// to two devices in different rooms, and a running turn still ends only through cutOff when this device
// claimed and lost.
func (n *Nearest) tookTurn(ts turnState) {
	now := n.now()
	key := strings.ToLower(ts.From)
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.peerTurns == nil {
		n.peerTurns = map[string]peerTurn{}
	}
	for k, pt := range n.peerTurns {
		if now.Sub(pt.at) >= turnTTL {
			delete(n.peerTurns, k)
		}
	}
	if prev, ok := n.peerTurns[key]; ok && ts.Seq <= prev.seq {
		slog.Debug("nearest device: ignoring stale peer turn state", "from", ts.From,
			"running", ts.Running, "seq", ts.Seq, "have_seq", prev.seq)
		return
	}
	n.peerTurns[key] = peerTurn{
		from:    ts.From,
		running: ts.Running,
		seq:     ts.Seq,
		at:      now,
	}
	slog.Debug("nearest device: peer turn state", "from", ts.From, "running", ts.Running, "seq", ts.Seq)
}

// nextTurnSeqLocked returns the next strictly increasing turn-state sequence number (#102). Seeding
// from wall-clock milliseconds keeps the sequence advancing across restarts (a peer whose clock is off
// by more than auth's skew is refused anyway), while n.turnSeq+1 keeps it strictly increasing even if
// two transitions happen in the same millisecond or the clock steps back. Called with the lock held.
func (n *Nearest) nextTurnSeqLocked(now time.Time) uint64 {
	n.turnSeq++
	if ms := now.UnixMilli(); ms > 0 && uint64(ms) > n.turnSeq {
		n.turnSeq = uint64(ms)
	}
	return n.turnSeq
}

// turnStateChanged is called when this device's own voice turn opens (running=true) or ends
// (running=false) (#102). It notifies the same peers claims go to so a neighbor winning a wake word
// while this device is mid-turn opens without wake word audio even when this device's own reply drowned
// the word and it sent no claim. Sending is fire-and-forget and never blocks the voice path.
func (n *Nearest) turnStateChanged(running bool) {
	if running {
		n.turnStarted()
	} else {
		n.turnEnded()
	}
}

func (n *Nearest) turnStarted() {
	now := n.now()
	if !n.open() {
		n.mu.Lock()
		n.turnRunning = true
		n.mu.Unlock()
		return
	}
	peers := hearing(n.peers())
	var (
		gen      uint64
		seq      uint64
		send     bool
		prevStop func()
	)
	n.mu.Lock()
	if n.turnRunning {
		n.mu.Unlock()
		return
	}
	n.turnRunning = true
	n.turnGen++
	gen = n.turnGen
	prevStop = n.stopTurnRefresh
	n.stopTurnRefresh = nil
	if len(peers) > 0 && n.enabled && n.hears() && config.Get().Home.HouseWord != "" {
		send = true
		n.turnAnnounced = true
		seq = n.nextTurnSeqLocked(now)
	}
	n.mu.Unlock()

	if prevStop != nil {
		prevStop()
	}
	if send {
		n.tellTurn(peers, turnState{From: config.Get().Device.Name, Running: true, Seq: seq})
	}
	n.scheduleTurnRefresh(gen)
}

func (n *Nearest) turnEnded() {
	now := n.now()
	var (
		seq       uint64
		announced bool
		prevStop  func()
	)
	n.mu.Lock()
	if !n.turnRunning {
		n.mu.Unlock()
		return
	}
	n.turnRunning = false
	n.turnGen++
	prevStop = n.stopTurnRefresh
	n.stopTurnRefresh = nil
	announced = n.turnAnnounced
	n.turnAnnounced = false
	if announced && config.Get().Home.HouseWord != "" {
		seq = n.nextTurnSeqLocked(now)
	}
	n.mu.Unlock()

	if prevStop != nil {
		prevStop()
	}
	if seq == 0 {
		return
	}
	if peers := hearing(n.peers()); len(peers) > 0 {
		n.tellTurn(peers, turnState{From: config.Get().Device.Name, Running: false, Seq: seq})
	}
}

// scheduleTurnRefresh arms the periodic refresh for turn generation gen, stopping it at once if the
// turn ended before the timer was stored (#102).
func (n *Nearest) scheduleTurnRefresh(gen uint64) {
	if n.afterRefresh == nil {
		return
	}
	stop := n.afterRefresh(turnRefresh, func() { n.refreshTurn(gen) })
	n.mu.Lock()
	still := n.turnRunning && n.turnGen == gen
	var prevStop func()
	if still {
		prevStop = n.stopTurnRefresh
		n.stopTurnRefresh = stop
	}
	n.mu.Unlock()
	if prevStop != nil {
		prevStop()
	}
	if !still && stop != nil {
		stop()
	}
}

// refreshTurn re-sends Running=true while turn generation gen is still active (#102), keeping peers
// from expiring a long turn after turnTTL.
func (n *Nearest) refreshTurn(gen uint64) {
	if !n.open() {
		return
	}
	peers := hearing(n.peers())
	now := n.now()
	var (
		seq  uint64
		send bool
		keep bool
	)
	n.mu.Lock()
	if n.turnRunning && n.turnGen == gen {
		keep = true
		if len(peers) > 0 && n.enabled && n.hears() && config.Get().Home.HouseWord != "" {
			send = true
			n.turnAnnounced = true
			seq = n.nextTurnSeqLocked(now)
		}
	}
	n.mu.Unlock()
	if !keep {
		return
	}
	if send {
		n.tellTurn(peers, turnState{From: config.Get().Device.Name, Running: true, Seq: seq})
	}
	n.scheduleTurnRefresh(gen)
}

// unsureSince is the best unsure claim from another device since from that beats mine and is still
// waited on: neither withdrawn nor followed by that device's claim for the word itself, and younger
// than unsureFor. Called with the lock held.
func (n *Nearest) unsureSince(from time.Time, mine claim, now time.Time) (arrived, bool) {
	want := unsurePrefix + mine.Word
	var best arrived
	found := false
	for i, a := range n.others {
		if a.at.Before(from) || a.Word != want || a.Withdrawn || now.Sub(a.at) >= unsureFor {
			continue
		}
		settled := false
		for _, b := range n.others[i+1:] {
			if b.From == a.From && (b.Word == mine.Word || b.Word == want && b.Withdrawn && b.Turn == a.Turn) {
				settled = true
				break
			}
		}
		if settled {
			continue
		}
		c := a.claim
		c.Word = mine.Word
		if better(c, mine, false) && (!found || better(a.claim, best.claim, false)) {
			best, found = a, true
		}
	}
	return best, found
}

// better is whether a heard the word better than b. measured is whether every claim for the word in the
// window carries its mean, decided for the whole contest rather than per pair, so an older device and a
// newer one never split. Unmeasured, it is the score, then the name that sorts first. Measured, scores
// rounded to the same dB are a near-tie, broken by the mean standout (steadier than the peak the score is
// made of, and against each device's own floor, so a hotter mic or louder room does not win it), then
// the exact score, then the name.
func better(a, b claim, measured bool) bool {
	if measured {
		if ra, rb := math.Round(a.Score), math.Round(b.Score); ra != rb {
			return ra > rb
		}
		if *a.Mean != *b.Mean {
			return *a.Mean > *b.Mean
		}
	}
	if a.Score != b.Score {
		return a.Score > b.Score
	}
	return a.From < b.From
}

// answeredElsewhere is a device that had already answered telling this one so, for the claim mine.
func (n *Nearest) answeredElsewhere(mine *pending, by string) {
	n.mu.Lock()
	mine.elsewhere, mine.elsewhereBy = true, by
	n.mu.Unlock()
	slog.Debug("nearest device: told the word was already answered", "by", by)
}

// took is a claim that arrived from another device. It answers whether this device has already
// answered the same wake word: a claim that comes after that, however much better, is too late, and the
// device that sent it stands down.
//
// A detector can fire again on the same words a second or two later (#661), so the turn this device
// opened keeps being claimed for as long as it lasts, up to kept: past the window alone, another device's
// repeat found nobody to tell it the word was taken, and opened a second turn. When a new wake word is
// heard here during a running turn, n.mine is replaced by that new claim with answered false (#102), so
// claims for the new word are contended instead of turned away, and if this device loses it, this device
// does not report "already answered" for it. A faint win waiting on Home Assistant has not answered
// (pending.provisional, #944): a claim then is kept, for BeatenSince to weigh. A claim that is turned away as already answered is not kept
// in others: the peer that sent it is standing down, so it must not beat a newer claim of this device's
// own and leave neither device answering.
func (n *Nearest) took(c claim) (answeredHere bool) {
	busy := n.busy()
	now := n.now()
	var notify func(string)
	var lateBy time.Duration
	var provisional bool
	defer func() {
		if lateBy > 0 {
			slog.Info("nearest device: a claim came after this device decided", "from", c.From,
				"score", round(c.Score), "late_by", lateBy.Round(time.Millisecond), "answered_here", answeredHere,
				"provisional", provisional)
		}
	}()
	func() {
		n.mu.Lock()
		defer n.mu.Unlock()
		fresh := n.others[:0]
		for _, a := range n.others {
			if now.Sub(a.at) < kept {
				fresh = append(fresh, a)
			}
		}
		n.others = fresh
		mine := n.mine
		if mine != nil && mine.Word == c.Word && !c.Confirmed {
			// A claim for the same word made as the word was said, that came once this device's window
			// had closed (#944): sent late, slow on the network, or a clock apart. A confirmed one comes
			// late by its nature, once Home Assistant has heard the word.
			if late := now.Sub(mine.at.Add(mine.window)); late > 0 && now.Sub(mine.at) < kept {
				lateBy, provisional = late, mine.provisional
			}
		}
		if mine != nil && mine.answered && mine.Word == c.Word {
			at := mine.answeredAt
			if at.IsZero() {
				at = mine.at
			}
			since := now.Sub(at)
			answeredHere = since <= 2*mine.window || busy && now.Sub(mine.at) < kept
		}
		if answeredHere {
			return
		}
		n.others = append(n.others, arrived{claim: c, at: now})
		if c.Confirmed && !c.Withdrawn && c.Word != "" {
			notify = n.peerConfirmed
		}
	}()
	if notify != nil {
		notify(c.Word)
	}
	return answeredHere
}

func round(v float64) float64 { return float64(int(v*10+0.5)) / 10 }

func newTurn() string {
	var b [8]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

// readSigned checks an incoming house request's method, local-network origin, signature header and body
// before returning the verified bytes and current config (#102). Claims and turn-state updates share
// this exact check so neither has a weaker path.
func (n *Nearest) readSigned(w http.ResponseWriter, r *http.Request, what string) ([]byte, config.Config, bool) {
	if r.Method != http.MethodPost {
		web.Refuse(w, "post "+what, http.StatusMethodNotAllowed)
		return nil, config.Config{}, false
	}
	// A house message is this house's only: never one from away, over the tailnet.
	if web.AwayRequest(r) {
		http.NotFound(w, r)
		return nil, config.Config{}, false
	}
	// The header first, and the body only with a deadline: nothing that has not signed is waited on.
	if err := looksSigned(r.Header.Get(authHeader), time.Now()); err != nil {
		warn(n.now(), "nearest device: "+what+" that does not check out", "from", r.RemoteAddr, "err", err)
		web.Refuse(w, "not this house", http.StatusForbidden)
		return nil, config.Config{}, false
	}
	_ = http.NewResponseController(w).SetReadDeadline(time.Now().Add(bodyWithin))
	body, err := readBody(r)
	if err != nil {
		web.Refuse(w, "not "+what, http.StatusBadRequest)
		return nil, config.Config{}, false
	}
	c := config.Get()
	if err := verify(c.Home.HouseWord, c.Device.Name, r.Header.Get(authHeader), body, time.Now()); err != nil {
		warn(n.now(), "nearest device: "+what+" that does not check out", "from", r.RemoteAddr, "err", err)
		web.Refuse(w, "not this house", http.StatusForbidden)
		return nil, config.Config{}, false
	}
	return body, c, true
}

// receive takes a claim from another device of this house.
func (n *Nearest) receive(w http.ResponseWriter, r *http.Request) {
	body, c, ok := n.readSigned(w, r, "a claim")
	if !ok {
		return
	}
	var cl claim
	if err := json.Unmarshal(body, &cl); err != nil || cl.From == "" {
		web.Refuse(w, "not a claim", http.StatusBadRequest)
		return
	}
	if cl.From == c.Device.Name {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if n.took(cl) {
		w.Header().Set(answeredHeader, answeredMAC(c.Home.HouseWord, nonceOf(r.Header.Get(authHeader)), cl.From, c.Device.Name))
		http.Error(w, "answered here already", http.StatusConflict)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// receiveTurn takes a turn-state update from another device of this house (#102).
func (n *Nearest) receiveTurn(w http.ResponseWriter, r *http.Request) {
	body, c, ok := n.readSigned(w, r, "a turn state")
	if !ok {
		return
	}
	var ts turnState
	if err := json.Unmarshal(body, &ts); err != nil || ts.From == "" || ts.Seq == 0 {
		web.Refuse(w, "not a turn state", http.StatusBadRequest)
		return
	}
	if strings.EqualFold(ts.From, c.Device.Name) {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	n.tookTurn(ts)
	w.WriteHeader(http.StatusNoContent)
}

// warned is when a warning about another device's claims or answers was last written, for warn.
var warned struct {
	sync.Mutex
	at time.Time
}

// warn logs, at most once every warnEvery: whatever is sending bad claims or unproven refusals may send
// them as fast as it likes.
func warn(now time.Time, msg string, args ...any) {
	warned.Lock()
	quiet := !warned.at.IsZero() && now.Sub(warned.at) < warnEvery
	if !quiet {
		warned.at = now
	}
	warned.Unlock()
	if !quiet {
		slog.Warn(msg, args...)
	}
}

// noted is when a line about sending a claim to each other device was last written, for note.
var noted struct {
	sync.Mutex
	at map[string]time.Time
}

// note logs at Info, at most once every warnEvery for each other device and line (#944): a claim not delivered,
// refused or slow is per wake word, and a device that stays away or slow says so once a minute, not at
// every wake. They were written only for debugging, so a device that answered alongside another could
// not say whether its claim had gone.
func note(now time.Time, to, msg string, args ...any) {
	key := to + "\x00" + msg
	noted.Lock()
	last, seen := noted.at[key]
	quiet := seen && now.Sub(last) < warnEvery
	if !quiet {
		if noted.at == nil {
			noted.at = map[string]time.Time{}
		}
		if len(noted.at) > 4*maxPeers {
			clear(noted.at)
		}
		noted.at[key] = now
	}
	noted.Unlock()
	if !quiet {
		slog.Info(msg, args...)
	}
}

// claimControl keeps claims in the house: announce's IsGlobalUnicast lets 100.64.0.0/10 and
// fd7a:115c:a1e0::/48 through (including from a bridge record), and a claim signed with the house word
// must not go out over a tailnet or to an upstream CGNAT peer. A home network numbered in 100.64.0.0/10
// on one of this device's own non-tailnet interfaces is still let through, as web.Away lets it through.
func claimControl(_, address string, _ syscall.RawConn) error {
	if !web.FromTailnet(address) {
		return nil
	}
	host, _, err := net.SplitHostPort(address)
	if err != nil {
		return err
	}
	ip, err := netip.ParseAddr(host)
	if err != nil {
		return err
	}
	ip = ip.Unmap()
	_, nets := web.LocalNets()
	for _, n := range nets {
		if n.Contains(ip) {
			return nil
		}
	}
	return fmt.Errorf("nearest device: %s is a tailnet or CGNAT address, not on this network", host)
}

// capPeers keeps the first maxPeers of peers, and says so in the log (at most once every warnEvery)
// when it leaves any out: those devices are not told, and may answer the same wake word.
func capPeers(peers []announce.Peer) []announce.Peer {
	if len(peers) <= maxPeers {
		return peers
	}
	warn(time.Now(), "nearest device: more devices than are told about a wake word; the rest are left out",
		"devices", len(peers), "told", maxPeers, "first_left_out", peers[maxPeers].Name)
	return peers[:maxPeers]
}

// client sends claims. Connections are kept between wakes, so the next claim does not wait on a new
// one; the timeout is the longest window, after which a claim is of no use to anybody.
var client = &http.Client{
	Timeout: time.Duration(config.MaxNearestWindowMs) * time.Millisecond,
	Transport: tlsskip.Wrap(&http.Transport{
		DialContext:         (&net.Dialer{Timeout: time.Duration(config.MaxNearestWindowMs) * time.Millisecond, Control: claimControl}).DialContext,
		MaxIdleConnsPerHost: 1,
		IdleConnTimeout:     10 * time.Minute,
	}),
}

// post sends a claim to one other device, and answers whether that device said, with proof, that it had
// already answered the word. Anything else, failing to arrive included, says so in the log at most: the
// device answers without it, as it would have anyway.
func post(p announce.Peer, c claim) (answeredThere bool) {
	body, err := json.Marshal(c)
	if err != nil {
		slog.Warn("nearest device: a claim that could not be written", "err", err)
		return false
	}
	word := config.Get().Home.HouseWord
	ctx, cancel := context.WithTimeout(context.Background(), client.Timeout)
	defer cancel()
	url := "http://" + net.JoinHostPort(p.Address, fmt.Sprint(p.Port)) + path
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return false
	}
	start := time.Now()
	header := sign(word, p.Name, body, start)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(authHeader, header)
	resp, err := client.Do(req)
	took := time.Since(start)
	if err != nil {
		note(time.Now(), p.Name, "nearest device: claim not delivered", "to", p.Name, "word", c.Word,
			"ms", took.Milliseconds(), "err", err)
		return false
	}
	_ = resp.Body.Close()
	// Over half the window, the claim most likely reached that device after it had decided (#944).
	if took > config.Get().Nearest.Window()/2 {
		note(time.Now(), p.Name, "nearest device: claim slow to deliver", "to", p.Name, "word", c.Word,
			"ms", took.Milliseconds(), "status", resp.StatusCode)
	}
	if resp.StatusCode == http.StatusConflict {
		if answeredBy(word, header, resp.Header.Get(answeredHeader), c.From, p.Name) {
			return true
		}
		warn(time.Now(), "nearest device: told the word was answered, without proof; answering anyway", "by", p.Name)
		return false
	}
	if resp.StatusCode >= 300 {
		note(time.Now(), p.Name, "nearest device: claim refused", "to", p.Name, "word", c.Word, "status", resp.Status)
	}
	return false
}

// postTurn sends a turn-state update to one other device (#102). Signed and bounded like post; an older
// device answering 404 or any network failure logs at debug only and is otherwise ignored.
func postTurn(p announce.Peer, ts turnState) {
	body, err := json.Marshal(ts)
	if err != nil {
		slog.Debug("nearest device: turn state could not be written", "err", err)
		return
	}
	word := config.Get().Home.HouseWord
	if word == "" {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), client.Timeout)
	defer cancel()
	url := "http://" + net.JoinHostPort(p.Address, fmt.Sprint(p.Port)) + turnPath
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(authHeader, sign(word, p.Name, body, time.Now()))
	resp, err := client.Do(req)
	if err != nil {
		slog.Debug("nearest device: turn state not delivered", "to", p.Name, "running", ts.Running, "err", err)
		return
	}
	_ = resp.Body.Close()
	if resp.StatusCode >= 300 {
		slog.Debug("nearest device: turn state refused", "to", p.Name, "running", ts.Running, "status", resp.Status)
		return
	}
	slog.Debug("nearest device: turn state sent", "to", p.Name, "running", ts.Running, "seq", ts.Seq)
}

// wordName is a wake word as the devices compare it (wakeword.SharedName): voice compares another
// device's confirmed word with its own the same way.
func wordName(id string) string { return wakeword.SharedName(id) }
