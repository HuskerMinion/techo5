package echod

import (
	"strings"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/hardware/privacy"
)

// latchOnly is a mute held by the daemon whose latch can be read from another process but whose
// software part cannot (the 2nd gen Show 5: no converter cut to read).
type latchOnly struct{ latched bool }

func (l latchOnly) Get() (bool, error)     { return l.latched, nil }
func (l latchOnly) Set(bool) error         { return nil }
func (l latchOnly) Toggle() (bool, error)  { return l.latched, nil }
func (l latchOnly) HardwareActs(bool) bool { return true }
func (l latchOnly) Lag() time.Duration     { return 0 }
func (l latchOnly) Latched() (bool, error) { return l.latched, nil }

// The CLI says what it can see of the 2nd gen Show 5's mute: the button's latch, and that the software
// mute is the daemon's.
func TestDaemonHeldMuteWithoutAConverter(t *testing.T) {
	// No converter cut to read, whatever board and mixer the machine running the test has.
	codecCut = func() (bool, bool, error) { return false, false, nil }
	t.Cleanup(func() { codecCut = privacy.CodecCut })
	for _, tc := range []struct {
		latched bool
		want    []string
	}{
		{true, []string{"button latch: on", "MUTED"}},
		{false, []string{"button latch: off", "software mute: held by the running daemon"}},
	} {
		var out strings.Builder
		if err := daemonHeldMute(&out, latchOnly{tc.latched}); err != nil {
			t.Fatal(err)
		}
		for _, w := range tc.want {
			if !strings.Contains(out.String(), w) {
				t.Errorf("latched %v: %q does not say %q", tc.latched, out.String(), w)
			}
		}
	}
}
