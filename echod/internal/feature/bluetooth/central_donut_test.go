//go:build dot && (donut || lidar)

package bluetooth

import "testing"

// The Echo Dot 3rd gen lends connections; the Echo Input and the Echo Plus 2nd gen, which share its
// build, do not.
func TestConnectionsOnlyOnTheDot3(t *testing.T) {
	if centralFor(true) == nil {
		t.Error("the Echo Dot 3rd gen has no GATT client to lend")
	}
	if centralFor(false) != nil {
		t.Error("an Echo Input or an Echo Plus 2nd gen lends connections, which is untried there")
	}
}
