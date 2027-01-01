package phone

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/feature/announce"
	"github.com/HuskerMinion/techo5/echod/internal/lib/sealed"
)

// house is a device answering intercom calls on a test port, with the house word set.
func house(t *testing.T) (*Phone, announce.Peer) {
	t.Helper()
	config.Use(filepath.Join(t.TempDir(), "state.json"))
	if err := config.Set().Home().HouseWord("bluebird"); err != nil {
		t.Fatal(err)
	}
	p := Get()
	p.Hangup()
	p.set(func(s *State) { s.Phase, s.Peer = Idle, "" })
	p.mu.Lock()
	p.declined = nil
	p.mu.Unlock()
	// A call's handler outlives its request (the connection is taken over), so the test waits for
	// each to finish: the next test swaps the config out from under it otherwise.
	var calls sync.WaitGroup
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		defer calls.Done()
		p.intercomIn(w, r)
	}))
	t.Cleanup(func() {
		srv.Close()
		calls.Wait()
	})
	host, port, _ := net.SplitHostPort(srv.Listener.Addr().String())
	n, _ := strconv.Atoi(port)
	return p, announce.Peer{Name: "Kitchen", Address: host, Port: n}
}

// standInKnown makes knownDevice ask f until the test ends.
func standInKnown(t *testing.T, f func(name, from string) bool) {
	t.Helper()
	old := knownDeviceFn.Swap(&f)
	t.Cleanup(func() { knownDeviceFn.Store(old) })
}

func waitFor(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(3 * time.Second); time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
		if ok() {
			return
		}
	}
	t.Fatalf("waited for %s", what)
}

// A caller with the wrong house word never gets as far as ringing.
func TestIntercomRefusesTheWrongWord(t *testing.T) {
	p, peer := house(t)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if _, err := dialDevice(ctx, peer, sealed.Key(intercomLabel, "not this house")); err == nil {
		t.Fatal("a call with the wrong word got through")
	}
	if p.State().Phase != Idle {
		t.Fatalf("the device is %v after a refused call", p.State().Phase)
	}
}

// A call rings with the caller's name, and declining it tells the caller.
func TestIntercomRingsAndCanBeDeclined(t *testing.T) {
	p, peer := house(t)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	caller := shownName([]byte(config.Get().Device.Name))
	l, err := dialDevice(ctx, peer, intercomKey())
	if err != nil {
		t.Fatal(err)
	}
	defer l.close()
	if got := <-l.control; got != msgRinging {
		t.Fatalf("first answer %q, not ringing", got)
	}
	waitFor(t, "ringing", func() bool { st := p.State(); return st.Phase == Ringing && st.Intercom && st.Peer == caller })
	p.Hangup()
	select {
	case got := <-l.control:
		if got != msgDecline {
			t.Fatalf("declining sent %q", got)
		}
	case <-ctx.Done():
		t.Fatal("the caller never heard it was declined")
	}
	waitFor(t, "idle", func() bool { st := p.State(); return st.Phase == Idle && !st.Intercom })
}

// A device that rings says so again and again, which keeps a caller on an older release from giving up
// before the ring is over, and the answer still comes through after it.
func TestIntercomSaysItStillRings(t *testing.T) {
	was := ringAgain
	ringAgain = 20 * time.Millisecond
	t.Cleanup(func() { ringAgain = was }) // before house, whose own cleanup waits for the call
	p, peer := house(t)
	got, l := firstAnswer(t, peer)
	for range 3 {
		if got != msgRinging {
			t.Fatalf("heard %q while it rings", got)
		}
		select {
		case got = <-l.control:
		case <-time.After(3 * time.Second):
			t.Fatal("the device did not say again that it rings")
		}
	}
	p.Hangup()
	for got == msgRinging {
		select {
		case got = <-l.control:
		case <-time.After(3 * time.Second):
			t.Fatal("the caller never heard it was declined")
		}
	}
	if got != msgDecline {
		t.Fatalf("declining sent %q", got)
	}
}

// The other end's time to ring runs out first, so a call nobody answers ends as it says, not as canceled.
func TestIntercomRingEndsBeforeTheCallerGivesUp(t *testing.T) {
	if waitQuiet < intercomRingFor+handshakeFor {
		t.Errorf("a caller waits %v for a ring of %v", waitQuiet, intercomRingFor)
	}
	if old := 40 * time.Second; ringAgain >= old {
		t.Errorf("said every %v, a ring is given up on by a caller that waits %v", ringAgain, old)
	}
}

// A device already on a call says so, and the call it is on carries on.
func TestIntercomIsBusyOnACall(t *testing.T) {
	p, peer := house(t)
	p.set(func(s *State) { s.Phase, s.Peer = Talking, "Someone" })
	defer p.set(func(s *State) { s.Phase, s.Peer = Idle, "" })
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	l, err := dialDevice(ctx, peer, intercomKey())
	if err != nil {
		t.Fatal(err)
	}
	defer l.close()
	if got := <-l.control; got != msgBusy {
		t.Fatalf("a busy device answered %q", got)
	}
	if st := p.State(); st.Phase != Talking || st.Peer != "Someone" {
		t.Fatalf("the call in progress became %v with %q", st.Phase, st.Peer)
	}
}

// What a caller calls itself is shown as words, never as control characters or a page of text.
func TestShownName(t *testing.T) {
	if got := shownName([]byte("Kitchen\x1b[2J")); got != "Kitchen[2J" {
		t.Errorf("got %q", got)
	}
	if got := shownName(nil); got != "Another room" {
		t.Errorf("empty name shown as %q", got)
	}
	long := make([]byte, 100)
	for i := range long {
		long[i] = 'a'
	}
	if got := shownName(long); len(got) != nameMost {
		t.Errorf("long name kept %d characters", len(got))
	}
}

// firstAnswer is what a device says first to a call.
func firstAnswer(t *testing.T, peer announce.Peer) (byte, *link) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	t.Cleanup(cancel)
	l, err := dialDevice(ctx, peer, intercomKey())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(l.close)
	select {
	case got := <-l.control:
		return got, l
	case <-ctx.Done():
		t.Fatal("no answer at all")
	}
	return 0, nil
}

// Do not disturb turns a call away before anything rings, and says why.
func TestIntercomDoNotDisturb(t *testing.T) {
	p, peer := house(t)
	if err := config.Set().Home().DoNotDisturb(true); err != nil {
		t.Fatal(err)
	}
	if got, _ := firstAnswer(t, peer); got != msgNotNow {
		t.Fatalf("with do not disturb on, a call got %q", got)
	}
	if p.State().Phase != Idle {
		t.Fatalf("the device is %v", p.State().Phase)
	}
}

// A device whose call was just declined cannot ring again straight away.
func TestIntercomDeclinedCallerWaits(t *testing.T) {
	p, peer := house(t)
	got, _ := firstAnswer(t, peer)
	if got != msgRinging {
		t.Fatalf("first call got %q", got)
	}
	waitFor(t, "ringing", func() bool { return p.State().Phase == Ringing })
	p.Hangup()
	waitFor(t, "idle", func() bool { return p.State().Phase == Idle })
	if got, _ := firstAnswer(t, peer); got != msgDecline {
		t.Fatalf("calling again at once got %q", got)
	}
	p.mu.Lock()
	for k := range p.declined {
		p.declined[k] = time.Now().Add(-declineHold)
	}
	p.mu.Unlock()
	if got, _ := firstAnswer(t, peer); got != msgRinging {
		t.Fatalf("calling again later got %q", got)
	}
	p.Hangup()
}

// With Drop In allowed, a call is answered by itself after its chime, and says it was a drop in.
func TestIntercomDropInAnswersItself(t *testing.T) {
	p, peer := house(t)
	if err := config.Set().Home().DropIn(true); err != nil {
		t.Fatal(err)
	}
	standInKnown(t, func(name, from string) bool { return from == peer.Address })
	got, l := firstAnswer(t, peer)
	if got != msgRinging {
		t.Fatalf("first answer %q", got)
	}
	waitFor(t, "a drop in", func() bool { return p.State().DropIn })
	select {
	case got := <-l.control:
		if got != msgAnswer {
			t.Fatalf("then %q, not answered", got)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("a drop in was never answered")
	}
	p.Hangup()
	waitFor(t, "idle", func() bool { return p.State().Phase == Idle })
}

// The call ring setting must never disable the existing immediate Drop In behavior.
func TestIntercomRingtonePreservesDefaultDropIn(t *testing.T) {
	p, peer := house(t)

	if err := config.Set().Home().DropIn(true); err != nil {
		t.Fatal(err)
	}

	if err := config.Set().Home().IntercomAutoAnswerDelay(0); err != nil {
		t.Fatal(err)
	}

	standInKnown(t, func(name, from string) bool {
		return from == peer.Address
	})

	got, l := firstAnswer(t, peer)
	if got != msgRinging {
		t.Fatalf("first answer %q", got)
	}

	waitFor(t, "ringing", func() bool {
		return p.State().Phase == Ringing
	})

	if !p.State().DropIn {
		t.Fatal("Drop In was disabled by the ringtone setting")
	}

	select {
	case got := <-l.control:
		if got != msgAnswer {
			t.Fatalf("expected Drop In answer, got %q", got)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("native Drop In did not answer")
	}

	p.Hangup()
	waitFor(t, "idle", func() bool {
		return p.State().Phase == Idle
	})
}

// Drop In answers by itself only for a device this one knows, calling from that device's address.
// Anyone else who has the house word - it also travels in announcements - rings like any call.
func TestIntercomDropInOnlyForAKnownDevice(t *testing.T) {
	p, peer := house(t)
	if err := config.Set().Home().DropIn(true); err != nil {
		t.Fatal(err)
	}
	standInKnown(t, func(name, from string) bool { return false })

	got, l := firstAnswer(t, peer)
	if got != msgRinging {
		t.Fatalf("first answer %q", got)
	}
	waitFor(t, "ringing", func() bool { return p.State().Phase == Ringing })
	if p.State().DropIn {
		t.Fatal("an unknown caller was let drop in")
	}
	select {
	case got := <-l.control:
		t.Fatalf("an unknown caller's call was answered by itself (%q)", got)
	case <-time.After(1500 * time.Millisecond):
	}
	p.Hangup()
	waitFor(t, "idle", func() bool { return p.State().Phase == Idle })
}

// A device without microphones (a Skylight) is not offered as a callee and cannot be called, by name
// or from Home Assistant; one on an older release, which says nothing either way, still can.
func TestIntercomLeavesOutADeviceThatCannotHear(t *testing.T) {
	p, _ := house(t)
	was := peersNow
	peersNow = func() []announce.Peer {
		return []announce.Peer{
			{Name: "Kitchen", Address: "192.0.2.1"},
			{Name: "Office Skylight", Address: "192.0.2.2", NoMicrophone: true},
		}
	}
	t.Cleanup(func() { peersNow = was })

	var names []string
	for _, c := range p.Callees() {
		if c.Device {
			names = append(names, c.Name)
		}
	}
	if len(names) != 1 || names[0] != "Kitchen" {
		t.Errorf("callees %q, want only the Kitchen", names)
	}
	if _, ok := findPeer("office skylight"); ok {
		t.Error("found the Skylight to call")
	}
	if err := p.CallDevice("Office Skylight"); err == nil || !strings.Contains(err.Error(), "no device called") {
		t.Errorf("calling the Skylight: %v", err)
	}
	if knownDevice("Office Skylight", "192.0.2.2") {
		t.Error("a Skylight is a device that could call")
	}
	if !knownDevice("Kitchen", "192.0.2.1") {
		t.Error("the Kitchen is not known")
	}
}

// On the Skylight itself, a call says why it cannot be placed, not that the house word is missing.
func TestIntercomFromADeviceWithoutMicrophones(t *testing.T) {
	p, _ := house(t)
	was := hasMicrophone
	hasMicrophone = func() bool { return false }
	t.Cleanup(func() { hasMicrophone = was })
	err := p.CallDevice("Kitchen")
	if err == nil || !strings.Contains(err.Error(), "cannot place calls") {
		t.Errorf("calling from a Skylight: %v", err)
	}
	if p.Callees() != nil {
		t.Errorf("a Skylight offered callees: %v", p.Callees())
	}
}
