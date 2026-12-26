//go:build dot

package all

import (
	"testing"

	esphome "github.com/ygelfand/go-esphome-device"

	"github.com/HuskerMinion/techo5/echod/internal/component"
)

// A Dot takes show_entities and does nothing: a call that names nothing, which a device with a screen
// may refuse, is taken too.
func TestADotTakesShowEntities(t *testing.T) {
	var found []*esphome.Action
	for _, a := range component.Default().Actions() {
		if a.Name == "show_entities" {
			found = append(found, a)
		}
	}
	if len(found) != 1 {
		t.Fatalf("show_entities registered %d times", len(found))
	}
	if _, err := found[0].Run(esphome.Call{}); err != nil {
		t.Errorf("show_entities on a Dot: %v", err)
	}
}
