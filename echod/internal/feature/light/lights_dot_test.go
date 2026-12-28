//go:build dot

package light

import (
	"fmt"
	"testing"

	esphome "github.com/ygelfand/go-esphome-device"

	"github.com/HuskerMinion/techo5/echod/internal/hardware/led"
)

// Home Assistant is offered one light for each LED the device can light on its own, numbered from 1.
func TestOneLightPerLED(t *testing.T) {
	l := build()
	if len(l.segs) != led.Lights {
		t.Fatalf("%d lights, want %d", len(l.segs), led.Lights)
	}
	for i, s := range l.segs {
		if want := fmt.Sprintf("segment_%d", i+1); s.ObjectID != want {
			t.Errorf("light %d is %q, want %q", i, s.ObjectID, want)
		}
	}
}

// A light set by hand holds its own color and leaves its neighbors the ring's.
func TestALightSetByHandIsItsOwn(t *testing.T) {
	for i := range led.Lights {
		l := build()
		l.applySegment(l.segs[i], esphome.LightState{On: true, Brightness: 1, Red: 1})
		for k, c := range l.frame {
			want := led.Color{}
			if k == i {
				want = led.Color{R: 255}
			}
			if c != want {
				t.Errorf("light %d set: light %d is %v, want %v", i+1, k+1, c, want)
			}
		}
	}
}
