package speaker

import (
	"errors"
	"testing"
	"time"
)

// The checkers gate as idle.go uses it, built here so the tests run on every build.
var testGate = &ampGate{control: "Ext_Speaker_Amp_Switch", on: "Off", off: "On", mute: "OUT Playback Switch"}

// Going to sleep mutes the line-out before the amplifier goes off, and waking turns the amplifier on
// before the line-out is let go: the order that does not pop either way.
func TestAmpGateOrder(t *testing.T) {
	sleep := testGate.sleep()
	if len(sleep) != 2 || sleep[0].name != "OUT Playback Switch" || sleep[0].level != 0 || sleep[0].value != "" ||
		sleep[1].name != "Ext_Speaker_Amp_Switch" || sleep[1].value != "On" {
		t.Errorf("sleep: %+v", sleep)
	}
	on, unmute := testGate.wake(true)
	if len(on) != 1 || on[0].name != "Ext_Speaker_Amp_Switch" || on[0].value != "Off" {
		t.Errorf("wake, on: %+v", on)
	}
	if len(unmute) != 1 || unmute[0].name != "OUT Playback Switch" || unmute[0].level != 1 || unmute[0].value != "" {
		t.Errorf("wake, unmute: %+v", unmute)
	}
}

// On the jack the line-out's mute is the headphone path's: waking only brings the amplifier back.
func TestAmpGateWakeLeavesTheJacksMute(t *testing.T) {
	on, unmute := testGate.wake(false)
	if len(on) != 1 || len(unmute) != 0 {
		t.Errorf("wake on the jack: on %+v, unmute %+v", on, unmute)
	}
}

// The amplifier sleeps idleAfter after the speaker was last wanted, not before, and anything wanting
// it starts the count again.
func TestIdleAmpSleepsAfterIdle(t *testing.T) {
	var a idleAmp
	idleAfter := ampIdleAfter()
	t0 := time.Unix(0, 0)
	if act, hold := a.step(t0, false, idleAfter); act != ampNone || hold {
		t.Fatalf("first idle period: %v %v", act, hold)
	}
	if act, _ := a.step(t0.Add(idleAfter-time.Millisecond), false, idleAfter); act != ampNone {
		t.Fatal("asleep before idleAfter")
	}
	a.step(t0.Add(idleAfter-time.Millisecond), true, idleAfter) // wanted again: the count starts over
	if act, _ := a.step(t0.Add(idleAfter), false, idleAfter); act != ampNone {
		t.Fatal("a period that wanted the speaker did not restart the count")
	}
	t1 := t0.Add(idleAfter)
	if act, hold := a.step(t1.Add(idleAfter), false, idleAfter); act != ampSleep || hold {
		t.Fatalf("idleAfter idle: %v %v, want a sleep with nothing held", act, hold)
	}
	if act, _ := a.step(t1.Add(2*idleAfter), false, idleAfter); act != ampNone {
		t.Fatal("a second sleep started while the first was in progress")
	}
}

// A sound for a sleeping amplifier wakes it and waits, period after period, until it is awake: held,
// not dropped.
func TestIdleAmpHoldsTheFirstSoundUntilAwake(t *testing.T) {
	var a idleAmp
	now := time.Unix(0, 0)
	a.settled(ampAsleep)
	if act, hold := a.step(now, false, ampIdleAfter()); act != ampNone || hold {
		t.Fatalf("asleep and idle: %v %v", act, hold)
	}
	if act, hold := a.step(now, true, ampIdleAfter()); act != ampWake || !hold {
		t.Fatalf("asleep and wanted: %v %v, want a wake with the audio held", act, hold)
	}
	for range 3 {
		if act, hold := a.step(now, true, ampIdleAfter()); act != ampNone || !hold {
			t.Fatalf("waking: %v %v, want the audio still held and no second wake", act, hold)
		}
	}
	a.settled(ampAwake)
	if act, hold := a.step(now, true, ampIdleAfter()); act != ampNone || hold {
		t.Fatalf("awake: %v %v", act, hold)
	}
}

// Audio arriving while the amplifier goes down waits for the sleep to finish and the wake after it.
func TestIdleAmpHoldsWhatArrivesWhileGoingDown(t *testing.T) {
	var a idleAmp
	a.state = ampSleeping
	if _, hold := a.step(time.Now(), false, ampIdleAfter()); hold {
		t.Error("going down with nothing to play held something")
	}
	if act, hold := a.step(time.Now(), true, ampIdleAfter()); act != ampNone || !hold {
		t.Errorf("going down with audio: %v %v", act, hold)
	}
	a.settled(ampAsleep)
	if act, hold := a.step(time.Now(), true, ampIdleAfter()); act != ampWake || !hold {
		t.Errorf("asleep with audio waiting: %v %v", act, hold)
	}
}

// Every lane counts as wanting the speaker, and so does a claim holding it; audio going to a sink does
// not want the codec's amplifier.
func TestPlayerWanted(t *testing.T) {
	p := &Player{}
	if p.wanted() {
		t.Fatal("an empty player wants the speaker")
	}
	p.Hold(true)
	if !p.wanted() {
		t.Error("a claim holding the speaker does not count")
	}
	p.Hold(false)
	for name, set := range map[string]func(){
		"pending": func() { p.pending = []int16{1, 1} },
		"bed":     func() { p.bed = []int16{1, 1} },
		"under":   func() { p.under = []int16{1, 1} },
		"bell":    func() { p.bell = []int16{1, 1} },
		"ringing": func() { p.ringing.Store(true) },
		"source":  func() { p.Attach(silentSource{}) },
	} {
		p.pending, p.bed, p.under, p.bell = nil, nil, nil, nil
		p.ringing.Store(false)
		p.Attach(nil)
		set()
		if !p.wanted() {
			t.Errorf("%s does not count", name)
		}
	}
	p.sink.Store(&sinkState{})
	if p.wanted() {
		t.Error("audio going to a sink wants the codec's amplifier")
	}
	// The ultrasound tone goes to the codec whatever else goes to the sink: it keeps the amplifier
	// awake, or the microphones hear nothing of it (techo5-dot#129).
	p.pending, p.bed, p.under, p.bell = nil, nil, nil, nil
	p.ringing.Store(false)
	p.Attach(nil)
	p.SetUltrasound(34000)
	if !p.wanted() {
		t.Error("the ultrasound tone does not want the speaker")
	}
	p.sink.Store(nil)
	if !p.wanted() {
		t.Error("the ultrasound tone does not want the speaker with no sink")
	}
	p.SetUltrasound(0)
	if p.wanted() {
		t.Error("the speaker is still wanted after the tone stopped")
	}
}

// The ultrasound tone wakes a sleeping amplifier as a sound does, and keeps it from going to sleep
// while it plays: the Echo Dot 4th gen's probe went out into an amplifier in Deep Sleep
// (techo5-dot#129).
func TestTheUltrasoundToneKeepsTheAmplifierAwake(t *testing.T) {
	p := &Player{}
	wait := ampIdleAfter()
	t0 := time.Unix(0, 0)
	p.idle.step(t0, p.wanted(), wait)
	if act, _ := p.idle.step(t0.Add(wait), p.wanted(), wait); act != ampSleep {
		t.Fatalf("an idle player did not sleep: %v", act)
	}
	p.idle.settled(ampAsleep)
	p.SetUltrasound(34000)
	if act, _ := p.idle.step(t0.Add(2*wait), p.wanted(), wait); act != ampWake {
		t.Fatalf("the tone did not wake the amplifier: %v", act)
	}
	p.idle.settled(ampAwake)
	for i := range 3 {
		if act, _ := p.idle.step(t0.Add(time.Duration(3+i)*wait), p.wanted(), wait); act != ampNone {
			t.Fatalf("the amplifier went to sleep under the tone: %v", act)
		}
	}
}

type silentSource struct{}

func (silentSource) Render(uint64, []int16) {}

// The write loop's side: a sleeping amplifier with audio queued is woken, and the audio held until the
// wake has finished; then it goes out.
func TestIdleStepWakesAndReleases(t *testing.T) {
	p := &Player{gate: testGate, out: OutputSpeaker}
	p.outNow.Store(OutputSpeaker)
	p.idle.settled(ampAsleep)
	p.pending = []int16{1, 1}
	if !p.idleStep() {
		t.Fatal("audio for a sleeping amplifier was not held")
	}
	deadline := time.Now().Add(2 * time.Second)
	for p.idleStep() {
		if time.Now().After(deadline) {
			t.Fatal("the amplifier never woke")
		}
		time.Sleep(time.Millisecond)
	}
}

// The amplifier is not put to sleep on the jack, where the line-out mute is the headphone path's, nor
// while a switch to the jack drains: it stays awake and is tried again later.
func TestAmpSleepOnlyOnTheSpeaker(t *testing.T) {
	writesWork(t, true)
	for _, c := range []struct {
		out      Output
		draining bool
	}{{OutputHeadphone, false}, {OutputBoth, false}, {OutputSpeaker, true}} {
		p := &Player{gate: testGate, out: c.out, draining: c.draining}
		p.idle.state = ampSleeping
		p.ampSleep()
		if p.idle.state != ampAwake {
			t.Errorf("%s (draining %v): the amplifier went to sleep", c.out, c.draining)
		}
	}
	p := &Player{gate: testGate, out: OutputSpeaker}
	p.idle.state = ampSleeping
	p.ampSleep()
	if p.idle.state != ampAsleep {
		t.Error("the speaker's amplifier did not go to sleep")
	}
}

// writesWork makes the gated amplifier's writes succeed, or fail, for the length of a test.
func writesWork(t *testing.T, ok bool) {
	was := gateWrite
	gateWrite = func(*Player, []kctl) bool { return ok }
	t.Cleanup(func() { gateWrite = was })
}

// A sleep overtaken while it waited, by a wake or by something wanting the speaker, leaves the
// amplifier on. One whose writes fail counts as asleep, so the next sound's wake puts back whatever
// half of it went through.
func TestAmpSleepOvertaken(t *testing.T) {
	writesWork(t, true)
	p := &Player{gate: testGate, out: OutputSpeaker}
	p.idle.state = ampAwake // a wake got there first
	p.ampSleep()
	if p.idle.state != ampAwake {
		t.Error("a sleep after a wake put the amplifier down")
	}
	p.idle.state = ampSleeping
	p.bell = []int16{1}
	p.ampSleep()
	if p.idle.state != ampAwake {
		t.Error("the amplifier went to sleep under a ring")
	}
	writesWork(t, false)
	p = &Player{gate: testGate, out: OutputSpeaker}
	p.idle.state = ampSleeping
	p.ampSleep()
	if p.idle.state != ampAsleep {
		t.Error("a sleep that failed counts as awake: half of it would never be undone")
	}
}

// A sleep that waited for pathMu while something else moved the amplifier on leaves the state to it:
// marked awake over an amplifier that is off, the next sound would play silently. That is a resting
// gate's ampRest (6.18 checkers) or a failed wake (any gate), and a wake still on its way.
func TestAmpSleepLeavesALaterState(t *testing.T) {
	writesWork(t, true)
	rest := *testGate
	rest.rest = true
	p := &Player{gate: &rest, out: OutputSpeaker}
	p.idle.state = ampSleeping
	if !p.ampRest() {
		t.Fatal("nothing wants the speaker, and the gate did not rest")
	}
	p.ampSleep() // the one that was waiting
	if !p.idle.is(ampAsleep) {
		t.Error("after a rest, the waiting sleep counts the amplifier awake")
	}

	for _, s := range []ampState{ampAsleep, ampWaking} {
		p = &Player{gate: testGate, out: OutputSpeaker}
		p.idle.state = s
		p.ampSleep()
		if p.idle.state != s {
			t.Errorf("a late sleep changed state %d to %d", s, p.idle.state)
		}
	}
}

// A wake whose writes fail leaves the amplifier asleep, so the next period tries again with the audio
// held, until wakeTries have failed; then the audio is let out anyway.
func TestAmpWakeFails(t *testing.T) {
	writesWork(t, false)
	p := &Player{gate: testGate, out: OutputHeadphone}
	for i := 1; i < wakeTries; i++ {
		p.idle.state = ampWaking
		p.ampWake()
		if p.idle.state != ampAsleep {
			t.Fatalf("wake %d failed and counted as awake", i)
		}
	}
	p.ampWake()
	if p.idle.state != ampAwake {
		t.Error("the audio was held for good")
	}
}

// The Echo 2nd gen's gate (paths_dot.go) is its amplifier's enumerated mute alone: sleeping holds it,
// waking on the speaker lets it go, and no enable is written either way.
var radarTestGate = &ampGate{mute: "MFP Gpio Mute", muted: "On", unmuted: "Off"}

func TestAmpGateMuteOnly(t *testing.T) {
	sleep := radarTestGate.sleep()
	if len(sleep) != 1 || sleep[0].name != "MFP Gpio Mute" || sleep[0].value != "On" {
		t.Errorf("sleep: %+v", sleep)
	}
	on, unmute := radarTestGate.wake(true)
	if len(on) != 0 {
		t.Errorf("wake wrote an enable: %+v", on)
	}
	if len(unmute) != 1 || unmute[0].name != "MFP Gpio Mute" || unmute[0].value != "Off" {
		t.Errorf("wake, unmute: %+v", unmute)
	}
	if on, unmute := radarTestGate.wake(false); len(on) != 0 || len(unmute) != 0 {
		t.Errorf("wake on the jack: on %+v, unmute %+v", on, unmute)
	}
}

// ownState is an amplifier's own state as a gate has it (ampGate.state): what it was asked, and the
// error it answers with.
type ownState struct {
	asked []bool
	fail  error
}

func (o *ownState) set(play bool) error {
	o.asked = append(o.asked, play)
	return o.fail
}

// A gate that is the amplifier's own state (the Echo Dot 4th gen's, amp_brownie.go) is asked to sleep
// and to play in place of the mixer's writes, and one that fails is handled as a write that failed:
// asleep after a sleep, tried again after a wake.
func TestAmpGateState(t *testing.T) {
	writesWork(t, true)
	own := &ownState{}
	p := &Player{gate: &ampGate{state: own}, out: OutputSpeaker}
	p.idle.state = ampSleeping
	p.ampSleep()
	p.idle.state = ampWaking
	p.ampWake()
	if len(own.asked) != 2 || own.asked[0] || !own.asked[1] {
		t.Fatalf("asked %v, want sleep then play", own.asked)
	}
	if p.idle.state != ampAwake {
		t.Error("the amplifier did not count as awake after its wake")
	}
	own.fail = errors.New("no bus")
	p.idle.state = ampSleeping
	p.ampSleep()
	if p.idle.state != ampAsleep {
		t.Error("a sleep that failed counts as awake")
	}
	p.idle.state = ampWaking
	p.ampWake()
	if p.idle.state != ampAsleep {
		t.Error("a wake that failed counts as awake")
	}
}

// An amplifier that only plays with the speaker's clock is not woken for the jack, whose sound would wait
// for a wake that cannot succeed; back on the speaker it is.
func TestAmpWakeLeavesAnOwnStateAloneOnTheJack(t *testing.T) {
	writesWork(t, true)
	st := &ownState{}
	p := &Player{gate: &ampGate{state: st}, out: OutputHeadphone}
	p.idle.settled(ampWaking)
	p.ampWake()
	if len(st.asked) != 0 || !p.idle.is(ampAwake) {
		t.Errorf("on the jack: wrote %v, awake %v", st.asked, p.idle.is(ampAwake))
	}
	p.out = OutputSpeaker
	p.idle.settled(ampWaking)
	p.ampWake()
	if len(st.asked) != 1 || !st.asked[0] || !p.idle.is(ampAwake) {
		t.Errorf("on the speaker: wrote %v, awake %v", st.asked, p.idle.is(ampAwake))
	}
}
