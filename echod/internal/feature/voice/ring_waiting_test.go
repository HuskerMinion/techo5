package voice

import (
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/feature/wakeword"
	"github.com/HuskerMinion/techo5/echod/internal/hardware/led"
)

// interruptedReply is a reply a wake word just cut off: the new turn waits for the old run to close.
func interruptedReply(t *testing.T) *conversation {
	t.Helper()
	c := thinkingTurn(t)
	c.enter(phaseReplying)
	c.start(nextTurn{slot: 0, woke: true, at: time.Now()})
	if c.phase != phaseIdle || c.pending == nil {
		t.Fatalf("after the interrupt: %s with pending %+v, want idle with one waiting", c.phase, c.pending)
	}
	return c
}

// A wake word over a reply shows as listening at once, while its turn still waits for the old run to
// close: what is said meanwhile is heard (#1462).
func TestTheRingListensWhileTheOldReplyCloses(t *testing.T) {
	c := interruptedReply(t)
	want := led.LookFor(wakeword.Effect(0), phaseListening.String())
	if got := c.claim.Showing().Effect; got == "" || got != want {
		t.Errorf("the ring shows %q while the turn waits, want %q", got, want)
	}
}

// A turn that waited and is then canceled, or can't open after all, leaves the ring dark.
func TestTheRingGoesOutWithAWaitingTurn(t *testing.T) {
	t.Run("canceled", func(t *testing.T) {
		c := interruptedReply(t)
		c.handle(event{kind: evCancel})
		if got := c.claim.Showing().Effect; got != "" || c.pending != nil {
			t.Errorf("the ring shows %q with pending %+v after a cancel, want nothing", got, c.pending)
		}
	})
	t.Run("could not open", func(t *testing.T) {
		c := interruptedReply(t)
		c.pending.slot = 99 // no such pipeline
		c.startPending()
		if c.phase != phaseIdle || c.pending != nil {
			t.Fatalf("a turn for no pipeline is %s with pending %+v, want idle", c.phase, c.pending)
		}
		if got := c.claim.Showing().Effect; got != "" {
			t.Errorf("the ring shows %q for a turn that did not open, want nothing", got)
		}
	})
}
