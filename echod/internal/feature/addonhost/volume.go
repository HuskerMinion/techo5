package addonhost

import (
	"sync"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/feature/media"
	"github.com/HuskerMinion/techo5/echod/pkg/addonapi/serve"
)

// Add-on volume ("volume1"): wires pkg/addonapi/serve's volume sink to the device's own player, as
// Sendspin's volume is: the player owns the level, shows it in Home Assistant and remembers it. In quiet
// hours a raise stops at the night volume (CapRaise), and device.state says where it ended. A request for
// what the player already has does nothing.
//
// A level is on the speaker at once, but saved only once it has settled (saveAfter), or when the add-on
// disconnects: every save rewrites the settings file on the flash, and an add-on may fade the volume.

// saveAfter is how long after the last level it is saved.
const saveAfter = 2 * time.Second

type speakerVolume struct {
	player func() player
	after  time.Duration

	mu      sync.Mutex
	pending *time.Timer // the save still to come; nil when there is none
}

// player is the part of media.Player the sink uses; a seam for the tests.
type player interface {
	SetUnsaved(step int)
	SaveVolume()
	Volume() int
	Muted() bool
	CapRaise(to int) int
	Mute(muted bool)
}

// SetLevel turns percent into the device's steps and sets them through CapRaise, as Sendspin does.
func (s *speakerVolume) SetLevel(percent int) {
	p := s.player()
	step := p.CapRaise(percent * media.VolumeSteps / 100)
	if step == p.Volume() {
		return
	}
	p.SetUnsaved(step)
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.pending == nil {
		s.pending = time.AfterFunc(s.after, s.Save)
	} else {
		s.pending.Reset(s.after)
	}
}

func (s *speakerVolume) SetMuted(muted bool) {
	if p := s.player(); muted != p.Muted() {
		p.Mute(muted)
	}
}

// Save stores a level that still waits to be saved.
func (s *speakerVolume) Save() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.pending == nil {
		return
	}
	s.pending.Stop()
	s.pending = nil
	s.player().SaveVolume()
}

// startVolume hooks the server's volume.set sink to the device's player.
func (h *Host) startVolume() {
	h.srv.SetVolume(&speakerVolume{player: func() player { return media.Get() }, after: saveAfter})
}

// SetVolume overrides the server's volume.set sink (used by tests).
func (h *Host) SetVolume(v serve.Volume) { h.srv.SetVolume(v) }
