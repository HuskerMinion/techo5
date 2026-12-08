package serve

import (
	"os"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/pkg/addonapi"
)

// fakeRadioSink is a built-in radio that records plays and stops and holds a mutable station list
// and status for serve tests.
type fakeRadioSink struct {
	mu       sync.Mutex
	stations []addonapi.RadioStation
	state    addonapi.RadioState
	played   []string
	stopped  int
}

func newFakeRadioSink() *fakeRadioSink {
	return &fakeRadioSink{
		stations: []addonapi.RadioStation{
			{Name: "KEXP 90.3", Source: addonapi.RadioSourceFavorite},
			{Name: "SomaFM Groove Salad", Source: addonapi.RadioSourceSaved},
			{Name: "KCRW 89.9", Source: addonapi.RadioSourceNearby},
		},
	}
}

func (f *fakeRadioSink) RadioList() []addonapi.RadioStation {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.stations)
}

func (f *fakeRadioSink) RadioPlay(station string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if !slices.ContainsFunc(f.stations, func(s addonapi.RadioStation) bool { return s.Name == station }) {
		return addonapi.Errorf(addonapi.CodeNotFound, "no station named %q", station)
	}
	f.played = append(f.played, station)
	f.state = addonapi.RadioState{
		Playing: true,
		Station: station,
		Title:   "Take It Easy",
		Artist:  "Eagles",
		Live:    true,
	}
	return nil
}

func (f *fakeRadioSink) RadioStop() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if !f.state.Playing && !f.state.Live {
		return addonapi.Errorf(addonapi.CodeBadRequest, "no built-in radio station is playing")
	}
	f.stopped++
	f.state = addonapi.RadioState{}
	return nil
}

func (f *fakeRadioSink) RadioStatus() addonapi.RadioState {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.state
}

func (f *fakeRadioSink) setState(st addonapi.RadioState) {
	f.mu.Lock()
	f.state = st
	f.mu.Unlock()
}

// Every radio.* op requires radio.control (denied without it) and answers unavailable on a device
// with no Radio sink registered (a Dot).
func TestRadioNeedsCapabilityAndSink(t *testing.T) {
	r := newRig(t, func(dir string) Grant {
		g := everything(dir)
		g.Caps = []string{addonapi.CapScreen}
		return g
	})
	r.s.SetRadio(newFakeRadioSink())
	c := r.dial()
	if _, err := c.RadioList(ctx(t)); code(err) != addonapi.CodeDenied {
		t.Fatalf("radio.list without radio.control: %v", err)
	}
	if err := c.RadioPlay(ctx(t), "KEXP 90.3"); code(err) != addonapi.CodeDenied {
		t.Fatalf("radio.play without radio.control: %v", err)
	}
	if err := c.RadioStop(ctx(t)); code(err) != addonapi.CodeDenied {
		t.Fatalf("radio.stop without radio.control: %v", err)
	}
	if _, err := c.RadioStatus(ctx(t)); code(err) != addonapi.CodeDenied {
		t.Fatalf("radio.status without radio.control: %v", err)
	}

	rNoRadio := newRig(t, everything)
	cNoRadio := rNoRadio.dial()
	if _, err := cNoRadio.RadioList(ctx(t)); code(err) != addonapi.CodeUnavailable {
		t.Fatalf("radio.list without sink: %v", err)
	}
	if err := cNoRadio.RadioPlay(ctx(t), "KEXP 90.3"); code(err) != addonapi.CodeUnavailable {
		t.Fatalf("radio.play without sink: %v", err)
	}
	if err := cNoRadio.RadioStop(ctx(t)); code(err) != addonapi.CodeUnavailable {
		t.Fatalf("radio.stop without sink: %v", err)
	}
	if _, err := cNoRadio.RadioStatus(ctx(t)); code(err) != addonapi.CodeUnavailable {
		t.Fatalf("radio.status without sink: %v", err)
	}
}

// radio.list, radio.play, radio.status and radio.stop follow the station list, reject unknown
// stations with not_found, reject blank/control names with bad_request, and refuse radio.stop when
// no built-in radio station is playing.
func TestRadioOps(t *testing.T) {
	r := newRig(t, everything)
	rf := newFakeRadioSink()
	r.s.SetRadio(rf)
	c := r.dial()

	stations, err := c.RadioList(ctx(t))
	if err != nil {
		t.Fatal(err)
	}
	if len(stations) != 3 || stations[0].Name != "KEXP 90.3" || stations[0].Source != addonapi.RadioSourceFavorite ||
		stations[1].Source != addonapi.RadioSourceSaved || stations[2].Source != addonapi.RadioSourceNearby {
		t.Fatalf("radio.list = %+v", stations)
	}

	// Idle status and stop refusal.
	st, err := c.RadioStatus(ctx(t))
	if err != nil {
		t.Fatal(err)
	}
	if st != (addonapi.RadioState{}) {
		t.Fatalf("initial radio.status = %+v, want zero", st)
	}
	if err := c.RadioStop(ctx(t)); code(err) != addonapi.CodeBadRequest {
		t.Fatalf("radio.stop while idle: %v", err)
	}

	// Blank, control-char, and unknown station names.
	for _, badName := range []string{"", "   ", "KEXP\n90.3"} {
		if err := c.RadioPlay(ctx(t), badName); code(err) != addonapi.CodeBadRequest {
			t.Errorf("radio.play(%q): %v, want bad_request", badName, err)
		}
	}
	if err := c.RadioPlay(ctx(t), "Unknown FM"); code(err) != addonapi.CodeNotFound {
		t.Fatalf("radio.play(unknown): %v, want not_found", err)
	}

	// Play a listed station, read its status, then stop it.
	if err := c.RadioPlay(ctx(t), "KEXP 90.3"); err != nil {
		t.Fatal(err)
	}
	st, err = c.RadioStatus(ctx(t))
	if err != nil {
		t.Fatal(err)
	}
	want := addonapi.RadioState{Playing: true, Station: "KEXP 90.3", Title: "Take It Easy", Artist: "Eagles", Live: true}
	if st != want {
		t.Fatalf("radio.status = %+v, want %+v", st, want)
	}
	if err := c.RadioStop(ctx(t)); err != nil {
		t.Fatal(err)
	}
	if st, err := c.RadioStatus(ctx(t)); err != nil || st != (addonapi.RadioState{}) {
		t.Fatalf("radio.status after stop = %+v, err = %v", st, err)
	}
	if err := c.RadioStop(ctx(t)); code(err) != addonapi.CodeBadRequest {
		t.Fatalf("second radio.stop: %v, want bad_request", err)
	}

	// Empty station list returns [] (not nil error).
	rf.mu.Lock()
	rf.stations = nil
	rf.mu.Unlock()
	empty, err := c.RadioList(ctx(t))
	if err != nil || empty == nil || len(empty) != 0 {
		t.Fatalf("empty radio.list = %#v, err = %v", empty, err)
	}
}

// During quiet hours, radio.play answers busy unless the owner tapped the add-on's tile, card, page
// or face within the last 5 seconds (consumed once, like media.play). radio.stop is allowed in
// quiet hours.
func TestRadioQuietHoursAndTapWindow(t *testing.T) {
	r := newRig(t, everything)
	r.freeze()
	r.s.SetScreen(&sink{})
	rf := newFakeRadioSink()
	r.s.SetRadio(rf)
	c := r.dial()

	r.d.mu.Lock()
	r.d.quiet = true
	r.d.mu.Unlock()

	// Without a tap, quiet hours block radio.play.
	if err := c.RadioPlay(ctx(t), "KEXP 90.3"); code(err) != addonapi.CodeBusy {
		t.Fatalf("radio.play in quiet hours without tap: %v", err)
	}

	// A tile tap (Asked) opens the 5 s window for one play, then closes again.
	r.s.Asked("meals")
	if err := c.RadioPlay(ctx(t), "KEXP 90.3"); err != nil {
		t.Fatalf("radio.play within 5 s of tile tap: %v", err)
	}
	if err := c.RadioPlay(ctx(t), "KCRW 89.9"); code(err) != addonapi.CodeBusy {
		t.Fatalf("second radio.play after tap was consumed: %v", err)
	}

	// radio.stop is allowed during quiet hours without a tap.
	if err := c.RadioStop(ctx(t)); err != nil {
		t.Fatalf("radio.stop in quiet hours: %v", err)
	}

	// A tap on the add-on's shown home face opens the 5 s window; past 5 s it expires.
	if err := c.SetScene(ctx(t), addonapi.OnPage, addonapi.Column(addonapi.Button("play", "Play", ""))); err != nil {
		t.Fatal(err)
	}
	r.s.SetFaceState("meals", true, addonapi.FaceReasonShown)
	if !touch(r, "meals", addonapi.OnPage, "play") {
		t.Fatal("touch on shown home face was not delivered")
	}
	r.advance(addonapi.ScreenOpenWindow + time.Millisecond)
	if err := c.RadioPlay(ctx(t), "KEXP 90.3"); code(err) != addonapi.CodeBusy {
		t.Fatalf("radio.play after 5 s tap window expired: %v", err)
	}

	if !touch(r, "meals", addonapi.OnPage, "play") {
		t.Fatal("second touch on shown home face was not delivered")
	}
	r.advance(addonapi.ScreenOpenWindow - time.Millisecond)
	if err := c.RadioPlay(ctx(t), "KEXP 90.3"); err != nil {
		t.Fatalf("radio.play inside 5 s face tap window: %v", err)
	}
}

// radio.play allows a burst of 3 plays at once, then one every 5 seconds.
func TestRadioPlayRateLimit(t *testing.T) {
	r := newRig(t, everything)
	r.freeze()
	r.s.SetRadio(newFakeRadioSink())
	c := r.dial()

	for i := range addonapi.RadioPlayBurst {
		if err := c.RadioPlay(ctx(t), "KEXP 90.3"); err != nil {
			t.Fatalf("burst play %d: %v", i+1, err)
		}
	}
	if err := c.RadioPlay(ctx(t), "KEXP 90.3"); code(err) != addonapi.CodeRateLimited {
		t.Fatalf("4th rapid radio.play: %v, want rate_limited", err)
	}
	r.advance(addonapi.RadioPlayEvery - time.Millisecond)
	if err := c.RadioPlay(ctx(t), "KEXP 90.3"); code(err) != addonapi.CodeRateLimited {
		t.Fatalf("radio.play just before 5 s refill: %v, want rate_limited", err)
	}
	r.advance(time.Millisecond)
	if err := c.RadioPlay(ctx(t), "KCRW 89.9"); err != nil {
		t.Fatalf("radio.play after 5 s refill: %v", err)
	}
	if err := c.RadioPlay(ctx(t), "KCRW 89.9"); code(err) != addonapi.CodeRateLimited {
		t.Fatalf("immediate follow-up radio.play: %v, want rate_limited", err)
	}
}

// A radio.play refused as rate_limited during quiet hours must not spend the owner's tap window,
// and radio.play must not panic when Server.Device is nil.
func TestRadioPlayRateLimitPreservesQuietTapAndNilDevice(t *testing.T) {
	r := newRig(t, everything)
	r.freeze()
	r.s.SetRadio(newFakeRadioSink())
	c := r.dial()

	// Exhaust the burst while not quiet.
	for i := range addonapi.RadioPlayBurst {
		if err := c.RadioPlay(ctx(t), "KEXP 90.3"); err != nil {
			t.Fatalf("burst play %d: %v", i+1, err)
		}
	}
	// Turn on quiet hours and register an on-device tap.
	r.d.mu.Lock()
	r.d.quiet = true
	r.d.mu.Unlock()
	r.s.Asked("meals")

	// A rate-limited call must return rate_limited without consuming the quiet-hours tap.
	if err := c.RadioPlay(ctx(t), "KEXP 90.3"); code(err) != addonapi.CodeRateLimited {
		t.Fatalf("rate-limited play in quiet hours: %v, want rate_limited", err)
	}
	// Advance until the rate-limit bucket refills (still within the 5 s tap window: 5 s == 5 s).
	r.advance(addonapi.RadioPlayEvery)
	if err := c.RadioPlay(ctx(t), "KCRW 89.9"); err != nil {
		t.Fatalf("radio.play after refill with unspent quiet tap: %v", err)
	}

	// Nil Device must not panic in OpRadioPlay.
	r.s.Device = nil
	r.advance(addonapi.RadioPlayEvery)
	if err := c.RadioPlay(ctx(t), "KEXP 90.3"); err != nil {
		t.Fatalf("radio.play with nil Device: %v", err)
	}
}

// radio.state coalesces bursts of changes, suppresses unchanged duplicates, and is delivered only
// to add-ons granted radio.control.
func TestRadioStateCoalescingAndCapabilityGate(t *testing.T) {
	oldCoalesce := radioCoalesce
	radioCoalesce = 30 * time.Millisecond
	t.Cleanup(func() { radioCoalesce = oldCoalesce })

	r := newRig(t, everything)
	rf := newFakeRadioSink()
	r.s.SetRadio(rf)
	c := r.dial()

	// A second add-on without radio.control must never receive radio.state.
	otherPath, err := r.s.Open(Grant{ID: "other", UID: uint32(os.Getuid()), Caps: []string{addonapi.CapTimers}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { r.s.Close("other") })
	cOther, err := addonapi.Dial(ctx(t), otherPath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cOther.Close() })

	readRadioState := func() addonapi.RadioState {
		t.Helper()
		select {
		case ev, ok := <-c.Events():
			if !ok {
				t.Fatal("events closed waiting for radio.state")
			}
			if ev.Event != addonapi.EventRadioState {
				t.Fatalf("got event %q, want %q", ev.Event, addonapi.EventRadioState)
			}
			var st addonapi.RadioState
			if err := ev.Decode(&st); err != nil {
				t.Fatalf("decoding radio.state: %v", err)
			}
			return st
		case <-time.After(5 * time.Second):
			t.Fatal("waited too long for radio.state")
			return addonapi.RadioState{}
		}
	}

	// A burst of rapid changes coalesces into a single radio.state carrying the latest fields.
	for _, title := range []string{"Track 1", "Track 2", "Track 3", "Track 4", "Final Song"} {
		rf.setState(addonapi.RadioState{
			Playing: true,
			Station: "KEXP 90.3",
			Title:   title,
			Artist:  "Band",
			Live:    true,
		})
		r.s.RadioChanged()
	}
	got := readRadioState()
	want := addonapi.RadioState{Playing: true, Station: "KEXP 90.3", Title: "Final Song", Artist: "Band", Live: true}
	if got != want {
		t.Fatalf("coalesced radio.state = %+v, want %+v", got, want)
	}

	// No extra event from the burst, and another RadioChanged with the same state sends nothing.
	r.s.RadioChanged()
	select {
	case ev := <-c.Events():
		t.Fatalf("unexpected duplicate radio.state: %+v", ev)
	case <-time.After(90 * time.Millisecond):
	}

	// Stopping triggers a new radio.state with zero fields.
	if err := c.RadioStop(ctx(t)); err != nil {
		t.Fatal(err)
	}
	if got := readRadioState(); got != (addonapi.RadioState{}) {
		t.Fatalf("radio.state after stop = %+v, want zero", got)
	}

	// The add-on without radio.control received nothing.
	select {
	case ev := <-cOther.Events():
		t.Fatalf("add-on without radio.control got event %+v", ev)
	case <-time.After(60 * time.Millisecond):
	}
}
