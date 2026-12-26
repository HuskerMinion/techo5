//go:build dot && !cannoli

package bluetooth

import "testing"

// The Echo 2nd gen shares the Dot 2nd gen's build and is the only one of the two to lend connections.
func TestConnectionsOnlyOnTheEcho2(t *testing.T) {
	if centralFor(true) == nil {
		t.Error("the Echo 2nd gen has no GATT client to lend")
	}
	if centralFor(false) != nil {
		t.Error("a Dot 2nd or 3rd gen lends connections, which its bluetoothd is not started for")
	}
}
