package detect

import (
	"math"
	"path/filepath"
	"testing"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/hardware/mic"
)

// Wake word direction exists exactly where the array was measured, and nowhere else: a board that
// cannot tell must not grow an entity that never says anything.
func TestDirectionOnlyWhereTheArrayWasMeasured(t *testing.T) {
	d := newDirection()
	if got := d != nil; got != mic.HasDirection() {
		t.Errorf("direction entity offered: %v, array measured: %v", got, mic.HasDirection())
	}
	if d != nil && (len(d.entities()) != 2 || d.send.ObjectID != "send_wake_direction") {
		t.Errorf("entities %v, want the sensor and Send wake word direction", d.entities())
	}
	// Nothing to set on a board without one, and nothing breaks for asking.
	var none *direction
	none.set()
	if none.entities() != nil {
		t.Error("a board without a direction lists entities for it")
	}
}

// While Send wake word direction is off the sensor stays unknown, even with a bearing to hand and a wake
// word heard: where somebody stood is not sent unless chosen. Turned off again, the last bearing goes.
func TestDirectionUnknownWhileSendIsOff(t *testing.T) {
	d := newDirection()
	if d == nil {
		t.Skip("no measured array on this board")
	}
	config.Use(filepath.Join(t.TempDir(), "state.json"))
	was := facing
	facing = func() (float64, bool) { return 0.25, true }
	t.Cleanup(func() { facing = was; mic.Get().KeepFacing("wake direction", false) })

	unknown := func(when string) {
		t.Helper()
		if v := d.sensor.Get(); !math.IsNaN(float64(v)) {
			t.Errorf("%s: sensor reads %v, want unknown", when, v)
		}
	}

	d.restore(config.Get())
	if d.send.Get() {
		t.Fatal("Send wake word direction is on before anybody chose it")
	}
	unknown("restored off")
	d.set()
	unknown("wake word heard while off")

	d.setSend(true)
	d.set()
	if v := d.sensor.Get(); v != 90 {
		t.Fatalf("sensor reads %v while on, want 90", v)
	}

	d.setSend(false)
	unknown("turned off after a bearing")
	d.set()
	unknown("wake word heard after turning off")
}
