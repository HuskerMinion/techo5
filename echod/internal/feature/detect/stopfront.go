package detect

import (
	"os"

	"github.com/HuskerMinion/techo5/echod/internal/lib/wake"
)

// stopExact is whether the built-in stop word runs on the exact front end on a board whose other words
// run on the approximate one. TECHO5_WAKE_FRONTEND=approx is the way back for it too.
var stopExact = os.Getenv("TECHO5_WAKE_FRONTEND") != "approx"

// onStopScale is whether a model is the built-in stop word on the exact front end beside words on the
// approximate one, and so has its scores put on the approximate one's scale (stopScale). A board that
// runs every word on the exact front end keeps the plain score, as its settings were made on it.
func onStopScale(m wake.Model, exact bool) bool { return m.BuiltInStop && stopExact && !exact }

// stopKnots pairs a score on the exact front end with what it counts as, from nothing to certain.
//
// The approximate front end hears the stop word badly over the device's own voice: four "stop"s over a
// reply on an Echo Dot 2nd gen scored 0.23, 0.23, 0.77 and 0.86 on it and 0.95, 0.91, 1.00 and 0.99 on
// the exact one (#1261). The exact one scores other speech higher too, words with an "st" in them most
// ("still", "strong"), so at the same cutoffs it would stop for a word nobody said about thirty times as
// often. Its score is therefore read against stricter marks. They are put on the scale the threshold
// setting, the allowance for the speaker and the near misses already use, so each of those keeps meaning
// what it did, and a threshold somebody chose stays where they put it.
var stopKnots = [][2]float64{{0, 0}, {0.30, 0.20}, {0.50, 0.30}, {0.80, 0.50}, {0.90, 0.60}, {0.97, 0.70}, {1, 1}}

// stopScale is a score on the exact front end as the stop word's threshold counts it.
func stopScale(s float64) float64 {
	last := stopKnots[0]
	for _, k := range stopKnots[1:] {
		if s <= k[0] {
			return last[1] + (max(s, last[0])-last[0])*(k[1]-last[1])/(k[0]-last[0])
		}
		last = k
	}
	return last[1]
}
