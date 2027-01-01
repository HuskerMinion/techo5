package serve

import "github.com/HuskerMinion/techo5/echod/pkg/addonapi"

// Add-on volume ("volume1"): volume.set goes straight to the speaker's side, as Sendspin's volume does.
// Nothing is held: the volume and the mute stay as they were set when the add-on stops.

// Volume is the speaker's side of add-on volume (Server.SetVolume). Level is in percent, 0 to 100. Both
// are called outside the server's lock, serialized by volumeMu so two requests cannot leave the saved
// level behind the live one. A call that would change nothing is the sink's to skip, and so is when a level
// is saved: Save, called when an add-on's last connection goes, stores one that still waits to be.
type Volume interface {
	SetLevel(percent int)
	SetMuted(muted bool)
	Save()
}

// SetVolume gives the server the speaker's side of add-on volume; nil refuses volume ops as unavailable.
func (s *Server) SetVolume(v Volume) {
	s.mu.Lock()
	s.volume = v
	s.mu.Unlock()
}

// volumeDrop saves a level that still waits to be saved, when an add-on's last connection goes.
func (s *Server) volumeDrop() {
	s.mu.Lock()
	v := s.volume
	s.mu.Unlock()
	if v != nil {
		v.Save()
	}
}

// volumeOp answers volume.set.
func (s *Server) volumeOp(c *conn, req addonapi.Request) (any, error) {
	s.mu.Lock()
	v := s.volume
	s.mu.Unlock()
	if v == nil {
		return nil, addonapi.Errorf(addonapi.CodeUnavailable, "this device has no volume control for an add-on")
	}
	s.mu.Lock()
	ok := c.a.volumeSets.take(s.Now())
	s.mu.Unlock()
	if !ok {
		s.strike(c.a)
		return nil, addonapi.Errorf(addonapi.CodeRateLimited, "volume.set at most %d times a second", addonapi.VolumeSetsPerSecond)
	}
	var set addonapi.VolumeSet
	if err := args(req, &set); err != nil {
		return nil, err
	}
	if err := addonapi.ValidVolumeSet(set); err != nil {
		return nil, err
	}
	s.volumeMu.Lock()
	defer s.volumeMu.Unlock()
	// A mute goes before the level, so a raise sent with it is never heard; an unmute goes after it, so
	// the old level is not heard first.
	if set.Muted != nil && *set.Muted {
		v.SetMuted(true)
	}
	if set.Level != nil {
		v.SetLevel(*set.Level)
	}
	if set.Muted != nil && !*set.Muted {
		v.SetMuted(false)
	}
	return nil, nil
}
