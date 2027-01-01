package portal

import (
	"bytes"
	"context"
	"log/slog"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/hardware/buttons"
)

// dotTest is a test portal with the Dot's aloud on it, recording what it says, its tones and its ring.
type dotTest struct {
	*testPortal
	a *aloud

	mu       sync.Mutex
	said     [][]string
	tones    []bool
	ringOn   bool
	quiet    bool
	sink     bool            // a Bluetooth speaker attached
	hushed   int             // hushes of the microphones not let go of
	later    []func()        // what after was asked to run, in order
	guarded  []time.Duration // the readouts guardSink watched
	ringing  bool            // an alarm or a timer ringing
	ringStop int             // how often a press stopped one
}

func newDotTest(t *testing.T) *dotTest {
	t.Helper()
	saved := speaksPassword
	speaksPassword = func() bool { return true }
	t.Cleanup(func() { speaksPassword = saved })
	d := &dotTest{testPortal: newTestPortal()}
	d.a = &aloud{
		p: d.Portal,
		say: func(clips []string) time.Duration {
			d.mu.Lock()
			defer d.mu.Unlock()
			d.said = append(d.said, clips)
			return 20 * time.Second
		},
		tone:    func(on bool) { d.mu.Lock(); d.tones = append(d.tones, on); d.mu.Unlock() },
		ring:    func(on bool) { d.mu.Lock(); d.ringOn = on; d.mu.Unlock() },
		quiet:   func() bool { d.mu.Lock(); defer d.mu.Unlock(); return d.quiet },
		now:     d.Portal.now,
		sinking: func() bool { d.mu.Lock(); defer d.mu.Unlock(); return d.sink },
		guardSink: func(dur time.Duration) {
			d.mu.Lock()
			d.guarded = append(d.guarded, dur)
			d.mu.Unlock()
		},
		hush: func() func() {
			d.mu.Lock()
			d.hushed++
			d.mu.Unlock()
			var once sync.Once
			return func() { once.Do(func() { d.mu.Lock(); d.hushed--; d.mu.Unlock() }) }
		},
		after: func(_ time.Duration, f func()) { d.mu.Lock(); d.later = append(d.later, f); d.mu.Unlock() },
		stopRing: func() bool {
			d.mu.Lock()
			defer d.mu.Unlock()
			if !d.ringing {
				return false
			}
			d.ringing = false
			d.ringStop++
			return true
		},
		async: func(f func()) { f() },
	}
	t.Cleanup(Stopped.Listen(func(s Stop) { d.a.stopped(s) }))
	return d
}

// press is the action button doing k, as the buttons' listeners see it: the sign-in's own, and whether
// the others (the assistant, the setup page, the radio) were let have it.
func (d *dotTest) press(k buttons.Kind) (othersToo bool) {
	e := buttons.Event{Name: buttons.Action, Kind: k}
	before := d.a.owns(e)
	d.a.button(e)
	if after := d.a.owns(e); after != before {
		panic("the claim changed with the sign-in's own listener: " + string(k))
	}
	return !before
}

// step is a look of the loop and the Dot's look at what it found.
func (d *dotTest) step(dt time.Duration) {
	d.after(dt)
	d.a.changed()
}

// last is the last thing said, and whether anything was.
func (d *dotTest) last() []string {
	d.mu.Lock()
	defer d.mu.Unlock()
	if len(d.said) == 0 {
		return nil
	}
	return d.said[len(d.said)-1]
}

func (d *dotTest) count() int { d.mu.Lock(); defer d.mu.Unlock(); return len(d.said) }

// The hold is the sign-in's only while a network wants one and the device can open the hotspot; while
// that is so the other listeners leave the hold alone, and the taps stay theirs until a hotspot is up.
func TestDotHoldArmedOnlyWhileDetected(t *testing.T) {
	d := newDotTest(t)
	d.step(0)
	if !d.press(buttons.Hold) || !d.press(buttons.Tap) {
		t.Fatal("the action button was taken with no sign-in wanted")
	}
	if ph := d.State().Hotspot.Phase; ph != Off {
		t.Fatalf("a hold with no sign-in wanted: %v", ph)
	}
	d.answer(signIn)
	d.step(0)
	d.step(settle)
	if !d.State().Detected {
		t.Fatal("not detected")
	}
	if got := d.last(); !slices.Equal(got, []string{clipOffer}) {
		t.Fatalf("the notice: %v", got)
	}
	d.step(tick)
	if d.count() != 1 {
		t.Error("the notice was said again for the same finding")
	}
	if !d.press(buttons.Tap) || !d.press(buttons.DoubleTap) {
		t.Error("a tap was taken with no hotspot up")
	}
	if d.press(buttons.Hold) {
		t.Error("the others had the hold that starts the hotspot")
	}
	if ph := d.State().Hotspot.Phase; ph != Starting {
		t.Fatalf("after the hold: %v", ph)
	}
	if !slices.Equal(d.tones, []bool{true}) {
		t.Errorf("tones %v", d.tones)
	}
	d.step(0)
	if !d.ringOn || d.State().Hotspot.Phase != Running {
		t.Fatal("the ring is not on with the hotspot up")
	}
	for _, k := range []buttons.Kind{buttons.Tap, buttons.DoubleTap, buttons.TripleTap, buttons.Hold} {
		if d.a.owns(buttons.Event{Name: buttons.Action, Kind: k}) == false {
			t.Errorf("%s was left to the others with the hotspot up", k)
		}
	}
	if d.a.owns(buttons.Event{Name: buttons.Mute, Kind: buttons.Hold}) {
		t.Error("the mute button was taken")
	}
	if d.press(buttons.Hold) {
		t.Error("the others had the hold that stops it")
	}
	d.step(0)
	if d.State().Hotspot.Phase != Off || d.ringOn {
		t.Fatal("not stopped by the hold")
	}
	if got := d.last(); !slices.Equal(got, []string{clipStopped}) {
		t.Errorf("after the stop: %v", got)
	}
	left(t, d.f)
	// Armed again: the network still wants it.
	if d.press(buttons.Hold) {
		t.Error("not armed again after the stop")
	}
}

// Nothing but the button starts it: the Portal offers no entity, action or service to Home Assistant,
// and a network wanting a sign-in starts nothing by itself.
func TestDotNeverStartedRemotely(t *testing.T) {
	d := newDotTest(t)
	d.detected(t)
	for i := 0; i < 5; i++ {
		d.step(againSignIn)
	}
	if ph := d.State().Hotspot.Phase; ph != Off {
		t.Fatalf("started by itself: %v", ph)
	}
	// What Home Assistant could reach: an entity, an action or a service of the component's own.
	typ := reflect.TypeOf(d.Portal)
	for _, m := range []string{"Entities", "Actions", "Services"} {
		if _, ok := typ.MethodByName(m); ok {
			t.Errorf("the portal has %s", m)
		}
	}
}

// The readout says the name and every digit of the password, in groups of four; nothing logged has
// the password in it.
func TestDotSpeaksThePasswordAndLogsNone(t *testing.T) {
	var logs bytes.Buffer
	saved := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(saved) })

	d := newDotTest(t)
	d.detected(t)
	d.a.changed()
	d.press(buttons.Hold)
	d.step(0)
	h := d.State().Hotspot
	if h.Phase != Running || len(h.Password) != spokenLen || strings.Trim(h.Password, spokenChars) != "" {
		t.Fatalf("hotspot %+v", h)
	}
	got := d.last()
	if !slices.Equal(got, readout(h.Name, h.Password, true, true)) {
		t.Fatalf("said %v", got)
	}
	var digits []string
	for _, c := range got[slices.Index(got, clipPassword):] {
		if strings.HasPrefix(c, "c") {
			digits = append(digits, strings.TrimPrefix(c, "c"))
		}
	}
	if strings.Join(digits, "") != h.Password {
		t.Errorf("the digits said %v are not the password", digits)
	}
	// Again on a tap, once what is being said has been said.
	n := d.count()
	d.press(buttons.Tap)
	if d.count() != n {
		t.Error("a tap talked over the readout")
	}
	d.after(30 * time.Second)
	d.press(buttons.Tap)
	if d.count() != n+1 || !slices.Equal(d.last(), readout(h.Name, h.Password, false, true)) {
		t.Errorf("the tap's readout: %v", d.last())
	}
	d.answer(online)
	d.step(tick)
	if strings.Contains(logs.String(), h.Password) {
		t.Errorf("the password is in the log:\n%s", logs.String())
	}
	if !strings.Contains(logs.String(), "hotspot started") {
		t.Errorf("nothing was logged at all:\n%s", logs.String())
	}
}

func TestReadout(t *testing.T) {
	got := readout("TECHO5-AB12", "0123456789012345", true, true)
	want := []string{clipStarted, pauseLong, clipName, pauseShort, clipDash, pauseShort, "ca", pauseShort, "cb",
		pauseShort, "c1", pauseShort, "c2", pauseLong, clipPassword,
		pauseShort, "c0", pauseShort, "c1", pauseShort, "c2", pauseShort, "c3",
		pauseLong, "c4", pauseShort, "c5", pauseShort, "c6", pauseShort, "c7",
		pauseLong, "c8", pauseShort, "c9", pauseShort, "c0", pauseShort, "c1",
		pauseLong, "c2", pauseShort, "c3", pauseShort, "c4", pauseShort, "c5",
		pauseLong, clipAgain}
	if !slices.Equal(got, want) {
		t.Errorf("readout\n got %v\nwant %v", got, want)
	}
	if again := readout("TECHO5", "12", false, true); !slices.Equal(again, []string{clipName, pauseLong, clipPassword, pauseShort, "c1", pauseShort, "c2", pauseLong, clipAgain}) {
		t.Errorf("a name with no end: %v", again)
	}
	// Every character a name (TECHO5- and hex) or a spoken password can hold has a clip.
	for _, r := range "0123456789abcdefABCDEF" + spokenChars {
		if charClip(r) == "" {
			t.Errorf("no clip for %q", r)
		}
	}
}

// How each stop is said: online, the ten minutes, a failure; and a hold that went on to Bluetooth
// pairing stops the hotspot it started without a word.
func TestDotStops(t *testing.T) {
	t.Run("online", func(t *testing.T) {
		d := newDotTest(t)
		d.detected(t)
		d.press(buttons.Hold)
		d.step(0)
		d.answer(online)
		d.step(tick)
		if got := d.last(); !slices.Equal(got, []string{clipOnline}) || d.ringOn {
			t.Errorf("said %v, ring %v", got, d.ringOn)
		}
		if d.press(buttons.Hold) != true {
			t.Error("the hold is still taken once online")
		}
	})
	t.Run("ten minutes", func(t *testing.T) {
		d := newDotTest(t)
		d.detected(t)
		d.press(buttons.Hold)
		d.step(0)
		d.step(lifetime)
		if got := d.last(); !slices.Equal(got, []string{clipTime}) {
			t.Errorf("said %v", got)
		}
		if ph := d.State().Hotspot.Phase; ph != Off {
			t.Errorf("still %v", ph)
		}
	})
	t.Run("held on to pairing", func(t *testing.T) {
		d := newDotTest(t)
		d.detected(t)
		d.a.changed()
		d.press(buttons.Hold)
		d.step(0)
		n := d.count()
		if !d.press(buttons.LongHold) {
			t.Error("the long hold was kept from Bluetooth pairing")
		}
		d.step(0)
		if ph := d.State().Hotspot.Phase; ph != Off {
			t.Errorf("still %v", ph)
		}
		if d.count() != n {
			t.Errorf("the stop was said: %v", d.last())
		}
	})
	t.Run("a long hold of another press", func(t *testing.T) {
		d := newDotTest(t)
		d.detected(t)
		d.press(buttons.Hold)
		d.step(0)
		d.press(buttons.Tap) // a new press: the hold that started it is over
		d.press(buttons.LongHold)
		d.step(0)
		if ph := d.State().Hotspot.Phase; ph != Running {
			t.Errorf("a long hold after a tap stopped it: %v", ph)
		}
	})
	t.Run("failed", func(t *testing.T) {
		saved := readyWithin
		readyWithin = 50 * time.Millisecond
		t.Cleanup(func() { readyWithin = saved })
		d := newDotTest(t)
		d.f.silent = true
		d.detected(t)
		d.press(buttons.Hold)
		d.step(0)
		if got := d.last(); !slices.Equal(got, []string{clipFailed}) {
			t.Errorf("said %v", got)
		}
		if !d.press(buttons.Hold) {
			t.Error("the hold is still taken after the hotspot failed")
		}
	})
}

// The notice is the device talking of itself, so it waits out quiet hours; and a device that cannot open
// the hotspot says so, and leaves the button alone.
func TestDotNotice(t *testing.T) {
	d := newDotTest(t)
	d.quiet = true
	d.detected(t)
	d.a.changed()
	if d.count() != 0 {
		t.Fatalf("said in quiet hours: %v", d.last())
	}
	d.mu.Lock()
	d.quiet = false
	d.mu.Unlock()
	d.a.changed()
	if got := d.last(); !slices.Equal(got, []string{clipOffer}) {
		t.Errorf("after quiet hours: %v", got)
	}
}

// A Dot with no hotspot says only that a sign-in is wanted, and its hold is not the sign-in's.
func TestDotNoticeNoHotspot(t *testing.T) {
	d := newDotTest(t)
	d.Portal.mu.Lock()
	d.Portal.hotspot = func() bool { return false }
	d.Portal.mu.Unlock()
	d.detected(t)
	d.a.changed()
	if got := d.last(); !slices.Equal(got, []string{clipNotice}) {
		t.Errorf("a device with no hotspot: %v", got)
	}
	if !d.press(buttons.Hold) || d.State().Hotspot.Phase != Off {
		t.Error("a device with no hotspot took the hold")
	}
}

// An image without iw (the Dots') takes the link's frequency from the supplicant: a link on 2.4 GHz
// channel 1 puts the hotspot there too, and the plan needs no iw for an ap0 the driver already has.
func TestPlanWithoutIw(t *testing.T) {
	tp := newTestPortal()
	tp.f.failCmd = "iw "
	tp.freq = func(context.Context) int { return 2412 }
	tp.detected(t)
	pl, err := tp.plan(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if pl.channel != 1 || pl.band5 || pl.makeAP {
		t.Errorf("plan %+v", pl)
	}
	tp.freq = func(context.Context) int { return 0 }
	if pl, err := tp.plan(context.Background()); err != nil || pl.channel != defaultChannel {
		t.Errorf("with no frequency known: channel %d, %v", pl.channel, err)
	}
}

// runLater runs what the readout left for after it: the microphones let go of.
func (d *dotTest) runLater() {
	d.mu.Lock()
	later := d.later
	d.later = nil
	d.mu.Unlock()
	for _, f := range later {
		f()
	}
}

// running brings a dotTest to a hotspot up and read out.
func (d *dotTest) running(t *testing.T) Hotspot {
	t.Helper()
	d.detected(t)
	d.a.changed()
	d.press(buttons.Hold)
	d.step(0)
	h := d.State().Hotspot
	if h.Phase != Running {
		t.Fatalf("not running: %+v", h)
	}
	return h
}

// countDigits is how many digits clips say: the name's (four hex digits at most) and the password's.
func countDigits(clips []string) int {
	n := 0
	for _, c := range clips {
		if len(c) == 2 && c[0] == 'c' && c[1] >= '0' && c[1] <= '9' {
			n++
		}
	}
	return n
}

// With a Bluetooth speaker playing the Dot's sound, the password is not said, the name and how to hear it
// are, with the word to turn Bluetooth off; once it is off, a press says the password.
func TestDotNoPasswordToABluetoothSpeaker(t *testing.T) {
	d := newDotTest(t)
	d.sink = true
	h := d.running(t)
	got := d.last()
	if digits := countDigits(got); digits > 4 {
		t.Fatalf("%d digits went to the Bluetooth speaker, more than the name has: %v", digits, got)
	}
	if slices.Contains(got, clipPassword) || !slices.Contains(got, clipBluetooth) || !slices.Contains(got, clipName) || got[0] != clipStarted {
		t.Errorf("said %v", got)
	}
	if d.hushed != 0 || len(d.guarded) != 0 {
		t.Error("the microphones were hushed with no password said")
	}
	d.mu.Lock()
	d.sink = false
	d.mu.Unlock()
	d.after(time.Minute)
	d.press(buttons.Tap)
	if got := d.last(); !slices.Equal(got, readout(h.Name, h.Password, false, true)) {
		t.Errorf("with Bluetooth off: %v", got)
	}
}

// While the password is said the microphones are hushed, so no wake word, kept clip, baby monitor or call
// hears it, and a Bluetooth speaker coming on is watched for; after it, they hear again.
func TestDotReadoutHushesTheMicrophones(t *testing.T) {
	d := newDotTest(t)
	d.running(t)
	if d.hushed != 1 || len(d.guarded) != 1 || d.guarded[0] != 20*time.Second {
		t.Fatalf("hushed %d, guarded %v", d.hushed, d.guarded)
	}
	d.runLater()
	if d.hushed != 0 {
		t.Error("the microphones stayed hushed after the readout")
	}
	d.after(time.Minute)
	d.press(buttons.Tap)
	if d.hushed != 1 {
		t.Error("the readout again on a press did not hush them")
	}
	d.runLater()
	if d.hushed != 0 {
		t.Error("still hushed")
	}
}

// A press never waits on the portal's lock, which a look at the tools holds through commands of seconds:
// the claim and the hold's work are taken without it.
func TestDotPressNeverWaits(t *testing.T) {
	d := newDotTest(t)
	d.detected(t)
	d.a.async = func(f func()) { go f() }
	d.mu.Lock()
	d.tones = nil
	d.mu.Unlock()
	d.Portal.mu.Lock() // a look at the tools, holding it
	done := make(chan bool, 1)
	go func() {
		e := buttons.Event{Name: buttons.Action, Kind: buttons.Hold}
		claimed := takesButtonOf(d.a, e)
		d.a.button(e)
		done <- claimed
	}()
	select {
	case claimed := <-done:
		if !claimed {
			t.Error("the hold was not the sign-in's")
		}
	case <-time.After(2 * time.Second):
		d.Portal.mu.Unlock()
		t.Fatal("the press waited on the portal's lock")
	}
	d.Portal.mu.Unlock()
	deadline := time.Now().Add(2 * time.Second)
	for d.State().Hotspot.Phase != Starting && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if ph := d.State().Hotspot.Phase; ph != Starting {
		t.Errorf("the hold's work did not start it once the lock was free: %v", ph)
	}
}

// takesButtonOf is takesButton for a given aloud.
func takesButtonOf(a *aloud, e buttons.Event) bool { return a.owns(e) }

// A press while the hotspot is up stops an alarm or a timer ringing first, and says nothing; the next
// says the password again.
func TestDotTapStopsARingFirst(t *testing.T) {
	d := newDotTest(t)
	h := d.running(t)
	d.after(time.Minute)
	d.mu.Lock()
	d.ringing = true
	d.mu.Unlock()
	n := d.count()
	if d.press(buttons.Tap) {
		t.Error("the tap was left to the others")
	}
	if d.ringStop != 1 || d.count() != n {
		t.Errorf("rings stopped %d, said %d more", d.ringStop, d.count()-n)
	}
	d.press(buttons.Tap)
	if !slices.Equal(d.last(), readout(h.Name, h.Password, false, true)) {
		t.Errorf("the next press: %v", d.last())
	}
}

// In quiet hours the stops nobody just asked for are not said (the ten minutes, online, the link gone);
// a stop by a hold is, as the reply to it.
func TestDotQuietHoursStops(t *testing.T) {
	for _, c := range []struct {
		name string
		do   func(d *dotTest)
		said string // "" for nothing
	}{
		{"ten minutes", func(d *dotTest) { d.step(lifetime) }, ""},
		{"online", func(d *dotTest) { d.answer(online); d.step(tick) }, ""},
		{"the link gone", func(d *dotTest) { d.f.proc("hostapd").exit(); d.step(tick) }, ""},
		{"a hold", func(d *dotTest) { d.press(buttons.Hold); d.step(0) }, clipStopped},
	} {
		t.Run(c.name, func(t *testing.T) {
			d := newDotTest(t)
			d.running(t)
			d.after(2 * replyWithin) // the hold that started it is long past
			d.mu.Lock()
			d.quiet = true
			d.mu.Unlock()
			n := d.count()
			c.do(d)
			if d.State().Hotspot.Phase == Running {
				t.Fatal("still running")
			}
			switch {
			case c.said == "" && d.count() != n:
				t.Errorf("said in quiet hours: %v", d.last())
			case c.said != "" && !slices.Equal(d.last(), []string{c.said}):
				t.Errorf("the reply to the press: %v", d.last())
			}
		})
	}
}

// A hold gone on to pairing that took back a start which then failed leaves no hush behind: a later stop
// by a hold is said.
func TestDotHushClearedByAFailedStart(t *testing.T) {
	saved := readyWithin
	readyWithin = 50 * time.Millisecond
	t.Cleanup(func() { readyWithin = saved })
	d := newDotTest(t)
	d.f.silent = true
	d.detected(t)
	d.a.changed()
	d.press(buttons.Hold)
	d.press(buttons.LongHold) // held on to pairing: the start is taken back, and its stop not said
	if d.a.hushTill.IsZero() {
		t.Fatal("no hush for the hold gone on to pairing")
	}
	// The start had already failed by the time the cancel was looked at.
	d.a.stopped(StopFailed)
	n := d.count()
	if !d.a.hushTill.IsZero() {
		t.Fatal("the hush stayed after the failed start")
	}
	d.a.mu.Lock()
	d.a.lastPress = d.Portal.now()
	d.a.mu.Unlock()
	d.a.stopped(StopCanceled)
	if d.count() != n+1 || !slices.Equal(d.last(), []string{clipStopped}) {
		t.Errorf("a later stop was not said: %v", d.last())
	}
}
