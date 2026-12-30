//go:build !linux || !dot || !donut

package update

// AddonUpdateReserveMB has no estimate here: add-ons keep the build's usual reserve.
func AddonUpdateReserveMB(string) (int64, bool) { return 0, false }
