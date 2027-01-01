package metrics

import (
	"math"
	"strconv"
	"strings"
	"sync"

	"github.com/HuskerMinion/techo5/echod/internal/layout"
)

// The Echo Spot's OPT3001 on 6.18. The mainline driver gives the lux that reaches the chip, behind the
// cover glass. Amazon's driver (drivers/iio/light/opt3001.c, als_get_data) scales it by what the unit's
// own chip read under 300 lux at the factory, which idme holds in "alscal". This is Amazon's arithmetic,
// so a unit on 6.18 reports what it did on 4.9 (techo5-spot#25: about 2 where 4.9 gave 20 to 30).

// opt3001EVT is the board of the first test units, whose reading Amazon's driver takes at 10/23.
const opt3001EVT = "0130001200130017"

// opt3001Cal is one unit's calibration.
type opt3001Cal struct {
	at300 int64 // what the chip read under 300 lux, in thousandths of a lux
	evt   bool
}

// parseOPT3001Cal reads idme's alscal ("00,06" or "00,06.23": the reading in the dark, which Amazon's
// driver doesn't use, then the one at 300 lux, its whole part in hex) and board_id. ok is false when
// there is no calibration in it.
func parseOPT3001Cal(alscal, boardID string) (opt3001Cal, bool) {
	_, at300, found := strings.Cut(strings.TrimSpace(strings.TrimRight(alscal, "\x00")), ",")
	if !found {
		return opt3001Cal{}, false
	}
	whole, part, _ := strings.Cut(at300, ".")
	n, err := strconv.ParseInt(whole, 16, 32)
	if err != nil {
		return opt3001Cal{}, false
	}
	var thousandths int64
	if part != "" {
		if thousandths, err = strconv.ParseInt(part, 10, 32); err != nil {
			return opt3001Cal{}, false
		}
		// By size and not by digits, as Amazon's does: ".05" counts as .5 there too.
		switch {
		case thousandths < 10:
			thousandths *= 100
		case thousandths < 100:
			thousandths *= 10
		}
	}
	c := opt3001Cal{at300: n*1000 + thousandths, evt: strings.HasPrefix(boardID, opt3001EVT)}
	return c, c.at300 > 0
}

// lux is Amazon's reading, in whole lux, for what the mainline driver gives.
func (c opt3001Cal) lux(v float64) float64 {
	num, den := 300.0, float64(c.at300)
	if c.evt {
		num, den = num*10, den*23
	}
	return math.Floor(math.Round(v*1000) * num / den)
}

// opt3001Calibration is this unit's calibration, read from idme once; ok only on a Spot on 6.18 with a
// readable alscal.
var opt3001Calibration = sync.OnceValues(func() (opt3001Cal, bool) {
	if !layout.SpotMainline() {
		return opt3001Cal{}, false
	}
	return parseOPT3001Cal(layout.Idme("alscal"), layout.Idme("board_id"))
})
