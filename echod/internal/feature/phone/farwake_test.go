package phone

import (
	"bytes"
	"testing"
	"time"
)

func TestSignalEncodeDecode(t *testing.T) {
	b := encodeSignal()
	if !decodeSignal(b) {
		t.Fatal("own signal not understood")
	}
	if !decodeSignal([]byte{2, 9}) {
		t.Error("a newer version should be understood")
	}
	if decodeSignal(nil) || decodeSignal([]byte{0}) {
		t.Error("empty or version 0 must not count")
	}
	var buf bytes.Buffer
	if err := writeMsg(&buf, msgWake, b); err != nil {
		t.Fatal(err)
	}
	ty, p, err := readMsg(&buf)
	if err != nil || ty != msgWake || !bytes.Equal(p, b) {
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

func TestLinkSortsWakeSignal(t *testing.T) {
	l := &link{}
	if !l.sort(msgWake, encodeSignal()) || !l.lastWake().IsZero() {
		t.Error("a wake report before the peer said it takes the signal must be ignored")
	}
	if l.peerWake.Load() {
		t.Error("peer marked supported too early")
	}
	if !l.sort(msgCaps, encodeSignal()) || !l.peerWake.Load() {
		t.Fatal("caps not taken")
	}
	if !l.sort(msgWake, encodeSignal()) || l.lastWake().IsZero() {
		t.Error("wake report not recorded")
	}
	if l.sort(msgAudio, nil) || l.sort(msgAnswer, nil) {
		t.Error("other messages must not be taken")
	}
}

func TestOwnWake(t *testing.T) {
	defer current.Store(nil)
	current.Store(nil)
	if _, ok := OwnWake(time.Now()); ok {
		t.Error("no call: must be unsupported")
	}
	l := &link{}
	current.Store(l)
	if _, ok := OwnWake(time.Now()); ok {
		t.Error("peer without the signal: must be unsupported")
	}
	l.sort(msgCaps, encodeSignal())
	if proven, ok := OwnWake(time.Now()); !ok || !proven {
		t.Errorf("peer silent: got proven=%v ok=%v", proven, ok)
	}
	// The far end heard it first: its word coming out of our speaker.
	l.sort(msgWake, encodeSignal())
	if proven, ok := OwnWake(time.Now().Add(200 * time.Millisecond)); !ok || proven {
		t.Errorf("peer reported first: proven=%v ok=%v", proven, ok)
	}
	// The far end reported after our word: our word through its speaker, not counted.
	own := time.Now().Add(-100 * time.Millisecond)
	if proven, ok := OwnWake(own); !ok || !proven {
		t.Errorf("peer reported after ours: proven=%v ok=%v", proven, ok)
	}
	// Reported long ago: this word is only ours.
	l.wakeAt.Store(time.Now().Add(-5 * time.Second).UnixNano())
	if proven, _ := OwnWake(time.Now()); !proven {
		t.Error("an old report must not block")
	}
}
