package main

import "math"

// fakeVolume is the fake's side of add-on volume (serve.Volume, volume1): it logs what the add-on set and
// keeps it in the device's state, as a device's player does, on every family.
type fakeVolume struct{ d *fake }

// SetLevel takes percent in the device's 30 steps, rounded down, and device.state says step/30.
func (f fakeVolume) SetLevel(percent int) {
	step := percent * 30 / 100
	f.d.mu.Lock()
	was := f.d.state.Volume
	f.d.state.Volume = math.Round(float64(step)/30*100) / 100
	moved := f.d.state.Volume != was
	f.d.mu.Unlock()
	if moved {
		f.d.say("the volume is step %d of 30 (%d%% asked)", step, percent)
		f.d.srv.DeviceStateChanged(f.d.DeviceState())
	}
}

// Save has nothing to do: the fake keeps no settings on flash.
func (fakeVolume) Save() {}

func (f fakeVolume) SetMuted(muted bool) {
	f.d.mu.Lock()
	moved := f.d.state.SpeakerMuted != muted
	f.d.state.SpeakerMuted = muted
	f.d.mu.Unlock()
	if moved {
		f.d.say("the speaker is muted: %v", muted)
		f.d.srv.DeviceStateChanged(f.d.DeviceState())
	}
}
