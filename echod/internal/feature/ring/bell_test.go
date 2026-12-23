package ring

import (
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/hardware/led"
	"github.com/HuskerMinion/techo5/echod/internal/hardware/speaker"
)

// room records what the bell did to the rest of the device.
type room struct {
	mu      sync.Mutex
	attends []bool
	chimes  int
	byLen   map[int]int // chimes by how many notes they had, to tell rings apart
	gains   []float64   // each chime's share of the full level, in order
	steps   []int       // each chime's volume step, in order
	ducks   []bool      // the music ducked and let up again, in order
	shines  []Light     // what the light showed, in order
}

func (r *room) ducked() []bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]bool(nil), r.ducks...)
}

func (r *room) heard(notes int) int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.byLen[notes]
}

func (r *room) took() []bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]bool(nil), r.attends...)
}

func (r *room) rounds() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.chimes
}

// quietBell runs the bell fast, into a recorder instead of a speaker and a light.
func quietBell(t *testing.T, rings time.Duration) *room {
	t.Helper()
	rm := &room{}
	wasFor, wasEvery, wasChime, wasAttend, wasDuck, wasShine := ringFor, ringEvery, chime, attend, duck, shine
	ringFor, ringEvery = rings, 5*time.Millisecond
	chime = func(n []speaker.Note, gain float64, step int) {
		rm.mu.Lock()
		rm.chimes++
		rm.steps = append(rm.steps, step)
		rm.gains = append(rm.gains, gain)
		if rm.byLen == nil {
			rm.byLen = map[int]int{}
		}
		rm.byLen[len(n)]++
		rm.mu.Unlock()
	}
	attend = func(on bool) { rm.mu.Lock(); rm.attends = append(rm.attends, on); rm.mu.Unlock() }
	duck = func(on bool) { rm.mu.Lock(); rm.ducks = append(rm.ducks, on); rm.mu.Unlock() }
	shine = func(on Light) { rm.mu.Lock(); rm.shines = append(rm.shines, on); rm.mu.Unlock() }
	t.Cleanup(func() {
		// Both: the bell stops before the last ring's ended and done have run.
		waitFor(t, "the bell to stop", func() bool {
			bell.mu.Lock()
			defer bell.mu.Unlock()
			return !bell.running && !IsSounding()
		})
		ringFor, ringEvery, chime, attend, duck, shine = wasFor, wasEvery, wasChime, wasAttend, wasDuck, wasShine
		state.mu.Lock()
		state.sounding, state.until, state.offer = 0, time.Time{}, time.Time{}
		state.mu.Unlock()
	})
	return rm
}

func waitFor(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(2 * time.Second); time.Now().Before(end); time.Sleep(time.Millisecond) {
		if ok() {
			return
		}
	}
	t.Fatalf("timed out waiting for %s", what)
}

// ends counts how many times a ring's ended was called.
type ends struct {
	mu sync.Mutex
	n  int
}

func (e *ends) ended() { e.mu.Lock(); e.n++; e.mu.Unlock() }

func (e *ends) count() int {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.n
}

func TestAStoppedRingEndsOnceAndGivesTheRoomBack(t *testing.T) {
	rm := quietBell(t, time.Minute)
	var e ends

	stop := Start("alarm", "", nil, e.ended)
	// Sounding before Start returns, so nothing sees a ring started and silent.
	if !IsSounding() {
		t.Fatal("not sounding straight after Start")
	}
	waitFor(t, "a chime", func() bool { return rm.rounds() > 0 })

	stop()
	stop() // a second stop, from a second button, is nothing
	waitFor(t, "ended", func() bool { return e.count() > 0 })
	waitFor(t, "the bell to stop", func() bool {
		bell.mu.Lock()
		defer bell.mu.Unlock()
		return !bell.running
	})
	if e.count() != 1 {
		t.Errorf("ended called %d times, want 1", e.count())
	}
	if IsSounding() {
		t.Error("still sounding after the only ring ended")
	}
	if got := rm.took(); len(got) != 2 || !got[0] || got[1] {
		t.Errorf("light and duck went %v, want taken once and given back once", got)
	}
}

// The reason there is one bell: the music comes back up when the last ring ends, not the first.
func TestTwoRingsShareOneLightAndOneDuck(t *testing.T) {
	rm := quietBell(t, time.Minute)
	var alarm, timer ends

	stopAlarm := Start("alarm", "", nil, alarm.ended)
	stopTimer := Start("timer", "", nil, timer.ended)

	stopTimer()
	waitFor(t, "the timer to end", func() bool { return timer.count() == 1 })
	if got := rm.took(); len(got) != 1 || !got[0] {
		t.Fatalf("with the alarm still ringing, light and duck went %v, want only taken", got)
	}
	if !IsSounding() {
		t.Fatal("the alarm stopped sounding when the timer ended")
	}

	stopAlarm()
	waitFor(t, "the alarm to end", func() bool { return alarm.count() == 1 })
	waitFor(t, "the room back", func() bool { return len(rm.took()) == 2 })
	if got := rm.took(); got[1] {
		t.Errorf("light and duck went %v, want given back at the end", got)
	}
}

func TestARingNobodyStopsRingsOut(t *testing.T) {
	quietBell(t, 30*time.Millisecond)
	var e ends

	Start("timer", "", nil, e.ended)
	waitFor(t, "the ring to run out", func() bool { return e.count() == 1 })
	// ended is told first and the ring stops sounding right after it (bell.go), so a look straight
	// after ended can still find it sounding: it has to stop, not have stopped already.
	waitFor(t, "the ring to stop sounding", func() bool { return !IsSounding() })
}

// A button press silences, and nobody answers the offer: every ring on the bell ends, not just one.
func TestAnUnansweredSilenceEndsEveryRing(t *testing.T) {
	rm := quietBell(t, time.Minute)
	now := time.Now()
	was := state.now
	var mu sync.Mutex
	state.now = func() time.Time { mu.Lock(); defer mu.Unlock(); return now }
	t.Cleanup(func() { state.now = was })

	var alarm, timer ends
	Start("alarm", "", nil, alarm.ended)
	Start("timer", "", nil, timer.ended)
	waitFor(t, "a chime", func() bool { return rm.rounds() > 0 })

	if !Silence() {
		t.Fatal("nothing to silence")
	}
	quiet := rm.rounds()
	time.Sleep(4 * ringEvery)
	if rm.rounds() != quiet {
		t.Error("a silenced ring went on chiming")
	}

	mu.Lock()
	now = now.Add(OfferFor)
	mu.Unlock()
	nudge()
	waitFor(t, "both rings to end", func() bool { return alarm.count() == 1 && timer.count() == 1 })
}

// A button silences what is ringing when it is pressed. A timer that finishes during the offer is a
// new reason to make a noise: it sounds, and the offer running out ends only what it silenced.
func TestARingStartedDuringTheOfferSounds(t *testing.T) {
	rm := quietBell(t, time.Minute)
	now := time.Now()
	was := state.now
	var mu sync.Mutex
	state.now = func() time.Time { mu.Lock(); defer mu.Unlock(); return now }
	t.Cleanup(func() { state.now = was })

	alarmNotes := []speaker.Note{{Freq: 440, Ms: 1}}
	timerNotes := []speaker.Note{{Freq: 880, Ms: 1}, {Freq: 880, Ms: 1}}
	var alarm, timer ends
	Start("alarm", "", alarmNotes, alarm.ended)
	waitFor(t, "the alarm", func() bool { return rm.heard(1) > 0 })

	Silence()
	time.Sleep(4 * ringEvery)
	stopTimer := Start("timer", "", timerNotes, timer.ended)
	defer stopTimer()
	waitFor(t, "the timer to sound over the silence", func() bool { return rm.heard(2) > 1 })
	quiet := rm.heard(1)
	time.Sleep(4 * ringEvery)
	if rm.heard(1) != quiet {
		t.Error("the silenced alarm chimed again")
	}

	mu.Lock()
	now = now.Add(OfferFor)
	mu.Unlock()
	nudge()
	waitFor(t, "the alarm to end", func() bool { return alarm.count() == 1 })
	time.Sleep(4 * ringEvery)
	if timer.count() != 0 {
		t.Fatal("the offer running out ended a ring it never silenced")
	}
	before := rm.heard(2)
	waitFor(t, "the timer still sounding", func() bool { return rm.heard(2) > before })
}

// Again: a new reason to ring un-silences a silenced ring.
func TestAgainSoundsASilencedRing(t *testing.T) {
	rm := quietBell(t, time.Minute)
	var e ends
	stop := Start("timer", "", []speaker.Note{{Freq: 880, Ms: 1}}, e.ended)
	defer stop()
	waitFor(t, "a chime", func() bool { return rm.rounds() > 0 })
	Silence()
	time.Sleep(4 * ringEvery)
	quiet := rm.rounds()
	Again()
	if Offered() {
		t.Error("the offer still stands after a new reason to ring")
	}
	waitFor(t, "the ring to sound again", func() bool { return rm.rounds() > quiet })
}

// A round short enough for the time between rounds keeps it; one that outlasts it - Home Assistant's
// timer sound - is let finish, with a breath, before the next; and with two ringing the longer decides.
func TestALongRoundIsLetFinish(t *testing.T) {
	short := [][]speaker.Note{speaker.ToneTimer}
	if got := roundGap(short); got != ringEvery {
		t.Errorf("the beeps wait %v between rounds, want %v", got, ringEvery)
	}
	long := speaker.ClipTimer.Note()
	want := time.Duration(long.Ms)*time.Millisecond + ringBreath
	if got := roundGap([][]speaker.Note{{long}}); got != want {
		t.Errorf("Home Assistant's timer sound waits %v between rounds, want %v", got, want)
	}
	if got := roundGap([][]speaker.Note{speaker.ToneTimer, {long}}); got != want {
		t.Errorf("with both ringing the rounds are %v apart, want %v", got, want)
	}
}

// A quiet ring (#651) sounds as a ring does - it takes the room and ends as any other - with no chime
// and the music not ducked, until it is given the alarm sound, which then chimes over ducked music.
func TestAQuietRingChimesOnlyOnceGivenASound(t *testing.T) {
	rm := quietBell(t, time.Second)
	var mu sync.Mutex
	ended := 0
	stop, sound := StartQuiet("alarm", "", func() { mu.Lock(); ended++; mu.Unlock() })
	if !IsSounding() {
		t.Fatal("a quiet ring is not sounding")
	}
	time.Sleep(30 * time.Millisecond)
	if n := rm.rounds(); n != 0 {
		t.Errorf("a quiet ring chimed %d times", n)
	}
	if d := rm.ducked(); len(d) != 0 {
		t.Errorf("a quiet ring ducked the music: %v", d)
	}
	sound([]speaker.Note{{}, {}, {}}, 0)
	waitFor(t, "the alarm sound", func() bool { return rm.heard(3) > 0 })
	if d := rm.ducked(); len(d) != 1 || !d[0] {
		t.Errorf("the alarm sound did not duck the music: %v", d)
	}
	stop()
	waitFor(t, "the ring to end", func() bool { mu.Lock(); defer mu.Unlock(); return ended == 1 })
	waitFor(t, "the music let up", func() bool { d := rm.ducked(); return len(d) == 2 && !d[1] })
}

// A ring started with a length of its own rings out after that, not after ringFor, and one without
// rings for ringFor (#977).
func TestRingOwnLength(t *testing.T) {
	rm := quietBell(t, time.Hour)
	_ = rm
	ended := make(chan struct{})
	StartRisingFor("alarm", "", nil, 0, 40*time.Millisecond, func() { close(ended) })
	select {
	case <-ended:
	case <-time.After(2 * time.Second):
		t.Fatal("a ring with its own length did not ring out")
	}
	bell.mu.Lock()
	n := len(bell.rings)
	bell.mu.Unlock()
	if n != 0 {
		t.Errorf("%d rings left after it rang out", n)
	}
	// Without a length it keeps ringFor (an hour here), so it is still sounding.
	stop := Start("timer", "", nil, func() {})
	time.Sleep(100 * time.Millisecond)
	if !IsSounding() {
		t.Error("a ring with no length of its own stopped early")
	}
	stop()
}

// A ring that starts before anything set its light shows the default one, not a dark ring.
func TestARingBeforeAnyLightIsSetShowsTheDefault(t *testing.T) {
	rm := quietBell(t, time.Minute)
	stop := Start("alarm", "", nil, func() {})
	stop()
	waitFor(t, "the light to go out", func() bool {
		rm.mu.Lock()
		defer rm.mu.Unlock()
		return slices.Equal(rm.shines, []Light{DefaultLight, {}})
	})
	if DefaultLight.Content().Effect == "" {
		t.Error("the default light shows nothing")
	}
}

// A ring shows the light that is set, also when it changes during the ring, and none after the last ring.
func TestARingShowsTheLightSet(t *testing.T) {
	rm := quietBell(t, time.Minute)
	t.Cleanup(func() { SetLight(DefaultLight) })
	pulse := Light{Color: led.Color{B: 0xFF}, Effect: led.EffectPulse}
	comet := Light{Color: led.Color{B: 0xFF}, Effect: led.EffectComet}
	shone := func() []Light {
		rm.mu.Lock()
		defer rm.mu.Unlock()
		return slices.Clone(rm.shines)
	}

	SetLight(pulse)
	if got := shone(); len(got) != 0 {
		t.Fatalf("the light shone %v with nothing ringing", got)
	}

	stopTimer := Start("timer", "", nil, func() {})
	SetLight(comet)
	stopAlarm := Start("alarm", "", nil, func() {})
	stopTimer()
	stopAlarm()
	want := []Light{pulse, comet, {}}
	waitFor(t, "the light to go out", func() bool { return slices.Equal(shone(), want) })
}
