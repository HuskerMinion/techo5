package phone

import (
	"bytes"
	"strings"
	"testing"
	"time"
)

func TestSignalEncodeDecode(t *testing.T) {
	if !decodeSignal(encodeSignal()) || !decodeSignal([]byte{3, 9}) {
		t.Fatal("own or newer signal not understood")
	}
	if decodeSignal(nil) || decodeSignal([]byte{0}) || decodeSignal([]byte{1}) {
		t.Error("empty, version 0 or version 1 must not count")
	}
	b := encodeCaps([]string{"alexa", "hey_jarvis", "Bad Id", "", "x,y"})
	if b[0] != wakeSignalVersion || string(b[1:]) != "alexa,hey_jarvis" {
		t.Fatalf("caps payload %q", b)
	}
	w, ok := decodeCaps(b)
	if !ok || len(w) != 2 || w[0] != "alexa" || w[1] != "hey_jarvis" {
		t.Fatalf("decoded %v %v", w, ok)
	}
	if w, ok := decodeCaps([]byte{1}); ok || len(w) != 0 {
		t.Error("a version 1 payload has no list: unsupported")
	}
	if w, ok := decodeCaps([]byte{2}); !ok || len(w) != 0 {
		t.Error("version 2 with an empty list is supported, no words")
	}
	long := encodeCaps([]string{strings.Repeat("a", 41), strings.Repeat("b", 40)})
	if string(long[1:]) != strings.Repeat("b", 40) {
		t.Error("an id over 40 characters must be dropped")
	}
	var buf bytes.Buffer
	if err := writeMsg(&buf, msgCaps, b); err != nil {
		t.Fatal(err)
	}
	ty, p, err := readMsg(&buf)
	if err != nil || ty != msgCaps || !bytes.Equal(p, b) {
		t.Fatalf("round trip: %c %v %v", ty, p, err)
	}
}

func TestWakeOnlyHere(t *testing.T) {
	own := time.Now()
	ms := time.Millisecond
	cases := []struct {
		name string
		far  time.Time
		want bool
	}{
		{"never reported", time.Time{}, true},
		{"reported long before", own.Add(-WakeBefore - 100*ms), true},
		{"reported just before", own.Add(-800 * ms), false},
		{"reported at the same moment", own, false},
		{"reported after (the far end hearing our word)", own.Add(150 * ms), true},
	}
	for _, c := range cases {
		if got := WakeOnlyHere(own, c.far); got != c.want {
			t.Errorf("%s: got %v, want %v", c.name, got, c.want)
		}
	}
}

func caps(words ...string) []byte { return encodeCaps(words) }

func TestLinkSortsWakeSignal(t *testing.T) {
	l := &link{}
	if !l.sort(msgWake, encodeSignal()) || !l.wakes.last().IsZero() {
		t.Error("a wake report before the peer said it takes the signal must be ignored")
	}
	if !l.sort(msgCaps, []byte{1}) || l.peerWake.Load() {
		t.Error("a version 1 caps must leave the peer unsupported")
	}
	if !l.sort(msgCaps, caps("alexa")) || !l.peerWake.Load() {
		t.Fatal("caps not taken")
	}
	if !l.sort(msgWake, encodeSignal()) || l.wakes.last().IsZero() {
		t.Error("wake report not recorded")
	}
	if l.sort(msgAudio, nil) || l.sort(msgAnswer, nil) {
		t.Error("other messages must not be taken")
	}
}

func TestWakeTimesRing(t *testing.T) {
	var w wakeTimes
	base := time.Now()
	for i := 0; i < 6; i++ {
		w.add(base.Add(time.Duration(i) * time.Second))
	}
	if !w.last().Equal(base.Add(5 * time.Second)) {
		t.Error("last is not the newest")
	}
	n := 0
	for _, x := range w.all() {
		if !x.IsZero() && x.Before(base.Add(2*time.Second)) {
			t.Error("an entry older than the last four is kept")
		}
		if !x.IsZero() {
			n++
		}
	}
	if n != 4 {
		t.Errorf("kept %d", n)
	}
}

func TestOwnWake(t *testing.T) {
	defer current.Store(nil)
	current.Store(nil)
	if _, ok := OwnWake(time.Now(), "alexa"); ok {
		t.Error("no call: must be unsupported")
	}
	l := &link{}
	current.Store(l)
	if _, ok := OwnWake(time.Now(), "alexa"); ok {
		t.Error("peer without the signal: must be unsupported")
	}
	l.sort(msgCaps, caps("alexa"))
	if proven, ok := OwnWake(time.Now(), "alexa"); !ok || !proven {
		t.Errorf("peer silent: got proven=%v ok=%v", proven, ok)
	}
	// The far end does not listen for this word: its silence proves nothing.
	if proven, ok := OwnWake(time.Now(), "hey_jarvis"); !ok || proven {
		t.Errorf("other word: proven=%v ok=%v", proven, ok)
	}
	// The far end heard it first: its word coming out of our speaker.
	l.sort(msgWake, encodeSignal())
	if proven, ok := OwnWake(time.Now().Add(200*time.Millisecond), "alexa"); !ok || proven {
		t.Errorf("peer reported first: proven=%v ok=%v", proven, ok)
	}
	// A second report after the decision's moment must not hide the one in the window.
	own := time.Now().Add(200 * time.Millisecond)
	l.wakes.add(own.Add(50 * time.Millisecond))
	if proven, _ := OwnWake(own, "alexa"); proven {
		t.Error("a later report hid the in-window one")
	}
	// The far end reported after our word: our word through its speaker, not counted.
	l2 := &link{}
	current.Store(l2)
	l2.sort(msgCaps, caps("alexa"))
	l2.sort(msgWake, encodeSignal())
	if proven, ok := OwnWake(time.Now().Add(-100*time.Millisecond), "alexa"); !ok || !proven {
		t.Errorf("peer reported after ours: proven=%v ok=%v", proven, ok)
	}
	// Reported long ago: this word is only ours.
	l3 := &link{}
	current.Store(l3)
	l3.sort(msgCaps, caps("alexa"))
	l3.wakes.add(time.Now().Add(-5 * time.Second))
	if proven, _ := OwnWake(time.Now(), "alexa"); !proven {
		t.Error("an old report must not block")
	}
}
