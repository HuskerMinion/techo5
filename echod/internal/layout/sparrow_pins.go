//go:build !dot && !spot && !panel

package layout

import (
	"bufio"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
)

// SparrowPins is the Lenovo Smart Clock's pin table: MediaTek's pinctrl lists every pin of the SoC
// with its mode, direction, output and input level, one line each ("  23: 000101100"), and reading it
// moves nothing. The clock's controls are read here rather than through gpiolib because Lenovo's
// kernel leaves the keypad driver off: Vol+ sits on a keypad column (pin 42) whose mode a GPIO
// export would change.
const SparrowPins = "/sys/devices/platform/soc/1000b000.pinctrl/mt_gpio"

// SparrowPinLevels reads the input level of each pin asked for, from one read of the table.
func SparrowPinLevels(pins ...int) (map[int]bool, error) {
	f, err := os.Open(SparrowPins)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return sparrowPinLevels(f, pins...)
}

// sparrowPinLevels is SparrowPinLevels on a table already open.
func sparrowPinLevels(r io.Reader, pins ...int) (map[int]bool, error) {
	want := map[int]bool{}
	for _, p := range pins {
		want[p] = true
	}
	got := map[int]bool{}
	sc := bufio.NewScanner(r)
	for sc.Scan() {
		num, rest, ok := strings.Cut(strings.TrimSpace(sc.Text()), ":")
		if !ok {
			continue
		}
		n, err := strconv.Atoi(num)
		if err != nil || !want[n] {
			continue
		}
		// MODE, DIR, DOUT, DIN: the fourth character is the level on the pad.
		v := strings.TrimSpace(rest)
		if len(v) < 4 {
			return nil, fmt.Errorf("pin %d: unexpected line %q", n, sc.Text())
		}
		got[n] = v[3] == '1'
	}
	if err := sc.Err(); err != nil {
		return nil, err
	}
	for _, p := range pins {
		if _, ok := got[p]; !ok {
			return nil, fmt.Errorf("pin %d not in %s", p, SparrowPins)
		}
	}
	return got, nil
}
