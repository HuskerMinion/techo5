//go:build !dot && linux && !panel

package improv

import "testing"

// Identify blinks the page while it waits for a network, and ends dark.
func TestBlinkEndsDark(t *testing.T) {
	m := newTestImprov()
	m.show(Status{Phase: Waiting, Name: "Kitchen"})
	m.blink()
	if st := m.Status(); st.Lit || st.Phase != Waiting {
		t.Fatalf("after the blink: %+v", st)
	}
	m.show(Status{Phase: Joining})
	m.blink()
	if m.Status().Lit {
		t.Fatal("blinked while joining")
	}
}
