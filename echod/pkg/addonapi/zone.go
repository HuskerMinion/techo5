package addonapi

import (
	"errors"
	"time"

	"github.com/HuskerMinion/techo5/echod/pkg/tzrule"
)

// Location is the device's time zone (Device.TimeZone, from stage 4) as a location, for telling the
// time as the device does: an add-on's own clock is UTC. The zone is an IANA name when it was chosen on
// the device, which needs a zone database (import time/tzdata to carry one), or the POSIX rule Home
// Assistant gives its devices, which needs none.
func (d Device) Location() (*time.Location, error) {
	if d.TimeZone == "" {
		return nil, errors.New("addonapi: the device gave no time zone (a device before stage 4, or none set)")
	}
	if loc, err := time.LoadLocation(d.TimeZone); err == nil {
		return loc, nil
	}
	if tzrule.Is(d.TimeZone) {
		return tzrule.Load(d.TimeZone)
	}
	return time.LoadLocation(d.TimeZone)
}
