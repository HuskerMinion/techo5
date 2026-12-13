package addonhost

import (
	"github.com/HuskerMinion/techo5/echod/internal/feature/media"
	"github.com/HuskerMinion/techo5/echod/pkg/addonapi/serve"
)

// Add-on volume ("volume1"): wires pkg/addonapi/serve's volume sink to the device's own player, as
// Sendspin's volume is: the player owns the level, shows it in Home Assistant and remembers it. In quiet
// hours a raise stops at the night volume (CapRaise), and device.state says where it ended. A request for
// what the player already has does nothing: a Set saves to flash and shows the volume on the device.

type speakerVolume struct{}

// player is the part of media.Player the sink uses; a seam for the tests.
type player interface {
	Set(step int)
	Volume() int
	Muted() bool
	CapRaise(to int) int
	Mute(muted bool)
}

func (speakerVolume) SetLevel(percent int) { setLevel(media.Get(), percent) }

func (speakerVolume) SetMuted(muted bool) { setMuted(media.Get(), muted) }

// setLevel turns percent into the device's steps and sets them through CapRaise, as Sendspin does.
func setLevel(p player, percent int) {
	if step := p.CapRaise(percent * media.VolumeSteps / 100); step != p.Volume() {
		p.Set(step)
	}
}

func setMuted(p player, muted bool) {
	if muted != p.Muted() {
		p.Mute(muted)
	}
}

// startVolume hooks the server's volume.set sink to the device's player.
func (h *Host) startVolume() { h.srv.SetVolume(speakerVolume{}) }

// SetVolume overrides the server's volume.set sink (used by tests).
func (h *Host) SetVolume(v serve.Volume) { h.srv.SetVolume(v) }
