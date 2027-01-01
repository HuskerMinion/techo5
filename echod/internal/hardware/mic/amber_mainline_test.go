//go:build !dot && !spot && !panel

package mic

import "testing"

// The Smart Display 8's mainline routes are the ThinkSmart's but for the decimators' volume, and
// taking that from the ThinkSmart's must leave the ThinkSmart's own as it was.
func TestAmberMainlineKernel(t *testing.T) {
	if len(amberMainlineKernel.controls) != len(thinkSmartKernel.controls) {
		t.Fatalf("controls: %d, want %d", len(amberMainlineKernel.controls), len(thinkSmartKernel.controls))
	}
	for i, c := range amberMainlineKernel.controls {
		ts := thinkSmartKernel.controls[i]
		if c.name != ts.name {
			t.Fatalf("control %d: %q, want %q", i, c.name, ts.name)
		}
		switch c.name {
		case "TX1 Digital Volume", "TX2 Digital Volume":
			if c.value != 108 || ts.value != 115 {
				t.Errorf("%s: amber %d, ThinkSmart %d; want 108 and 115", c.name, c.value, ts.value)
			}
		default:
			if c.value != ts.value {
				t.Errorf("%s: amber %d, ThinkSmart %d", c.name, c.value, ts.value)
			}
		}
	}
	if !amberMainlineKernel.softRef || amberMainlineKernel.micDevice != 1 {
		t.Error("amber mainline lost the ThinkSmart's front end or software reference")
	}
}
