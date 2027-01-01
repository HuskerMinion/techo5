//go:build !dot || iris

package ambient

import (
	"fmt"
	"log/slog"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/lib/i2c"
)

// The Lenovo Smart Clock's light sensor: a Lite-On LTR-578ALS light and proximity sensor at 0x53 on
// I2C0. Lenovo's 4.4 kernel has no driver for it (the device tree's als_ps@0 is MediaTek's empty
// hwmsensor placeholder, so there is no m_alsps_misc); Android Things' OEM app read it from user space
// through Peripheral I/O (oemcustom.drivers.Ltr578), and so does this, through /dev/i2c-0.
//
// The settings and the lux formula are the OEM app's: gain 18x, 20-bit readings every 500 ms, and
// lux as the count over three, with three counts and under read as dark. The window over the sensor
// accounts for the three: the datasheet's count-to-lux for that gain and resolution is 1/120.
const (
	ltrBus  = 0
	ltrAddr = 0x53

	ltrMainCtrl = 0x00 // bit 1 switches the light half on, bit 0 the proximity half
	ltrMeasRate = 0x04 // resolution (bits 6..4) and rate (bits 2..0)
	ltrGain     = 0x05
	ltrPartID   = 0x06 // 0xb1: part 0xb, revision 1
	ltrData0    = 0x0D // twenty bits, low byte first; the top four in the third register's low nibble

	ltrALSOn    = 0x02
	ltrGain18   = 0x04
	ltrRate500  = 0x03 // 20-bit (400 ms) every 500 ms
	ltrPartMask = 0xF0
	ltrPart     = 0xB0
)

type ltr578 struct {
	bus *i2c.Bus
}

// openLTR578 checks the part, switches the light half on and waits out its first reading.
func openLTR578() (*ltr578, error) {
	bus, err := i2c.Open(ltrBus, ltrAddr, false)
	if err != nil {
		return nil, err
	}
	fail := func(what string, err error) (*ltr578, error) {
		bus.Close()
		return nil, fmt.Errorf("ltr578: %s: %w", what, err)
	}
	id, err := bus.ReadReg(ltrPartID)
	if err != nil {
		return fail("reading the part id", err)
	}
	if id&ltrPartMask != ltrPart {
		bus.Close()
		return nil, fmt.Errorf("ltr578: part id %#02x is not an LTR-578", id)
	}
	if err := bus.WriteReg(ltrGain, ltrGain18); err != nil {
		return fail("setting the gain", err)
	}
	if err := bus.WriteReg(ltrMeasRate, ltrRate500); err != nil {
		return fail("setting the rate", err)
	}
	ctrl, err := bus.ReadReg(ltrMainCtrl)
	if err != nil {
		return fail("reading the control register", err)
	}
	if err := bus.WriteReg(ltrMainCtrl, ctrl|ltrALSOn); err != nil {
		return fail("switching it on", err)
	}
	time.Sleep(600 * time.Millisecond)
	return &ltr578{bus: bus}, nil
}

// count is the last raw reading, 0..2^20-1.
func (l *ltr578) count() (int, error) {
	var b [3]uint8
	for i := range b {
		v, err := l.bus.ReadReg(ltrData0 + uint8(i))
		if err != nil {
			return 0, err
		}
		b[i] = v
	}
	return ltrCount(b[0], b[1], b[2]), nil
}

func ltrCount(lo, mid, hi uint8) int { return int(hi&0x0F)<<16 | int(mid)<<8 | int(lo) }

// ltrLux is the OEM app's formula for a production unit.
func ltrLux(n int) float64 {
	if n <= 3 {
		return 0
	}
	return float64(n) / 3
}

func (l *ltr578) sample() (float64, bool, error) {
	n, err := l.count()
	if err != nil {
		return 0, false, err
	}
	return ltrLux(n), true, nil
}

func (l *ltr578) close() error {
	if ctrl, err := l.bus.ReadReg(ltrMainCtrl); err == nil {
		_ = l.bus.WriteReg(ltrMainCtrl, ctrl&^ltrALSOn)
	}
	return l.bus.Close()
}

// startLTR578 opens the clock's sensor.
func (s *Sensor) startLTR578() error {
	l, err := openLTR578()
	if err != nil {
		return fmt.Errorf("ambient: %w", err)
	}
	s.mu.Lock()
	s.poll = l
	s.mu.Unlock()
	n, _ := l.count()
	slog.Info("light sensor on", "device", fmt.Sprintf("/dev/i2c-%d 0x%02x", ltrBus, ltrAddr), "period", period, "lux", ltrLux(n))
	return nil
}
