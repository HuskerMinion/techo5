//go:build !iris

package clockdisplay

import (
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/hardware/segclock"
)

func irisLux() func() (float64, bool) { return nil }

func irisWeather(*segclock.Face, time.Time, bool) {}
