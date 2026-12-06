package voice

import (
	"testing"

	"github.com/HuskerMinion/techo5/echod/internal/config"
)

// The echo canceller stops learning only while a turn listens, and learns through the reply: frozen
// for the whole turn, a device that had played no music went into every reply with nothing learned and
// removed no echo from it (#901).
func TestTheCancellerLearnsThroughTheReply(t *testing.T) {
	var last []bool
	was := setAdapting
	setAdapting = func(on bool) { last = append(last, on) }
	t.Cleanup(func() { setAdapting = was })

	w := newWatcher(t, config.OnHA{})
	w.handle(event{kind: evStart, at: w.at})
	if w.phase != phaseListening || len(last) == 0 || last[len(last)-1] {
		t.Fatalf("listening: phase %s, adapting %v; want it off", w.phase, last)
	}
	w.handle(event{kind: evHeard, text: "explain an engine"})
	w.handle(event{kind: evReplyText, text: "An engine burns fuel."})
	if len(last) == 0 || !last[len(last)-1] {
		t.Fatalf("past listening (phase %s): adapting %v; want it on", w.phase, last)
	}
	w.handle(event{kind: evCancel})
	if !last[len(last)-1] {
		t.Fatalf("idle: adapting %v; want it on", last)
	}
}
