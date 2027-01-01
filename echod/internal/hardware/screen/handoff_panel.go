//go:build panel

package screen

import (
	"errors"

	"github.com/HuskerMinion/techo5/echod/pkg/addonapi"
)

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
	Inputs     []addonapi.PanelInput
}

var AllowInputAddress = func(string) bool { return false }

func (d *Device) Yield(uint32) (PanelInfo, error) {
	return PanelInfo{}, errors.New("screen: panel app surface cannot be yielded")
}

func (d *Device) SyncInputs(uint32) []addonapi.PanelInput { return nil }

func (d *Device) Revoke() {}

func (d *Device) Reclaim() {}

func (d *Device) SuspendForVideo() error {
	return errors.New("screen: panel app surface cannot suspend for video")
}

func (d *Device) ResumeFromVideo() {}

func (d *Device) Yielded() bool { return false }
