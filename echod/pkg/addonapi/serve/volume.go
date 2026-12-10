package serve

import "github.com/HuskerMinion/techo5/echod/pkg/addonapi"

// Add-on volume ("volume1"): volume.set goes straight to the speaker's side, as Sendspin's volume does.
// Nothing is held: the volume and the mute stay as they were set when the add-on stops.

// Volume is the speaker's side of add-on volume (Server.SetVolume). Level is in percent, 0 to 100.
type Volume interface {
	SetLevel(percent int)
	SetMuted(muted bool)
}

// SetVolume gives the server the speaker's side of add-on volume; nil refuses volume ops as unavailable.
func (s *Server) SetVolume(v Volume) {
	s.mu.Lock()
	s.volume = v
	s.mu.Unlock()
}

// volumeOp answers volume.set.
func (s *Server) volumeOp(req addonapi.Request) (any, error) {
	s.mu.Lock()
	v := s.volume
	s.mu.Unlock()
	if v == nil {
		return nil, addonapi.Errorf(addonapi.CodeUnavailable, "this device has no volume control for an add-on")
	}
	var set addonapi.VolumeSet
	if err := args(req, &set); err != nil {
		return nil, err
	}
	if err := addonapi.ValidVolumeSet(set); err != nil {
		return nil, err
	}
	if set.Level != nil {
		v.SetLevel(*set.Level)
	}
	if set.Muted != nil {
		v.SetMuted(*set.Muted)
	}
	return nil, nil
}
