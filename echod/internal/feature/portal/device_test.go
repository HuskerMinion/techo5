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

	mu     sync.Mutex
	said   [][]string
	tones  []bool
	ringOn bool
	quiet  bool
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
		tone:  func(on bool) { d.mu.Lock(); d.tones = append(d.tones, on); d.mu.Unlock() },
		ring:  func(on bool) { d.mu.Lock(); d.ringOn = on; d.mu.Unlock() },
		quiet: func() bool { d.mu.Lock(); defer d.mu.Unlock(); return d.quiet },
		now:   d.Portal.now,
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
	if !slices.Equal(got, readout(h.Name, h.Password, true)) {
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
	if d.count() != n+1 || !slices.Equal(d.last(), readout(h.Name, h.Password, false)) {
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
	got := readout("TECHO5-AB12", "0123456789012345", true)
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
	if again := readout("TECHO5", "12", false); !slices.Equal(again, []string{clipName, pauseLong, clipPassword, pauseShort, "c1", pauseShort, "c2", pauseLong, clipAgain}) {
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

	saved := hotspotHere
	hotspotHere = func() bool { return false }
	t.Cleanup(func() { hotspotHere = saved })
	d = newDotTest(t)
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
