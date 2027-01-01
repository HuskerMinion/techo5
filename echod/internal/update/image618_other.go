//go:build !linux

package update

import (
	"context"
	"errors"
)

// Image slots only exist on the device.

func imageMode() bool { return false }

func installImage(context.Context, Manifest, func(float32), func(string)) error {
	return errors.New("update: image-slot installs only work on the device")
}

func CurrentImageStatus() ImageStatus { return ImageStatus{} }

func ReconcileImage(context.Context) ImageStatus { return ImageStatus{} }

func ImageResume(context.Context, func()) error {
	return errors.New("update: image slots only work on the device")
}

func ImageCancel(context.Context) error {
	return errors.New("update: image slots only work on the device")
}

func SwitchSlot(context.Context, string, func()) error {
	return errors.New("update: image slots only work on the device")
}
