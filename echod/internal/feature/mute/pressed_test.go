package mute

import (
	"testing"
	"time"

	esphome "github.com/ygelfand/go-esphome-device"
)

// twoPartLine is the Echo 2nd gen's mute on Linux 6.1: the button's half, which the kernel flips on a
// press, and a software half beside it. The microphones are cut while either is set.
type twoPartLine struct {
	button, soft bool
}

func (l *twoPartLine) Get() (bool, error)   { return l.button || l.soft, nil }
func (l *twoPartLine) Set(muted bool) error { l.soft = muted; return nil }
func (l *twoPartLine) Toggle() (bool, error) {
	l.soft = !(l.button || l.soft)
	return l.button || l.soft, nil
}
func (l *twoPartLine) HardwareActs(bool) bool { return true }
func (l *twoPartLine) Lag() time.Duration     { return 0 }
func (l *twoPartLine) Pressed(was bool) {
	if was {
		l.soft = false
	}
}

// A press that ends a mute lets the software half go too. Before, a mute restored at start-up sat
// beside the button's and held the microphones through every press: each one said "muted" again.
func TestAPressThatUnmutesClearsTheSoftwareMuteToo(t *testing.T) {
	line := &twoPartLine{button: false, soft: true} // the button released by the kernel, a mute restored at start
	m := &Mute{sw: &esphome.Switch{}, line: line, store: func(bool) {}}
	m.sw.Set(true)
	var said []bool
	m.announce = func(muted, asked bool) { said = append(said, muted) }

	m.Toggle()

	if line.soft {
		t.Error("the software mute was left on")
	}
	if m.sw.Get() || len(said) != 1 || said[0] {
		t.Errorf("switch %v, said %v: want live", m.sw.Get(), said)
	}
}

// A press that mutes leaves the software half alone: the kernel's own half is the mute.
func TestAPressThatMutesLeavesTheSoftwareMuteAlone(t *testing.T) {
	line := &twoPartLine{button: true} // the kernel set its half on the press
	m := &Mute{sw: &esphome.Switch{}, line: line, store: func(bool) {}}
	m.announce = func(bool, bool) {}

	m.Toggle()

	if line.soft || !m.sw.Get() {
		t.Errorf("soft %v, switch %v: want the button's mute alone", line.soft, m.sw.Get())
	}
}
