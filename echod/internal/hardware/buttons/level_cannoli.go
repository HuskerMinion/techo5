//go:build dot && cannoli && !brownie && !churro

package buttons

import (
	"os"
	"strings"

	"github.com/HuskerMinion/techo5/echod/internal/lib/i2c"
)

// The Echo Dot 5th gen's mute button is an input of a CPLD that loses an interrupt raised while another is
// being cleared (drivers/gpio/gpio-amzncpld.c in Amazon's GPL tree). After a lost release, the kernel has
// the button down until its next press. The level is register 0xF0, bit 1, low while the button is down.
const (
	cpldName       = "/sys/bus/i2c/devices/4-0008/name"
	cpldModel      = "cpld45575"
	cpldBus        = 4
	cpldAddress    = 0x08
	cpldInputs     = 0xF0
	cpldMuteButton = 1 << 1
)

func init() {
	name, err := os.ReadFile(cpldName)
	if err != nil || strings.TrimSpace(string(name)) != cpldModel {
		return
	}
	isUp = func(button Name) bool {
		if button != Mute {
			return false
		}
		bus, err := i2c.Open(cpldBus, cpldAddress, true)
		if err != nil {
			return false
		}
		defer bus.Close()
		inputs, err := bus.ReadRegShared(cpldInputs)
		return err == nil && inputs&cpldMuteButton != 0
	}
}
