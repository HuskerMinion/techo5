//go:build dot && cannoli && brownie

package speaker

import (
	"os"
	"strings"
)

// jackState is the jack switch of Amazon's 4.9 kernel on the Echo Dot 4th gen and the Echo 4th gen, 1 while something is plugged in: an attribute of Amazon's
// accdet driver (accdet_amzn.c), since that kernel has no /sys/class/switch/h2w.
var jackState = "/sys/bus/platform/drivers/Accdet_Driver/accdet_plugged"

// jackSwitch49 is whether something is in the jack, by jackState.
func jackSwitch49() (bool, error) {
	b, err := os.ReadFile(jackState)
	return err == nil && strings.TrimSpace(string(b)) == "1", err
}
