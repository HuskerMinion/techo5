//go:build !linux

package update

import "errors"

// ButtonRemovePrompts is the button's name; there is one on an Echo Dot only.
const ButtonRemovePrompts = "Remove Fire OS voice prompts"

func HasFireOSPrompts() bool { return false }

func RemoveFireOSPrompts() (int64, error) {
	return 0, errors.New("update: Fire OS's voice prompts are only on the device")
}
