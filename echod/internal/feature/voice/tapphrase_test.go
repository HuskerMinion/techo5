package voice

import (
	"testing"
	"time"
)

// Home Assistant refuses a phrase it was sent in the last 2 s as a second device hearing the same word
// (#1242). A turn nobody said a word for reports none on the first slot, so it is never refused for one;
// every turn that needs its phrase to reach the right assistant still reports it.
func TestATapReportsNoWakePhrase(t *testing.T) {
	for _, tc := range []struct {
		name string
		n    nextTurn
		want string
	}{
		{"tap or button", nextTurn{slot: 0}, ""},
		{"asked by Home Assistant", nextTurn{slot: 0, asked: true}, ""},
		{"wake word", nextTurn{slot: 0, woke: true}, "first"},
		{"follow-up", nextTurn{slot: 0, followUp: true}, "first"},
		{"held for the second assistant", nextTurn{slot: 1}, "second"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newWakeRig(t, "Home Assistant 2026.12.1")
			first, _ := r.phraseFor(0)
			second, ok := r.phraseFor(1)
			if first == "" || !ok || second == "" || first == second {
				t.Fatalf("the rig's phrases are %q and %q, want two different ones", first, second)
			}
			want := map[string]string{"": "", "first": first, "second": second}[tc.want]
			tc.n.at = r.at
			r.start(tc.n)
			r.drain()
			if len(r.plainStarts) != 1 || r.plainStarts[0] != want {
				t.Fatalf("started with %q, want one start with %q", r.plainStarts, want)
			}
		})
	}
}

// The case in #1242: a tap right after a turn, cutting it short. The turn waits for the stopped run to
// close, and still reports no phrase when it opens.
func TestATapThatInterruptsReportsNoWakePhrase(t *testing.T) {
	r := newWakeRig(t, "Home Assistant 2026.12.1")
	r.start(nextTurn{slot: 0, woke: true, at: r.at})
	r.drain()
	r.enter(phaseThinking) // while it is still listening, a tap changes nothing
	r.at = r.at.Add(1800 * time.Millisecond)
	r.start(nextTurn{slot: 0, at: r.at})
	r.drain()
	if r.pending == nil {
		t.Fatal("the tap is not waiting for the first turn's run to close")
	}
	r.startPending()
	r.drain()
	if len(r.plainStarts) != 2 || r.plainStarts[0] == "" || r.plainStarts[1] != "" {
		t.Fatalf("started with %q, want the wake word's phrase and then none", r.plainStarts)
	}
}
