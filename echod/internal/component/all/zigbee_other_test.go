//go:build !(dot && cannoli && brownie && laser) && !(dot && lidar)

package all

import (
	"strings"
	"testing"

	"github.com/HuskerMinion/techo5/echod/internal/component"
)

// No other device has the component, or an entity of its.
func TestNoZigbeeRadioHere(t *testing.T) {
	for _, c := range component.Default().All() {
		if strings.Contains(c.Name(), "zigbee") {
			t.Errorf("the component %q is registered on this device", c.Name())
		}
	}
	for _, e := range component.Default().Entities() {
		if strings.Contains(objectID(e), "zigbee") {
			t.Errorf("the entity %q is on this device", objectID(e))
		}
	}
}
