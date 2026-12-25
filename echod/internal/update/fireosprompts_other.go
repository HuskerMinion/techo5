//go:build !linux

package update

import "errors"

func HasFireOSPrompts() bool { return false }

func FireOSPromptsOffer() (PromptsOffer, bool) { return PromptsOffer{}, false }

func RemoveFireOSPrompts(string) (int64, error) {
	return 0, errors.New("update: Fire OS's voice prompts are only on the device")
}
