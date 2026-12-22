package voice

import "testing"

// Words can still come in while a turn listens or waits on the pipeline; none do once it replies (#1170).
func TestATurnMayAnswerARingUntilItReplies(t *testing.T) {
	for p, want := range map[phase]bool{
		phaseIdle: false, phaseListening: true, phaseThinking: true, phaseReplying: false,
	} {
		if got := hearing(p); got != want {
			t.Errorf("hearing(%v) = %v, want %v", p, got, want)
		}
	}
}
