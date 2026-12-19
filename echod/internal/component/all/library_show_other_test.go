//go:build dot || spot

package all

import (
	"testing"

	"github.com/HuskerMinion/techo5/echod/internal/component"
)

// The Spot and the Dot have no music library to put up, so they offer no library_show (#1078): an
// automation calling it on them fails as an unknown action rather than as one that does nothing.
func TestNoLibraryShowActionHere(t *testing.T) {
	for _, a := range component.Default().Actions() {
		if a.Name == "library_show" {
			t.Error("library_show is offered on a device with no music library")
		}
	}
}
