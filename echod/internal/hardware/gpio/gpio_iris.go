//go:build iris

package gpio

import "errors"

// The Iris has no hardware mute line to drive: its switch on the back cuts the microphones by itself, the
// button in front is read by the buttons package, and the cut from Home Assistant is software-only. Microphone() and LED()
// return errors to let the caller fall back to the software mute.

var errNoHardware = errors.New("no hardware mute GPIO on this device")

// Mute controls the hardware microphone cut.
type Mute struct{}

func (m *Mute) Set(muted bool) error          { return errNoHardware }
func (m *Mute) Get() (bool, error)            { return false, errNoHardware }
func (m *Mute) Toggle() (muted bool, _ error) { return false, errNoHardware }

// MuteLED is the mute indicator LED.
type MuteLED struct{}

func (l *MuteLED) SetBright(bright bool) error { return errNoHardware }
func (l *MuteLED) Bright() (bool, error)       { return false, errNoHardware }

func Microphone() (*Mute, error) { return nil, errNoHardware }
func LED() (*MuteLED, error)     { return nil, errNoHardware }
