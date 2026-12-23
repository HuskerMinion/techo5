//go:build linux

package btaudio

import (
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/lib/bluealsa"
	"github.com/HuskerMinion/techo5/echod/internal/lib/bluez"
	"github.com/HuskerMinion/techo5/echod/internal/lib/input"
)

func key(code uint16, v int32) input.Event {
	return input.Event{Type: input.EvKey, Code: code, Value: v}
}

func TestAVRCPActionFor(t *testing.T) {
	cases := []struct {
		ev   input.Event
		want avrcpAction
	}{
		{key(keyVolumeUp, 1), avrcpVolUp},
		{key(keyVolumeUp, 2), avrcpVolUp},
		{key(keyVolumeUp, 0), avrcpNone},
		{key(keyVolumeDown, 1), avrcpVolDown},
		{key(keyPlayPause, 1), avrcpToggle},
		{key(keyPlayPause, 2), avrcpNone},
		{key(keyPlay, 1), avrcpPlay},
		{key(keyPlayCD, 1), avrcpPlay},
		{key(keyPause, 1), avrcpPause},
		{key(keyPauseCD, 1), avrcpPause},
		{key(keyNextSong, 1), avrcpNext},
		{key(keyPreviousSng, 1), avrcpPrev},
		{key(30, 1), avrcpNone},
		{input.Event{Type: input.EvSyn, Code: keyVolumeUp, Value: 1}, avrcpNone},
	}
	for _, c := range cases {
		if got := avrcpActionFor(c.ev); got != c.want {
			t.Errorf("%+v: got %v want %v", c.ev, got, c.want)
		}
	}
}

func TestAVRCPLimit(t *testing.T) {
	var last time.Time
	t0 := time.Unix(1000, 0)
	if !avrcpLimit(avrcpVolUp, t0, &last) {
		t.Fatal("first step refused")
	}
	if avrcpLimit(avrcpVolUp, t0.Add(100*time.Millisecond), &last) {
		t.Fatal("step within 200ms let through")
	}
	if !avrcpLimit(avrcpToggle, t0.Add(110*time.Millisecond), &last) {
		t.Fatal("play/pause limited")
	}
	if !avrcpLimit(avrcpVolDown, t0.Add(200*time.Millisecond), &last) {
		t.Fatal("step after 200ms refused")
	}
}

// A speaker whose one button sends Play every time pauses what plays (#1128). One with a Pause of its own,
// or a Play sent by itself as the speaker connects, does not.
func TestAVRCPPlayKey(t *testing.T) {
	for _, c := range []struct {
		name              string
		playing, hasPause bool
		open              time.Duration
		want              avrcpAction
	}{
		{"playing", true, false, time.Minute, avrcpPause},
		{"paused", false, false, time.Minute, avrcpPlay},
		{"playing, and it has a Pause", true, true, time.Minute, avrcpPlay},
		{"playing, just connected", true, false, time.Second, avrcpPlay},
	} {
		if got := avrcpPlayKey(c.playing, c.hasPause, c.open); got != c.want {
			t.Errorf("%s: got %v want %v", c.name, got, c.want)
		}
	}
}

type fakeKeys struct {
	ch     chan input.Event
	closed chan struct{}
	once   sync.Once
}

func newFakeKeys() *fakeKeys {
	return &fakeKeys{ch: make(chan input.Event, 16), closed: make(chan struct{})}
}
func (k *fakeKeys) Read() (input.Event, error) {
	select {
	case ev := <-k.ch:
		return ev, nil
	case <-k.closed:
		return input.Event{}, errors.New("closed")
	}
}
func (k *fakeKeys) Close() error { k.once.Do(func() { close(k.closed) }); return nil }

func TestAVRCPReaderFollowsOutput(t *testing.T) {
	src := newFakeKeys()
	var mu sync.Mutex
	var got []avrcpAction
	var found []string
	oldF, oldO, oldD := findAVRCP, openAVRCP, doAVRCP
	defer func() { findAVRCP, openAVRCP, doAVRCP = oldF, oldO, oldD }()
	nodeUp := false
	findAVRCP = func(name, addr string) string {
		mu.Lock()
		defer mu.Unlock()
		found = append(found, name+"|"+addr)
		if !nodeUp {
			return ""
		}
		return "/dev/input/event9"
	}
	openAVRCP = func(string) (keySource, error) { return src, nil }
	doAVRCP = func(a avrcpAction) { mu.Lock(); got = append(got, a); mu.Unlock() }

	f := &Feature{poke: make(chan struct{}, 8)}
	d := &bluez.Device{Name: "Speaker", Address: "AA:BB:CC:DD:EE:FF"}
	f.avrcpFor(d) // no node yet: nothing read
	if f.keys.src != nil {
		t.Fatal("opened with no node")
	}
	mu.Lock()
	nodeUp = true
	mu.Unlock()
	f.avrcpFor(d)
	if f.keys.src == nil {
		t.Fatal("node not opened once it appeared")
	}
	src.ch <- key(keyVolumeUp, 1)
	src.ch <- key(keyPlayPause, 1)
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		mu.Lock()
		n := len(got)
		mu.Unlock()
		if n == 2 {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	mu.Lock()
	if len(got) != 2 || got[0] != avrcpVolUp || got[1] != avrcpToggle {
		t.Fatalf("actions %v", got)
	}
	mu.Unlock()
	f.avrcpFor(nil) // the output went: the node is let go
	select {
	case <-src.closed:
	default:
		t.Fatal("node not closed when the output went")
	}
	if f.keys.src != nil {
		t.Fatal("source kept")
	}
}

// What the device's player says it does: stopped unless a speaker is the output.
func TestPlayback(t *testing.T) {
	for _, c := range []struct {
		out, playing bool
		want         string
	}{
		{true, true, bluez.PlaybackPlaying},
		{true, false, bluez.PlaybackPaused},
		{false, true, bluez.PlaybackStopped},
		{false, false, bluez.PlaybackStopped},
	} {
		if got := playback(c.out, c.playing); got != c.want {
			t.Errorf("out %v, playing %v: %s", c.out, c.playing, got)
		}
	}
}

// A control asked of the device's player acts while a speaker is the output, and only then. A Play while
// something plays pauses, until the speaker has sent a Pause of its own.
func TestPlayerAsked(t *testing.T) {
	got := make(chan avrcpAction, 4)
	oldD, oldP := doAVRCP, avrcpPlaying
	defer func() { doAVRCP, avrcpPlaying = oldD, oldP }()
	doAVRCP = func(a avrcpAction) { got <- a }
	avrcpPlaying = func() bool { return true }

	f := &Feature{}
	f.playerAsked("Pause")
	select {
	case a := <-got:
		t.Fatalf("did %v with no speaker", a)
	case <-time.After(20 * time.Millisecond):
	}
	f.stream = &bluealsa.Stream{}
	f.keys.opened = time.Now().Add(-playGrace)
	for _, c := range []struct {
		method string
		want   avrcpAction
	}{{"Play", avrcpPause}, {"Next", avrcpNext}, {"Pause", avrcpPause}, {"Play", avrcpPlay}, {"Stop", avrcpPause}} {
		f.playerAsked(c.method)
		select {
		case a := <-got:
			if a != c.want {
				t.Errorf("%s did %v, want %v", c.method, a, c.want)
			}
		case <-time.After(2 * time.Second):
			t.Fatalf("%s did nothing", c.method)
		}
	}
}

// A speaker's Play as it connects does not pause what plays, whether or not its key node is there yet,
// and what one speaker sent does not count for the next.
func TestPlayAsASpeakerConnects(t *testing.T) {
	oldF, oldP := findAVRCP, avrcpPlaying
	defer func() { findAVRCP, avrcpPlaying = oldF, oldP }()
	findAVRCP = func(string, string) string { return "" }
	avrcpPlaying = func() bool { return true }

	f := &Feature{}
	if a := f.keys.means(avrcpPlay); a != avrcpPlay {
		t.Errorf("before the first look: %v", a)
	}
	one, two := &bluez.Device{Address: "02:00:00:00:00:01"}, &bluez.Device{Address: "02:00:00:00:00:02"}
	f.avrcpFor(one)
	if a := f.keys.means(avrcpPlay); a != avrcpPlay {
		t.Errorf("just connected, no node: %v", a)
	}
	f.keys.opened = time.Now().Add(-playGrace)
	f.avrcpFor(one) // a later look at the same speaker
	if a := f.keys.means(avrcpPlay); a != avrcpPause {
		t.Errorf("connected for a while: %v", a)
	}
	f.keys.means(avrcpPause)
	f.avrcpFor(two)
	if f.keys.hasPause {
		t.Error("the first speaker's Pause counts for the second")
	}
	if a := f.keys.means(avrcpPlay); a != avrcpPlay {
		t.Errorf("another speaker, just connected: %v", a)
	}
	f.avrcpFor(nil)
	if a := f.keys.means(avrcpPlay); a != avrcpPlay {
		t.Errorf("after the speaker went: %v", a)
	}
}
