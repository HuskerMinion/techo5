//go:build panel

package screen

import "errors"

// PanelInfo is for the same calls as on an Echo's panel (handoff.go); add-ons do not run on an
// Android Panel.
type PanelInfo struct {
	Kind       string
	Device     string
	RenderNode string
	Connector  string
	Width      int
	Height     int
	Rotation   int
}

func (d *Device) Yield(uint32) (PanelInfo, error) {
	return PanelInfo{}, errors.New("screen: panel app surface cannot be yielded")
}

func (d *Device) Revoke() {}

func (d *Device) Reclaim() {}

func (d *Device) Yielded() bool { return false }
