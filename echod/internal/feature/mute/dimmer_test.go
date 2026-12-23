package mute

import (
	"math"
	"testing"

	"github.com/HuskerMinion/techo5/echod/internal/feature/light"
)

type fakeDimmer struct{ level float64 }

func (f *fakeDimmer) SetLevel(level float64) error {
	f.level = level
	return nil
}

func TestTheRoomReplacesTheSliderOnlyWhileAdaptiveIsOn(t *testing.T) {
	hardware, saved := &fakeDimmer{}, 0
	d := newDimmer(hardware, func(percent int) error {
		saved = percent
		return nil
	})
	shows := func(what string, want float64) {
		t.Helper()
		if math.Abs(hardware.level-want) > 1e-6 {
			t.Errorf("%s: level %v, want %v", what, hardware.level, want)
		}
	}

	d.restore(40)
	shows("restored", 0.4)

	d.room = light.RoomLevel{On: true, Level: 0.02}
	d.show()
	shows("adaptive in a dark room", 0.02)

	d.slider.OnCommand(70)
	shows("the slider while adaptive", 0.02)
	if saved != 70 {
		t.Errorf("saved %d, want 70", saved)
	}

	d.room = light.RoomLevel{}
	d.show()
	shows("adaptive off", 0.7)
}
