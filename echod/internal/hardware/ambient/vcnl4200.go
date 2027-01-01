//go:build !dot || iris

package ambient

import (
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/layout"
	"github.com/HuskerMinion/techo5/echod/internal/lib/i2c"
)

// The Lenovo ThinkSmart View has a Vishay VCNL4200 light and proximity sensor, which the kernel's
// vcnl4000 driver serves as an IIO device of that name: in_illuminance_raw counts, and
// in_illuminance_scale lux a count (0.024 on a unit read 2026-11-19). It is polled, as the TCS3400
// is.
const vcnl4200Name = "vcnl4000"

// viewGlass is the View's dark cover glass over the sensor, which passes about a hundredth of the
// light: beside an Echo 2 the View read 1/77 to 1/177 of its lux, so auto-brightness stayed near its
// dimmest in a lit room. The lux is multiplied by this to give the room's.
const viewGlass = 100

// The chip's proximity half: the kernel driver switches it on at probe and nothing here reads it, but
// its infrared LED adds to the light reading, which the glass factor makes show in a dark room (41 to
// 51 % screen instead of 30 %). It is shut down over I2C beside the driver, and looked at again now and
// then in case the driver has switched it back on.
const (
	vcnlBus    = 0
	vcnlAddr   = 0x51
	vcnlPSConf = 0x03   // PS_CONF1 (low byte) and PS_CONF2 (high byte)
	vcnlID     = 0x0E   // device ID: 0x58 in the low byte
	vcnlPSSD   = 0x0001 // PS_SD: the proximity half shut down
	vcnlIDLow  = 0x58

	proximityRecheck = 10 * time.Minute
)

// rawLux is an IIO light sensor read as raw counts times its scale, times factor for a window that
// lets less light through. stop, when set, keeps the proximity half shut down (polled with the light).
type rawLux struct {
	dir    string
	factor float64
	stop   func() (bool, error)
	next   time.Time
}

func (r *rawLux) sample() (float64, bool, error) {
	raw, err := readFloat(filepath.Join(r.dir, "in_illuminance_raw"))
	if err != nil {
		return 0, false, err
	}
	scale, err := readFloat(filepath.Join(r.dir, "in_illuminance_scale"))
	if err != nil {
		return 0, false, err
	}
	// After the reading, not before it: the driver switches the chip's halves on at its first light reading,
	// so a look before the first one finds the proximity half still off from power-on and would leave it on
	// until the next look.
	if r.stop != nil && !time.Now().Before(r.next) {
		r.next = time.Now().Add(proximityRecheck)
		if stopped, err := r.stop(); err != nil {
			slog.Warn("light sensor: could not shut the proximity half down", "err", err)
		} else if stopped {
			slog.Info("light sensor: proximity half shut down, its infrared kept out of the light reading")
		}
	}
	return raw * scale * r.factor, true, nil
}

func (*rawLux) close() error { return nil }

// vcnlBoard is the glass factor and the proximity shutdown for the board. Both are the ThinkSmart View's
// alone: the factor was measured behind its cover glass, and nothing on it reads the proximity half. The
// Lenovo Smart Display 8 has the same sensor and comes here too; its presence detection needs the proximity
// half, so there the lux is the driver's and the chip is left as the driver sets it.
func vcnlBoard(view bool) (float64, func() (bool, error)) {
	if view {
		return viewGlass, stopProximity
	}
	return 1, nil
}

// stopProximity sets PS_SD on the View's VCNL4200 if it is clear, and says whether it had to. The
// read and the write are each one transfer, so the driver cannot come in between their halves.
func stopProximity() (bool, error) {
	bus, err := i2c.Open(vcnlBus, vcnlAddr, true)
	if err != nil {
		return false, err
	}
	defer bus.Close()
	id, err := bus.ReadWordShared(vcnlID)
	if err != nil {
		return false, err
	}
	if id&0xff != vcnlIDLow {
		return false, fmt.Errorf("device id %#04x at 0x%02x is not a VCNL4200", id, vcnlAddr)
	}
	ps, err := bus.ReadWordShared(vcnlPSConf)
	if err != nil {
		return false, err
	}
	if ps&vcnlPSSD != 0 {
		return false, nil
	}
	return true, bus.WriteWord(vcnlPSConf, ps|vcnlPSSD)
}

func readFloat(path string) (float64, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return 0, err
	}
	return strconv.ParseFloat(strings.TrimSpace(string(b)), 64)
}

func (s *Sensor) startVCNL4200() error {
	dir, err := findIIO(vcnl4200Name)
	if err != nil {
		return fmt.Errorf("ambient: %w", err)
	}
	r := &rawLux{dir: dir}
	r.factor, r.stop = vcnlBoard(layout.ThinkSmart())
	lux, _, err := r.sample()
	if err != nil {
		return fmt.Errorf("ambient: %w", err)
	}
	s.mu.Lock()
	s.poll = r
	s.mu.Unlock()
	slog.Info("light sensor on", "device", dir, "period", period, "lux", lux)
	return nil
}
