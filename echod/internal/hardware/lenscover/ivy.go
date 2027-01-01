//go:build !dot && !spot && !panel

package lenscover

import "github.com/HuskerMinion/techo5/echod/internal/layout"

// ivyPins reads the pin table; tests stand in for it.
var ivyPins = layout.SparrowPinLevels

// The Lenovo Smart Display 7's shutter is a pin its kernel hands to nobody, so it is read from the pin
// table, as the microphone switch is. It is only ever read.
func init() {
	if layout.Ivy() {
		coverPin = ivyCovered
	}
}

func ivyCovered() (bool, error) {
	lv, err := ivyPins(layout.IvyShutterPin)
	if err != nil {
		return false, err
	}
	return lv[layout.IvyShutterPin] != layout.IvyShutterOpen, nil
}
