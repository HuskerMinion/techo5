//go:build !linux || panel || (cannoli && !brownie)

package maintenance

import "errors"

// trimEnabled is false on builds that never trim eMMC: the panel build runs inside an Android app
// (where Android trims storage on its own), and the Echo Dot 5th gen (cannoli) uses raw NAND with
// UBI rather than eMMC.
const trimEnabled = false

func trimDir(string) (uint64, error) {
	return 0, errors.New("fstrim is not supported on this build")
}
