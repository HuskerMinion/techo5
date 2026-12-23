//go:build dot && cannoli && !brownie && !churro

package privacy

import (
	"path/filepath"
	"strconv"
	"sync"

	"github.com/HuskerMinion/techo5/echod/internal/hardware/metrics"
)

// The Echo Dot 5th gen's mute light is on PWM channel 2 (init.ledcontroller.rc of Fire OS NS65751).
const (
	pwmChip       = "/sys/class/pwm/pwmchip0"
	pwmChannel    = "2"
	pwmPeriod     = 640000 // ns, the kernel's default for the channel
	pwmLowest     = 4500
	pwmFull       = 560000
	glacierLowest = 2500
	glacierFull   = 350000

	// glacierCover is the white cover's number in idme.
	glacierCover = 1
)

type pwmLight struct {
	channel      string
	lowest, full float64

	mu   sync.Mutex
	duty int
}

// LightDimmer is nil where the kernel has no such channel.
var LightDimmer = sync.OnceValue(func() Dimmer {
	light, ok := newPWMLight(pwmChip, metrics.Reader{}.CoverColor())
	if !ok {
		return nil
	}
	return light
})

func newPWMLight(chip string, cover int) (*pwmLight, bool) {
	light := &pwmLight{channel: filepath.Join(chip, "pwm"+pwmChannel), lowest: pwmLowest, full: pwmFull}
	if cover == glacierCover {
		light.lowest, light.full = glacierLowest, glacierFull
	}
	if !present(light.channel) {
		if err := write(filepath.Join(chip, "export"), pwmChannel); err != nil || !present(light.channel) {
			return nil, false
		}
	}
	if err := light.set("period", pwmPeriod); err != nil {
		return nil, false
	}
	return light, true
}

// dutyAt approximates Fire OS's table of 100 steps (muteTable in led_mute_ring_config_1.json): within 4% of
// it from a quarter of the range up, and within 14% below that.
func (l *pwmLight) dutyAt(level float64) int {
	level = min(max(level, 0), 1)
	return int(l.lowest + (l.full-l.lowest)*level*level)
}

func (l *pwmLight) SetLevel(level float64) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	duty := l.dutyAt(level)
	if duty == l.duty {
		return nil
	}
	if err := l.set("duty_cycle", duty); err != nil {
		return err
	}
	if l.duty == 0 {
		if err := l.set("enable", 1); err != nil {
			return err
		}
	}
	l.duty = duty
	return nil
}

func (l *pwmLight) set(attribute string, value int) error {
	return write(filepath.Join(l.channel, attribute), strconv.Itoa(value))
}
