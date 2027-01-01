package addonapi

import "context"

// Add-on volume ("volume1"): an add-on with the volume.set capability sets the device's music volume
// and the speaker's mute, the same ones Sendspin and Spotify Connect set. device.state says them back
// (Volume, SpeakerMuted), the add-on's own changes included.

// LevelVolume1 is the catalog requires level for setting the volume (volume.set).
const LevelVolume1 = "volume1"

// CapVolumeSet lets an add-on set the device's volume and mute.
const CapVolumeSet = "volume.set"

// OpVolumeSet is volume.set's op.
const OpVolumeSet = "volume.set"

// VolumeSetsPerSecond and VolumeSetBurst bound how fast an add-on may call volume.set: each change is
// saved to flash and shown on the device.
const (
	VolumeSetsPerSecond = 4
	VolumeSetBurst      = 10
)

// VolumeSet is volume.set's arguments: Level is the volume in percent, Muted the speaker's mute. A field
// left out is left as it is; one of them is needed.
type VolumeSet struct {
	Level *int  `json:"level,omitempty"`
	Muted *bool `json:"muted,omitempty"`
}

// ValidVolumeSet checks a volume.set's arguments.
func ValidVolumeSet(v VolumeSet) error {
	if v.Level == nil && v.Muted == nil {
		return bad("volume.set needs a level or muted")
	}
	if v.Level != nil && (*v.Level < 0 || *v.Level > 100) {
		return bad("level is 0 to 100 percent, not %d", *v.Level)
	}
	return nil
}

// SetVolume sets the device's volume in percent (volume.set, volume1). The device takes it in its 30
// steps, and in quiet hours a raise stops at the night volume; device.state says where it ended.
func (c *Client) SetVolume(ctx context.Context, percent int) error {
	v := VolumeSet{Level: &percent}
	if err := ValidVolumeSet(v); err != nil {
		return err
	}
	return c.Call(ctx, OpVolumeSet, v, nil)
}

// SetMuted mutes or unmutes the speaker (volume.set, volume1), keeping its volume.
func (c *Client) SetMuted(ctx context.Context, muted bool) error {
	return c.Call(ctx, OpVolumeSet, VolumeSet{Muted: &muted}, nil)
}
